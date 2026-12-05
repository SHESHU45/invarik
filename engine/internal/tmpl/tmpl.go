// Package tmpl renders scenario templates ({{ .var }}, {{ uniq }}) against run-time variables.
package tmpl

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync/atomic"
	"text/template"
	"time"
)

// Uniq produces short, lowercase-alphanumeric values that are unique within and across runs
// (safe for codes, emails, external ids in most apps).
type Uniq struct {
	prefix string
	n      atomic.Uint64
}

// NewUniq creates a generator with a random run prefix.
func NewUniq() *Uniq {
	r, _ := rand.Int(rand.Reader, big.NewInt(36*36*36))
	ts := strconv.FormatInt(time.Now().Unix()%(36*36*36*36), 36)
	return &Uniq{prefix: ts + strconv.FormatInt(r.Int64(), 36)}
}

// Prefix identifies the run.
func (u *Uniq) Prefix() string { return u.prefix }

// Next returns a new unique value.
func (u *Uniq) Next() string { return u.prefix + strconv.FormatUint(u.n.Add(1), 36) }

// Renderer renders templates with a fixed function set.
type Renderer struct {
	uniq  *Uniq
	cache map[string]*template.Template
}

func NewRenderer(u *Uniq) *Renderer {
	return &Renderer{uniq: u, cache: map[string]*template.Template{}}
}

// String renders s with vars. Strings without "{{" are returned unchanged.
func (r *Renderer) String(s string, vars map[string]any) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	t, ok := r.cache[s]
	if !ok {
		var err error
		t, err = template.New("").Option("missingkey=error").Funcs(template.FuncMap{"uniq": r.uniq.Next}).Parse(s)
		if err != nil {
			return "", err
		}
		r.cache[s] = t
	}
	var b strings.Builder
	if err := t.Execute(&b, vars); err != nil {
		return "", fmt.Errorf("render %q: %w", s, err)
	}
	return b.String(), nil
}

// Value renders every string inside a decoded YAML/JSON value (maps, lists, scalars).
func (r *Renderer) Value(v any, vars map[string]any) (any, error) {
	switch x := v.(type) {
	case string:
		return r.String(x, vars)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			rv, err := r.Value(e, vars)
			if err != nil {
				return nil, err
			}
			out[k] = rv
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			rv, err := r.Value(e, vars)
			if err != nil {
				return nil, err
			}
			out[i] = rv
		}
		return out, nil
	default:
		return v, nil
	}
}
