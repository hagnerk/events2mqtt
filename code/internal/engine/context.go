package engine

import (
	"context"
	"time"
)

// noContext is a context.Context that never cancels. The functions of the
// expression table are typed with a context parameter only to receive the
// evaluation context; they never wait on it.
type noContext struct{}

func (noContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (noContext) Done() <-chan struct{}       { return nil }
func (noContext) Err() error                  { return nil }
func (noContext) Value(key any) any           { return nil }

var _ context.Context = noContext{}
