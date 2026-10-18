package rules

import (
	"fmt"
	"sort"
	"strings"
)

// Error is one problem found in the configuration.
type Error struct {
	// File is the file the problem is in; for an unreadable path, the path.
	File string
	// Line is the 1-based line, or 0 when the problem has no line.
	Line int
	// Path names the item, such as `output "boiler", policy "p"`; it is
	// empty when the problem concerns no item.
	Path    string
	Message string

	// fileIndex orders errors by file.
	fileIndex int
}

// Error formats the problem as `file:line: item path: message`.
func (e Error) Error() string {
	var b strings.Builder
	b.WriteString(e.File)
	if e.Line > 0 {
		fmt.Fprintf(&b, ":%d", e.Line)
	}
	b.WriteString(": ")
	if e.Path != "" {
		b.WriteString(e.Path)
		b.WriteString(": ")
	}
	b.WriteString(e.Message)
	return b.String()
}

// Errors is every problem found by Load, sorted by file order then line.
type Errors []Error

// Error joins the problems, one per line.
func (e Errors) Error() string {
	lines := make([]string, len(e))
	for i, err := range e {
		lines[i] = err.Error()
	}
	return strings.Join(lines, "\n")
}

func (e Errors) sorted() Errors {
	sort.SliceStable(e, func(i, j int) bool {
		if e[i].fileIndex != e[j].fileIndex {
			return e[i].fileIndex < e[j].fileIndex
		}
		return e[i].Line < e[j].Line
	})
	return e
}
