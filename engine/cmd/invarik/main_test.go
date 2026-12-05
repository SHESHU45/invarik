package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateExitCodes(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.yaml")
	bad := filepath.Join(dir, "bad.yaml")
	os.WriteFile(good, []byte(`name: ok
target: { base_url: "http://localhost:1", db: "${DB}" }
burst: { actors: [2], step: { request: { method: POST, path: /x } } }
invariants: [{ id: a, must_be_empty: select 1 where false, witness: select 1 }]
`), 0o644)
	os.WriteFile(bad, []byte(`name: bad
target: { base_url: "http://localhost:1", db: "${DB}" }
burst: { actors: [1], step: { request: { method: POST, path: /x } } }
invariants: [{ id: a, must_be_empty: delete from t }]
`), 0o644)

	var out, errOut bytes.Buffer
	if code := run([]string{"validate", good}, &out, &errOut); code != exitOK {
		t.Fatalf("good: exit %d\n%s%s", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := run([]string{"validate", bad}, &out, &errOut); code != exitError {
		t.Fatalf("bad: exit %d, want %d", code, exitError)
	}
	for _, want := range []string{"bad.yaml:3:", "actor count must be between 2", "bad.yaml:4:", "read-only", "2 error(s)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
	if code := run([]string{"validate", dir}, &out, &errOut); code != exitError {
		t.Fatalf("dir: exit %d, want %d", code, exitError)
	}
	if code := run([]string{"frobnicate"}, &out, &errOut); code != exitUsage {
		t.Fatalf("unknown command: exit %d, want %d", code, exitUsage)
	}
}
