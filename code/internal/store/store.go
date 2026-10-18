// Package store reads and writes the persisted state file (AD-9). It owns a
// versioned DTO and maps it to and from engine.Snapshot, the only shape in
// which state crosses between the engine and its callers.
package store

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

// Version is the schema version written to the state file.
const Version = 1

// itemWarning is the Warning.Item used for problems with the file as a whole.
const itemWarning = "state file"

// Store loads and saves the persisted state.
type Store interface {
	// Load returns the saved snapshot. A missing file is a first start: an
	// empty snapshot and no warning. An unreadable file or an unknown version
	// gives an empty snapshot and one warning; an entry that cannot be decoded
	// is dropped with one warning. Load never fails.
	Load() (engine.Snapshot, []engine.Warning)
	// Save writes snap atomically.
	Save(snap engine.Snapshot) error
}

// File is the Store backed by one JSON file.
type File struct {
	path string
	zone *time.Location
}

var _ Store = (*File)(nil)

// New returns a Store on path. Instants are written in zone, so that their
// offset is the configured one; a nil zone writes them as they are.
func New(path string, zone *time.Location) *File {
	return &File{path: path, zone: zone}
}

// dto is the on-disk shape of the state file.
type dto struct {
	Version int                 `json:"version"`
	Inputs  map[string]entryDTO `json:"inputs"`
	Latches map[string]entryDTO `json:"latches"`
	Outputs map[string]entryDTO `json:"outputs"`
	Since   []sinceDTO          `json:"since"`
}

type entryDTO struct {
	Value     any    `json:"value"`
	ChangedAt string `json:"changed_at"`
}

type sinceDTO struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
	At    string `json:"at"`
}

// Marshal renders snap as the JSON content of a state file, with instants in
// zone. The output is deterministic.
func Marshal(snap engine.Snapshot, zone *time.Location) ([]byte, error) {
	conv := func(t time.Time) string {
		if zone != nil && !t.IsZero() {
			t = t.In(zone)
		}
		return t.Format(time.RFC3339Nano)
	}
	entries := func(m map[string]engine.Entry) (map[string]entryDTO, error) {
		out := make(map[string]entryDTO, len(m))
		for name, e := range m {
			if err := checkValue(e.Value); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			out[name] = entryDTO{Value: e.Value, ChangedAt: conv(e.ChangedAt)}
		}
		return out, nil
	}
	d := dto{Version: Version, Since: []sinceDTO{}}
	var err error
	if d.Inputs, err = entries(snap.Inputs); err != nil {
		return nil, fmt.Errorf("inputs: %w", err)
	}
	if d.Latches, err = entries(snap.Latches); err != nil {
		return nil, fmt.Errorf("latches: %w", err)
	}
	if d.Outputs, err = entries(snap.Outputs); err != nil {
		return nil, fmt.Errorf("outputs: %w", err)
	}
	for k, at := range snap.Since {
		switch k.Value.(type) {
		case bool, string:
		default:
			return nil, fmt.Errorf("since %s: value %v is neither a bool nor a string", k.Name, k.Value)
		}
		d.Since = append(d.Since, sinceDTO{Name: k.Name, Value: k.Value, At: conv(at)})
	}
	slices.SortFunc(d.Since, func(a, b sinceDTO) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(fmt.Sprintf("%T:%v", a.Value, a.Value), fmt.Sprintf("%T:%v", b.Value, b.Value)))
	})
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(d); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// checkValue refuses a value the file format cannot hold.
func checkValue(v any) error {
	switch x := v.(type) {
	case bool, string:
		return nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return errors.New("number is not finite")
		}
		return nil
	}
	return fmt.Errorf("value %v (%T) is neither a bool, a number nor a string", v, v)
}

// Unmarshal decodes the content of a state file. See Store.Load for the
// handling of problems.
func Unmarshal(data []byte) (engine.Snapshot, []engine.Warning) {
	empty := engine.Snapshot{}
	var warns []engine.Warning
	warn := func(item, format string, args ...any) {
		warns = append(warns, engine.Warning{Item: item, Message: fmt.Sprintf(format, args...)})
	}

	var raw struct {
		Version *int                       `json:"version"`
		Inputs  map[string]json.RawMessage `json:"inputs"`
		Latches map[string]json.RawMessage `json:"latches"`
		Outputs map[string]json.RawMessage `json:"outputs"`
		Since   []json.RawMessage          `json:"since"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		warn(itemWarning, "unreadable, starting empty: %v", err)
		return empty, warns
	}
	if raw.Version == nil || *raw.Version != Version {
		got := "none"
		if raw.Version != nil {
			got = fmt.Sprint(*raw.Version)
		}
		warn(itemWarning, "unknown version %s (want %d), starting empty", got, Version)
		return empty, warns
	}

	entries := func(kind string, m map[string]json.RawMessage) map[string]engine.Entry {
		out := map[string]engine.Entry{}
		for name, msg := range m {
			var e entryDTO
			if err := json.Unmarshal(msg, &e); err != nil {
				warn(name, "dropped saved %s: %v", kind, err)
				continue
			}
			if err := checkValue(e.Value); err != nil {
				warn(name, "dropped saved %s: %v", kind, err)
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, e.ChangedAt)
			if err != nil {
				warn(name, "dropped saved %s: bad changed_at: %v", kind, err)
				continue
			}
			out[name] = engine.Entry{Value: e.Value, ChangedAt: at}
		}
		return out
	}
	snap := engine.Snapshot{
		Inputs:  entries("input", raw.Inputs),
		Latches: entries("latch", raw.Latches),
		Outputs: entries("output", raw.Outputs),
		Since:   map[engine.SinceKey]time.Time{},
	}
	for i, msg := range raw.Since {
		var s sinceDTO
		if err := json.Unmarshal(msg, &s); err != nil {
			warn(itemWarning, "dropped saved since entry %d: %v", i+1, err)
			continue
		}
		switch s.Value.(type) {
		case bool, string:
		default:
			warn(s.Name, "dropped saved since(%s, %v): value is neither a bool nor a string", s.Name, s.Value)
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, s.At)
		if err != nil {
			warn(s.Name, "dropped saved since(%s, %v): bad at: %v", s.Name, s.Value, err)
			continue
		}
		snap.Since[engine.SinceKey{Name: s.Name, Value: s.Value}] = at
	}
	return snap, warns
}

// Load implements Store.
func (f *File) Load() (engine.Snapshot, []engine.Warning) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return engine.Snapshot{}, nil
	}
	if err != nil {
		return engine.Snapshot{}, []engine.Warning{{Item: itemWarning, Message: fmt.Sprintf("unreadable, starting empty: %v", err)}}
	}
	return Unmarshal(data)
}

// Save implements Store: temp file in the same directory, fsync, atomic
// rename, then a best-effort fsync of the directory.
func (f *File) Save(snap engine.Snapshot) (err error) {
	data, err := Marshal(snap, f.zone)
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	dir := filepath.Dir(f.path)
	tmp, err := os.CreateTemp(dir, filepath.Base(f.path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary state file: %w", err)
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("write state: %w", err)
	}
	mode := os.FileMode(0o644)
	if fi, serr := os.Stat(f.path); serr == nil {
		mode = fi.Mode().Perm()
	}
	if err = tmp.Chmod(mode); err != nil {
		return fmt.Errorf("chmod state: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("sync state: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("close state: %w", err)
	}
	if err = os.Rename(tmp.Name(), f.path); err != nil {
		return fmt.Errorf("replace state file: %w", err)
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
