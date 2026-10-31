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
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
)

// Version is the schema version written to the state file.
const Version = 1

// itemWarning is the Warning.Item used for problems with the file as a whole.
const itemWarning = "state file"

// ItemFile is the Warning.Item of a problem with the file as a whole, as
// opposed to one of its entries.
const ItemFile = itemWarning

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
	log  *slog.Logger

	mu sync.Mutex
	// foreign is the version of an unknown-version file met by Load, until
	// the first Save has copied that file aside.
	foreign string
	// inPlaceLogged is true once the in-place fallback has been logged.
	inPlaceLogged bool
}

var _ Store = (*File)(nil)

// New returns a Store on path. Instants are written in zone, so that their
// offset is the configured one; a nil zone writes them as they are.
func New(path string, zone *time.Location) *File {
	return &File{path: path, zone: zone}
}

// WithLogger sets the logger of the store, used to report the in-place
// fallback and the backup of Save. It returns f.
func (f *File) WithLogger(log *slog.Logger) *File {
	f.log = log
	return f
}

// dto is the on-disk shape of the state file.
type dto struct {
	Version int                 `json:"version"`
	Inputs  map[string]entryDTO `json:"inputs"`
	Latches map[string]entryDTO `json:"latches"`
	Outputs map[string]entryDTO `json:"outputs"`
	Since   []sinceDTO          `json:"since"`
	Derived []derivedDTO        `json:"derived"`
}

type entryDTO struct {
	Value     any    `json:"value"`
	ChangedAt string `json:"changed_at"`
}

type derivedDTO struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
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
	d := dto{Version: Version, Since: []sinceDTO{}, Derived: []derivedDTO{}}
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
	for name, v := range snap.Derived {
		if err := checkValue(v); err != nil {
			return nil, fmt.Errorf("derived %s: %w", name, err)
		}
		d.Derived = append(d.Derived, derivedDTO{Name: name, Value: v})
	}
	slices.SortFunc(d.Derived, func(a, b derivedDTO) int { return cmp.Compare(a.Name, b.Name) })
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
	snap, warns, _ := decode(data)
	return snap, warns
}

// decode is Unmarshal that also returns the version of a file whose version is
// not the current one, "none" when it has none; "" otherwise.
func decode(data []byte) (snap engine.Snapshot, warns []engine.Warning, foreign string) {
	empty := engine.Snapshot{}
	warn := func(item, format string, args ...any) {
		warns = append(warns, engine.Warning{Item: item, Message: fmt.Sprintf(format, args...)})
	}

	var raw struct {
		Version *int                       `json:"version"`
		Inputs  map[string]json.RawMessage `json:"inputs"`
		Latches map[string]json.RawMessage `json:"latches"`
		Outputs map[string]json.RawMessage `json:"outputs"`
		Since   []json.RawMessage          `json:"since"`
		Derived []json.RawMessage          `json:"derived"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		warn(itemWarning, "unreadable, starting empty: %v", err)
		return empty, warns, ""
	}
	if raw.Version == nil || *raw.Version != Version {
		got := "none"
		if raw.Version != nil {
			got = fmt.Sprint(*raw.Version)
		}
		warn(itemWarning, "unknown version %s (want %d), starting empty", got, Version)
		return empty, warns, got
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
	snap = engine.Snapshot{
		Inputs:  entries("input", raw.Inputs),
		Latches: entries("latch", raw.Latches),
		Outputs: entries("output", raw.Outputs),
		Since:   map[engine.SinceKey]time.Time{},
		Derived: map[string]any{},
	}
	for i, msg := range raw.Since {
		var s sinceDTO
		if err := json.Unmarshal(msg, &s); err != nil {
			warn(fmt.Sprintf("since entry %d", i+1), "dropped saved since entry: %v", err)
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
	for i, msg := range raw.Derived {
		var e derivedDTO
		if err := json.Unmarshal(msg, &e); err != nil {
			warn(fmt.Sprintf("derived entry %d", i+1), "dropped saved derived entry: %v", err)
			continue
		}
		if err := checkValue(e.Value); err != nil {
			warn(e.Name, "dropped saved derived state: %v", err)
			continue
		}
		snap.Derived[e.Name] = e.Value
	}
	return snap, warns, ""
}

// Load implements Store. When the file has an unknown version, the next Save
// first copies it to BackupPath.
func (f *File) Load() (engine.Snapshot, []engine.Warning) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return engine.Snapshot{}, nil
	}
	if err != nil {
		return engine.Snapshot{}, []engine.Warning{{Item: itemWarning, Message: fmt.Sprintf("unreadable, starting empty: %v", err)}}
	}
	snap, warns, foreign := decode(data)
	f.mu.Lock()
	f.foreign = foreign
	f.mu.Unlock()
	return snap, warns
}

// BackupPath returns where the next Save copies the file it replaces: the path
// of an unknown-version file met by Load, "<state>.bak-v<version>". It is
// empty when there is nothing to back up.
func (f *File) BackupPath() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.foreign == "" {
		return ""
	}
	return f.path + ".bak-v" + f.foreign
}

// RemoveStale deletes the "<state>.tmp-*" files that a crash during Save left
// behind and returns their paths. Only run calls it. It keeps going after a
// failure and reports the errors joined.
func (f *File) RemoveStale() ([]string, error) {
	dir := filepath.Dir(f.path)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	prefix := filepath.Base(f.path) + ".tmp-"
	var removed []string
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if err := os.Remove(p); err != nil {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, p)
	}
	return removed, errors.Join(errs...)
}

// Save implements Store: temp file in the same directory, fsync, atomic
// rename, then a best-effort fsync of the directory.
//
// When the rename fails, as it does for a file that is a single-file bind
// mount (EBUSY) or lives on another device (EXDEV), Save rewrites the file in
// place and fsyncs it. That fallback is not atomic: a crash while it runs can
// leave a truncated file, which the next start reads as unreadable and
// replaces by an empty state.
//
// A file of an unknown version met by Load is copied to BackupPath first; if
// that fails, Save fails and leaves the file untouched.
func (f *File) Save(snap engine.Snapshot) (err error) {
	data, err := Marshal(snap, f.zone)
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	if err := f.backup(); err != nil {
		return err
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
	if rerr := rename(tmp.Name(), f.path); rerr != nil {
		if !errors.Is(rerr, syscall.EBUSY) && !errors.Is(rerr, syscall.EXDEV) {
			err = fmt.Errorf("replace state file: %w", rerr)
			return err
		}
		// The deferred cleanup removes the temporary file on failure; on
		// success it is still there and must go.
		if err = f.rewriteInPlace(data, rerr); err != nil {
			return err
		}
		os.Remove(tmp.Name())
		return nil
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// rewriteInPlace is the fallback of Save when the rename failed with renameErr.
func (f *File) rewriteInPlace(data []byte, renameErr error) error {
	file, err := os.OpenFile(f.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("replace state file: %w (rewriting in place: %v)", renameErr, err)
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("replace state file: %w (rewriting in place: %v)", renameErr, err)
	}
	f.mu.Lock()
	first := !f.inPlaceLogged
	f.inPlaceLogged = true
	f.mu.Unlock()
	if first && f.log != nil {
		f.log.Warn("cannot replace the state file by renaming, rewriting it in place from now on; "+
			"a crash during a write can leave it truncated",
			"path", f.path, "error", renameErr)
	}
	return nil
}

// backup copies an unknown-version file to BackupPath, once.
func (f *File) backup() error {
	dst := f.BackupPath()
	if dst == "" {
		return nil
	}
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		f.clearForeign()
		return nil
	}
	if err != nil {
		return fmt.Errorf("back up state file: %w", err)
	}
	mode := os.FileMode(0o644)
	if fi, serr := os.Stat(f.path); serr == nil {
		mode = fi.Mode().Perm()
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("back up state file: %w", err)
	}
	_, err = out.Write(data)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("back up state file to %s: %w", dst, err)
	}
	f.clearForeign()
	if f.log != nil {
		f.log.Warn("saved the unknown-version state file aside before replacing it", "backup", dst)
	}
	return nil
}

func (f *File) clearForeign() {
	f.mu.Lock()
	f.foreign = ""
	f.mu.Unlock()
}

// rename replaces the state file with the temporary one; a variable so that a
// test can make it fail the way a bind mount does.
var rename = os.Rename
