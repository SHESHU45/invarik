package spec

import (
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Severity of a validation issue.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Issue is one problem found in a scenario or step-group file, with its source position.
type Issue struct {
	File     string
	Line     int
	Col      int
	Severity Severity
	Path     string // e.g. burst.roles[1].count
	Msg      string
}

func (i Issue) String() string {
	pos := i.File
	if i.Line > 0 {
		pos = fmt.Sprintf("%s:%d:%d", i.File, i.Line, i.Col)
	}
	if i.Path != "" {
		return fmt.Sprintf("%s: %s: %s (at %s)", pos, i.Severity, i.Msg, i.Path)
	}
	return fmt.Sprintf("%s: %s: %s", pos, i.Severity, i.Msg)
}

// Issues is a list of issues with helpers.
type Issues []Issue

func (is Issues) HasErrors() bool {
	for _, i := range is {
		if i.Severity == Error {
			return true
		}
	}
	return false
}

func (is Issues) Sort() {
	sort.SliceStable(is, func(a, b int) bool {
		if is[a].File != is[b].File {
			return is[a].File < is[b].File
		}
		if is[a].Line != is[b].Line {
			return is[a].Line < is[b].Line
		}
		return is[a].Col < is[b].Col
	})
}

// path is a location inside a YAML document: mapping keys (string) and sequence indices (int).
type path []any

func (p path) add(elems ...any) path {
	out := make(path, 0, len(p)+len(elems))
	return append(append(out, p...), elems...)
}

func (p path) String() string {
	var b strings.Builder
	for _, e := range p {
		switch v := e.(type) {
		case int:
			fmt.Fprintf(&b, "[%d]", v)
		default:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			fmt.Fprint(&b, v)
		}
	}
	return b.String()
}

// locate returns the position of the node at p, or of the deepest existing ancestor if p doesn't fully exist.
func locate(root *yaml.Node, p path) (int, int) {
	n := root
	if n != nil && n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	if n == nil {
		return 0, 0
	}
	line, col := n.Line, n.Column
	for _, e := range p {
		var next, key *yaml.Node
		switch v := e.(type) {
		case string:
			if n.Kind == yaml.MappingNode {
				for i := 0; i+1 < len(n.Content); i += 2 {
					if n.Content[i].Value == v {
						key, next = n.Content[i], n.Content[i+1]
						break
					}
				}
			}
		case int:
			if n.Kind == yaml.SequenceNode && v < len(n.Content) {
				next = n.Content[v]
			}
		}
		if next == nil {
			return line, col
		}
		n = next
		// Point at the key for block mappings/lists ("burst:"), at the value for scalars ("timeout: 10").
		if key != nil && n.Kind != yaml.ScalarNode && n.Style&yaml.FlowStyle == 0 {
			line, col = key.Line, key.Column
		} else {
			line, col = n.Line, n.Column
		}
	}
	return line, col
}
