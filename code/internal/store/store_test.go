package store_test

import (
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"github.com/hagnerk/events2mqtt/code/internal/store"
)

var update = flag.Bool("update", false, "rewrite the golden file")

func paris(t *testing.T) *time.Location {
	t.Helper()
	z, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skipf("no zone data: %v", err)
	}
	return z
}

func sample(z *time.Location) engine.Snapshot {
	at := time.Date(2026, 10, 18, 22, 1, 0, 0, z)
	return engine.Snapshot{
		Inputs: map[string]engine.Entry{
			"pir_kitchen":    {Value: false, ChangedAt: at},
			"trv_living":     {Value: "heat", ChangedAt: at.Add(-time.Hour)},
			"outdoor_temp":   {Value: 4.5, ChangedAt: at.Add(-2 * time.Hour)},
			"boiler_relay_s": {Value: "ON", ChangedAt: at},
		},
		Latches: map[string]engine.Entry{"kitchen_level": {Value: "high", ChangedAt: at.Add(-time.Minute)}},
		Outputs: map[string]engine.Entry{"boiler": {Value: "OFF", ChangedAt: at.Add(123 * time.Millisecond)}},
		Since: map[engine.SinceKey]time.Time{
			{Name: "pir_kitchen", Value: true}:    at,
			{Name: "trv_living", Value: "heat"}:   at.Add(-time.Hour),
			{Name: "kitchen_level", Value: "off"}: at.Add(-time.Minute),
		},
		Derived: map[string]any{"kitchen_motion": true, "cold_hours": 3.5, "mode_name": "away"},
	}
}

func TestGolden(t *testing.T) {
	z := paris(t)
	got, err := store.Marshal(sample(z), z)
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "state-v1.golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("state file differs from the golden file (run with -update to rewrite):\n%s", got)
	}
	// The golden file loads back to the same snapshot.
	snap, warns := store.Unmarshal(want)
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
	assertEqual(t, snap, sample(z))
}

func assertEqual(t *testing.T, got, want engine.Snapshot) {
	t.Helper()
	cmpEntries := func(kind string, a, b map[string]engine.Entry) {
		if len(a) != len(b) {
			t.Errorf("%s: got %v, want %v", kind, a, b)
		}
		for n, e := range b {
			g, ok := a[n]
			if !ok || g.Value != e.Value || !g.ChangedAt.Equal(e.ChangedAt) {
				t.Errorf("%s %s: got %+v, want %+v", kind, n, g, e)
			}
		}
	}
	cmpEntries("inputs", got.Inputs, want.Inputs)
	cmpEntries("latches", got.Latches, want.Latches)
	cmpEntries("outputs", got.Outputs, want.Outputs)
	if !maps.Equal(got.Derived, want.Derived) {
		t.Errorf("derived: got %v, want %v", got.Derived, want.Derived)
	}
	if len(got.Since) != len(want.Since) {
		t.Errorf("since: got %v, want %v", got.Since, want.Since)
	}
	for k, at := range want.Since {
		if g, ok := got.Since[k]; !ok || !g.Equal(at) {
			t.Errorf("since %v: got %v, want %v", k, g, at)
		}
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	z := paris(t)
	path := filepath.Join(t.TempDir(), "state.json")
	s := store.New(path, z)
	if err := s.Save(sample(z)); err != nil {
		t.Fatal(err)
	}
	snap, warns := s.Load()
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
	assertEqual(t, snap, sample(z))
	// Overwriting leaves no temporary file behind.
	if err := s.Save(engine.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(filepath.Dir(path))
	if len(files) != 1 {
		t.Errorf("directory holds %d files, want only the state file", len(files))
	}
}

func TestSaveFailureKeepsOldFile(t *testing.T) {
	z := paris(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	s := store.New(path, z)
	if err := s.Save(sample(z)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	bad := engine.Snapshot{Inputs: map[string]engine.Entry{"x": {Value: nil}}}
	if err := s.Save(bad); err == nil {
		t.Fatal("saving a nil value succeeded")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("a failed save changed the file")
	}
	if err := store.New(filepath.Join(dir, "missing", "state.json"), z).Save(sample(z)); err == nil {
		t.Error("saving into a missing directory succeeded")
	}
}

func TestMissingFileIsAFirstStart(t *testing.T) {
	snap, warns := store.New(filepath.Join(t.TempDir(), "none.json"), nil).Load()
	if len(warns) != 0 || len(snap.Inputs) != 0 {
		t.Errorf("snap %+v warns %v", snap, warns)
	}
}

func TestUnreadableAndUnknownVersion(t *testing.T) {
	for name, content := range map[string]string{
		"garbage":       "not json",
		"empty":         "",
		"no version":    `{"inputs":{}}`,
		"other version": `{"version":99,"inputs":{"a":{"value":true,"changed_at":"2026-10-18T22:01:00+02:00"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			snap, warns := store.New(path, nil).Load()
			if len(warns) != 1 || warns[0].Item != "state file" || len(snap.Inputs) != 0 {
				t.Errorf("snap %+v warns %v", snap, warns)
			}
		})
	}
}

func TestBadEntriesAreDroppedOneByOne(t *testing.T) {
	content := `{"version":1,
 "inputs":{
  "ok":{"value":1,"changed_at":"2026-10-18T22:01:00+02:00"},
  "null":{"value":null,"changed_at":"2026-10-18T22:01:00+02:00"},
  "object":{"value":{"a":1},"changed_at":"2026-10-18T22:01:00+02:00"},
  "badtime":{"value":true,"changed_at":"yesterday"},
  "shape":"oops"},
 "since":[
  {"name":"a","value":true,"at":"2026-10-18T22:01:00+02:00"},
  {"name":"b","value":3,"at":"2026-10-18T22:01:00+02:00"},
  {"name":"c","value":true,"at":"never"}]}`
	snap, warns := store.Unmarshal([]byte(content))
	if len(snap.Inputs) != 1 || snap.Inputs["ok"].Value != float64(1) {
		t.Errorf("inputs %+v", snap.Inputs)
	}
	if len(snap.Since) != 1 {
		t.Errorf("since %+v", snap.Since)
	}
	if len(warns) != 6 {
		t.Errorf("want 6 warnings, got %d: %v", len(warns), warns)
	}
	for _, w := range warns {
		if !strings.Contains(w.Message, "dropped") {
			t.Errorf("warning %v", w)
		}
	}
}

func TestMarshalIsDeterministic(t *testing.T) {
	z := paris(t)
	a, _ := store.Marshal(sample(z), z)
	for range 20 {
		b, _ := store.Marshal(sample(z), z)
		if string(a) != string(b) {
			t.Fatal("output differs between runs")
		}
	}
}

func TestSaveKeepsExistingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.New(path, nil).Save(engine.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
}

func TestZeroInstantRoundTrips(t *testing.T) {
	z := paris(t)
	data, err := store.Marshal(engine.Snapshot{Latches: map[string]engine.Entry{"l": {Value: "off"}}}, z)
	if err != nil {
		t.Fatal(err)
	}
	snap, warns := store.Unmarshal(data)
	if len(warns) != 0 || !snap.Latches["l"].ChangedAt.IsZero() {
		t.Errorf("snap %+v warns %v", snap, warns)
	}
}

func TestRemoveStaleDeletesOnlyTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	keep := []string{path, filepath.Join(dir, "state.json.bak-v9"), filepath.Join(dir, "other.json.tmp-1")}
	stale := []string{filepath.Join(dir, "state.json.tmp-123"), filepath.Join(dir, "state.json.tmp-456")}
	for _, p := range append(slices.Clone(keep), stale...) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := store.New(path, time.UTC).RemoveStale()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(removed)
	if !slices.Equal(removed, stale) {
		t.Errorf("removed %v, want %v", removed, stale)
	}
	for _, p := range keep {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	// A missing directory is not an error.
	if _, err := store.New(filepath.Join(dir, "missing", "s.json"), nil).RemoveStale(); err != nil {
		t.Errorf("missing directory: %v", err)
	}
}

func TestStatusStyleLoadNeverRemovesOrBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	stale := path + ".tmp-1"
	for p, c := range map[string]string{path: `{"version":9}`, stale: "x"} {
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := store.New(path, time.UTC)
	f.Load()
	for _, p := range []string{stale, path} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("Load touched %s: %v", p, err)
		}
	}
	if _, err := os.Stat(path + ".bak-v9"); err == nil {
		t.Error("Load wrote a backup")
	}
}

func TestUnknownVersionIsBackedUpByTheFirstSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	original := `{"version":7,"future":"data"}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	f := store.New(path, time.UTC)
	if f.BackupPath() != "" {
		t.Error("backup path before Load")
	}
	if _, warns := f.Load(); len(warns) != 1 {
		t.Fatalf("warnings: %v", warns)
	}
	want := path + ".bak-v7"
	if f.BackupPath() != want {
		t.Fatalf("BackupPath() = %q, want %q", f.BackupPath(), want)
	}
	at := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
	if err := f.Save(snapshotAtForTest(at)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(want); err != nil || string(got) != original {
		t.Errorf("backup = %q, %v", got, err)
	}
	if snap, warns := f.Load(); len(warns) != 0 || snap.Outputs["boiler"].Value != "ON" {
		t.Errorf("new file: %v, %v", snap, warns)
	}
	// A second Save does not copy again.
	if err := os.WriteFile(want, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(snapshotAtForTest(at)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(want); string(got) != "kept" {
		t.Errorf("backup rewritten: %q", got)
	}
}

func TestFailedBackupAbortsSaveAndKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	original := `{"version":7}`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	// A directory in the way makes the backup impossible.
	if err := os.Mkdir(path+".bak-v7", 0o755); err != nil {
		t.Fatal(err)
	}
	f := store.New(path, time.UTC)
	f.Load()
	err := f.Save(snapshotAtForTest(time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)))
	if err == nil || !strings.Contains(err.Error(), "back up") {
		t.Fatalf("Save error = %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Errorf("file changed: %q", got)
	}
}

func snapshotAtForTest(at time.Time) engine.Snapshot {
	return engine.Snapshot{Outputs: map[string]engine.Entry{"boiler": {Value: "ON", ChangedAt: at}}}
}

func TestOldFileWithoutDerivedLoadsSilently(t *testing.T) {
	data := `{"version":1,"inputs":{},"latches":{},"outputs":{},"since":[]}`
	snap, warns := store.Unmarshal([]byte(data))
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
	if len(snap.Derived) != 0 {
		t.Errorf("derived = %v", snap.Derived)
	}
}

func TestMalformedEntriesWarnWithNonFileItems(t *testing.T) {
	data := `{"version":1,"inputs":{},"latches":{},"outputs":{},
"since":[5,{"name":"a","value":true,"at":"2026-10-18T22:01:00Z"}],
"derived":[7,{"name":"d","value":null},{"name":"ok","value":true}]}`
	snap, warns := store.Unmarshal([]byte(data))
	if len(warns) != 3 {
		t.Fatalf("warnings: %v", warns)
	}
	for _, w := range warns {
		if w.Item == store.ItemFile {
			t.Errorf("file-level item for %v", w)
		}
	}
	if warns[0].Item != "since entry 1" || warns[1].Item != "derived entry 1" || warns[2].Item != "d" {
		t.Errorf("items: %v", warns)
	}
	if len(snap.Since) != 1 || len(snap.Derived) != 1 || snap.Derived["ok"] != true {
		t.Errorf("snapshot: %+v", snap)
	}
}

func TestMarshalOfAnExportWithoutNonFiniteDerived(t *testing.T) {
	snap := engine.Snapshot{Derived: map[string]any{"ok": 1.5}}
	if _, err := store.Marshal(snap, nil); err != nil {
		t.Fatal(err)
	}
}
