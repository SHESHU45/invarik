package sqlrun

import (
	"reflect"
	"testing"
)

func TestBind(t *testing.T) {
	vars := map[string]any{"code": "c1", "n": int64(2), "before": map[string]any{"stocked": int64(10)}}
	q := `select x::int, ':code', "a:code", c from t -- :code
	      where code = :code and n > :n and s = :before.stocked /* :n */ and again = :code and arr = any(:code)`
	got, args, err := Bind(q, vars)
	if err != nil {
		t.Fatal(err)
	}
	want := `select x::int, ':code', "a:code", c from t -- :code
	      where code = $1 and n > $2 and s = $3 /* :n */ and again = $1 and arr = any($1)`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if !reflect.DeepEqual(args, []any{"c1", int64(2), int64(10)}) {
		t.Fatalf("args %v", args)
	}
}

func TestBindEscapedQuotesAndMissing(t *testing.T) {
	got, args, err := Bind(`select 'it''s :x' as s where a = :a`, map[string]any{"a": 1})
	if err != nil || got != `select 'it''s :x' as s where a = $1` || len(args) != 1 {
		t.Fatalf("got %q %v %v", got, args, err)
	}
	if _, _, err := Bind(`select :missing`, map[string]any{}); err == nil {
		t.Fatal("expected error for missing parameter")
	}
	if _, _, err := Bind(`select :before.nope`, map[string]any{"before": map[string]any{}}); err == nil {
		t.Fatal("expected error for missing snapshot")
	}
}
