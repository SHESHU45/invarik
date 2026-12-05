package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFiles writes name->content into a temp dir and returns the dir.
func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.TrimLeft(content, "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const validScenario = `
name: testapp.coupon_limit
target:
  base_url: http://localhost:18081
  db: ${TESTAPP_DB}
setup:
  - request: { method: POST, path: /coupons, json: { code: "c-{{ uniq }}", limit: 1 } }
    capture: { code: $.code }
burst:
  actors: [2, 5]
  step:
    request: { method: POST, path: "/coupons/{{ .code }}/redeem", json: { user: "u{{ .actor }}" } }
invariants:
  - id: redemptions-within-limit
    must_be_empty: |
      select c.code from coupons c join redemptions r on r.code = c.code
      where c.code = :code group by c.code, c.usage_limit having count(*) > c.usage_limit
    witness: select 1 from redemptions where code = :code
`

func TestValidScenarioHasNoIssues(t *testing.T) {
	dir := writeFiles(t, map[string]string{"s.yaml": validScenario})
	sc, issues := Load(filepath.Join(dir, "s.yaml"), LoadOptions{})
	if len(issues) != 0 {
		t.Fatalf("expected no issues, got:\n%v", issues)
	}
	if sc.Trials != 20 || sc.Invariants[0].Provenance != "TEAM_LOCKED" {
		t.Fatalf("defaults not applied: trials=%d provenance=%q", sc.Trials, sc.Invariants[0].Provenance)
	}
}

func TestInvalidScenarios(t *testing.T) {
	cases := []struct {
		name     string
		replace  [2]string // old, new applied to validScenario
		extra    map[string]string
		wantLine int
		wantMsg  string
		severity Severity
	}{
		{name: "yaml syntax", replace: [2]string{"burst:\n", "burst:\n  : :\n"}, wantLine: 0, wantMsg: "invalid YAML"},
		{name: "unknown field with suggestion",
			replace: [2]string{"    must_be_empty: |", "    must_be_emty: |"}, wantLine: 14,
			wantMsg: `unknown field "must_be_emty" in invariant (did you mean "must_be_empty"?)`},
		{name: "bad duration", replace: [2]string{"invariants:", "settle: { strategy: fixed, timeout: 10 }\ninvariants:"},
			wantLine: 12, wantMsg: `invalid duration "10"`},
		{name: "missing name", replace: [2]string{"name: testapp.coupon_limit\n", ""}, wantLine: 1, wantMsg: "name is required"},
		{name: "bad name", replace: [2]string{"name: testapp.coupon_limit", "name: Coupon Limit"}, wantLine: 1,
			wantMsg: "must be lowercase"},
		{name: "public host blocked", replace: [2]string{"http://localhost:18081", "https://api.example.com"}, wantLine: 3,
			wantMsg: "not local or private"},
		{name: "allowed host ok but literal dsn password warns",
			replace:  [2]string{"db: ${TESTAPP_DB}", "db: postgres://u:secret@localhost/x"},
			wantLine: 4, wantMsg: "literal password", severity: Warning},
		{name: "undefined template var with suggestion",
			replace: [2]string{"/coupons/{{ .code }}/redeem", "/coupons/{{ .cdoe }}/redeem"}, wantLine: 11,
			wantMsg: `undefined variable .cdoe in template (did you mean "code"?)`},
		{name: "actor not available in shared setup",
			replace: [2]string{`code: "c-{{ uniq }}"`, `code: "c-{{ .actor }}"`}, wantLine: 6,
			wantMsg: "undefined variable .actor"},
		{name: "undefined sql param", replace: [2]string{"where code = :code", "where code = :coupon"}, wantLine: 17,
			wantMsg: "undefined SQL parameter :coupon"},
		{name: "invariant must be read-only",
			replace:  [2]string{"witness: select 1 from redemptions where code = :code", "witness: delete from redemptions"},
			wantLine: 17, wantMsg: "must be a read-only query"},
		{name: "invariant cannot hide a write in a CTE",
			replace: [2]string{"witness: select 1 from redemptions where code = :code",
				"witness: with d as (delete from redemptions returning 1) select * from d"},
			wantLine: 17, wantMsg: "must be read-only (found DELETE)"},
		{name: "no witness warns", replace: [2]string{"    witness: select 1 from redemptions where code = :code\n", ""},
			wantLine: 13, wantMsg: "no witness query", severity: Warning},
		{name: "one actor cannot race", replace: [2]string{"actors: [2, 5]", "actors: [1, 5]"}, wantLine: 9,
			wantMsg: "actor count must be between 2"},
		{name: "step and roles both set",
			replace:  [2]string{"burst:\n", "burst:\n  roles: [{ name: a, request: { method: GET, path: /x } }]\n"},
			wantLine: 8, wantMsg: "both `step` and `roles`"},
		{name: "sweep only with roles", replace: [2]string{"actors: [2, 5]", "actors: [2, 5]\n  sweep: [5ms]"},
			wantLine: 10, wantMsg: "sweep only applies to roles"},
		{name: "two actions in one step",
			replace:  [2]string{"    capture: { code: $.code }", "    sql: select 1\n    capture: { code: $.code }"},
			wantLine: 6, wantMsg: "more than one action (request, sql)"},
		{name: "bad jsonpath", replace: [2]string{"capture: { code: $.code }", "capture: { code: code }"}, wantLine: 7,
			wantMsg: "unsupported JSONPath"},
		{name: "bad method", replace: [2]string{"{ method: POST, path: \"/coupons/{{", "{ method: FETCH, path: \"/coupons/{{"},
			wantLine: 11, wantMsg: "method must be one of"},
		{name: "bad status", replace: [2]string{`json: { user: "u{{ .actor }}" } }`, `json: { user: "u{{ .actor }}" } }` + "\n    success: { status: 2x }"},
			wantLine: 12, wantMsg: `invalid status "2x"`},
		{name: "unknown auth", replace: [2]string{"request: { method: POST, path: /coupons,", "request: { auth: admin, method: POST, path: /coupons,"},
			wantLine: 6, wantMsg: `unknown auth "admin"`},
		{name: "literal auth secret warns", replace: [2]string{"setup:", "auth:\n  admin: { header: Authorization, value: Bearer abc }\nsetup:"},
			wantLine: 6, wantMsg: "auth value is a literal", severity: Warning},
		{name: "unknown group with suggestion",
			replace:  [2]string{"setup:\n", "include: [g.yaml]\nsetup:\n  - use: shop.make_coupn\n"},
			extra:    map[string]string{"g.yaml": "groups:\n  shop.make_coupon:\n    outputs: [code]\n    steps:\n      - request: { method: POST, path: /coupons }\n        capture: { code: $.code }\n"},
			wantLine: 7, wantMsg: `unknown step group "shop.make_coupn" (did you mean "shop.make_coupon"?)`},
		{name: "missing include", replace: [2]string{"setup:\n", "include: [nope.yaml]\nsetup:\n"}, wantLine: 5,
			wantMsg: `include "nope.yaml": file not found`},
		{name: "group output never captured",
			replace:  [2]string{"setup:\n", "include: [g.yaml]\nsetup:\n  - use: shop.x\n"},
			extra:    map[string]string{"g.yaml": "groups:\n  shop.x:\n    outputs: [code, other]\n    steps:\n      - request: { method: POST, path: /c }\n        capture: { code: $.code }\n"},
			wantLine: 3, wantMsg: `output "other" is never captured`},
		{name: "graphql mutation without payload check warns",
			replace: [2]string{`request: { method: POST, path: "/coupons/{{ .code }}/redeem", json: { user: "u{{ .actor }}" } }`,
				`request: { path: /graphql/, graphql: { query: "mutation { redeem { errors { code } } }" } }`},
			wantLine: 11, wantMsg: "GraphQL mutations usually report failures", severity: Warning},
		{name: "duplicate invariant id",
			replace:  [2]string{"invariants:\n", "invariants:\n  - { id: redemptions-within-limit, must_be_empty: select 1 }\n"},
			wantLine: 14, wantMsg: `duplicate invariant id "redemptions-within-limit"`},
		{name: "queue_drained needs redis",
			replace:  [2]string{"invariants:", "settle: { strategy: queue_drained, timeout: 5s, queue: sidekiq }\ninvariants:"},
			wantLine: 12, wantMsg: "settle.redis is required"},
		{name: "multiple documents", replace: [2]string{"    witness: select 1 from redemptions where code = :code\n",
			"    witness: select 1 from redemptions where code = :code\n---\nname: second\n"},
			wantLine: 18, wantMsg: "multiple YAML documents"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(validScenario, tc.replace[0]) {
				t.Fatalf("test bug: %q not found in base scenario", tc.replace[0])
			}
			files := map[string]string{"s.yaml": strings.Replace(validScenario, tc.replace[0], tc.replace[1], 1)}
			for k, v := range tc.extra {
				files[k] = v
			}
			dir := writeFiles(t, files)
			_, issues := Load(filepath.Join(dir, "s.yaml"), LoadOptions{})
			sev := tc.severity
			if sev == "" {
				sev = Error
			}
			for _, is := range issues {
				if strings.Contains(is.Msg, tc.wantMsg) && is.Severity == sev {
					if tc.wantLine > 0 && is.Line != tc.wantLine {
						t.Fatalf("found message at line %d, want line %d: %s", is.Line, tc.wantLine, is)
					}
					return
				}
			}
			t.Fatalf("want %s containing %q, got:\n%s", sev, tc.wantMsg, joinIssues(issues))
		})
	}
}

func TestCheckEnv(t *testing.T) {
	dir := writeFiles(t, map[string]string{"s.yaml": validScenario})
	_, issues := Load(filepath.Join(dir, "s.yaml"), LoadOptions{CheckEnv: true,
		LookupEnv: func(string) (string, bool) { return "", false }})
	if !strings.Contains(joinIssues(issues), "environment variable TESTAPP_DB is not set") {
		t.Fatalf("missing env not reported:\n%s", joinIssues(issues))
	}
	_, issues = Load(filepath.Join(dir, "s.yaml"), LoadOptions{CheckEnv: true,
		LookupEnv: func(string) (string, bool) { return "postgres://localhost/x", true }})
	if issues.HasErrors() {
		t.Fatalf("unexpected errors with env set:\n%s", joinIssues(issues))
	}
}

func TestPerActorVarsAreArraysInInvariantsAndScalarsInBurst(t *testing.T) {
	s := strings.Replace(validScenario, "burst:\n", "setup_per_actor:\n  - request: { method: POST, path: /accounts, json: { external_id: \"a{{ .actor }}\" } }\n    capture: { account_id: $.id }\nburst:\n", 1)
	s = strings.Replace(s, `json: { user: "u{{ .actor }}" }`, `json: { user: "{{ .account_id }}" }`, 1)
	s = strings.Replace(s, "where code = :code", "where code = :code and user_id = any(:account_id)", 1)
	dir := writeFiles(t, map[string]string{"s.yaml": s})
	if _, issues := Load(filepath.Join(dir, "s.yaml"), LoadOptions{}); len(issues) != 0 {
		t.Fatalf("expected clean, got:\n%s", joinIssues(issues))
	}
}

func TestSQLParams(t *testing.T) {
	q := `select x::int, ':not_a_param' from t -- :nor_this
	      where a = :one and b = any(:two) and c = :before.stocked /* :hidden */ and d = ':x'`
	got := strings.Join(SQLParams(q), ",")
	if got != "one,two,before.stocked" {
		t.Fatalf("got %q", got)
	}
}

func TestStatusSet(t *testing.T) {
	s, err := ParseStatusSet("2xx, 409")
	if err != nil {
		t.Fatal(err)
	}
	for code, want := range map[int]bool{200: true, 204: true, 409: true, 400: false, 500: false} {
		if s.Match(code) != want {
			t.Errorf("Match(%d) = %v, want %v", code, !want, want)
		}
	}
	if !(StatusSet(nil)).Match(201) || (StatusSet(nil)).Match(302) {
		t.Error("empty set should accept exactly 2xx")
	}
}

func TestIsLocalHost(t *testing.T) {
	for host, want := range map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true, "10.1.2.3": true,
		"192.168.1.5": true, "app.test": true, "api.localhost": true, "host.docker.internal": true,
		"example.com": false, "8.8.8.8": false, "staging.example.com": false} {
		if IsLocalHost(host) != want {
			t.Errorf("IsLocalHost(%q) = %v, want %v", host, !want, want)
		}
	}
}

// Every example scenario in the repo must stay valid (they are the format's living documentation).
func TestExampleScenariosAreValid(t *testing.T) {
	var files []string
	for _, root := range []string{"../../racebench", "../../testapp/scenarios"} {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".yaml") && !IsGroupFile(p) {
				files = append(files, p)
			}
			return nil
		})
	}
	if len(files) < 4 {
		t.Fatalf("expected example scenarios, found %d", len(files))
	}
	for _, f := range files {
		if _, issues := Load(f, LoadOptions{}); len(issues) != 0 {
			t.Errorf("%s:\n%s", f, joinIssues(issues))
		}
	}
}

func joinIssues(is Issues) string {
	var b strings.Builder
	for _, i := range is {
		b.WriteString(i.String())
		b.WriteByte('\n')
	}
	return b.String()
}
