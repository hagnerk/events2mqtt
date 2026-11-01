package mqtt

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// stalledBroker accepts one connection, answers its CONNECT with a CONNACK
// and then never reads again, like a broker that is still connected but has
// stopped consuming. Once the TCP buffers are full, every write of the
// client blocks.
func stalledBroker(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conns := make(chan net.Conn, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		conn.(*net.TCPConn).SetReadBuffer(4096)
		if _, _, err := readPacket(conn); err != nil { // CONNECT
			return
		}
		conn.Write(connack) // accepted
		conns <- conn
	}()
	t.Cleanup(func() {
		l.Close()
		select {
		case c := <-conns:
			c.Close()
		default:
		}
	})
	return l.Addr().(*net.TCPAddr).Port
}

// AD-17: a publish never blocks the loop, even when the broker stops reading.
func TestPublishNeverBlocksOnAStalledBroker(t *testing.T) {
	port := stalledBroker(t)
	c := New(Config{Host: "127.0.0.1", Port: port, ClientID: "stall", ConnectTimeout: 5 * time.Second})
	if err := c.Connect(nil, Handler{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)

	payload := make([]byte, 1<<20)
	const sends = 64 // 64 MiB, far more than the loopback TCP buffers hold
	const bound = 500 * time.Millisecond
	for i := range sends {
		returned := make(chan time.Duration, 1)
		errs := make(chan error, 1)
		go func() {
			start := time.Now()
			errs <- c.Publish("cmd/stall", payload, func(error) {})
			returned <- time.Since(start)
		}()
		select {
		case d := <-returned:
			if err := <-errs; i == 0 && err != nil {
				t.Fatalf("first publish = %v, want nil", err)
			}
			if d > bound {
				t.Fatalf("publish %d blocked the caller for %s (bound %s)", i+1, d, bound)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("publish %d still blocks the caller after 5 s: the broker stopped reading and a blocking paho call runs on the caller's goroutine", i+1)
		}
	}
	// The queue is bounded: a full queue comes back as an error naming the topic.
	for range 200 {
		err := c.Publish("cmd/stall", payload, func(error) {})
		if err == nil {
			continue
		}
		if errors.Is(err, ErrNotConnected) || !strings.Contains(err.Error(), "cmd/stall") {
			t.Fatalf("err = %v, want a queue-full error naming the topic", err)
		}
		return
	}
	t.Fatal("the queue never reported full")
}
