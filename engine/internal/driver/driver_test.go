package driver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"invarik/engine/internal/spec"
	"invarik/engine/internal/tmpl"
)

func TestPrepareAndSend(t *testing.T) {
	var gotAuth, gotBody, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id": 42, "items": [{"sku": "a"}, {"sku": "b"}], "data": {"m": {"errors": []}}}`))
	}))
	defer srv.Close()
	auth := map[string]spec.AuthHeader{"api": {Header: "Authorization", Value: "Bearer s3cr3t-token"}}
	c := New(srv.URL+"/", auth, tmpl.NewRenderer(tmpl.NewUniq()), 5*time.Second, 8)

	p, err := c.Prepare(&spec.Request{Auth: "api", Method: "post", Path: "/carts/{{ .cart }}/items",
		JSON: map[string]any{"qty": 1, "who": "u{{ .actor }}", "tags": []any{"{{ .cart }}"}}},
		&spec.Success{JSONPathEmpty: spec.StringList{"$.data.m.errors"}}, map[string]any{"cart": "c9", "actor": 3})
	if err != nil {
		t.Fatal(err)
	}
	r := c.Send(context.Background(), p)
	if !r.OK || r.Status != 200 {
		t.Fatalf("not ok: %d %s", r.Status, r.Reason)
	}
	if gotPath != "/carts/c9/items" || gotAuth != "Bearer s3cr3t-token" {
		t.Fatalf("path %q auth %q", gotPath, gotAuth)
	}
	var body map[string]any
	json.Unmarshal([]byte(gotBody), &body)
	if body["who"] != "u3" || body["qty"] != float64(1) || body["tags"].([]any)[0] != "c9" {
		t.Fatalf("body %s", gotBody)
	}
	caps, err := Capture(r.JSON, map[string]string{"id": "$.id", "skus": "$.items[*].sku"})
	if err != nil || caps["id"] != int64(42) || len(caps["skus"].([]any)) != 2 {
		t.Fatalf("capture %v %v", caps, err)
	}
	if _, err := Capture(r.JSON, map[string]string{"x": "$.nope"}); err == nil {
		t.Fatal("missing capture should error")
	}
	if s := c.Redact("Authorization: Bearer s3cr3t-token; token=s3cr3t-token"); strings.Contains(s, "s3cr3t") {
		t.Fatalf("not redacted: %s", s)
	}
}

func TestEvaluate(t *testing.T) {
	doc := func(s string) any {
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		var v any
		d.Decode(&v)
		return v
	}
	gql := &Prepared{GraphQL: true}
	cases := []struct {
		name   string
		p      *Prepared
		status int
		body   string
		ok     bool
		reason string
	}{
		{"default 2xx ok", &Prepared{}, 201, `{}`, true, ""},
		{"default rejects 409", &Prepared{}, 409, `{}`, false, "status 409 (want 2xx)"},
		{"explicit status", &Prepared{Success: &spec.Success{Status: spec.StatusSet{"409"}}}, 409, `{}`, true, ""},
		{"graphql top-level errors", gql, 200, `{"errors":[{"message":"x"}]}`, false, "GraphQL $.errors present"},
		{"graphql payload errors need predicate", gql, 200, `{"data":{"m":{"errors":[{"code":"X"}]}}}`, true, ""},
		{"payload errors with predicate", &Prepared{GraphQL: true, Success: &spec.Success{JSONPathEmpty: spec.StringList{"$.data.m.errors"}}},
			200, `{"data":{"m":{"errors":[{"code":"X"}]}}}`, false, "$.data.m.errors not empty"},
		{"equals", &Prepared{Success: &spec.Success{JSONPathEquals: map[string]string{"$.type": "order"}}}, 200, `{"type":"cart"}`,
			false, `$.type = "cart" (want "order")`},
		{"absent", &Prepared{Success: &spec.Success{JSONPathAbsent: spec.StringList{"$.error"}}}, 200, `{"error":"x"}`,
			false, "$.error present"},
	}
	for _, c := range cases {
		ok, reason := Evaluate(c.p, c.status, doc(c.body))
		if ok != c.ok || !strings.HasPrefix(reason, c.reason) {
			t.Errorf("%s: got ok=%v %q, want ok=%v %q", c.name, ok, reason, c.ok, c.reason)
		}
	}
}
