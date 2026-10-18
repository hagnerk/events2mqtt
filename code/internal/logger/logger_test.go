package logger

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestNewUsesUTCTimestamps(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, slog.LevelInfo)

	tokyo := time.FixedZone("JST", 9*3600)
	at := time.Date(2026, 10, 18, 9, 30, 0, 0, tokyo)
	r := slog.NewRecord(at, slog.LevelInfo, "hello", 0)
	if err := l.Handler().Handle(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if want := "time=2026-10-18T00:30:00.000Z "; !strings.HasPrefix(buf.String(), want) {
		t.Errorf("log = %q, want prefix %q", buf.String(), want)
	}
}

func TestNewFiltersByLevel(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, slog.LevelWarn)
	l.Info("hidden")
	l.Warn("shown")
	out := buf.String()
	if strings.Contains(out, "hidden") || !strings.Contains(out, "msg=shown") {
		t.Errorf("unexpected output %q", out)
	}
}

func TestComponent(t *testing.T) {
	var buf bytes.Buffer
	Component(New(&buf, slog.LevelInfo), "main").Info("started")
	if out := buf.String(); !strings.Contains(out, "component=main") {
		t.Errorf("log %q has no component attribute", out)
	}
}
