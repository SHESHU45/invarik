// Package sqlrun binds scenario SQL (:name parameters) to Postgres placeholders and runs it.
package sqlrun

import (
	"fmt"
	"strconv"
	"strings"
)

// Bind rewrites :name and :before.name parameters to $1..$n (reusing numbers for repeated names) and returns the
// argument list. String literals, quoted identifiers, comments and :: casts are left untouched.
func Bind(q string, vars map[string]any) (string, []any, error) {
	var out strings.Builder
	var args []any
	index := map[string]int{}
	isIdent := func(c byte, first bool) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (!first && c >= '0' && c <= '9')
	}
	for i := 0; i < len(q); {
		c := q[i]
		switch {
		case c == '\'' || c == '"': // literal or quoted identifier ('' / "" escapes)
			j := i + 1
			for j < len(q) {
				if q[j] == c {
					if j+1 < len(q) && q[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			end := min(j+1, len(q))
			out.WriteString(q[i:end])
			i = end
		case c == '-' && i+1 < len(q) && q[i+1] == '-':
			j := strings.IndexByte(q[i:], '\n')
			if j < 0 {
				j = len(q) - i
			}
			out.WriteString(q[i : i+j])
			i += j
		case c == '/' && i+1 < len(q) && q[i+1] == '*':
			j := strings.Index(q[i+2:], "*/")
			end := len(q)
			if j >= 0 {
				end = i + 2 + j + 2
			}
			out.WriteString(q[i:end])
			i = end
		case c == ':' && i+1 < len(q) && q[i+1] == ':': // cast
			out.WriteString("::")
			i += 2
		case c == ':' && i+1 < len(q) && isIdent(q[i+1], true) && (i == 0 || !isIdent(q[i-1], false)):
			j := i + 1
			for j < len(q) && isIdent(q[j], false) {
				j++
			}
			if j+1 < len(q) && q[j] == '.' && isIdent(q[j+1], true) { // :before.name
				j++
				for j < len(q) && isIdent(q[j], false) {
					j++
				}
			}
			name := q[i+1 : j]
			n, ok := index[name]
			if !ok {
				v, defined := lookup(vars, name)
				if !defined {
					return "", nil, fmt.Errorf("SQL parameter :%s has no value", name)
				}
				args = append(args, v)
				n = len(args)
				index[name] = n
			}
			out.WriteString("$" + strconv.Itoa(n))
			i = j
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String(), args, nil
}

// lookup resolves "name" or "before.name" (vars["before"] is a map[string]any).
func lookup(vars map[string]any, name string) (any, bool) {
	if head, tail, ok := strings.Cut(name, "."); ok {
		m, isMap := vars[head].(map[string]any)
		if !isMap {
			return nil, false
		}
		v, found := m[tail]
		return v, found
	}
	v, ok := vars[name]
	return v, ok
}
