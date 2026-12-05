package runner

// M1 acceptance (docs/engine_plan.md §7), against the live testapp stack:
//
//	make testapp-up && TESTAPP_IT=1 go test ./internal/runner -run Acceptance -v
//
// buggy instance ⇒ VIOLATED for all three bugs; fixed ⇒ NO_VIOLATION_FOUND; wrong API key ⇒ UNVERIFIED;
// async bug judged without settle ⇒ UNVERIFIED (witness guard); broken invariant SQL ⇒ the run fails loudly.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"invarik/engine/internal/spec"
	"invarik/engine/internal/verdict"
)

func env(instance, key string) func(string) (string, bool) {
	port := map[string]string{"buggy": "18081", "fixed": "18082"}[instance]
	vals := map[string]string{
		"TESTAPP_URL":     "http://localhost:" + port,
		"TESTAPP_DB":      "postgres://testapp:testapp@localhost:55440/testapp_" + instance,
		"TESTAPP_API_KEY": key,
	}
	return func(k string) (string, bool) { v, ok := vals[k]; return v, ok }
}

func load(t *testing.T, name string) *spec.Scenario {
	t.Helper()
	sc, issues := spec.Load("../../testapp/scenarios/"+name+".yaml", spec.LoadOptions{})
	if issues.HasErrors() {
		t.Fatalf("%s invalid: %v", name, issues)
	}
	return sc
}

func run(t *testing.T, sc *spec.Scenario, lookup func(string) (string, bool), trials int) (verdict.Kind, error) {
	t.Helper()
	r, err := Run(context.Background(), sc, Options{Trials: trials, Actors: []int{2}, LookupEnv: lookup})
	if err != nil {
		return "", err
	}
	for _, g := range r.Groups {
		for _, iv := range g.Invariants {
			t.Logf("%s n=%d %-30s %-22s seq %d/%d (prod %d) conc %d/%d (prod %d)", sc.Name, g.N, iv.ID, iv.Verdict,
				iv.Sequential.Violated, iv.Sequential.Trials, iv.Sequential.Productive,
				iv.Concurrent.Violated, iv.Concurrent.Trials, iv.Concurrent.Productive)
		}
	}
	return r.Verdict, nil
}

func TestAcceptance(t *testing.T) {
	if os.Getenv("TESTAPP_IT") == "" {
		t.Skip("set TESTAPP_IT=1 with the testapp stack running (make testapp-up)")
	}
	const key = "testapp-local-key"
	scenarios := []string{"coupon_limit", "account_dup", "topup_double_credit"}

	for _, inst := range []string{"buggy", "fixed"} {
		want := map[string]verdict.Kind{"buggy": verdict.Violated, "fixed": verdict.NoViolationFound}[inst]
		for _, name := range scenarios {
			t.Run(inst+"/"+name, func(t *testing.T) {
				got, err := run(t, load(t, name), env(inst, key), 10)
				if err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Fatalf("verdict %s, want %s", got, want)
				}
			})
		}
	}

	t.Run("wrong api key is UNVERIFIED, never a pass", func(t *testing.T) {
		got, err := run(t, load(t, "account_dup"), env("buggy", "wrong-key"), 5)
		if err != nil {
			t.Fatal(err)
		}
		if got != verdict.Unverified {
			t.Fatalf("verdict %s, want UNVERIFIED", got)
		}
	})

	t.Run("async bug without settle is UNVERIFIED (witness sees no credit yet)", func(t *testing.T) {
		sc := load(t, "topup_double_credit")
		sc.Settle = nil
		got, err := run(t, sc, env("buggy", key), 5)
		if err != nil {
			t.Fatal(err)
		}
		if got != verdict.Unverified {
			t.Fatalf("verdict %s, want UNVERIFIED", got)
		}
	})

	t.Run("broken invariant SQL fails the run loudly", func(t *testing.T) {
		sc := load(t, "coupon_limit")
		sc.Invariants[0].MustBeEmpty = "select * from no_such_table where code = :code"
		_, err := run(t, sc, env("buggy", key), 2)
		if err == nil || !strings.Contains(err.Error(), "no_such_table") {
			t.Fatalf("want a run error naming the bad table, got %v", err)
		}
	})

	t.Run("unsupported features are refused, not silently skipped", func(t *testing.T) {
		sc := load(t, "coupon_limit")
		sc.SetupPerActor = []spec.Step{{Set: map[string]string{"x": "y"}}}
		if _, err := run(t, sc, env("buggy", key), 1); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("want ErrUnsupported, got %v", err)
		}
	})

	t.Run("public target is refused at run time", func(t *testing.T) {
		lookup := func(k string) (string, bool) {
			if k == "TESTAPP_URL" {
				return "https://api.example.com", true
			}
			return env("buggy", key)(k)
		}
		if _, err := run(t, load(t, "coupon_limit"), lookup, 1); err == nil || !strings.Contains(err.Error(), "not local or private") {
			t.Fatalf("want safety-rail error, got %v", err)
		}
	})
}
