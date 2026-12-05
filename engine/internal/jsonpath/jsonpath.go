// Package jsonpath evaluates the small JSONPath subset scenarios use: $, .field, [n], [*].
package jsonpath

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
)

var tokenRe = regexp.MustCompile(`\.([A-Za-z_][\w-]*)|\[(\d+|\*)\]`)

// Eval returns every value matched by path in doc (decoded with json.Decoder.UseNumber or plain).
// found is false when the path doesn't exist; [*] yields one value per element.
func Eval(doc any, path string) (values []any, found bool, err error) {
	if len(path) == 0 || path[0] != '$' {
		return nil, false, fmt.Errorf("JSONPath must start with $: %q", path)
	}
	rest := path[1:]
	toks := tokenRe.FindAllStringSubmatchIndex(rest, -1)
	pos := 0
	for _, t := range toks {
		if t[0] != pos {
			return nil, false, fmt.Errorf("unsupported JSONPath %q", path)
		}
		pos = t[1]
	}
	if pos != len(rest) {
		return nil, false, fmt.Errorf("unsupported JSONPath %q", path)
	}
	cur := []any{doc}
	for _, t := range toks {
		var next []any
		for _, v := range cur {
			switch {
			case t[2] >= 0: // .field
				m, ok := v.(map[string]any)
				if !ok {
					continue
				}
				if e, ok := m[rest[t[2]:t[3]]]; ok {
					next = append(next, e)
				}
			default: // [n] or [*]
				arr, ok := v.([]any)
				if !ok {
					continue
				}
				idx := rest[t[4]:t[5]]
				if idx == "*" {
					next = append(next, arr...)
					continue
				}
				i, _ := strconv.Atoi(idx)
				if i < len(arr) {
					next = append(next, arr[i])
				}
			}
		}
		cur = next
		if len(cur) == 0 {
			return nil, false, nil
		}
	}
	return cur, true, nil
}

// Empty reports whether a matched value is "empty": null, "", [], {}.
func Empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// Scalar normalises a JSON value for use as a variable: json.Number becomes int64 or float64.
func Scalar(v any) any {
	if n, ok := v.(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return f
		}
		return n.String()
	}
	return v
}

// String formats a scalar the way it would appear in JSON (for equality checks).
func String(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}
