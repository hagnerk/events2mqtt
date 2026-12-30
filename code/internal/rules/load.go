// Package rules turns the YAML rule configuration, one file or a conf.d
// directory, into an immutable engine.Compiled (AD-6). It imports only
// engine; every expression is compiled through engine.CompileExpr.
package rules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/hagnerk/events2mqtt/code/internal/engine"
	"go.yaml.in/yaml/v3"
)

// Load reads the configuration at path, a YAML file or a directory of
// *.yaml and *.yml files merged in lexical order, and returns the validated
// model. On any problem it returns nil and an Errors holding every problem at
// once. coordinates is nil when the operator set none; zone is the effective
// time zone, kept for the checks that depend on it.
func Load(path string, zone *time.Location, coordinates *engine.Coordinates) (c *engine.Compiled, err error) {
	defer func() {
		if r := recover(); r != nil {
			c, err = nil, Errors{{File: path, Message: fmt.Sprintf("internal error: %v", r)}}
		}
	}()
	b := &builder{coordinates: coordinates, zone: zone}
	files, err := listFiles(path)
	if err != nil {
		return nil, Errors{{File: path, Message: fsMessage(err)}}
	}
	b.files = files
	for i := range files {
		b.decodeFile(i)
	}
	compiled := b.build()
	if len(b.errs) == 0 && len(b.inputs)+len(b.derived)+len(b.latches)+len(b.outputs) == 0 {
		b.errs = append(b.errs, Error{File: path, Message: "the configuration defines nothing"})
	}
	if len(b.errs) > 0 {
		return nil, b.errs.sorted()
	}
	return compiled, nil
}

// fsMessage drops the operation and path from a file system error.
func fsMessage(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// listFiles returns the file itself, or the YAML files of a directory.
func listFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		full := filepath.Join(path, e.Name())
		fi, err := os.Stat(full)
		if err != nil {
			return nil, err
		}
		if fi.IsDir() {
			continue
		}
		files = append(files, full)
	}
	if len(files) == 0 {
		return nil, errors.New("directory holds no *.yaml or *.yml file")
	}
	return files, nil
}

// scalar is a scalar value with its line.
type scalar struct {
	v    string
	line int
	set  bool
}

// list is a sequence of scalars.
type list struct {
	items []scalar
	line  int
	set   bool
}

func (l list) values() []string {
	out := make([]string, len(l.items))
	for i, it := range l.items {
		out[i] = it.v
	}
	return out
}

// head is what every named item has.
type head struct {
	name string
	file int
	line int
	// bad is set when the item could not be decoded; it is then skipped.
	bad bool
	// dead is set when the item lost its name to an earlier definition or has
	// an invalid name.
	dead bool
}

type rawInput struct {
	head
	topic, field, typ scalar
	values            list
}

type rawDerived struct {
	head
	expr scalar
}

type rawEvent struct {
	head
	topic, field, equals scalar
}

type rawTransition struct {
	line         int
	on, when, to scalar
	from         list
}

type rawLatch struct {
	head
	values      list
	valuesOK    bool
	initial     scalar
	resetAfter  scalar
	events      []rawEvent
	transitions []rawTransition
}

type rawPolicy struct {
	line  int
	name  scalar
	when  scalar
	state scalar
	bad   bool
}

type rawOutput struct {
	head
	topic, def, observed scalar
	// value, field and refresh belong to a value output.
	value, field, refresh scalar
	policies              []rawPolicy
	// policiesKey says whether, and where, the policies key is written.
	policiesKey scalar
	// states and minDuration belong to a state output.
	states      rawStates
	minDuration rawMinDuration
}

// rawMinDuration is the decoded min_duration key of an output.
type rawMinDuration struct {
	line int
	set  bool
	// bad is set when the key or one of its values could not be decoded.
	bad   bool
	items []rawStateDuration
}

// rawStateDuration is one entry of min_duration. The line of value is the one
// of the state name.
type rawStateDuration struct {
	state string
	value scalar
}

// rawStates is the decoded states key of an output.
type rawStates struct {
	line int
	set  bool
	// mapping is true when the key holds a mapping, so that its names are
	// known.
	mapping bool
	// bad is set when a state could not be decoded.
	bad   bool
	items []rawState
}

type rawState struct {
	name scalar
	// values holds each value of the payload: a string, a bool or a float64.
	values  map[string]any
	payload []byte
	// bad is set when the payload could not be decoded.
	bad bool
}

// builder accumulates the decoded items and the errors.
type builder struct {
	files       []string
	coordinates *engine.Coordinates
	zone        *time.Location
	errs        Errors

	inputs  []*rawInput
	derived []*rawDerived
	latches []*rawLatch
	outputs []*rawOutput

	failed  map[string]bool
	origins map[string]origin
}

func (b *builder) errorf(file, line int, path, format string, args ...any) {
	b.errs = append(b.errs, Error{
		File:      b.files[file],
		Line:      line,
		Path:      path,
		Message:   fmt.Sprintf(format, args...),
		fileIndex: file,
	})
}

var yamlLine = regexp.MustCompile(`^yaml: (?:line (\d+): )?(.*)$`)

func (b *builder) yamlError(f int, err error) {
	m := yamlLine.FindStringSubmatch(err.Error())
	if m == nil {
		b.errorf(f, 0, "", "%v", err)
		return
	}
	line := 0
	_, _ = fmt.Sscan(m[1], &line)
	b.errorf(f, line, "", "invalid YAML: %s", m[2])
}

func (b *builder) decodeFile(f int) {
	data, err := os.ReadFile(b.files[f])
	if err != nil {
		b.errorf(f, 0, "", "%s", fsMessage(err))
		return
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if !errors.Is(err, io.EOF) {
			b.yamlError(f, err)
		}
		return
	}
	var second yaml.Node
	switch err := dec.Decode(&second); {
	case err == nil:
		line := second.Line
		if len(second.Content) > 0 {
			line = second.Content[0].Line
		}
		b.errorf(f, line, "top level", "a file holds a single YAML document, found a second one")
	case !errors.Is(err, io.EOF):
		b.yamlError(f, err)
	}
	if len(doc.Content) == 0 {
		return
	}
	root := doc.Content[0]
	top, ok, _ := b.mapping(f, root, "top level", []string{"inputs", "derived", "latches", "outputs"}, false)
	if !ok {
		return
	}
	for _, e := range top {
		items, ok, _ := b.mapping(f, e.v, "top level", nil, true)
		if !ok {
			continue
		}
		for _, it := range items {
			switch e.key {
			case "inputs":
				b.decodeInput(f, it)
			case "derived":
				b.decodeDerived(f, it)
			case "latches":
				b.decodeLatch(f, it)
			case "outputs":
				b.decodeOutput(f, it)
			}
		}
	}
}

// entry is one key of a decoded mapping.
type entry struct {
	key  string
	k, v *yaml.Node
}

func kindName(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a sequence"
	case yaml.AliasNode:
		return "an alias"
	default:
		return "a scalar"
	}
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!null"
}

// mapping checks that n is a mapping and returns its entries. A duplicate key
// and, when allowed is not nil, an unknown key are reported and left out. A
// null node counts as an empty mapping when allowNull is set.
func (b *builder) mapping(f int, n *yaml.Node, path string, allowed []string, allowNull bool) ([]entry, bool, bool) {
	if allowNull && isNull(n) {
		return nil, true, true
	}
	if n.Kind != yaml.MappingNode {
		b.errorf(f, n.Line, path, "expected a mapping, found %s", kindName(n))
		return nil, false, false
	}
	var out []entry
	clean := true
	seen := map[string]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch {
		case k.Tag == "!!merge":
			b.errorf(f, k.Line, path, "merge keys (<<) are not supported")
			clean = false
			continue
		case k.Kind != yaml.ScalarNode:
			b.errorf(f, k.Line, path, "a key must be a plain scalar, found %s", kindName(k))
			clean = false
			continue
		}
		if first, dup := seen[k.Value]; dup {
			b.errorf(f, k.Line, path, "duplicate key %q (first at line %d)", k.Value, first)
			clean = false
			continue
		}
		seen[k.Value] = k.Line
		if allowed != nil {
			known := false
			for _, a := range allowed {
				known = known || a == k.Value
			}
			if !known {
				b.errorf(f, k.Line, path, "unknown key %q", k.Value)
				clean = false
				continue
			}
		}
		out = append(out, entry{key: k.Value, k: k, v: v})
	}
	return out, true, clean
}

func find(entries []entry, key string) *entry {
	for i := range entries {
		if entries[i].key == key {
			return &entries[i]
		}
	}
	return nil
}

// scalar reads an optional scalar key. ok is false after a reported error.
func (b *builder) scalar(f int, entries []entry, key, path string) (s scalar, ok bool) {
	e := find(entries, key)
	if e == nil {
		return scalar{}, true
	}
	if e.v.Kind != yaml.ScalarNode {
		b.errorf(f, e.v.Line, path, "key %q: expected a scalar, found %s", key, kindName(e.v))
		return scalar{}, false
	}
	v := e.v.Value
	if isNull(e.v) {
		v = ""
	}
	return scalar{v: v, line: e.k.Line, set: true}, true
}

func (b *builder) list(f int, entries []entry, key, path string) (l list, ok bool) {
	e := find(entries, key)
	if e == nil {
		return list{}, true
	}
	if e.v.Kind != yaml.SequenceNode {
		b.errorf(f, e.v.Line, path, "key %q: expected a sequence, found %s", key, kindName(e.v))
		return list{}, false
	}
	l = list{line: e.k.Line, set: true}
	ok = true
	for _, n := range e.v.Content {
		if n.Kind != yaml.ScalarNode {
			b.errorf(f, n.Line, path, "key %q: expected a scalar item, found %s", key, kindName(n))
			ok = false
			continue
		}
		v := n.Value
		if isNull(n) {
			v = ""
		}
		l.items = append(l.items, scalar{v: v, line: n.Line, set: true})
	}
	return l, ok
}

// fields reads several scalar keys into dst, in order, clearing ok on error.
func (b *builder) fields(f int, entries []entry, path string, ok *bool, keys []string, dst []*scalar) {
	for i, key := range keys {
		s, good := b.scalar(f, entries, key, path)
		*dst[i] = s
		*ok = *ok && good
	}
}

func (b *builder) decodeInput(f int, it entry) {
	path := fmt.Sprintf("input %q", it.key)
	in := &rawInput{head: head{name: it.key, file: f, line: it.k.Line}}
	b.inputs = append(b.inputs, in)
	m, ok, _ := b.mapping(f, it.v, path, []string{"topic", "field", "type", "values"}, false)
	if !ok {
		in.bad = true
		return
	}
	good := true
	b.fields(f, m, path, &good, []string{"topic", "field", "type"}, []*scalar{&in.topic, &in.field, &in.typ})
	var lok bool
	in.values, lok = b.list(f, m, "values", path)
	in.bad = !good || !lok
}

func (b *builder) decodeDerived(f int, it entry) {
	path := fmt.Sprintf("derived %q", it.key)
	d := &rawDerived{head: head{name: it.key, file: f, line: it.k.Line}}
	b.derived = append(b.derived, d)
	if it.v.Kind != yaml.ScalarNode {
		b.errorf(f, it.v.Line, path, "expected an expression (a scalar), found %s", kindName(it.v))
		d.bad = true
		return
	}
	d.expr = scalar{v: it.v.Value, line: it.v.Line, set: !isNull(it.v)}
	if isNull(it.v) {
		d.expr.v = ""
	}
}

func (b *builder) decodeLatch(f int, it entry) {
	path := fmt.Sprintf("latch %q", it.key)
	l := &rawLatch{head: head{name: it.key, file: f, line: it.k.Line}}
	b.latches = append(b.latches, l)
	m, ok, _ := b.mapping(f, it.v, path, []string{"values", "initial", "reset_after", "events", "transitions"}, false)
	if !ok {
		l.bad = true
		return
	}
	good := true
	b.fields(f, m, path, &good, []string{"initial", "reset_after"}, []*scalar{&l.initial, &l.resetAfter})
	var lok bool
	l.values, lok = b.list(f, m, "values", path)
	good = good && lok

	if e := find(m, "events"); e != nil {
		events, ok, eclean := b.mapping(f, e.v, path, nil, true)
		good = good && ok && eclean
		for _, ev := range events {
			epath := fmt.Sprintf("latch %q, event %q", it.key, ev.key)
			raw := rawEvent{head: head{name: ev.key, file: f, line: ev.k.Line}}
			em, ok, _ := b.mapping(f, ev.v, epath, []string{"topic", "field", "equals"}, false)
			if !ok {
				good = false
				continue
			}
			eok := true
			b.fields(f, em, epath, &eok, []string{"topic", "field", "equals"}, []*scalar{&raw.topic, &raw.field, &raw.equals})
			good = good && eok
			l.events = append(l.events, raw)
		}
	}
	if e := find(m, "transitions"); e != nil {
		if e.v.Kind != yaml.SequenceNode {
			b.errorf(f, e.v.Line, path, "key \"transitions\": expected a sequence, found %s", kindName(e.v))
			good = false
		} else {
			for i, tn := range e.v.Content {
				tpath := fmt.Sprintf("latch %q, transition %d", it.key, i+1)
				raw := rawTransition{line: tn.Line}
				tm, ok, _ := b.mapping(f, tn, tpath, []string{"on", "from", "when", "to"}, false)
				if !ok {
					good = false
					continue
				}
				tok := true
				b.fields(f, tm, tpath, &tok, []string{"on", "when", "to"}, []*scalar{&raw.on, &raw.when, &raw.to})
				var fok bool
				raw.from, fok = b.list(f, tm, "from", tpath)
				good = good && tok && fok
				l.transitions = append(l.transitions, raw)
			}
		}
	}
	l.bad = !good
}

func (b *builder) decodeOutput(f int, it entry) {
	path := fmt.Sprintf("output %q", it.key)
	o := &rawOutput{head: head{name: it.key, file: f, line: it.k.Line}}
	b.outputs = append(b.outputs, o)
	m, ok, _ := b.mapping(f, it.v, path, []string{"topic", "states", "default", "observed", "min_duration", "policies", "value", "field", "refresh"}, false)
	if !ok {
		o.bad = true
		return
	}
	good := true
	b.fields(f, m, path, &good, []string{"topic", "default", "observed", "value", "field", "refresh"},
		[]*scalar{&o.topic, &o.def, &o.observed, &o.value, &o.field, &o.refresh})
	if e := find(m, "states"); e != nil {
		o.states = b.decodeStates(f, path, e)
	}
	if e := find(m, "min_duration"); e != nil {
		o.minDuration = b.decodeMinDuration(f, path, e)
	}
	if e := find(m, "policies"); e != nil {
		o.policiesKey = scalar{line: e.k.Line, set: true}
		if e.v.Kind != yaml.SequenceNode {
			b.errorf(f, e.v.Line, path, "key \"policies\": expected a sequence, found %s", kindName(e.v))
			good = false
		} else {
			for i, pn := range e.v.Content {
				o.policies = append(o.policies, b.decodePolicy(f, it.key, i+1, pn, &good))
			}
		}
	}
	o.bad = !good
}

// decodeStates reads the states of an output and encodes the payload of each
// one. A problem marks the states bad, not the output, so that the rest of the
// output is still checked.
func (b *builder) decodeStates(f int, path string, e *entry) rawStates {
	s := rawStates{line: e.k.Line, set: true}
	states, ok, clean := b.mapping(f, e.v, path+`, key "states"`, nil, false)
	if !ok {
		s.bad = true
		return s
	}
	s.mapping, s.bad = true, !clean
	for _, st := range states {
		spath := fmt.Sprintf(`%s, key "states", state %q`, path, st.key)
		raw := rawState{name: scalar{v: st.key, line: st.k.Line, set: true}, values: map[string]any{}}
		keys, ok, clean := b.mapping(f, st.v, spath, nil, false)
		raw.bad = !ok || !clean
		if !raw.bad && len(keys) == 0 {
			b.errorf(f, st.k.Line, spath, "a state needs at least one key")
			raw.bad = true
		}
		payload := map[string]any{}
		for _, k := range keys {
			sent, value, ok := payloadValue(k.v)
			if !ok {
				b.errorf(f, k.v.Line, spath, "key %q: a value must be a string, a boolean or a finite number", k.key)
				raw.bad = true
				continue
			}
			payload[k.key], raw.values[k.key] = sent, value
		}
		// Marshal writes the keys of a map in alphabetical order.
		data, err := json.Marshal(payload)
		if err != nil {
			b.errorf(f, st.k.Line, spath, "cannot encode the payload: %v", err)
			raw.bad = true
		}
		s.bad = s.bad || raw.bad
		raw.payload = data
		s.items = append(s.items, raw)
	}
	return s
}

// decodeMinDuration reads the min_duration key of an output. Like the states, a
// problem marks the key bad, not the output.
func (b *builder) decodeMinDuration(f int, path string, e *entry) rawMinDuration {
	m := rawMinDuration{line: e.k.Line, set: true}
	path += `, key "min_duration"`
	entries, ok, clean := b.mapping(f, e.v, path, nil, false)
	m.bad = !ok || !clean
	for _, en := range entries {
		value, ok := b.scalar(f, entries, en.key, path)
		if !ok {
			m.bad = true
			continue
		}
		m.items = append(m.items, rawStateDuration{state: en.key, value: value})
	}
	return m
}

// payloadValue reads one value of a payload from its YAML tag. sent is what is
// encoded, which keeps every digit of an integer; value is what observed
// compares with an input: a string, a bool or a float64.
func payloadValue(n *yaml.Node) (sent, value any, ok bool) {
	if n.Kind != yaml.ScalarNode {
		return nil, nil, false
	}
	switch n.ShortTag() {
	case "!!str":
		return n.Value, n.Value, true
	case "!!bool":
		var v bool
		if n.Decode(&v) != nil {
			return nil, nil, false
		}
		return v, v, true
	case "!!int":
		var v any
		if n.Decode(&v) != nil {
			return nil, nil, false
		}
		switch i := v.(type) {
		case int:
			return i, float64(i), true
		case int64:
			return i, float64(i), true
		case uint64:
			return i, float64(i), true
		}
	case "!!float":
		var v float64
		if n.Decode(&v) != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, nil, false
		}
		return v, v, true
	}
	return nil, nil, false
}

func (b *builder) decodePolicy(f int, output string, index int, n *yaml.Node, good *bool) rawPolicy {
	p := rawPolicy{line: n.Line}
	label := fmt.Sprintf("policy %d", index)
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "name" && n.Content[i+1].Kind == yaml.ScalarNode && n.Content[i+1].Value != "" {
				label = fmt.Sprintf("policy %q", n.Content[i+1].Value)
			}
		}
	}
	path := fmt.Sprintf("output %q, %s", output, label)
	m, ok, _ := b.mapping(f, n, path, []string{"name", "when", "state"}, false)
	if !ok {
		p.bad = true
		*good = false
		return p
	}
	pok := true
	b.fields(f, m, path, &pok, []string{"name", "when", "state"}, []*scalar{&p.name, &p.when, &p.state})
	p.bad = !pok
	*good = *good && pok
	return p
}
