// Package logger builds the slog logger of the binary: a text handler with
// UTC record timestamps. Only cmd/events2mqtt imports it; every other package
// receives a *slog.Logger already tagged with its component.
package logger

import (
	"io"
	"log/slog"
)

// ComponentKey is the attribute naming the part of the program that logs.
const ComponentKey = "component"

// New returns a text logger writing to w at the given minimum level, with
// record timestamps in UTC.
func New(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
				a.Value = slog.TimeValue(a.Value.Time().UTC())
			}
			return a
		},
	}))
}

// Component returns l tagged with the component attribute.
func Component(l *slog.Logger, name string) *slog.Logger {
	return l.With(ComponentKey, name)
}
