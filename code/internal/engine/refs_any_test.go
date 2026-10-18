package engine

import (
	"slices"
	"testing"
)

func TestReferencesThreeArgAny(t *testing.T) {
	got := References(`any(a < 7, b, c) && d`)
	if !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Errorf("References = %v", got)
	}
}
