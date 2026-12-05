package jsonpath

import (
	"encoding/json"
	"strings"
	"testing"
)

func decode(t *testing.T, s string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestEval(t *testing.T) {
	doc := decode(t, `{"data":{"c":{"errors":[],"id":"X","items":[{"id":1},{"id":2}],"n":null}},"type":"order"}`)
	cases := []struct {
		path  string
		want  []string
		found bool
	}{
		{"$.type", []string{"order"}, true},
		{"$.data.c.id", []string{"X"}, true},
		{"$.data.c.items[1].id", []string{"2"}, true},
		{"$.data.c.items[*].id", []string{"1", "2"}, true},
		{"$.data.c.items[5].id", nil, false},
		{"$.data.missing", nil, false},
		{"$.data.c.n", []string{"null"}, true},
	}
	for _, c := range cases {
		vals, found, err := Eval(doc, c.path)
		if err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		var got []string
		for _, v := range vals {
			got = append(got, String(v))
		}
		if found != c.found || strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %v found=%v, want %v found=%v", c.path, got, found, c.want, c.found)
		}
	}
	if v, _, _ := Eval(doc, "$.data.c.errors"); !Empty(v[0]) {
		t.Error("empty list should be Empty")
	}
	if _, _, err := Eval(doc, "$..id"); err == nil {
		t.Error("recursive descent should be rejected")
	}
	if Scalar(json.Number("7")) != int64(7) || Scalar(json.Number("1.5")) != 1.5 {
		t.Error("Scalar should normalise numbers")
	}
}
