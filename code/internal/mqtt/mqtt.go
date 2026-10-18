// Package mqtt is the paho adapter (AD-17). It connects, subscribes, forwards
// each incoming message unchanged as (topic, payload, retained) and publishes
// commands. It knows nothing of rules or state.
package mqtt

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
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
type Handler struct {
	// OnMessage receives every incoming message, unchanged.
	OnMessage func(topic string, payload []byte, retained bool)
	// OnConnected is called after every (re)connection, once the
	// subscriptions are in place.
	OnConnected func()
	// OnFatal is called when the subscriptions cannot be made.
	OnFatal func(err error)
}

// Client is a connection to the broker.
type Client struct {
	cfg  Config
	log  *slog.Logger
	mu   sync.Mutex
	paho paho.Client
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
	return &Client{cfg: cfg, log: log}
}

// options builds the paho options of the session (AD-17).
func (c *Client) options(topics []string, h Handler) *paho.ClientOptions {
	opts := paho.NewClientOptions()
	opts.AddBroker("tcp://" + net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)))
	opts.SetClientID(c.cfg.ClientID)
	if c.cfg.Username != "" {
		opts.SetUsername(c.cfg.Username)
		opts.SetPassword(c.cfg.Password)
	}
	opts.SetCleanSession(true)
	opts.SetAutoReconnect(true)
	opts.SetConnectRetry(true)
	opts.SetConnectRetryInterval(connectRetryInterval)
	opts.SetOrderMatters(true)
	opts.SetDefaultPublishHandler(func(_ paho.Client, m paho.Message) {
		if h.OnMessage != nil {
			h.OnMessage(m.Topic(), append([]byte(nil), m.Payload()...), m.Retained())
		}
	})
	opts.SetConnectionLostHandler(func(_ paho.Client, err error) {
		c.log.Warn("connection to the broker lost, reconnecting", "error", err)
	})
	opts.SetReconnectingHandler(func(paho.Client, *paho.ClientOptions) {
		c.log.Info("reconnecting to the broker")
	})
	opts.SetOnConnectHandler(func(cl paho.Client) {
		c.log.Info("connected to the broker", "broker", net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)))
		if err := subscribe(cl, topics); err != nil {
			c.log.Error("cannot subscribe", "error", err)
			if h.OnFatal != nil {
				h.OnFatal(err)
			}
			return
		}
		if h.OnConnected != nil {
			h.OnConnected()
		}
	})
	return opts
}

// subscribe subscribes to every topic at QoS 1 and waits for the broker.
func subscribe(cl paho.Client, topics []string) error {
	if len(topics) == 0 {
		return nil
	}
	filters := make(map[string]byte, len(topics))
	for _, t := range topics {
		filters[t] = QoS
	}
	tok := cl.SubscribeMultiple(filters, nil)
	if !tok.WaitTimeout(subscribeTimeout) {
		return fmt.Errorf("subscribe: no answer from the broker within %s", subscribeTimeout)
	}
	return tok.Error()
}

// Connect connects to the broker and returns once the first connection is up,
// or fails after the connect timeout. paho's OnConnect subscribes to topics
// and then calls h.OnConnected, on the first connection and on every
// reconnection alike (AD-10).
func (c *Client) Connect(topics []string, h Handler) error {
	pc := paho.NewClient(c.options(topics, h))
	c.mu.Lock()
	c.paho = pc
	c.mu.Unlock()
	timeout := c.cfg.ConnectTimeout
	if timeout <= 0 {
		timeout = DefaultConnectTimeout
	}
	tok := pc.Connect()
	if !tok.WaitTimeout(timeout) {
		// With ConnectRetry paho keeps trying; stop it.
		go pc.Disconnect(0)
		return fmt.Errorf("connect to %s:%d: no connection within %s", c.cfg.Host, c.cfg.Port, timeout)
	}
	if err := tok.Error(); err != nil {
		return fmt.Errorf("connect to %s:%d: %w", c.cfg.Host, c.cfg.Port, err)
	}
	return nil
}

// Publish sends a command at QoS 1 without the retain flag. It never blocks
// for long: it waits for the acknowledgement at most publishTimeout. In dry
// run it does nothing. While the connection is down it returns
// ErrNotConnected and sends nothing.
func (c *Client) Publish(topic string, payload []byte) error {
	if c.cfg.DryRun {
		c.log.Debug("dry run, publication dropped", "topic", topic, "payload", string(payload))
		return nil
	}
	pc := c.client()
	if pc == nil || !pc.IsConnectionOpen() {
		return ErrNotConnected
	}
	tok := pc.Publish(topic, QoS, false, payload)
	if !tok.WaitTimeout(publishTimeout) {
		return fmt.Errorf("publish to %s: not acknowledged within %s", topic, publishTimeout)
	}
	if err := tok.Error(); err != nil {
		return fmt.Errorf("publish to %s: %w", topic, err)
	}
	return nil
}

// Disconnect closes the connection cleanly. It publishes nothing.
func (c *Client) Disconnect() {
	if pc := c.client(); pc != nil {
		pc.Disconnect(disconnectQuiesce)
	}
}
