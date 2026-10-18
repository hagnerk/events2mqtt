package store

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

func snapshotAt(at time.Time, value string) engine.Snapshot {
	return engine.Snapshot{Outputs: map[string]engine.Entry{"boiler": {Value: value, ChangedAt: at}}}
}

func TestSaveFallsBackToRewritingInPlace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)

	rename = func(string, string) error { return syscall.EBUSY }
	t.Cleanup(func() { rename = os.Rename })

	var logs bytes.Buffer
	f := New(path, time.UTC).WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	at := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
	for _, v := range []string{"ON", "OFF"} {
		if err := f.Save(snapshotAt(at, v)); err != nil {
			t.Fatalf("Save(%s): %v", v, err)
		}
		snap, warns := f.Load()
		if len(warns) != 0 || snap.Outputs["boiler"].Value != v {
			t.Fatalf("after Save(%s): %v, warnings %v", v, snap.Outputs, warns)
		}
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Error("the file was replaced instead of rewritten in place")
	}
	if got := strings.Count(logs.String(), "rewriting it in place"); got != 1 {
		t.Errorf("fallback logged %d times, want once:\n%s", got, logs.String())
	}
	matches, _ := filepath.Glob(path + ".tmp-*")
	if len(matches) != 0 {
		t.Errorf("temporary files left: %v", matches)
	}
}

func TestSaveDoesNotRewriteInPlaceForOtherRenameErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	rename = func(string, string) error { return syscall.EACCES }
	t.Cleanup(func() { rename = os.Rename })

	err := New(path, time.UTC).Save(snapshotAt(time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC), "ON"))
	if err == nil || !errors.Is(err, syscall.EACCES) {
		t.Fatalf("Save error = %v, want EACCES", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "old" {
		t.Errorf("file changed: %q", got)
	}
	if matches, _ := filepath.Glob(path + ".tmp-*"); len(matches) != 0 {
		t.Errorf("temporary files left: %v", matches)
	}
}
