package tmpl

import (
	"regexp"
	"testing"
)

func TestRender(t *testing.T) {
	u := NewUniq()
	r := NewRenderer(u)
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		v, err := r.String("c-{{ uniq }}", nil)
		if err != nil {
			t.Fatal(err)
		}
		if seen[v] || !regexp.MustCompile(`^c-[a-z0-9]+$`).MatchString(v) {
			t.Fatalf("uniq value %q repeated or not lowercase alphanumeric", v)
		}
		seen[v] = true
	}
	got, err := r.Value(map[string]any{"a": "{{ .x }}-{{ .actor }}", "n": 1, "l": []any{"{{ .x }}"}},
		map[string]any{"x": "X", "actor": 3})
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	if m["a"] != "X-3" || m["n"] != 1 || m["l"].([]any)[0] != "X" {
		t.Fatalf("got %v", got)
	}
	if _, err := r.String("{{ .missing }}", map[string]any{}); err == nil {
		t.Fatal("missing variable must be an error, not an empty string")
	}
}
