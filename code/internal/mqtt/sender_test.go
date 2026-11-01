package mqtt

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

// pubToken is a publish token completed by the test.
type pubToken struct {
	paho.Token
	done chan struct{}
	err  error
}

func newPubToken(err error) *pubToken { return &pubToken{done: make(chan struct{}), err: err} }

func (p *pubToken) Done() <-chan struct{} { return p.done }
func (p *pubToken) Error() error          { return p.err }

// senderClient is a paho.Client that records what the sender hands over.
type senderClient struct {
	paho.Client
	mu     sync.Mutex
	opens  func() bool // nil means open
	topics []string
	tokens map[string]*pubToken
	gate   chan struct{} // when set, Publish waits for it to be closed
	// acked completes the token at once when true for the topic.
	acked func(topic string) bool
}

func (s *senderClient) IsConnectionOpen() bool {
	s.mu.Lock()
	f := s.opens
	s.mu.Unlock()
	return f == nil || f()
}

func (s *senderClient) Publish(topic string, _ byte, _ bool, _ any) paho.Token {
	if s.gate != nil {
		<-s.gate
	}
	tok := newPubToken(nil)
	s.mu.Lock()
	s.topics = append(s.topics, topic)
	if s.tokens == nil {
		s.tokens = map[string]*pubToken{}
	}
	s.tokens[topic] = tok
	acked := s.acked
	s.mu.Unlock()
	if acked == nil || acked(topic) {
		close(tok.done)
	}
	return tok
}

func (s *senderClient) Disconnect(uint) {}

func (s *senderClient) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.topics...)
}

// startedClient returns a Client whose sender drives fake.
func startedClient(fake *senderClient) *Client {
	c := New(Config{})
	cn := newConn(1)
	cn.pc = fake
	cn.connected.Store(true)
	c.paho = fake
	c.cur = cn
	c.startSender(fake, nil)
	return c
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func results(n int) (chan struct {
	i   int
	err error
}, func(int) func(error)) {
	ch := make(chan struct {
		i   int
		err error
	}, n)
	return ch, func(i int) func(error) {
		return func(err error) {
			ch <- struct {
				i   int
				err error
			}{i, err}
		}
	}
}

func TestSenderKeepsThePublishOrder(t *testing.T) {
	fake := &senderClient{}
	c := startedClient(fake)
	ch, mk := results(10)
	var want []string
	for i := range 10 {
		topic := "t/" + strconv.Itoa(i)
		want = append(want, topic)
		if err := c.Publish(topic, nil, mk(i)); err != nil {
			t.Fatal(err)
		}
	}
	for range 10 {
		if r := <-ch; r.err != nil {
			t.Errorf("done(%d) = %v", r.i, r.err)
		}
	}
	if got := strings.Join(fake.sent(), ","); got != strings.Join(want, ",") {
		t.Errorf("order = %s", got)
	}
	c.Disconnect()
}

func TestMissingPubackDoesNotDelayTheNextCommand(t *testing.T) {
	fake := &senderClient{acked: func(topic string) bool { return topic != "t/0" }}
	c := startedClient(fake)
	ch, mk := results(2)
	c.Publish("t/0", nil, mk(0))
	c.Publish("t/1", nil, mk(1))
	start := time.Now()
	r := <-ch
	if r.i != 1 || r.err != nil {
		t.Fatalf("first result = %+v, want t/1 acknowledged", r)
	}
	r = <-ch
	if r.i != 0 || r.err == nil || !strings.Contains(r.err.Error(), "not acknowledged") {
		t.Fatalf("second result = %+v, want a timeout for t/0", r)
	}
	if d := time.Since(start); d < publishTimeout/2 || d > publishTimeout+time.Second {
		t.Errorf("timeout after %s, want about %s", d, publishTimeout)
	}
	c.Disconnect()
}

func TestCommandIsDroppedWhenTheConnectionClosedBeforeSending(t *testing.T) {
	var calls int
	var mu sync.Mutex
	fake := &senderClient{opens: func() bool {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return calls == 1 // open for Publish's check, closed at send time
	}}
	c := startedClient(fake)
	ch, mk := results(1)
	if err := c.Publish("t/0", nil, mk(0)); err != nil {
		t.Fatal(err)
	}
	if r := <-ch; !errors.Is(r.err, ErrNotConnected) {
		t.Errorf("done = %v, want ErrNotConnected", r.err)
	}
	if n := len(fake.sent()); n != 0 {
		t.Errorf("%d commands sent on a closed connection", n)
	}
	c.Disconnect()
}

func TestFullQueueReturnsAnErrorNamingTheTopic(t *testing.T) {
	fake := &senderClient{gate: make(chan struct{})}
	c := startedClient(fake)
	// One command is held by the sender, sendQueueSize wait in the queue.
	for i := range sendQueueSize + 1 {
		eventually(t, "room in the queue", func() bool {
			return c.Publish("t/"+strconv.Itoa(i), nil, func(error) {}) == nil
		})
	}
	err := c.Publish("t/full", nil, func(error) {})
	if err == nil || errors.Is(err, ErrNotConnected) || !strings.Contains(err.Error(), "t/full") {
		t.Errorf("err = %v, want a queue-full error naming the topic", err)
	}
	close(fake.gate)
	c.Disconnect()
}

func TestDisconnectReportsQueuedCommandsAndLeavesNoGoroutine(t *testing.T) {
	before := runtime.NumGoroutine()
	fake := &senderClient{gate: make(chan struct{}), acked: func(string) bool { return false }}
	c := startedClient(fake)
	ch, mk := results(5)
	for i := range 5 {
		if err := c.Publish("t/"+strconv.Itoa(i), nil, mk(i)); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the sender to be inside Publish", func() bool { return len(c.queue) == 4 })
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(fake.gate)
	}()
	c.Disconnect()
	for range 5 {
		if r := <-ch; !errors.Is(r.err, ErrNotConnected) {
			t.Errorf("done(%d) = %v, want ErrNotConnected", r.i, r.err)
		}
	}
	if n := len(fake.sent()); n > 1 {
		t.Errorf("%d commands sent during Disconnect, want at most the one in flight", n)
	}
	if err := c.Publish("t/late", nil, func(error) {}); !errors.Is(err, ErrNotConnected) {
		t.Errorf("Publish after Disconnect = %v", err)
	}
	c.Disconnect() // idempotent
	eventually(t, "the goroutines to end", func() bool { return runtime.NumGoroutine() <= before })
}

func TestDisconnectWithoutConnect(t *testing.T) {
	c := New(Config{})
	c.Disconnect()
	c.Disconnect()
}

// lockedBuffer is a bytes.Buffer safe for a logger.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestWriteStallLosesTheConnection(t *testing.T) {
	port := stalledBroker(t)
	var logs lockedBuffer
	c := New(Config{Host: "127.0.0.1", Port: port, ClientID: "ws", ConnectTimeout: 5 * time.Second,
		Log: slog.New(slog.NewTextHandler(&logs, nil))})
	// paho may report the loss later than the default lostGrace under load.
	c.lostGrace = 2 * time.Second
	connectAndWait(t, c)
	t.Cleanup(c.Disconnect)
	payload := make([]byte, 1<<20)
	errs := make(chan error, 64)
	for range 64 {
		if err := c.Publish("cmd/ws", payload, func(err error) { errs <- err }); err != nil {
			break
		}
	}
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(logs.String(), "connection to the broker lost") {
		if time.Now().After(deadline) {
			t.Fatalf("connection not lost; logs: %s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-errs:
		if !errors.Is(err, ErrNotConnected) {
			t.Errorf("pending command: done = %v, want ErrNotConnected", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("no pending command was reported")
	}
}

func TestDisconnectReturnsOnAStalledBroker(t *testing.T) {
	port := stalledBroker(t)
	c := New(Config{Host: "127.0.0.1", Port: port, ClientID: "dc", ConnectTimeout: 5 * time.Second})
	connectAndWait(t, c)
	payload := make([]byte, 1<<20)
	for range 64 {
		if err := c.Publish("cmd/dc", payload, func(error) {}); err != nil {
			break
		}
	}
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	c.Disconnect()
	bound := disconnectQuiesce*time.Millisecond + publishTimeout + time.Second
	if d := time.Since(start); d > bound {
		t.Errorf("Disconnect took %s, bound %s", d, bound)
	}
}

// readPacket reads one MQTT control packet: its type and its body. The
// remaining length may use several bytes.
func readPacket(conn net.Conn) (typ byte, body []byte, err error) {
	head := make([]byte, 1)
	if _, err = io.ReadFull(conn, head); err != nil {
		return 0, nil, err
	}
	remaining, mult := 0, 1
	for {
		b := make([]byte, 1)
		if _, err = io.ReadFull(conn, b); err != nil {
			return 0, nil, err
		}
		remaining += int(b[0]&0x7f) * mult
		if b[0]&0x80 == 0 {
			break
		}
		mult *= 128
	}
	body = make([]byte, remaining)
	_, err = io.ReadFull(conn, body)
	return head[0] >> 4, body, err
}

var connack = []byte{0x20, 0x02, 0x00, 0x00}

// recordingBroker is a minimal MQTT 3.1.1 broker: it answers CONNECT, PUBACKs
// every QoS 1 PUBLISH and records the topics in order.
func recordingBroker(t *testing.T) (port int, topics func() []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		serve(conn, &mu, &got, nil)
	}()
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

// serve answers the packets of conn until it closes: CONNACK, PUBACK (the
// topic is appended to got), PINGRESP and, when suback is not nil and returns
// true, SUBACK.
func serve(conn net.Conn, mu *sync.Mutex, got *[]string, suback func() bool) {
	serveCode(conn, mu, got, func() int {
		if suback != nil && suback() {
			return 1
		}
		return -1
	})
}

// serveCode is serve with a SUBACK return code per SUBSCRIBE: 0x80 refuses,
// a negative code gives no answer.
func serveCode(conn net.Conn, mu *sync.Mutex, got *[]string, code func() int) {
	for {
		typ, body, err := readPacket(conn)
		if err != nil {
			return
		}
		switch typ {
		case 1:
			conn.Write(connack)
		case 3:
			n := int(body[0])<<8 | int(body[1])
			mu.Lock()
			*got = append(*got, string(body[2:2+n]))
			mu.Unlock()
			conn.Write([]byte{0x40, 0x02, body[2+n], body[3+n]})
		case 8:
			if c := code(); c >= 0 {
				conn.Write([]byte{0x90, 0x03, body[0], body[1], byte(c)})
			}
		case 12:
			conn.Write([]byte{0xd0, 0x00})
		case 14:
			return
		}
	}
}

func TestCommandsReachTheBrokerInPublishOrder(t *testing.T) {
	port, topics := recordingBroker(t)
	c := New(Config{Host: "127.0.0.1", Port: port, ClientID: "order", ConnectTimeout: 5 * time.Second})
	connectAndWait(t, c)
	t.Cleanup(c.Disconnect)
	ch, mk := results(10)
	var want []string
	for i := range 10 {
		topic := "t/" + strconv.Itoa(i)
		want = append(want, topic)
		if err := c.Publish(topic, []byte("x"), mk(i)); err != nil {
			t.Fatal(err)
		}
	}
	for range 10 {
		select {
		case r := <-ch:
			if r.err != nil {
				t.Errorf("done(%d) = %v", r.i, r.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a command was not acknowledged")
		}
	}
	if got := strings.Join(topics(), ","); got != strings.Join(want, ",") {
		t.Errorf("broker received %s, want %s", got, strings.Join(want, ","))
	}
}

func TestSenderSendsNothingOnceStopIsClosed(t *testing.T) {
	// With stop closed and a command queued, the sender's select picks
	// either case at random; only the inner check keeps the command unsent
	// when it picks the queue. Repeat so that missing it cannot go unseen.
	for i := range 40 {
		fake := &senderClient{}
		c := New(Config{})
		got := make(chan error, 1)
		c.queue <- command{topic: "t/x", done: func(err error) { got <- err }}
		close(c.stop)
		c.wg.Add(1)
		c.sender(fake, nil)
		if err := <-got; !errors.Is(err, ErrNotConnected) {
			t.Fatalf("run %d: done = %v, want ErrNotConnected", i, err)
		}
		if n := len(fake.sent()); n != 0 {
			t.Fatalf("run %d: %d commands sent after stop", i, n)
		}
	}
}

// twoPhaseBroker accepts two connections. The first answers CONNECT, then
// never reads (with a small receive buffer) until dropFirst is closed, which
// closes it. The second answers like recordingBroker.
func twoPhaseBroker(t *testing.T) (port int, dropFirst chan struct{}, topics func() []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	dropFirst = make(chan struct{})
	var mu sync.Mutex
	var got []string
	go func() {
		first, err := l.Accept()
		if err != nil {
			return
		}
		first.(*net.TCPConn).SetReadBuffer(4096)
		if typ, _, err := readPacket(first); err != nil || typ != 1 {
			first.Close()
			return
		}
		first.Write(connack)
		<-dropFirst
		first.Close()
		second, err := l.Accept()
		if err != nil {
			return
		}
		defer second.Close()
		serve(second, &mu, &got, nil)
	}()
	return l.Addr().(*net.TCPAddr).Port, dropFirst, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

func TestCommandsQueuedBeforeAConnectionLossNeverReachTheNextConnection(t *testing.T) {
	for run := range 20 {
		t.Run(strconv.Itoa(run), func(t *testing.T) {
			t.Parallel()
			port, dropFirst, topics := twoPhaseBroker(t)
			connected := make(chan struct{}, 4)
			c := New(Config{Host: "127.0.0.1", Port: port, ClientID: "replay", ConnectTimeout: 5 * time.Second})
			c.retryInterval = 50 * time.Millisecond
			// Under load paho can take longer than the default grace to report the loss.
			c.lostGrace = 2 * time.Second
			if err := c.Connect(nil, Handler{OnConnected: func(uint64) { connected <- struct{}{} }}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Disconnect)
			<-connected
			// Large commands: one blocks inside paho's write, the others
			// wait in paho's channel and in the adapter queue.
			const early = 8
			dones := make(chan error, early)
			payload := make([]byte, 1<<20)
			for i := range early {
				if err := c.Publish("early/"+strconv.Itoa(i), payload, func(err error) { dones <- err }); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(150 * time.Millisecond)
			close(dropFirst)
			for range early {
				select {
				case err := <-dones:
					if !errors.Is(err, ErrNotConnected) {
						t.Errorf("early command: done = %v, want ErrNotConnected", err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("an early command was never reported")
				}
			}
			eventually(t, "the reconnection", func() bool {
				return c.Publish("after", []byte("x"), func(error) {}) == nil
			})
			eventually(t, "the command published after the reconnection", func() bool {
				for _, s := range topics() {
					if s == "after" {
						return true
					}
				}
				return false
			})
			for _, s := range topics() {
				if strings.HasPrefix(s, "early/") {
					t.Errorf("%s reached the new connection", s)
				}
			}
		})
	}
}

func TestResubscribeTimeoutReconnectsInsteadOfFailing(t *testing.T) {
	old := subscribeWait
	subscribeWait = 200 * time.Millisecond
	t.Cleanup(func() { subscribeWait = old })

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	accepted := 0
	conns := make(chan net.Conn, 8)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			accepted++
			n := accepted
			mu.Unlock()
			conns <- conn
			var got []string
			// The second connection never answers its SUBSCRIBE.
			go serve(conn, &mu, &got, func() bool { return n != 2 })
		}
	}()
	t.Cleanup(func() {
		for {
			select {
			case c := <-conns:
				c.Close()
			default:
				return
			}
		}
	})

	var connected, fatal atomic.Int32
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "resub", ConnectTimeout: 5 * time.Second})
	c.retryInterval = 50 * time.Millisecond
	h := Handler{OnConnected: func(uint64) { connected.Add(1) }, OnFatal: func(error) { fatal.Add(1) }}
	if err := c.Connect([]string{"a"}, h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	eventually(t, "the first subscription", func() bool { return connected.Load() == 1 })
	(<-conns).Close() // the broker drops the first connection
	eventually(t, "a third connection after the resubscription timeout", func() bool { return connected.Load() == 2 })
	if n := fatal.Load(); n != 0 {
		t.Errorf("OnFatal called %d times", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if accepted != 3 {
		t.Errorf("accepted %d connections, want 3", accepted)
	}
}

// paho calls OnConnect before the connect token of a reconnection completes,
// so the Reconnect publications made from OnConnected must not meet a
// connection that is not installed yet (CAP-12).
func TestPublishFromOnConnectedAfterAReconnection(t *testing.T) {
	for i := range 20 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { l.Close() })
			var mu sync.Mutex
			var got []string
			conns := make(chan net.Conn, 4)
			go func() {
				for {
					conn, err := l.Accept()
					if err != nil {
						return
					}
					conns <- conn
					go serve(conn, &mu, &got, func() bool { return true })
				}
			}()
			t.Cleanup(func() {
				for {
					select {
					case c := <-conns:
						c.Close()
					default:
						return
					}
				}
			})

			var c *Client
			var connected atomic.Int32
			errs := make(chan error, 1)
			h := Handler{OnConnected: func(uint64) {
				if connected.Add(1) == 2 {
					errs <- c.Publish("rc", []byte("x"), func(error) {})
				}
			}}
			c = New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "rc", ConnectTimeout: 5 * time.Second})
			c.retryInterval = 10 * time.Millisecond
			if err := c.Connect(nil, h); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Disconnect)
			eventually(t, "the first connection", func() bool { return connected.Load() == 1 })
			(<-conns).Close()
			select {
			case err := <-errs:
				if err != nil {
					t.Fatalf("Publish from OnConnected after the reconnection = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no reconnection")
			}
			eventually(t, "the command on the second connection", func() bool {
				mu.Lock()
				defer mu.Unlock()
				return slices.Contains(got, "rc")
			})
		})
	}
}

// subBroker accepts connections on l and serves each with code(n), n being
// the 1-based index of the connection. Accepted connections are sent on conns.
func subBroker(t *testing.T, l net.Listener, mu *sync.Mutex, got *[]string, accepted *int, conns chan net.Conn, code func(n int) int) {
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			*accepted++
			n := *accepted
			mu.Unlock()
			conns <- conn
			go serveCode(conn, mu, got, func() int { return code(n) })
		}
	}()
	t.Cleanup(func() {
		l.Close()
		for {
			select {
			case c := <-conns:
				c.Close()
			default:
				return
			}
		}
	})
}

func TestResubscribeRefusalIsFatal(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	accepted := 0
	conns := make(chan net.Conn, 8)
	subBroker(t, l, &mu, &got, &accepted, conns, func(n int) int {
		if n == 1 {
			return 1
		}
		return 0x80
	})
	var connected, fatal atomic.Int32
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "refuse", ConnectTimeout: 5 * time.Second})
	c.retryInterval = 20 * time.Millisecond
	h := Handler{OnConnected: func(uint64) { connected.Add(1) }, OnFatal: func(error) { fatal.Add(1) }}
	if err := c.Connect([]string{"a"}, h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	eventually(t, "the first subscription", func() bool { return connected.Load() == 1 })
	(<-conns).Close()
	eventually(t, "OnFatal", func() bool { return fatal.Load() == 1 })
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if fatal.Load() != 1 || accepted != 2 {
		t.Errorf("OnFatal %d times, %d connections; want 1 and 2", fatal.Load(), accepted)
	}
}

func TestFirstSubscribeWithoutAnswerIsFatal(t *testing.T) {
	old := subscribeWait
	subscribeWait = 200 * time.Millisecond
	t.Cleanup(func() { subscribeWait = old })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	accepted := 0
	subBroker(t, l, &mu, &got, &accepted, make(chan net.Conn, 8), func(int) int { return -1 })
	var fatal atomic.Int32
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "noanswer", ConnectTimeout: 5 * time.Second})
	c.retryInterval = 20 * time.Millisecond
	if err := c.Connect([]string{"a"}, Handler{OnFatal: func(error) { fatal.Add(1) }}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	eventually(t, "OnFatal", func() bool { return fatal.Load() == 1 })
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if fatal.Load() != 1 || accepted != 1 {
		t.Errorf("OnFatal %d times, %d connections; want 1 and 1", fatal.Load(), accepted)
	}
}

func TestDisconnectDuringAPendingSubscriptionCallsNoHandler(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	accepted := 0
	subBroker(t, l, &mu, &got, &accepted, make(chan net.Conn, 8), func(int) int { return -1 })
	var connecting, after atomic.Int32
	h := Handler{
		OnConnecting: func(uint64) { connecting.Add(1) },
		OnConnected:  func(uint64) { after.Add(1) },
		OnFatal:      func(error) { after.Add(1) },
	}
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "pending", ConnectTimeout: 5 * time.Second})
	if err := c.Connect([]string{"a"}, h); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the subscription to start", func() bool { return connecting.Load() == 1 })
	start := time.Now()
	c.Disconnect()
	bound := disconnectQuiesce*time.Millisecond + publishTimeout + time.Second
	if d := time.Since(start); d > bound {
		t.Errorf("Disconnect took %s, bound %s", d, bound)
	}
	time.Sleep(200 * time.Millisecond)
	if n := after.Load(); n != 0 {
		t.Errorf("%d handler calls after Disconnect", n)
	}
}

func TestReconnectionSurvivesAFailedAttempt(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	var mu sync.Mutex
	var got []string
	conns := make(chan net.Conn, 4)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		conns <- conn
		serve(conn, &mu, &got, nil)
	}()
	var connected atomic.Int32
	c := New(Config{Host: "127.0.0.1", Port: port, ClientID: "failed", ConnectTimeout: 5 * time.Second})
	c.retryInterval = 20 * time.Millisecond
	if err := c.Connect(nil, Handler{OnConnected: func(uint64) { connected.Add(1) }}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	eventually(t, "the first connection", func() bool { return connected.Load() == 1 })
	l.Close()
	(<-conns).Close()
	time.Sleep(300 * time.Millisecond) // several refused attempts

	var l2 net.Listener
	eventually(t, "the port to be free again", func() bool {
		l2, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		return err == nil
	})
	t.Cleanup(func() { l2.Close() })
	go func() {
		for {
			conn, err := l2.Accept()
			if err != nil {
				return
			}
			conns <- conn
			go serve(conn, &mu, &got, nil)
		}
	}()
	eventually(t, "the second connection", func() bool { return connected.Load() == 2 })
	delivered := make(chan error, 1)
	eventually(t, "Publish", func() bool {
		return c.Publish("after", []byte("x"), func(err error) { delivered <- err }) == nil
	})
	if err := <-delivered; err != nil {
		t.Errorf("done = %v", err)
	}
}

func TestDisconnectWhileTheBrokerIsDown(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	conns := make(chan net.Conn, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		conns <- conn
		serve(conn, &mu, &got, nil)
	}()
	var connected atomic.Int32
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "down", ConnectTimeout: 5 * time.Second})
	c.retryInterval = 20 * time.Millisecond
	if err := c.Connect(nil, Handler{OnConnected: func(uint64) { connected.Add(1) }}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first connection", func() bool { return connected.Load() == 1 })
	l.Close()
	(<-conns).Close()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	c.Disconnect()
	bound := disconnectQuiesce*time.Millisecond + publishTimeout + time.Second
	if d := time.Since(start); d > bound {
		t.Errorf("Disconnect took %s, bound %s", d, bound)
	}
}

func TestNextWaitDoublesUpToTheCap(t *testing.T) {
	base := 2 * time.Second
	if got := nextWait(0, base); got != base {
		t.Errorf("nextWait(0) = %s", got)
	}
	if got := nextWait(base, base); got != 2*base {
		t.Errorf("nextWait(base) = %s", got)
	}
	if got := nextWait(maxReconnectInterval, base); got != maxReconnectInterval {
		t.Errorf("nextWait(max) = %s", got)
	}
	if got := nextWait(maxReconnectInterval-time.Second, base); got != maxReconnectInterval {
		t.Errorf("nextWait(max-1s) = %s", got)
	}
}

func TestBackoffGrowsWhileConnectionsNeverReachOnConnected(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var times []time.Time
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			times = append(times, time.Now())
			mu.Unlock()
			// CONNACK, no SUBACK, then close at once.
			if typ, _, err := readPacket(conn); err == nil && typ == 1 {
				conn.Write(connack)
			}
			conn.Close()
		}
	}()
	var logs lockedBuffer
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "backoff", ConnectTimeout: 5 * time.Second,
		Log: slog.New(slog.NewTextHandler(&logs, nil))})
	c.retryInterval = 100 * time.Millisecond
	if err := c.Connect([]string{"a"}, Handler{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	eventually(t, "four connections", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(times) >= 4
	})
	mu.Lock()
	defer mu.Unlock()
	checkBackoff(t, logs.String(), times, 100*time.Millisecond)
}

func TestFirstReconnectionAfterAHealthyConnectionIsImmediate(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	accepted := 0
	conns := make(chan net.Conn, 8)
	var second atomic.Int64
	subBroker(t, l, &mu, &got, &accepted, conns, func(n int) int {
		if n == 2 {
			second.CompareAndSwap(0, time.Now().UnixNano())
		}
		return 1
	})
	var connected atomic.Int32
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "healthy", ConnectTimeout: 5 * time.Second})
	c.retryInterval = 2 * time.Second
	c.minUptime = 50 * time.Millisecond
	if err := c.Connect([]string{"a"}, Handler{OnConnected: func(uint64) { connected.Add(1) }}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	eventually(t, "the first subscription", func() bool { return connected.Load() == 1 })
	time.Sleep(300 * time.Millisecond) // longer than minUptime
	dropped := time.Now()
	(<-conns).Close()
	eventually(t, "the second connection", func() bool { return second.Load() != 0 })
	if d := time.Unix(0, second.Load()).Sub(dropped); d > time.Second {
		t.Errorf("reconnected after %s, want at once", d)
	}
}

func TestDisconnectDuringAPendingConnectionAttempt(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var attempt atomic.Int32
	conns := make(chan net.Conn, 8)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conns <- conn
			if attempt.Add(1) == 1 {
				go serve(conn, new(sync.Mutex), new([]string), nil)
			} // later connections never get a CONNACK
		}
	}()
	t.Cleanup(func() {
		for {
			select {
			case c := <-conns:
				c.Close()
			default:
				return
			}
		}
	})
	var connected atomic.Int32
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "pendingattempt", ConnectTimeout: 5 * time.Second})
	if err := c.Connect(nil, Handler{OnConnected: func(uint64) { connected.Add(1) }}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first connection", func() bool { return connected.Load() == 1 })
	(<-conns).Close()
	eventually(t, "the attempt to start", func() bool { return attempt.Load() == 2 })
	start := time.Now()
	c.Disconnect()
	bound := disconnectQuiesce*time.Millisecond + publishTimeout + time.Second
	if d := time.Since(start); d > bound {
		t.Errorf("Disconnect took %s, bound %s", d, bound)
	}
}

// connectAndWait connects c with no subscription and waits for OnConnected:
// paho runs OnConnect in its own goroutine, so it may still be running when
// Connect returns, and Publish refuses commands until it ends.
func connectAndWait(t *testing.T, c *Client) {
	t.Helper()
	connected := make(chan struct{}, 4)
	if err := c.Connect(nil, Handler{OnConnected: func(uint64) { connected <- struct{}{} }}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("OnConnected was not called")
	}
}

// publishPacket is a QoS 0 PUBLISH of a broker to its client.
func publishPacket(topic string) []byte {
	n := 2 + len(topic)
	p := []byte{0x30, byte(n), byte(len(topic) >> 8), byte(len(topic))}
	return append(p, topic...)
}

// Every connection has a generation, 1 then one more per fresh client, and
// the three callbacks receive it.
func TestCallbacksReceiveTheGenerationOfTheirConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var got []string
	accepted := 0
	conns := make(chan net.Conn, 8)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			accepted++
			n := accepted
			mu.Unlock()
			conns <- conn
			go serveCode(conn, &mu, &got, func() int {
				conn.Write(publishPacket("m/" + strconv.Itoa(n)))
				return 1
			})
		}
	}()
	t.Cleanup(func() {
		for {
			select {
			case c := <-conns:
				c.Close()
			default:
				return
			}
		}
	})
	var hmu sync.Mutex
	var connecting, connected []uint64
	messages := map[string]uint64{}
	h := Handler{
		OnConnecting: func(g uint64) { hmu.Lock(); connecting = append(connecting, g); hmu.Unlock() },
		OnConnected:  func(g uint64) { hmu.Lock(); connected = append(connected, g); hmu.Unlock() },
		OnMessage:    func(g uint64, topic string, _ []byte, _ bool) { hmu.Lock(); messages[topic] = g; hmu.Unlock() },
	}
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "gen", ConnectTimeout: 5 * time.Second})
	c.retryInterval = 20 * time.Millisecond
	if err := c.Connect([]string{"a"}, h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	count := func() int { hmu.Lock(); defer hmu.Unlock(); return len(connected) }
	eventually(t, "the first OnConnected", func() bool { return count() == 1 })
	(<-conns).Close()
	eventually(t, "the second OnConnected", func() bool { return count() == 2 })
	eventually(t, "both messages", func() bool { hmu.Lock(); defer hmu.Unlock(); return len(messages) == 2 })
	hmu.Lock()
	defer hmu.Unlock()
	if !slices.Equal(connecting, []uint64{1, 2}) || !slices.Equal(connected, []uint64{1, 2}) {
		t.Errorf("OnConnecting %v, OnConnected %v; want [1 2] each", connecting, connected)
	}
	if messages["m/1"] != 1 || messages["m/2"] != 2 {
		t.Errorf("message generations = %v", messages)
	}
}

// paho reports the connection open from CONNACK, but Publish refuses commands
// until the connection reached OnConnected (the SUBACK).
func TestPublishIsRefusedUntilOnConnected(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var got []string
	release := make(chan struct{})
	conns := make(chan net.Conn, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		conns <- conn
		serve(conn, &mu, &got, func() bool { <-release; return true })
	}()
	t.Cleanup(func() {
		select {
		case c := <-conns:
			c.Close()
		default:
		}
	})
	connected := make(chan struct{}, 1)
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "gate", ConnectTimeout: 5 * time.Second})
	if err := c.Connect([]string{"a"}, Handler{OnConnected: func(uint64) { connected <- struct{}{} }}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	if !c.client().IsConnectionOpen() {
		t.Fatal("paho does not report the connection open after CONNACK")
	}
	if err := c.Publish("early", []byte("x"), func(error) {}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish before the SUBACK = %v, want ErrNotConnected", err)
	}
	close(release)
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("OnConnected was not called")
	}
	delivered := make(chan error, 1)
	if err := c.Publish("late", []byte("x"), func(err error) { delivered <- err }); err != nil {
		t.Fatalf("Publish after OnConnected = %v", err)
	}
	select {
	case err := <-delivered:
		if err != nil {
			t.Errorf("done = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the command was not acknowledged")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, []string{"late"}) {
		t.Errorf("broker received %v, want [late]", got)
	}
}

// A broker that drops every connection right after the SUBACK makes the
// connections flap: each one reached OnConnected but stayed up less than
// minUptime, so the gaps between attempts grow.
func TestBackoffGrowsWhileConnectionsDropRightAfterSuback(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var times []time.Time
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			times = append(times, time.Now())
			mu.Unlock()
			go func() {
				defer conn.Close()
				for {
					typ, body, err := readPacket(conn)
					if err != nil {
						return
					}
					switch typ {
					case 1:
						conn.Write(connack)
					case 8:
						conn.Write([]byte{0x90, 0x03, body[0], body[1], 1})
						time.Sleep(100 * time.Millisecond) // let OnConnected run before the drop
						return
					}
				}
			}()
		}
	}()
	var gmu sync.Mutex
	var gens []uint64
	var logs lockedBuffer
	c := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, ClientID: "flap", ConnectTimeout: 5 * time.Second,
		Log: slog.New(slog.NewTextHandler(&logs, nil))})
	c.retryInterval = 300 * time.Millisecond
	c.minUptime = time.Minute
	if err := c.Connect([]string{"a"}, Handler{OnConnected: func(g uint64) { gmu.Lock(); gens = append(gens, g); gmu.Unlock() }}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	eventually(t, "four connections", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(times) >= 4
	})
	eventually(t, "generations 1 to 3 to reach OnConnected", func() bool {
		gmu.Lock()
		defer gmu.Unlock()
		return slices.Contains(gens, 1) && slices.Contains(gens, 2) && slices.Contains(gens, 3)
	})
	mu.Lock()
	defer mu.Unlock()
	checkBackoff(t, logs.String(), times, 300*time.Millisecond)
}

// reconnectWait matches the delay that preceded a reconnection attempt.
var reconnectWait = regexp.MustCompile(`msg="reconnecting to the broker" after=(\S+)`)

// checkBackoff checks that the first three reconnection attempts waited base,
// then twice and four times as long, and that the broker saw no attempt sooner
// than its delay allows. The delays come from the log, so scheduling jitter
// cannot make the check flaky; the gaps measured at the broker are only a
// lower bound.
func checkBackoff(t *testing.T, logs string, times []time.Time, base time.Duration) {
	t.Helper()
	var waits []time.Duration
	for _, m := range reconnectWait.FindAllStringSubmatch(logs, -1) {
		d, err := time.ParseDuration(m[1])
		if err != nil {
			t.Fatalf("logged delay %q: %v", m[1], err)
		}
		waits = append(waits, d)
	}
	want := []time.Duration{base, 2 * base, 4 * base}
	if len(waits) < len(want) || !slices.Equal(waits[:len(want)], want) {
		t.Fatalf("reconnection delays %v, want %v first", waits, want)
	}
	for i, w := range want {
		if g := times[i+1].Sub(times[i]); g < w {
			t.Errorf("attempt %d came %s after the previous one, before its %s delay", i+2, g, w)
		}
	}
}

func TestWaitAfterResetsOnlyAfterTheMinimumUptime(t *testing.T) {
	base, up := 2*time.Second, 3*time.Second
	at := time.Now()
	cn := func(connected bool, uptime time.Duration) *conn {
		cn := newConn(1)
		cn.connectedAt = at
		cn.lostAt = at.Add(uptime)
		cn.connected.Store(connected)
		return cn
	}
	for _, tc := range []struct {
		name string
		cn   *conn
		want time.Duration
	}{
		{"never connected", cn(false, time.Hour), 4 * time.Second},
		{"too short", cn(true, up-time.Millisecond), 4 * time.Second},
		{"long enough", cn(true, up), 0},
		{"lost before the mark", cn(true, -time.Second), 4 * time.Second},
	} {
		if got := waitAfter(tc.cn, base, base, up); got != tc.want {
			t.Errorf("%s: waitAfter = %s, want %s", tc.name, got, tc.want)
		}
	}
}
