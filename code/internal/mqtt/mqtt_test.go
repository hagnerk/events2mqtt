package mqtt

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

func TestOptionsFollowTheAdapterContract(t *testing.T) {
	c := New(Config{Host: "broker.local", Port: 1884, Username: "u", Password: "secret", ClientID: "e2m"})
	o := c.options([]string{"a"}, Handler{})
	if !o.CleanSession || !o.AutoReconnect || !o.ConnectRetry {
		t.Errorf("CleanSession=%v AutoReconnect=%v ConnectRetry=%v", o.CleanSession, o.AutoReconnect, o.ConnectRetry)
	}
	if len(o.Servers) != 1 || o.Servers[0].Host != "broker.local:1884" {
		t.Errorf("servers = %v", o.Servers)
	}
	if o.ClientID != "e2m" || o.Username != "u" || o.Password != "secret" {
		t.Errorf("identity = %q %q", o.ClientID, o.Username)
	}
	if !o.Order {
		t.Error("message order is not preserved")
	}
}

func TestDryRunDropsEveryPublication(t *testing.T) {
	var logs bytes.Buffer
	c := New(Config{DryRun: true, Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err := c.Publish("t", []byte(`{"state":"ON"}`)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "dropped") {
		t.Errorf("no log: %q", logs.String())
	}
}

func TestPublishWhileDisconnectedIsDropped(t *testing.T) {
	c := New(Config{})
	if err := c.Publish("t", nil); !errors.Is(err, ErrNotConnected) {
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
