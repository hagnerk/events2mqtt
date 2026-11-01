// Package mqtt is the paho adapter (AD-17). It connects, subscribes, forwards
// each incoming message unchanged as (topic, payload, retained) and publishes
// commands. It knows nothing of rules or state. Publish never makes a
// blocking paho call: it queues the command for a single sender goroutine.
package mqtt

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

// QoS is the quality of service of subscriptions and commands.
const QoS = 1

// Timings. They are transport timings and stay on the real clock (AD-11).
const (
	DefaultConnectTimeout = 15 * time.Second
	connectRetryInterval  = 2 * time.Second
	subscribeTimeout      = 10 * time.Second
	publishTimeout        = 2 * time.Second
	disconnectQuiesce     = 500 // milliseconds

	// maxReconnectInterval caps the backoff of the reconnection; it is paho's
	// default MaxReconnectInterval.
	maxReconnectInterval = 10 * time.Minute

	// sendQueueSize bounds the commands waiting for the sender. A full queue
	// makes Publish fail, which the service handles as a failed attempt.
	sendQueueSize = 64
)

// ErrNotConnected is returned by Publish when the broker connection is down.
// The command is dropped: there is no offline queue (AD-10).
var ErrNotConnected = errors.New("not connected to the broker, command dropped")

// Config configures a Client. The password is never logged.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	ClientID string
	// DryRun makes Publish drop every command; the client still connects and
	// subscribes.
	DryRun bool
	// ConnectTimeout bounds the wait for the first connection; zero means
	// DefaultConnectTimeout.
	ConnectTimeout time.Duration
	// Log is the logger, already tagged with its component; nil discards.
	Log *slog.Logger
}

// Handler receives what happens on the connection. Its functions are called
// from paho goroutines and must only hand the event over to another goroutine.
//
// Every connection has a generation, passed to OnConnecting, OnMessage and
// OnConnected: 1 for the first connection, then one more for each fresh paho
// client the adapter builds (a failed reconnection attempt included). A newer
// generation supersedes the older ones, whose callbacks may still run
// afterwards and must be ignored.
type Handler struct {
	// OnMessage receives every incoming message, unchanged, with the
	// generation of the connection it arrived on.
	OnMessage func(gen uint64, topic string, payload []byte, retained bool)
	// OnConnecting is called first on every (re)connection, before the
	// subscriptions are made, so before any retained message can arrive. Every
	// OnMessage up to the matching OnConnected belongs to this connection.
	OnConnecting func(gen uint64)
	// OnConnected is called after every (re)connection, once the
	// subscriptions are in place. Publish accepts commands from then on and
	// refuses them (ErrNotConnected) before.
	OnConnected func(gen uint64)
	// OnFatal is called when the subscriptions cannot be made.
	OnFatal func(err error)
}

// Client is a connection to the broker.
type Client struct {
	cfg  Config
	log  *slog.Logger
	mu   sync.Mutex
	paho paho.Client
	// cur is the current connection, installed and cleared with paho; guarded
	// by mu.
	cur *conn
	// gen is the generation of the latest connection built; guarded by mu.
	gen uint64
	// stopped is set by Disconnect; guarded by mu.
	stopped bool

	queue    chan command
	stop     chan struct{}
	wg       sync.WaitGroup // the sender and the PUBACK waiters
	stopOnce sync.Once

	// retryInterval separates the attempts of a reconnection.
	retryInterval time.Duration
	// minUptime is how long a connection must stay up after OnConnected for
	// the reconnection backoff to reset.
	minUptime time.Duration
	// lostGrace is how long lostSoon waits; a field so that a test can lengthen it.
	lostGrace time.Duration
}

// conn is one paho client and its life. A connection is never reused: after
// a loss the adapter builds a fresh client, which owns a fresh outgoing
// channel, store and message IDs, so that nothing handed to the old one can
// reach the new connection (AD-10, AD-17).
type conn struct {
	pc     paho.Client
	lost   chan struct{} // closed once, when the connection is lost
	once   sync.Once
	exited <-chan struct{} // closed when its sender returned; nil without sender
	// gen is the generation of the connection (see Handler).
	gen uint64
	// connected is set when the connection reached OnConnected.
	connected atomic.Bool
	// connectedAt is the instant it reached OnConnected, written before
	// connected is set. lostAt is the instant it was marked lost, written
	// before lost is closed.
	connectedAt time.Time
	lostAt      time.Time
}

func newConn(gen uint64) *conn { return &conn{gen: gen, lost: make(chan struct{})} }

// minUptime is how long a connection must stay up after OnConnected for the
// reconnection backoff to reset (paho's rule).
const minUptime = 3 * time.Second

// command is a publication waiting for the sender.
type command struct {
	topic   string
	payload []byte
	done    func(error)
}

// isStopped reports whether Disconnect ran.
func (c *Client) isStopped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

// client returns the paho client, nil before Connect.
func (c *Client) client() paho.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paho
}

// New returns a Client; nothing is connected until Connect.
func New(cfg Config) *Client {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Client{cfg: cfg, log: log, queue: make(chan command, sendQueueSize), stop: make(chan struct{}), retryInterval: connectRetryInterval, minUptime: minUptime, lostGrace: lostGrace}
}

// connOptions builds the paho options of cn. AutoReconnect is off: the
// adapter reconnects itself with a fresh client. ConnectRetry only serves the
// first connection.
func (c *Client) connOptions(topics []string, h Handler, cn *conn, first bool) *paho.ClientOptions {
	opts := paho.NewClientOptions()
	opts.AddBroker("tcp://" + net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)))
	opts.SetClientID(c.cfg.ClientID)
	if c.cfg.Username != "" {
		opts.SetUsername(c.cfg.Username)
		opts.SetPassword(c.cfg.Password)
	}
	opts.SetCleanSession(true)
	opts.SetAutoReconnect(false)
	opts.SetConnectRetry(first)
	if !first {
		opts.SetConnectTimeout(c.connectTimeout())
	}
	opts.SetConnectRetryInterval(connectRetryInterval)
	opts.SetOrderMatters(true)
	// WriteTimeout does two things in paho. It bounds the hand-off of a packet
	// to the writer goroutine, so the sender is held at most this long (the
	// Subscribe hand-off too, only sooner than subscribeTimeout). It is
	// also the socket write deadline of each PUBLISH, so a broker that stays
	// connected but stops reading for longer drops the connection, and the
	// usual reconnection follows (AD-10, AD-17).
	opts.SetWriteTimeout(publishTimeout)
	opts.SetDefaultPublishHandler(func(_ paho.Client, m paho.Message) {
		if h.OnMessage != nil {
			h.OnMessage(cn.gen, m.Topic(), append([]byte(nil), m.Payload()...), m.Retained())
		}
	})
	opts.SetConnectionLostHandler(func(_ paho.Client, err error) {
		c.log.Warn("connection to the broker lost, reconnecting", "error", err)
		c.lose(cn)
	})
	opts.SetOnConnectHandler(func(cl paho.Client) {
		// paho runs this in its own goroutine: track it, so that Disconnect
		// waits for it and no handler is called after Disconnect returned.
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return
		}
		c.wg.Add(1)
		c.mu.Unlock()
		defer c.wg.Done()
		c.log.Info("connected to the broker", "broker", net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)))
		if h.OnConnecting != nil {
			h.OnConnecting(cn.gen)
		}
		if err := subscribeUntil(cl, topics, c.stop); err != nil {
			if c.isStopped() {
				return
			}
			var refused refusedError
			if !first && !errors.As(err, &refused) {
				// No answer or a failed hand-off after a reconnection: try again.
				c.log.Warn("cannot subscribe after a reconnection, reconnecting", "error", err)
				c.lose(cn)
				return
			}
			c.log.Error("cannot subscribe", "error", err)
			if h.OnFatal != nil {
				h.OnFatal(err)
			}
			return
		}
		select {
		case <-cn.lost: // lost while the SUBACK was pending
			return
		case <-c.stop:
			return
		default:
		}
		cn.connectedAt = time.Now()
		cn.connected.Store(true)
		if h.OnConnected != nil {
			h.OnConnected(cn.gen)
		}
	})
	return opts
}

// refusedError is a SUBACK refusal: retrying would not help.
type refusedError struct{ msg string }

func (e refusedError) Error() string { return e.msg }

// subackRefused is the per-topic result of a refused subscription.
const subackRefused = 0x80

// subscribeToken is the token of SubscribeMultiple; paho's SubscribeToken
// satisfies it.
type subscribeToken interface {
	paho.Token
	Result() map[string]byte
}

var _ subscribeToken = (*paho.SubscribeToken)(nil)

// subscriber is the part of paho.Client that subscribe uses.
type subscriber interface {
	SubscribeMultiple(filters map[string]byte, callback paho.MessageHandler) paho.Token
}

// subscribeWait is how long subscribe waits for the SUBACK; a variable so
// that a test can shorten it.
var subscribeWait = subscribeTimeout

// subscribeUntil subscribes to every topic at QoS 1 and waits for the broker. A
// topic that the broker refuses in its SUBACK (0x80) is an error.
// errStopped is the result of a subscription ended by Disconnect.
var errStopped = errors.New("subscribe: stopped")

func subscribeUntil(cl subscriber, topics []string, stop <-chan struct{}) error {
	if len(topics) == 0 {
		return nil
	}
	filters := make(map[string]byte, len(topics))
	for _, t := range topics {
		filters[t] = QoS
	}
	tok := cl.SubscribeMultiple(filters, nil)
	timer := time.NewTimer(subscribeWait)
	defer timer.Stop()
	select {
	case <-tok.Done():
	case <-stop:
		return errStopped
	case <-timer.C:
		return fmt.Errorf("subscribe: no answer from the broker within %s", subscribeWait)
	}
	if err := tok.Error(); err != nil {
		return err
	}
	st, ok := tok.(subscribeToken)
	if !ok {
		return nil
	}
	var refused []string
	for topic, code := range st.Result() {
		if code == subackRefused {
			refused = append(refused, topic)
		}
	}
	if len(refused) > 0 {
		slices.Sort(refused)
		return refusedError{fmt.Sprintf("subscribe: the broker refused %s", strings.Join(refused, ", "))}
	}
	return nil
}

// Connect connects to the broker and returns once the first connection is up,
// or fails after the connect timeout. paho's OnConnect calls h.OnConnecting,
// subscribes to topics and then calls h.OnConnected, on the first connection
// and on every reconnection alike (AD-10).
// connectTimeout is the bound of a connection attempt.
func (c *Client) connectTimeout() time.Duration {
	if c.cfg.ConnectTimeout > 0 {
		return c.cfg.ConnectTimeout
	}
	return DefaultConnectTimeout
}

func (c *Client) Connect(topics []string, h Handler) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return ErrNotConnected
	}
	c.gen++
	cn := newConn(c.gen)
	pc := paho.NewClient(c.connOptions(topics, h, cn, true))
	cn.pc = pc
	c.paho = pc
	c.cur = cn
	c.mu.Unlock()
	timeout := c.connectTimeout()
	tok := pc.Connect()
	if !tok.WaitTimeout(timeout) {
		// With ConnectRetry paho keeps trying; stop it.
		go pc.Disconnect(0)
		return fmt.Errorf("connect to %s:%d: no connection within %s", c.cfg.Host, c.cfg.Port, timeout)
	}
	if err := tok.Error(); err != nil {
		return fmt.Errorf("connect to %s:%d: %w", c.cfg.Host, c.cfg.Port, err)
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		pc.Disconnect(0)
		return ErrNotConnected
	}
	cn.exited = c.startSender(pc, cn.lost)
	c.wg.Add(1)
	c.mu.Unlock()
	go c.run(cn, topics, h)
	return nil
}

// Publish queues a command for sending at QoS 1 without the retain flag and
// never blocks: the caller's goroutine makes no blocking paho call (AD-17).
// While the connection is down, or not yet subscribed (paho reports it open
// from CONNACK, but the current connection has not reached OnConnected), or
// after Disconnect, it returns ErrNotConnected, synchronously, and sends
// nothing. When the queue is full it returns an error naming the topic.
// Otherwise it returns nil and calls done once, from another goroutine: with
// nil when the broker acknowledged the command, with the error when the send
// failed or no PUBACK came within publishTimeout, or with ErrNotConnected.
// ErrNotConnected is the outcome of a command still queued, or handed to paho
// and not yet acknowledged, when the connection is lost or Disconnect runs (it
// may then have reached the broker); a command whose PUBACK simply never comes
// gets the timeout error instead. Nothing queued or in flight at a loss is sent
// on the next connection, which uses a fresh paho client. In dry run it does
// nothing, returns nil and never calls done.
func (c *Client) Publish(topic string, payload []byte, done func(error)) error {
	if c.cfg.DryRun {
		c.log.Debug("dry run, publication dropped", "topic", topic, "payload", string(payload))
		return nil
	}
	pc := c.client()
	if pc == nil || !pc.IsConnectionOpen() {
		return ErrNotConnected
	}
	// Enqueue under the lock, so that Disconnect's drain sees every command
	// that was accepted. The send is non-blocking.
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.paho != pc || c.cur == nil || c.cur.pc != pc || !c.cur.connected.Load() {
		return ErrNotConnected
	}
	select {
	case c.queue <- command{topic: topic, payload: payload, done: done}:
		return nil
	default:
		return fmt.Errorf("publish to %s: send queue full", topic)
	}
}

// startSender starts the goroutine that hands the queued commands to pc until
// stop or lost is closed. The returned channel is closed when it returned.
func (c *Client) startSender(pc paho.Client, lost <-chan struct{}) <-chan struct{} {
	exited := make(chan struct{})
	c.wg.Add(1)
	go func() {
		defer close(exited)
		c.sender(pc, lost)
	}()
	return exited
}

// sender hands the commands to paho in order. Each hand-off is bounded by
// WriteTimeout; the wait for the PUBACK happens in a waiter, so that it never
// delays the next command.
func (c *Client) sender(pc paho.Client, lost <-chan struct{}) {
	defer c.wg.Done()
	for {
		select {
		case <-c.stop:
			c.drain()
			return
		case <-lost:
			c.drain()
			return
		case cmd := <-c.queue:
			select {
			case <-c.stop: // select picks at random when both are ready
				call(cmd.done, ErrNotConnected)
				c.drain()
				return
			case <-lost:
				call(cmd.done, ErrNotConnected)
				c.drain()
				return
			default:
			}
			if !pc.IsConnectionOpen() {
				call(cmd.done, ErrNotConnected)
				continue
			}
			tok := pc.Publish(cmd.topic, QoS, false, cmd.payload)
			c.wg.Add(1)
			go c.await(pc, tok, cmd, lost)
		}
	}
}

// drain reports every queued command as not sent.
func (c *Client) drain() {
	for {
		select {
		case cmd := <-c.queue:
			call(cmd.done, ErrNotConnected)
		default:
			return
		}
	}
}

// lostGrace is how long a failed or late command waits to learn that the
// connection was lost: paho fails the token of a write error just before it
// reports the loss.
const lostGrace = 250 * time.Millisecond

// lostSoon reports whether the connection is lost, or is lost within lostGrace.
func (c *Client) lostSoon(pc paho.Client, lost <-chan struct{}) bool {
	select {
	case <-lost:
		return true
	default:
	}
	if !pc.IsConnectionOpen() {
		return true
	}
	timer := time.NewTimer(c.lostGrace)
	defer timer.Stop()
	select {
	case <-lost:
		return true
	case <-c.stop:
		return true
	case <-timer.C:
		return false
	}
}

// await waits for the PUBACK of cmd and calls its done once.
func (c *Client) await(pc paho.Client, tok paho.Token, cmd command, lost <-chan struct{}) {
	defer c.wg.Done()
	timer := time.NewTimer(publishTimeout)
	defer timer.Stop()
	var err error
	select {
	case <-tok.Done():
		if tok.Error() != nil {
			if c.lostSoon(pc, lost) {
				err = ErrNotConnected
			} else {
				err = fmt.Errorf("publish to %s: %w", cmd.topic, tok.Error())
			}
		}
	case <-timer.C:
		if c.lostSoon(pc, lost) {
			err = ErrNotConnected
		} else {
			err = fmt.Errorf("publish to %s: not acknowledged within %s", cmd.topic, publishTimeout)
		}
	case <-c.stop:
		err = ErrNotConnected
	case <-lost:
		err = ErrNotConnected
	}
	call(cmd.done, err)
}

func call(done func(error), err error) {
	if done != nil {
		done(err)
	}
}

// Disconnect closes the connection cleanly. It publishes nothing: queued
// commands are reported through done with ErrNotConnected. It is idempotent
// and, when it returns, no goroutine of the adapter is running; it takes at
// most the quiesce time plus publishTimeout.
func (c *Client) Disconnect() {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		c.stopped = true
		pc := c.paho
		close(c.stop)
		c.mu.Unlock()
		if pc != nil {
			pc.Disconnect(disconnectQuiesce)
		}
		c.wg.Wait()
		c.drain() // commands queued when no sender ran
	})
}

// lose marks cn as lost: Publish refuses commands until the next connection
// is installed, and the run goroutine reconnects.
func (c *Client) lose(cn *conn) {
	// Under mu, c.paho first: a Publish that follows is refused, and one that
	// preceded is queued before lost closes, so the drains see it.
	c.mu.Lock()
	if c.paho == cn.pc {
		c.paho = nil
	}
	if c.cur == cn {
		c.cur = nil
	}
	cn.once.Do(func() {
		cn.lostAt = time.Now()
		close(cn.lost)
	})
	c.mu.Unlock()
}

// run is the adapter's reconnection goroutine. When the current connection is
// lost it waits for its sender, drops every command still queued
// (ErrNotConnected), closes the old client and connects a fresh one. It ends
// with Disconnect.
func (c *Client) run(cur *conn, topics []string, h Handler) {
	defer c.wg.Done()
	// wait is the delay before the next attempt: none after a connection that
	// reached OnConnected and stayed up for minUptime, otherwise the backoff
	// continues across connections.
	var wait time.Duration
	for {
		select {
		case <-cur.lost:
		case <-c.stop:
			c.closeIfLost(cur)
			return
		}
		if cur.exited != nil {
			select {
			case <-cur.exited:
			case <-c.stop:
				c.closeIfLost(cur)
				return
			}
		}
		c.drain()
		cur.pc.Disconnect(0)
		wait = waitAfter(cur, wait, c.retryInterval, c.minUptime)
		if cur, wait = c.reconnect(topics, h, wait); cur == nil {
			return
		}
	}
}

// closeIfLost closes a lost connection that may still be open (a failed
// resubscription) when Disconnect ran before run could.
func (c *Client) closeIfLost(cn *conn) {
	select {
	case <-cn.lost:
		cn.pc.Disconnect(0)
	default:
	}
}

// waitAfter is the delay before the attempt that follows the lost connection
// cn: none when it reached OnConnected and stayed up at least minUptime, from
// that instant to the loss; otherwise the backoff continues.
func waitAfter(cn *conn, wait, base, minUptime time.Duration) time.Duration {
	if cn.connected.Load() && cn.lostAt.Sub(cn.connectedAt) >= minUptime {
		return 0
	}
	return nextWait(wait, base)
}

// nextWait is the delay after a failed attempt or a connection that never
// reached OnConnected: base the first time, then doubled up to
// maxReconnectInterval.
func nextWait(wait, base time.Duration) time.Duration {
	if wait <= 0 {
		return base
	}
	return min(wait*2, maxReconnectInterval)
}

// reconnect tries with a fresh paho client each time, until one connects. It
// waits first (not at all when wait is zero), then nextWait after each failed
// attempt (AD-17: the backoff of paho's AutoReconnect). It returns the new
// connection and the delay that preceded it, or nil when Disconnect ran.
func (c *Client) reconnect(topics []string, h Handler, wait time.Duration) (*conn, time.Duration) {
	for {
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-c.stop:
				timer.Stop()
				return nil, wait
			case <-timer.C:
			}
		}
		c.log.Info("reconnecting to the broker", "after", wait)
		// Install the client before connecting, as Connect does: paho calls
		// OnConnect, and so the Reconnect publications, before the connect
		// token completes. Publish queues them once the connection has reached
		// OnConnected, and the sender started below sends them.
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return nil, wait
		}
		c.gen++
		cn := newConn(c.gen)
		cn.pc = paho.NewClient(c.connOptions(topics, h, cn, false))
		c.paho = cn.pc
		c.cur = cn
		c.mu.Unlock()
		tok := cn.pc.Connect()
		select {
		case <-tok.Done():
		case <-c.stop:
			cn.pc.Disconnect(0)
			return nil, wait
		}
		if err := tok.Error(); err != nil {
			c.log.Warn("cannot reconnect to the broker", "error", err)
			c.lose(cn)
			cn.pc.Disconnect(0)
			c.drain()
			wait = nextWait(wait, c.retryInterval)
			continue
		}
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			cn.pc.Disconnect(0)
			return nil, wait
		}
		cn.exited = c.startSender(cn.pc, cn.lost)
		c.mu.Unlock()
		return cn, wait
	}
}
