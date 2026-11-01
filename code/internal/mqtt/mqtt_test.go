package mqtt

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

func TestOptionsFollowTheAdapterContract(t *testing.T) {
	c := New(Config{Host: "broker.local", Port: 1884, Username: "u", Password: "secret", ClientID: "e2m"})
	o := c.connOptions([]string{"a"}, Handler{}, newConn(1), true)
	if !o.CleanSession || o.AutoReconnect || !o.ConnectRetry {
		t.Errorf("CleanSession=%v AutoReconnect=%v ConnectRetry=%v", o.CleanSession, o.AutoReconnect, o.ConnectRetry)
	}
	if len(o.Servers) != 1 || o.Servers[0].Host != "broker.local:1884" {
		t.Errorf("servers = %v", o.Servers)
	}
	if d := New(Config{}); d.minUptime != 3*time.Second || d.lostGrace != 250*time.Millisecond {
		t.Errorf("defaults minUptime=%s lostGrace=%s", d.minUptime, d.lostGrace)
	}
	if o.ClientID != "e2m" || o.Username != "u" || o.Password != "secret" {
		t.Errorf("identity = %q %q", o.ClientID, o.Username)
	}
	if !o.Order {
		t.Error("message order is not preserved")
	}
	if o.WriteTimeout != publishTimeout {
		t.Errorf("WriteTimeout = %s, want %s", o.WriteTimeout, publishTimeout)
	}
	r := c.connOptions([]string{"a"}, Handler{}, newConn(1), false)
	if r.AutoReconnect || r.ConnectRetry || r.ConnectTimeout != DefaultConnectTimeout || r.WriteTimeout != publishTimeout {
		t.Errorf("reconnection options: AutoReconnect=%v ConnectRetry=%v ConnectTimeout=%s WriteTimeout=%s", r.AutoReconnect, r.ConnectRetry, r.ConnectTimeout, r.WriteTimeout)
	}
}

func TestDryRunDropsEveryPublication(t *testing.T) {
	var logs bytes.Buffer
	c := New(Config{DryRun: true, Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err := c.Publish("t", []byte(`{"state":"ON"}`), func(error) { t.Error("done called in dry run") }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "dropped") {
		t.Errorf("no log: %q", logs.String())
	}
}

func TestPublishWhileDisconnectedIsDropped(t *testing.T) {
	c := New(Config{})
	if err := c.Publish("t", nil, func(error) { t.Error("done called") }); !errors.Is(err, ErrNotConnected) {
		t.Errorf("before Connect: %v", err)
	}
}

func TestConnectFailsWhenTheBrokerRefuses(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	var logs bytes.Buffer
	c := New(Config{Host: "127.0.0.1", Port: port, ClientID: "x", Password: "hunter2", ConnectTimeout: 500 * time.Millisecond,
		Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err := c.Connect([]string{"a"}, Handler{}); err == nil {
		t.Fatal("Connect succeeded against a closed port")
	}
	if strings.Contains(logs.String(), "hunter2") {
		t.Error("the password was logged")
	}
}

// fakeToken is a SubscribeToken that has already completed.
type fakeToken struct {
	paho.Token
	result map[string]byte
	err    error
}

func (f fakeToken) WaitTimeout(time.Duration) bool { return true }
func (f fakeToken) Error() error                   { return f.err }
func (f fakeToken) Result() map[string]byte        { return f.result }

func (f fakeToken) Done() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

type fakeSubscriber struct{ tok paho.Token }

func (f fakeSubscriber) SubscribeMultiple(map[string]byte, paho.MessageHandler) paho.Token {
	return f.tok
}

func TestSubscribeChecksTheSubackPerTopic(t *testing.T) {
	topics := []string{"a", "b"}
	err := subscribeUntil(fakeSubscriber{fakeToken{result: map[string]byte{"a": 1, "b": 0x80}}}, topics, nil)
	if err == nil || err.Error() != "subscribe: the broker refused b" {
		t.Fatalf("err = %v, want the broker refused b", err)
	}
	var refused refusedError
	if !errors.As(err, &refused) {
		t.Errorf("err = %T, want a refusedError", err)
	}
	if err := subscribeUntil(fakeSubscriber{fakeToken{result: map[string]byte{"a": 1, "b": 0}}}, topics, nil); err != nil {
		t.Errorf("granted QoS 0 and 1 refused: %v", err)
	}
	if err := subscribeUntil(fakeSubscriber{fakeToken{err: errors.New("boom")}}, topics, nil); err == nil {
		t.Error("token error ignored")
	}
}

// orderClient records the order of the calls made by OnConnect.
type orderClient struct {
	paho.Client
	calls *[]string
}

func (o orderClient) SubscribeMultiple(map[string]byte, paho.MessageHandler) paho.Token {
	*o.calls = append(*o.calls, "subscribe")
	return fakeToken{result: map[string]byte{"a": 1}}
}

func TestOnConnectCallsOnConnectingBeforeSubscribing(t *testing.T) {
	var calls []string
	h := Handler{
		OnConnecting: func(uint64) { calls = append(calls, "connecting") },
		OnConnected:  func(uint64) { calls = append(calls, "connected") },
	}
	o := New(Config{}).connOptions([]string{"a"}, h, newConn(1), true)
	o.OnConnect(orderClient{calls: &calls})
	if got := strings.Join(calls, ","); got != "connecting,subscribe,connected" {
		t.Errorf("order = %s", got)
	}
}

// loseClient loses cn while the SUBACK is pending, then completes the token.
type loseClient struct {
	paho.Client
	c  *Client
	cn *conn
}

func (l loseClient) SubscribeMultiple(map[string]byte, paho.MessageHandler) paho.Token {
	l.c.lose(l.cn)
	return fakeToken{result: map[string]byte{"a": 1}}
}

// A SUBACK that completes after the connection was marked lost calls no
// OnConnected, and the connection does not count as reached: the backoff keeps
// growing even with no minimum uptime.
func TestLateSubackOnALostConnectionIsNotConnected(t *testing.T) {
	c := New(Config{})
	cn := newConn(1)
	called := false
	h := Handler{OnConnected: func(uint64) { called = true }}
	c.connOptions([]string{"a"}, h, cn, true).OnConnect(loseClient{c: c, cn: cn})
	if called {
		t.Error("OnConnected called for a lost connection")
	}
	if cn.connected.Load() {
		t.Error("a lost connection counts as reached")
	}
	if got := waitAfter(cn, 2*time.Second, 2*time.Second, 0); got != 4*time.Second {
		t.Errorf("waitAfter = %s, want the backoff to grow to 4s", got)
	}
}
