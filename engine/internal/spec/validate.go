package spec

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	maxActors = 1000
	maxTrials = 10000
)

var (
	nameRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	httpMethods  = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	provenances  = map[string]bool{"DB_SCHEMA": true, "TEAM_LOCKED": true, "AI_PROPOSED": true}
	settleKinds  = map[string]bool{"fixed": true, "db_stable": true, "queue_drained": true}
	queueKinds   = map[string]bool{"sidekiq": true, "celery": true, "bullmq": true}
	orderKinds   = map[string]bool{"as_listed": true, "both": true, "all": true}
	reservedVars = map[string]bool{"actor": true, "trial": true, "before": true}
)

// scope tracks which variables are defined at a point in the scenario.
type scope struct {
	shared   map[string]bool // captured by shared setup (or group params/captures inside a group)
	perActor map[string]bool // captured by setup_per_actor (one value per actor; arrays in invariants)
	before   map[string]bool // snapshot names, referenced in SQL as :before.name
	actor    bool            // {{ .actor }} is meaningful here
}

func newScope() *scope {
	return &scope{shared: map[string]bool{}, perActor: map[string]bool{}, before: map[string]bool{}}
}

func (s *scope) templateVars() map[string]bool {
	out := map[string]bool{"trial": true}
	if s.actor {
		out["actor"] = true
	}
	for k := range s.shared {
		out[k] = true
	}
	for k := range s.perActor {
		out[k] = true
	}
	return out
}

func (s *scope) sqlVars() map[string]bool {
	out := s.templateVars()
	for k := range s.before {
		out["before."+k] = true
	}
	return out
}

type stage int

const (
	stageSetup stage = iota
	stagePerActor
	stageGroup
)

type validator struct {
	sc     *Scenario
	roots  map[string]*yaml.Node
	opts   LoadOptions
	issues Issues
}

func validate(sc *Scenario, roots map[string]*yaml.Node, opts LoadOptions) Issues {
	v := &validator{sc: sc, roots: roots, opts: opts}
	f := sc.Path

	// name
	switch {
	case sc.Name == "":
		v.errf(f, path{"name"}, "name is required")
	case !nameRe.MatchString(sc.Name):
		v.errf(f, path{"name"}, "name %q must be lowercase letters, digits, '.', '_' or '-'", sc.Name)
	}

	v.validateTarget()
	v.validateAuth()
	v.validateGroups()

	sc0 := newScope()
	v.validateSteps(f, path{"setup"}, sc.Setup, sc0, stageSetup)
	sc0.actor = true
	v.validateSteps(f, path{"setup_per_actor"}, sc.SetupPerActor, sc0, stagePerActor)
	v.validateBurst(sc0)
	v.validateSettle(sc0)
	v.validateInvariants(sc0)

	if sc.Trials < 0 || sc.Trials > maxTrials {
		v.errf(f, path{"trials"}, "trials must be between 1 and %d (default 20)", maxTrials)
	}
	if !v.issues.HasErrors() {
		applyDefaults(sc)
	}
	return v.issues
}

// ---------- reporting ----------

func (v *validator) add(sev Severity, file string, p path, format string, args ...any) {
	line, col := locate(v.roots[file], p)
	v.issues = append(v.issues, Issue{File: file, Line: line, Col: col, Severity: sev, Path: p.String(),
		Msg: fmt.Sprintf(format, args...)})
}

func (v *validator) errf(file string, p path, format string, args ...any) {
	v.add(Error, file, p, format, args...)
}
func (v *validator) warnf(file string, p path, format string, args ...any) {
	v.add(Warning, file, p, format, args...)
}

// ---------- target / auth / env ----------

// env checks ${VAR} references in s; with CheckEnv it requires them to be set and returns the expanded value.
func (v *validator) env(file string, p path, s string) (expanded string, resolved bool) {
	refs, err := EnvRefs(s)
	if err != nil {
		v.errf(file, p, "%s", err.Error())
		return "", false
	}
	if len(refs) == 0 {
		return s, true
	}
	if !v.opts.CheckEnv {
		return "", false
	}
	out, missing := ExpandEnv(s, v.opts.LookupEnv)
	for _, m := range missing {
		v.errf(file, p, "environment variable %s is not set", m)
	}
	return out, len(missing) == 0
}

func (v *validator) validateTarget() {
	f, t := v.sc.Path, v.sc.Target
	if t.BaseURL == "" {
		v.errf(f, path{"target", "base_url"}, "target.base_url is required")
	} else if u, ok := v.env(f, path{"target", "base_url"}, t.BaseURL); ok {
		if err := CheckTargetURL(u, t.AllowedHosts); err != nil {
			v.errf(f, path{"target", "base_url"}, "%s", err.Error())
		}
	}
	if t.DB == "" {
		v.errf(f, path{"target", "db"}, "target.db (Postgres DSN for invariants) is required")
	} else {
		v.env(f, path{"target", "db"}, t.DB)
		if !strings.Contains(t.DB, "${") {
			if u, err := url.Parse(t.DB); err == nil && u.User != nil {
				if _, hasPw := u.User.Password(); hasPw {
					v.warnf(f, path{"target", "db"}, "the DSN contains a literal password; use an environment variable "+
						"(e.g. db: ${APP_DB_DSN}) so credentials stay out of scenario files")
				}
			}
		}
	}
}

func (v *validator) validateAuth() {
	f := v.sc.Path
	for _, name := range sortedKeys(v.sc.Auth) {
		a := v.sc.Auth[name]
		p := path{"auth", name}
		if !identRe.MatchString(name) {
			v.errf(f, p, "auth name %q must be an identifier", name)
		}
		if a.Header == "" {
			v.errf(f, p.add("header"), "auth.%s.header is required", name)
		}
		if a.Value == "" {
			v.errf(f, p.add("value"), "auth.%s.value is required", name)
			continue
		}
		v.env(f, p.add("value"), a.Value)
		if !strings.Contains(a.Value, "${") {
			v.warnf(f, p.add("value"), "auth value is a literal; reference an environment variable (e.g. \"Bearer ${API_TOKEN}\") "+
				"so secrets stay out of scenario files")
		}
	}
}

// ---------- groups ----------

func (v *validator) validateGroups() {
	names := make([]string, 0, len(v.sc.Groups))
	for n := range v.sc.Groups {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		g := v.sc.Groups[name]
		base := path{"groups", name}
		s := newScope()
		s.actor = true
		for i, p := range g.Params {
			if !identRe.MatchString(p) || reservedVars[p] {
				v.errf(g.File, base.add("params", i), "param %q must be an identifier and not one of actor, trial, before", p)
			}
			s.shared[p] = true
		}
		if len(g.Steps) == 0 {
			v.errf(g.File, base, "group %q has no steps", name)
		}
		v.validateSteps(g.File, base.add("steps"), g.Steps, s, stageGroup)
		for i, out := range g.Outputs {
			if !s.shared[out] {
				v.errf(g.File, base.add("outputs", i), "output %q is never captured by the group's steps", out)
			}
		}
	}
	// cycles
	state := map[string]int{} // 0 unvisited, 1 in progress, 2 done
	var visit func(string, []string)
	visit = func(n string, stack []string) {
		if state[n] == 2 {
			return
		}
		if state[n] == 1 {
			g := v.sc.Groups[n]
			v.errf(g.File, path{"groups", n}, "step groups use each other in a cycle: %s", strings.Join(append(stack, n), " -> "))
			return
		}
		state[n] = 1
		for _, st := range v.sc.Groups[n].Steps {
			if st.Use != "" && v.sc.Groups[st.Use] != nil {
				visit(st.Use, append(stack, n))
			}
		}
		state[n] = 2
	}
	for _, n := range names {
		visit(n, nil)
	}
}

// ---------- steps ----------

func (v *validator) validateSteps(file string, base path, steps []Step, s *scope, st stage) {
	for i := range steps {
		v.validateStep(file, base.add(i), &steps[i], s, st)
	}
}

func (v *validator) validateStep(file string, p path, step *Step, s *scope, st stage) {
	var kinds []string
	if len(step.Set) > 0 {
		kinds = append(kinds, "set")
	}
	if step.Use != "" {
		kinds = append(kinds, "use")
	}
	if step.Request != nil {
		kinds = append(kinds, "request")
	}
	if step.SQL != "" {
		kinds = append(kinds, "sql")
	}
	if len(step.Snapshot) > 0 {
		kinds = append(kinds, "snapshot")
	}
	if step.Exec != nil {
		kinds = append(kinds, "exec")
	}
	switch len(kinds) {
	case 0:
		v.errf(file, p, "step needs exactly one of: set, use, request, sql, snapshot, exec")
		return
	case 1:
	default:
		v.errf(file, p, "step has more than one action (%s); split it into separate steps", strings.Join(kinds, ", "))
		return
	}
	if step.Success != nil && step.Request == nil {
		v.errf(file, p.add("success"), "success only applies to request steps")
	}
	if len(step.With) > 0 && step.Use == "" {
		v.errf(file, p.add("with"), "with only applies to use steps")
	}
	if len(step.Capture) > 0 && (len(step.Snapshot) > 0 || step.Exec != nil || len(step.Set) > 0) {
		v.errf(file, p.add("capture"), "capture is not supported on %s steps", kinds[0])
	}

	captured := map[string]string{}
	switch kinds[0] {
	case "set":
		for _, name := range sortedKeys(step.Set) {
			v.checkTemplate(file, p.add("set", name), step.Set[name], s.templateVars())
			captured[name] = ""
		}
	case "request":
		v.validateRequest(file, p.add("request"), step.Request, s.templateVars())
		v.validateSuccess(file, p.add("success"), step.Success)
		for _, name := range sortedKeys(step.Capture) {
			if err := checkJSONPath(step.Capture[name]); err != nil {
				v.errf(file, p.add("capture", name), "%s", err.Error())
			}
			captured[name] = ""
		}
	case "sql":
		v.checkSQLParams(file, p.add("sql"), step.SQL, s.sqlVars())
		for _, name := range sortedKeys(step.Capture) {
			if !identRe.MatchString(step.Capture[name]) {
				v.errf(file, p.add("capture", name), "SQL capture must name a result column, got %q", step.Capture[name])
			}
			captured[name] = ""
		}
	case "snapshot":
		for _, name := range sortedKeys(step.Snapshot) {
			q := step.Snapshot[name]
			if !identRe.MatchString(name) {
				v.errf(file, p.add("snapshot", name), "snapshot name %q must be an identifier", name)
			}
			if err := checkReadOnlySQL(q); err != nil {
				v.errf(file, p.add("snapshot", name), "snapshot query %s", err.Error())
			}
			v.checkSQLParams(file, p.add("snapshot", name), q, s.sqlVars())
			s.before[name] = true
		}
	case "exec":
		if len(step.Exec.Command) == 0 {
			v.errf(file, p.add("exec", "command"), "exec.command must be a non-empty list, e.g. [\"./seed.sh\", \"{{ .trial }}\"]")
		}
		for i, arg := range step.Exec.Command {
			v.checkTemplate(file, p.add("exec", "command", i), arg, s.templateVars())
		}
	case "use":
		v.validateUse(file, p, step, s, captured)
	}

	for name := range captured {
		if !identRe.MatchString(name) || reservedVars[name] {
			v.errf(file, p.add("capture", name), "variable name %q must be an identifier and not one of actor, trial, before", name)
			continue
		}
		if st == stagePerActor {
			s.perActor[name] = true
		} else {
			s.shared[name] = true
		}
	}
}

func (v *validator) validateUse(file string, p path, step *Step, s *scope, captured map[string]string) {
	g, ok := v.sc.Groups[step.Use]
	if !ok {
		var avail []string
		for n := range v.sc.Groups {
			avail = append(avail, n)
		}
		sort.Strings(avail)
		hint := "no step groups are loaded; add the file to `include:`"
		if len(avail) > 0 {
			hint = "available: " + strings.Join(avail, ", ")
			if sg := suggest(step.Use, avail); sg != "" {
				hint = fmt.Sprintf("did you mean %q?", sg)
			}
		}
		v.errf(file, p.add("use"), "unknown step group %q (%s)", step.Use, hint)
		return
	}
	params := map[string]bool{}
	for _, prm := range g.Params {
		params[prm] = true
	}
	for _, k := range sortedKeys(step.With) {
		if !params[k] {
			v.errf(file, p.add("with", k), "group %q has no param %q (params: %s)", g.Name, k, strings.Join(g.Params, ", "))
		}
		v.checkTemplate(file, p.add("with", k), step.With[k], s.templateVars())
	}
	for _, prm := range g.Params {
		if _, given := step.With[prm]; !given {
			v.errf(file, p.add("use"), "group %q requires param %q (add it under `with:`)", g.Name, prm)
		}
	}
	outputs := map[string]bool{}
	for _, o := range g.Outputs {
		outputs[o] = true
	}
	if len(step.Capture) == 0 {
		for _, o := range g.Outputs {
			captured[o] = ""
		}
		return
	}
	for _, local := range sortedKeys(step.Capture) {
		out := step.Capture[local]
		if !outputs[out] {
			v.errf(file, p.add("capture", local), "group %q has no output %q (outputs: %s)", g.Name, out, strings.Join(g.Outputs, ", "))
			continue
		}
		captured[local] = ""
	}
}

// ---------- requests ----------

func (v *validator) validateRequest(file string, p path, r *Request, vars map[string]bool) {
	if r == nil {
		v.errf(file, p, "request is required")
		return
	}
	method := strings.ToUpper(r.Method)
	if r.GraphQL != nil {
		if r.JSON != nil {
			v.errf(file, p, "request has both json and graphql; use one")
		}
		if method != "" && method != "POST" {
			v.errf(file, p.add("method"), "GraphQL requests are sent as POST (got %s)", r.Method)
		}
		if strings.TrimSpace(r.GraphQL.Query) == "" {
			v.errf(file, p.add("graphql", "query"), "graphql.query is required")
		}
		v.checkTemplate(file, p.add("graphql", "query"), r.GraphQL.Query, vars)
		v.walkTemplates(file, p.add("graphql", "variables"), r.GraphQL.Variables, vars)
	} else if !httpMethods[method] {
		v.errf(file, p.add("method"), "method must be one of GET, POST, PUT, PATCH, DELETE (got %q)", r.Method)
	}
	if r.Path == "" || !strings.HasPrefix(r.Path, "/") {
		v.errf(file, p.add("path"), "path must start with '/' (it is appended to target.base_url), got %q", r.Path)
	}
	v.checkTemplate(file, p.add("path"), r.Path, vars)
	if r.Auth != "" {
		if _, ok := v.sc.Auth[r.Auth]; !ok {
			v.errf(file, p.add("auth"), "unknown auth %q (defined: %s)", r.Auth, strings.Join(sortedKeys(v.sc.Auth), ", "))
		}
	}
	for _, h := range sortedKeys(r.Headers) {
		v.env(file, p.add("headers", h), r.Headers[h])
		v.checkTemplate(file, p.add("headers", h), r.Headers[h], vars)
	}
	v.walkTemplates(file, p.add("json"), r.JSON, vars)
}

func (v *validator) validateSuccess(file string, p path, s *Success) {
	if s == nil {
		return
	}
	for i, jp := range s.JSONPathEmpty {
		if err := checkJSONPath(jp); err != nil {
			v.errf(file, p.add("jsonpath_empty", i), "%s", err.Error())
		}
	}
	for i, jp := range s.JSONPathAbsent {
		if err := checkJSONPath(jp); err != nil {
			v.errf(file, p.add("jsonpath_absent", i), "%s", err.Error())
		}
	}
	for _, jp := range sortedKeys(s.JSONPathEquals) {
		if err := checkJSONPath(jp); err != nil {
			v.errf(file, p.add("jsonpath_equals", jp), "%s", err.Error())
		}
	}
}

// graphQLPayloadWarning flags GraphQL mutations whose success check can't see payload-level errors (Saleor lesson:
// failed mutations return HTTP 200 with data.<mutation>.errors).
func (v *validator) graphQLPayloadWarning(file string, p path, r *Request, s *Success) {
	if r == nil || r.GraphQL == nil || !strings.Contains(strings.ToLower(r.GraphQL.Query), "mutation") {
		return
	}
	if s != nil && (len(s.JSONPathEmpty) > 0 || len(s.JSONPathEquals) > 0) {
		return
	}
	v.warnf(file, p, "GraphQL mutations usually report failures inside the payload with HTTP 200; add "+
		"success.jsonpath_empty (e.g. \"$.data.<mutation>.errors\") or failed requests will count as successes")
}

// ---------- burst ----------

func (v *validator) validateBurst(s *scope) {
	f, b := v.sc.Path, v.sc.Burst
	p := path{"burst"}
	hasStep, hasRoles := b.Step != nil, len(b.Roles) > 0
	switch {
	case !hasStep && !hasRoles:
		v.errf(f, p, "burst needs `step` (every actor sends the same request) or `roles` (mixed operations)")
		return
	case hasStep && hasRoles:
		v.errf(f, p, "burst has both `step` and `roles`; use one")
		return
	}
	vars := s.templateVars()
	if hasStep {
		if len(b.Actors) == 0 {
			v.errf(f, p.add("actors"), "burst.actors is required with burst.step, e.g. actors: [2, 5]")
		}
		for i, n := range b.Actors {
			if n < 2 || n > maxActors {
				v.errf(f, p.add("actors", i), "actor count must be between 2 and %d (one actor can't race), got %d", maxActors, n)
			}
		}
		if b.Orders != "" {
			v.errf(f, p.add("orders"), "orders only applies to roles")
		}
		if len(b.Sweep) > 0 {
			v.errf(f, p.add("sweep"), "sweep only applies to roles (it delays the later roles)")
		}
		v.validateRequest(f, p.add("step", "request"), b.Step.Request, vars)
		v.validateSuccess(f, p.add("step", "success"), b.Step.Success)
		v.graphQLPayloadWarning(f, p.add("step", "request"), b.Step.Request, b.Step.Success)
		return
	}
	if len(b.Actors) > 0 {
		v.errf(f, p.add("actors"), "with roles, set role counts instead of burst.actors")
	}
	if len(b.Roles) == 1 {
		v.warnf(f, p.add("roles"), "a single role is the same as burst.step; roles are for mixed operations (A ‖ B)")
	}
	names, total := map[string]bool{}, 0
	for i, r := range b.Roles {
		rp := p.add("roles", i)
		switch {
		case r.Name == "" || !identRe.MatchString(r.Name):
			v.errf(f, rp.add("name"), "role name must be an identifier, got %q", r.Name)
		case names[r.Name]:
			v.errf(f, rp.add("name"), "duplicate role name %q", r.Name)
		}
		names[r.Name] = true
		if r.Count < 0 || r.Count > maxActors {
			v.errf(f, rp.add("count"), "role count must be between 1 and %d (default 1)", maxActors)
		}
		total += max(r.Count, 1)
		v.validateRequest(f, rp.add("request"), r.Request, vars)
		v.validateSuccess(f, rp.add("success"), r.Success)
		v.graphQLPayloadWarning(f, rp.add("request"), r.Request, r.Success)
	}
	if total < 2 {
		v.errf(f, p.add("roles"), "roles must add up to at least 2 actors")
	}
	if b.Orders != "" && !orderKinds[b.Orders] {
		v.errf(f, p.add("orders"), "orders must be as_listed, both or all (got %q)", b.Orders)
	}
	if b.Orders == "both" && len(b.Roles) != 2 {
		v.errf(f, p.add("orders"), "orders: both needs exactly 2 roles; use `all` for every permutation")
	}
	for i, d := range b.Sweep {
		if d.D() < 0 || d.D().Seconds() > 30 {
			v.errf(f, p.add("sweep", i), "sweep delays must be between 0 and 30s")
		}
	}
}

// ---------- settle ----------

func (v *validator) validateSettle(s *scope) {
	st := v.sc.Settle
	if st == nil {
		return
	}
	f, p := v.sc.Path, path{"settle"}
	if !settleKinds[st.Strategy] {
		v.errf(f, p.add("strategy"), "settle.strategy must be fixed, db_stable or queue_drained (got %q)", st.Strategy)
	}
	if st.Timeout.D() <= 0 {
		v.errf(f, p.add("timeout"), "settle.timeout is required and must be > 0, e.g. timeout: 10s")
	}
	if st.Stable.D() < 0 || (st.Timeout.D() > 0 && st.Stable.D() > st.Timeout.D()) {
		v.errf(f, p.add("stable"), "settle.stable must be between 0 and settle.timeout")
	}
	for i, q := range st.Queries {
		if err := checkReadOnlySQL(q); err != nil {
			v.errf(f, p.add("queries", i), "settle query %s", err.Error())
		}
		v.checkSQLParams(f, p.add("queries", i), q, s.sqlVars())
	}
	if st.Strategy == "queue_drained" {
		if st.Redis == "" {
			v.errf(f, p.add("redis"), "settle.redis is required for queue_drained, e.g. redis: ${APP_REDIS_URL}")
		} else {
			v.env(f, p.add("redis"), st.Redis)
		}
		if !queueKinds[st.Queue] {
			v.errf(f, p.add("queue"), "settle.queue must be sidekiq, celery or bullmq (got %q)", st.Queue)
		}
	} else if st.Redis != "" || st.Queue != "" {
		v.errf(f, p, "settle.redis and settle.queue only apply to strategy queue_drained")
	}
}

// ---------- invariants ----------

func (v *validator) validateInvariants(s *scope) {
	f := v.sc.Path
	if len(v.sc.Invariants) == 0 {
		v.errf(f, path{"invariants"}, "at least one invariant is required")
		return
	}
	vars := s.sqlVars()
	ids := map[string]bool{}
	for i, inv := range v.sc.Invariants {
		p := path{"invariants", i}
		switch {
		case inv.ID == "":
			v.errf(f, p.add("id"), "invariant id is required")
		case !nameRe.MatchString(inv.ID):
			v.errf(f, p.add("id"), "invariant id %q must be lowercase letters, digits, '.', '_' or '-'", inv.ID)
		case ids[inv.ID]:
			v.errf(f, p.add("id"), "duplicate invariant id %q", inv.ID)
		}
		ids[inv.ID] = true
		if inv.Provenance != "" && !provenances[inv.Provenance] {
			v.errf(f, p.add("provenance"), "provenance must be DB_SCHEMA, TEAM_LOCKED or AI_PROPOSED (got %q)", inv.Provenance)
		}
		if strings.TrimSpace(inv.MustBeEmpty) == "" {
			v.errf(f, p.add("must_be_empty"), "must_be_empty is required: a query returning the violating rows")
		} else {
			if err := checkReadOnlySQL(inv.MustBeEmpty); err != nil {
				v.errf(f, p.add("must_be_empty"), "invariant query %s", err.Error())
			}
			v.checkSQLParams(f, p.add("must_be_empty"), inv.MustBeEmpty, vars)
		}
		if inv.Witness == "" {
			v.warnf(f, p, "invariant %q has no witness query; a trial that never exercised the code path will "+
				"look like a pass instead of UNVERIFIED", inv.ID)
		} else {
			if err := checkReadOnlySQL(inv.Witness); err != nil {
				v.errf(f, p.add("witness"), "witness query %s", err.Error())
			}
			v.checkSQLParams(f, p.add("witness"), inv.Witness, vars)
		}
	}
}

// ---------- shared checks ----------

func (v *validator) checkTemplate(file string, p path, s string, vars map[string]bool) {
	refs, err := templateRefs(s)
	if err != nil {
		v.errf(file, p, "%s", err.Error())
		return
	}
	for _, r := range refs {
		if !vars[r] {
			v.errf(file, p, "undefined variable .%s in template%s", r, hintVars(r, vars))
		}
	}
}

func (v *validator) walkTemplates(file string, p path, val any, vars map[string]bool) {
	switch x := val.(type) {
	case string:
		v.checkTemplate(file, p, x, vars)
	case map[string]any:
		for _, k := range sortedKeys(x) {
			v.walkTemplates(file, p.add(k), x[k], vars)
		}
	case []any:
		for i, e := range x {
			v.walkTemplates(file, p.add(i), e, vars)
		}
	}
}

func (v *validator) checkSQLParams(file string, p path, q string, vars map[string]bool) {
	for _, prm := range SQLParams(q) {
		if !vars[prm] {
			v.errf(file, p, "undefined SQL parameter :%s%s", prm, hintVars(prm, vars))
		}
	}
}

func hintVars(name string, vars map[string]bool) string {
	all := sortedKeys(vars)
	if s := suggest(name, all); s != "" {
		return fmt.Sprintf(" (did you mean %q?)", s)
	}
	return fmt.Sprintf(" (defined here: %s)", strings.Join(all, ", "))
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---------- defaults ----------

func applyDefaults(sc *Scenario) {
	if sc.Trials == 0 {
		sc.Trials = 20
	}
	for i := range sc.Invariants {
		if sc.Invariants[i].Provenance == "" {
			sc.Invariants[i].Provenance = "TEAM_LOCKED"
		}
	}
	for i := range sc.Burst.Roles {
		if sc.Burst.Roles[i].Count == 0 {
			sc.Burst.Roles[i].Count = 1
		}
	}
	if len(sc.Burst.Roles) > 0 && sc.Burst.Orders == "" {
		sc.Burst.Orders = "as_listed"
	}
	if sc.Settle != nil && sc.Settle.Strategy == "db_stable" && sc.Settle.Stable == 0 {
		sc.Settle.Stable = Duration(1e9)
	}
}
