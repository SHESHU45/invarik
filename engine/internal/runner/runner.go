// Package runner executes a scenario: for each actor count N, it runs the trials sequentially (the oracle) and then
// concurrently; each trial is setup → burst → settle → judge. Verdicts come from internal/verdict.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"invarik/engine/internal/burst"
	"invarik/engine/internal/driver"
	"invarik/engine/internal/report"
	"invarik/engine/internal/spec"
	"invarik/engine/internal/sqlrun"
	"invarik/engine/internal/tmpl"
	"invarik/engine/internal/verdict"
)

// Options tune a run. Zero values mean "use the scenario's values / defaults".
type Options struct {
	Trials    int           // override scenario trials
	Actors    []int         // override burst.actors
	Timeout   time.Duration // per HTTP request (default 30s)
	LookupEnv func(string) (string, bool)
	Progress  io.Writer // live trial symbols; nil = silent
}

const (
	modeSeq = "sequential"
	modeCon = "concurrent"
)

// ErrUnsupported marks scenario features scheduled for later milestones.
var ErrUnsupported = errors.New("not supported yet")

// Run executes the scenario and returns the evidence. err is non-nil only when the scenario could not run at all
// (bad environment, unreachable database, unsupported feature); per-trial failures are recorded, not returned.
func Run(ctx context.Context, sc *spec.Scenario, opts Options) (*report.Run, error) {
	if opts.LookupEnv == nil {
		opts.LookupEnv = os.LookupEnv
	}
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}
	if err := checkSupported(sc); err != nil {
		return nil, err
	}
	trials := sc.Trials
	if opts.Trials > 0 {
		trials = opts.Trials
	}
	actors := sc.Burst.Actors
	if len(opts.Actors) > 0 {
		actors = opts.Actors
	}

	env := func(what, s string) (string, error) {
		out, missing := spec.ExpandEnv(s, opts.LookupEnv)
		if len(missing) > 0 {
			return "", fmt.Errorf("%s: environment variable(s) not set: %s", what, strings.Join(missing, ", "))
		}
		return out, nil
	}
	baseURL, err := env("target.base_url", sc.Target.BaseURL)
	if err != nil {
		return nil, err
	}
	if err := spec.CheckTargetURL(baseURL, sc.Target.AllowedHosts); err != nil {
		return nil, err
	}
	dsn, err := env("target.db", sc.Target.DB)
	if err != nil {
		return nil, err
	}
	auth := map[string]spec.AuthHeader{}
	for name, a := range sc.Auth {
		v, err := env("auth."+name, a.Value)
		if err != nil {
			return nil, err
		}
		auth[name] = spec.AuthHeader{Header: a.Header, Value: v}
	}
	if err := expandHeaders(sc, env); err != nil {
		return nil, err
	}

	db, err := sqlrun.Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	uniq := tmpl.NewUniq()
	maxN := 2
	for _, n := range actors {
		maxN = max(maxN, n)
	}
	r := &runner{sc: sc, db: db, render: tmpl.NewRenderer(uniq), progress: opts.Progress}
	r.client = driver.New(baseURL, auth, r.render, opts.Timeout, maxN*2)

	run := &report.Run{Schema: "invarik.run/v1", RunID: uniq.Prefix(), Scenario: sc.Name, File: sc.Path,
		Target: baseURL, Started: time.Now(), Trials: trials}
	var kinds []verdict.Kind
	for _, n := range actors {
		g := report.Group{N: n}
		for _, mode := range []string{modeSeq, modeCon} {
			if mode == modeCon {
				if err := r.client.Warm(ctx, n); err != nil {
					return nil, fmt.Errorf("target unreachable: %s", r.client.Redact(err.Error()))
				}
			}
			r.printf("%-28s n=%-3d %-10s ", trunc(sc.Name, 28), n, mode)
			for t := 1; t <= trials; t++ {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				tr, err := r.trial(ctx, n, t, mode == modeSeq)
				if err != nil {
					r.printf("!\n")
					return nil, fmt.Errorf("n=%d %s trial %d: %w", n, mode, t, err)
				}
				r.printf("%s", symbol(tr))
				if mode == modeSeq {
					g.Sequential = append(g.Sequential, tr)
				} else {
					g.Concurrent = append(g.Concurrent, tr)
				}
			}
			r.printf("\n")
		}
		g.Invariants = classify(sc, g)
		for _, iv := range g.Invariants {
			kinds = append(kinds, iv.Verdict)
		}
		run.Groups = append(run.Groups, g)
	}
	run.Finished = time.Now()
	run.Duration = run.Finished.Sub(run.Started)
	run.Verdict = verdict.Worst(kinds...)
	run.ExitCode = run.Verdict.ExitCode()
	return run, nil
}

// checkSupported rejects features that later milestones implement, with a clear message instead of a wrong run.
func checkSupported(sc *spec.Scenario) error {
	later := func(feature, milestone string) error {
		return fmt.Errorf("%w: %s (planned for %s, docs/engine_plan.md §7)", ErrUnsupported, feature, milestone)
	}
	for _, st := range sc.Setup {
		if st.Use != "" {
			return later("step groups (use:)", "M2")
		}
		if st.Exec != nil {
			return later("exec steps", "M2")
		}
	}
	if len(sc.SetupPerActor) > 0 {
		return later("setup_per_actor", "M2")
	}
	if len(sc.Burst.Roles) > 0 {
		return later("burst.roles (mixed operations)", "M2")
	}
	if sc.Settle != nil && sc.Settle.Strategy == "queue_drained" {
		return later("settle.strategy queue_drained", "M4")
	}
	return nil
}

func expandHeaders(sc *spec.Scenario, env func(string, string) (string, error)) error {
	reqs := []*spec.Request{}
	for _, st := range sc.Setup {
		if st.Request != nil {
			reqs = append(reqs, st.Request)
		}
	}
	if sc.Burst.Step != nil {
		reqs = append(reqs, sc.Burst.Step.Request)
	}
	for _, r := range reqs {
		for k, v := range r.Headers {
			ev, err := env("header "+k, v)
			if err != nil {
				return err
			}
			r.Headers[k] = ev
		}
	}
	return nil
}

type runner struct {
	sc       *spec.Scenario
	db       *sqlrun.DB
	client   *driver.Client
	render   *tmpl.Renderer
	progress io.Writer
}

func (r *runner) printf(format string, args ...any) {
	if r.progress != nil {
		fmt.Fprintf(r.progress, format, args...)
	}
}

// trial runs one setup → burst → settle → judge cycle. A returned error is fatal for the run (a scenario bug such
// as an invariant query that doesn't execute); app-side failures are recorded in the trial instead.
func (r *runner) trial(ctx context.Context, n, t int, sequential bool) (tr report.Trial, fatal error) {
	start := time.Now()
	mode := modeCon
	if sequential {
		mode = modeSeq
	}
	before := map[string]any{}
	vars := map[string]any{"trial": t, "before": before}
	tr = report.Trial{Trial: t, Mode: mode}
	defer func() { tr.Duration = time.Since(start) }()

	// Setup.
	for i := range r.sc.Setup {
		rec, err := r.setupStep(ctx, i, &r.sc.Setup[i], vars, before)
		tr.Setup = append(tr.Setup, rec)
		if err != nil {
			tr.SetupError = fmt.Sprintf("setup[%d] %s: %s", i, rec.Detail, err)
			tr.Vars = r.evidenceVars(vars)
			return tr, nil
		}
	}

	// Burst: prepare everything first, so the barrier only releases sends.
	step := r.sc.Burst.Step
	reqs := make([]*driver.Prepared, n)
	for a := 0; a < n; a++ {
		av := withActor(vars, a+1)
		p, err := r.client.Prepare(step.Request, step.Success, av)
		if err != nil {
			tr.SetupError = "burst request: " + err.Error()
			tr.Vars = r.evidenceVars(vars)
			return tr, nil
		}
		reqs[a] = p
	}
	out := burst.Fire(ctx, reqs, r.client.Send, sequential)
	tr.Spread = out.Spread
	for a, res := range out.Results {
		tr.Burst = append(tr.Burst, report.Request{Actor: a + 1, Request: r.client.Describe(reqs[a]), Status: res.Status,
			OK: res.OK, Reason: res.Reason, Offset: out.Offsets[a], Duration: res.Duration,
			Body: r.client.Redact(driver.Truncate(string(res.Body), 500))})
	}

	// Settle, then judge in one read-only snapshot.
	tr.Settle = r.settle(ctx, vars)
	tr.Vars = r.evidenceVars(vars)
	tr.Invariants, fatal = r.judge(ctx, vars, okCount(out.Results) > 0)
	return tr, fatal
}

func (r *runner) setupStep(ctx context.Context, i int, st *spec.Step, vars, before map[string]any) (report.Step, error) {
	start := time.Now()
	rec := report.Step{Index: i}
	defer func() { rec.Duration = time.Since(start) }()
	switch {
	case len(st.Set) > 0:
		rec.Kind, rec.Detail = "set", strings.Join(sortedKeys(st.Set), ",")
		for k, v := range st.Set {
			rv, err := r.render.String(v, vars)
			if err != nil {
				return rec, err
			}
			vars[k] = rv
		}
	case st.Request != nil:
		rec.Kind = "request"
		p, err := r.client.Prepare(st.Request, st.Success, vars)
		if err != nil {
			return rec, err
		}
		rec.Detail = r.client.Describe(p)
		res := r.client.Send(ctx, p)
		rec.Status = res.Status
		if !res.OK {
			return rec, fmt.Errorf("%s; body: %s", res.Reason, r.client.Redact(driver.Truncate(string(res.Body), 300)))
		}
		caps, err := driver.Capture(res.JSON, st.Capture)
		if err != nil {
			return rec, err
		}
		for k, v := range caps {
			vars[k] = v
		}
	case st.SQL != "":
		rec.Kind, rec.Detail = "sql", driver.Truncate(oneLine(st.SQL), 80)
		rows, err := r.db.Exec(ctx, st.SQL, vars)
		if err != nil {
			return rec, err
		}
		if len(st.Capture) > 0 {
			if len(rows.Values) == 0 {
				return rec, fmt.Errorf("query returned no rows to capture from")
			}
			first := rows.Maps(1)[0]
			for name, col := range st.Capture {
				v, ok := first[col]
				if !ok {
					return rec, fmt.Errorf("capture %s: no column %q (columns: %s)", name, col, strings.Join(rows.Columns, ", "))
				}
				vars[name] = v
			}
		}
	case len(st.Snapshot) > 0:
		rec.Kind, rec.Detail = "snapshot", strings.Join(sortedKeys(st.Snapshot), ",")
		for name, q := range st.Snapshot {
			rows, err := r.db.Exec(ctx, q, vars)
			if err != nil {
				return rec, fmt.Errorf("snapshot %s: %w", name, err)
			}
			if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
				return rec, fmt.Errorf("snapshot %s returned no rows", name)
			}
			before[name] = rows.Values[0][0]
		}
	default:
		return rec, fmt.Errorf("%w: step kind", ErrUnsupported)
	}
	rec.OK = true
	return rec, nil
}

// settle waits for the app to quiesce (fixed sleep, or until watched queries stop changing).
func (r *runner) settle(ctx context.Context, vars map[string]any) *report.Settle {
	s := r.sc.Settle
	if s == nil {
		return nil
	}
	start := time.Now()
	rec := &report.Settle{Strategy: s.Strategy}
	switch s.Strategy {
	case "fixed":
		sleep(ctx, s.Timeout.D())
		rec.Stable = true
	case "db_stable":
		queries := s.Queries
		if len(queries) == 0 {
			for _, inv := range r.sc.Invariants {
				queries = append(queries, inv.MustBeEmpty)
				if inv.Witness != "" {
					queries = append(queries, inv.Witness)
				}
			}
		}
		last, stableSince := "", time.Now()
		deadline := start.Add(s.Timeout.D())
		for time.Now().Before(deadline) && ctx.Err() == nil {
			var fp strings.Builder
			err := r.db.ReadOnly(ctx, func(q sqlrun.Querier) error {
				for _, sql := range queries {
					rows, err := q.Query(ctx, sql, vars)
					if err != nil {
						return err
					}
					fp.WriteString(rows.Fingerprint())
					fp.WriteString("|")
				}
				return nil
			})
			cur := fp.String()
			if err != nil {
				cur = "error:" + err.Error()
			}
			if cur != last {
				last, stableSince = cur, time.Now()
			} else if time.Since(stableSince) >= s.Stable.D() {
				rec.Stable = true
				break
			}
			sleep(ctx, 100*time.Millisecond)
		}
	}
	rec.Waited = time.Since(start)
	return rec
}

// judge evaluates every invariant and witness in one REPEATABLE READ, READ ONLY transaction.
func (r *runner) judge(ctx context.Context, vars map[string]any, anyOK bool) ([]report.InvariantTrial, error) {
	out := make([]report.InvariantTrial, len(r.sc.Invariants))
	err := r.db.ReadOnly(ctx, func(q sqlrun.Querier) error {
		for i, inv := range r.sc.Invariants {
			it := report.InvariantTrial{ID: inv.ID, WitnessRows: -1}
			rows, err := q.Query(ctx, inv.MustBeEmpty, vars)
			if err != nil {
				return fmt.Errorf("invariant %s: %w", inv.ID, err)
			}
			it.RowCount = len(rows.Values)
			it.Violated = it.RowCount > 0
			it.Rows = rows.Maps(5)
			witnessOK := true
			if inv.Witness != "" {
				w, err := q.Query(ctx, inv.Witness, vars)
				if err != nil {
					return fmt.Errorf("witness %s: %w", inv.ID, err)
				}
				it.WitnessRows = len(w.Values)
				witnessOK = it.WitnessRows > 0
			}
			it.Productive = anyOK && witnessOK
			out[i] = it
		}
		return nil
	})
	return out, err
}

// classify turns one group's trials into per-invariant verdicts.
func classify(sc *spec.Scenario, g report.Group) []report.InvariantVerdict {
	out := make([]report.InvariantVerdict, len(sc.Invariants))
	for i, inv := range sc.Invariants {
		iv := report.InvariantVerdict{ID: inv.ID, Provenance: inv.Provenance}
		count := func(trials []report.Trial, mode string) verdict.Counts {
			c := verdict.Counts{Trials: len(trials)}
			for _, tr := range trials {
				if tr.SetupError != "" || i >= len(tr.Invariants) {
					continue
				}
				it := tr.Invariants[i]
				switch {
				case it.Violated && it.Productive:
					c.Violated++
					if iv.Example == nil {
						iv.Example = &report.Example{Mode: mode, Trial: tr.Trial, Rows: it.Rows, Vars: tr.Vars}
					}
				case it.Violated:
					c.ViolatedUnproductive++
				}
				if it.Productive {
					c.Productive++
				}
			}
			return c
		}
		iv.Sequential = count(g.Sequential, modeSeq)
		iv.Concurrent = count(g.Concurrent, modeCon)
		iv.Verdict, iv.Reason = verdict.Classify(iv.Sequential, iv.Concurrent)
		if iv.Verdict == verdict.Violated && iv.Example != nil && iv.Example.Mode != modeCon {
			iv.Example = nil
		}
		if iv.Verdict == verdict.Violated && iv.Example == nil {
			for _, tr := range g.Concurrent {
				if tr.SetupError == "" && i < len(tr.Invariants) && tr.Invariants[i].Violated && tr.Invariants[i].Productive {
					iv.Example = &report.Example{Mode: modeCon, Trial: tr.Trial, Rows: tr.Invariants[i].Rows, Vars: tr.Vars}
					break
				}
			}
		}
		out[i] = iv
	}
	return out
}

// ---------- helpers ----------

func withActor(vars map[string]any, actor int) map[string]any {
	out := make(map[string]any, len(vars)+1)
	for k, v := range vars {
		out[k] = v
	}
	out["actor"] = actor
	return out
}

func (r *runner) evidenceVars(vars map[string]any) map[string]any {
	out := make(map[string]any, len(vars))
	for k, v := range vars {
		if s, ok := v.(string); ok {
			v = r.client.Redact(s)
		}
		out[k] = v
	}
	return out
}

func okCount(rs []driver.Result) int {
	c := 0
	for _, r := range rs {
		if r.OK {
			c++
		}
	}
	return c
}

// symbol is the one-character progress mark for a trial.
func symbol(tr report.Trial) string {
	if tr.SetupError != "" {
		return "E"
	}
	productive := false
	for _, it := range tr.Invariants {
		if it.Violated {
			return "V"
		}
		productive = productive || it.Productive
	}
	if !productive {
		return "u"
	}
	return "."
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
