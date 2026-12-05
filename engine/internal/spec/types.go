// Package spec defines the Invarik scenario format (YAML), loads it with source positions, and validates it.
//
// A scenario describes: how to reach the app and its database, the state to build before an attack (setup steps,
// optionally per actor), one burst step fired by many actors at once (same operation, or several roles), how to wait
// for the app to settle, and the SQL invariants that must hold afterwards. See docs/engine_plan.md §4.
package spec

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// Scenario is one scenario file.
type Scenario struct {
	Name          string                `yaml:"name"`
	Description   string                `yaml:"description"`
	Include       []string              `yaml:"include"` // step-group files, relative to the scenario file
	Target        Target                `yaml:"target"`
	Auth          map[string]AuthHeader `yaml:"auth"`
	Setup         []Step                `yaml:"setup"`           // once per trial, before the burst
	SetupPerActor []Step                `yaml:"setup_per_actor"` // once per actor per trial, before the burst
	Burst         Burst                 `yaml:"burst"`
	Settle        *Settle               `yaml:"settle"`
	Invariants    []Invariant           `yaml:"invariants"`
	Trials        int                   `yaml:"trials"`

	// Filled by the loader, not by YAML.
	Path   string            `yaml:"-"`
	Groups map[string]*Group `yaml:"-"`
}

// Target is the system under test.
type Target struct {
	BaseURL      string   `yaml:"base_url"`
	DB           string   `yaml:"db"`            // Postgres DSN; invariants run in a read-only transaction
	AllowedHosts []string `yaml:"allowed_hosts"` // non-local hosts the engine may attack (safety rail)
}

// AuthHeader is a named credential injected into requests that reference it. Values should use ${ENV} references.
type AuthHeader struct {
	Header string `yaml:"header"`
	Value  string `yaml:"value"`
}

// Step is one setup action. Exactly one of Set, Use, Request, SQL, Snapshot, Exec is set.
type Step struct {
	Name     string            `yaml:"name"`
	Set      map[string]string `yaml:"set"`      // define variables from templates, e.g. { ext_id: "ext-{{ uniq }}" }
	Use      string            `yaml:"use"`      // step group name
	With     map[string]string `yaml:"with"`     // group parameters (templated)
	Request  *Request          `yaml:"request"`  // HTTP call to the app
	SQL      string            `yaml:"sql"`      // fixture statement against the app DB (flagged in reports)
	Snapshot map[string]string `yaml:"snapshot"` // name -> single-value query; available as :before.name
	Exec     *Exec             `yaml:"exec"`     // escape hatch: run a command
	Success  *Success          `yaml:"success"`  // for Request; default: status 2xx (and no $.errors for GraphQL)
	// Capture maps a variable name to its source: a JSONPath ($.a.b) for Request, a column name for SQL,
	// or a group output name for Use (omitted on Use = import all outputs under their own names).
	Capture map[string]string `yaml:"capture"`
}

// Request is an HTTP call. Exactly one of JSON and GraphQL may be set.
type Request struct {
	Auth    string            `yaml:"auth"` // key into Scenario.Auth
	Method  string            `yaml:"method"`
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers"`
	JSON    any               `yaml:"json"`
	GraphQL *GraphQL          `yaml:"graphql"`
}

// GraphQL is a GraphQL operation sent as an HTTP POST body.
type GraphQL struct {
	Query     string         `yaml:"query"`
	Variables map[string]any `yaml:"variables"`
}

// Exec runs a local command (escape hatch for setup the DSL can't express).
type Exec struct {
	Command []string `yaml:"command"`
	Timeout Duration `yaml:"timeout"`
}

// Success decides whether a response counts as a successful (productive) request.
type Success struct {
	Status         StatusSet         `yaml:"status"`          // e.g. "2xx", "200", "200,201"
	JSONPathEmpty  StringList        `yaml:"jsonpath_empty"`  // paths that must be absent, null or empty
	JSONPathAbsent StringList        `yaml:"jsonpath_absent"` // paths that must not exist
	JSONPathEquals map[string]string `yaml:"jsonpath_equals"` // path -> expected scalar (as string)
}

// Burst is the step fired concurrently. Exactly one of Step and Roles is set.
type Burst struct {
	Actors []int      `yaml:"actors"` // same-operation mode: run once per N in the list
	Step   *BurstStep `yaml:"step"`
	Roles  []Role     `yaml:"roles"`  // mixed-operation mode
	Orders string     `yaml:"orders"` // roles: "as_listed" (default) | "both" | "all"
	Sweep  []Duration `yaml:"sweep"`  // roles: delays applied to every role after the first
}

// BurstStep is the request every actor sends in same-operation mode.
type BurstStep struct {
	Request *Request `yaml:"request"`
	Success *Success `yaml:"success"`
}

// Role is one participant type in mixed-operation mode.
type Role struct {
	Name    string   `yaml:"name"`
	Count   int      `yaml:"count"` // default 1
	Request *Request `yaml:"request"`
	Success *Success `yaml:"success"`
}

// Settle says how to wait for the app to quiesce before judging (async jobs, retries).
type Settle struct {
	Strategy string   `yaml:"strategy"` // fixed | db_stable | queue_drained
	Timeout  Duration `yaml:"timeout"`
	Stable   Duration `yaml:"stable"`  // db_stable: how long watched queries must stay unchanged (default 1s)
	Queries  []string `yaml:"queries"` // db_stable: watched queries (default: the invariants)
	Redis    string   `yaml:"redis"`   // queue_drained
	Queue    string   `yaml:"queue"`   // queue_drained: sidekiq | celery | bullmq
}

// Invariant is a rule the data must never break, expressed as a query returning the violating rows.
type Invariant struct {
	ID          string `yaml:"id"`
	Description string `yaml:"description"`
	Provenance  string `yaml:"provenance"` // DB_SCHEMA | TEAM_LOCKED (default) | AI_PROPOSED
	MustBeEmpty string `yaml:"must_be_empty"`
	// Witness must return ≥ 1 row when the scenario actually exercised the code path; otherwise the trial is
	// UNVERIFIED instead of passing (guards against vacuous invariants).
	Witness string `yaml:"witness"`
}

// Group is a reusable, parameterised list of steps (file format: `groups: {name: Group}`).
type Group struct {
	Params  []string `yaml:"params"`
	Outputs []string `yaml:"outputs"`
	Steps   []Step   `yaml:"steps"`

	Name string `yaml:"-"`
	File string `yaml:"-"`
}

// ---------- scalar types with strict decoding ----------
// Errors are returned as *yaml.TypeError with a "line N:" prefix so the loader can attribute them.

func typeErr(n *yaml.Node, format string, args ...any) error {
	return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: "+format, append([]any{n.Line}, args...)...)}}
}

// Duration accepts Go duration strings ("150ms", "10s").
type Duration time.Duration

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return typeErr(n, "must be a duration like \"10s\" or \"150ms\"")
	}
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return typeErr(n, "invalid duration %q (use e.g. \"10s\", \"150ms\")", n.Value)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) D() time.Duration { return time.Duration(d) }

// StringList accepts a single string or a list of strings.
type StringList []string

func (s *StringList) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*s = []string{n.Value}
		return nil
	case yaml.SequenceNode:
		out := make([]string, 0, len(n.Content))
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return typeErr(c, "must be a string")
			}
			out = append(out, c.Value)
		}
		*s = out
		return nil
	}
	return typeErr(n, "must be a string or a list of strings")
}

// StatusSet is a set of accepted HTTP status patterns: exact codes ("201") or classes ("2xx").
type StatusSet []string

func (s *StatusSet) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return typeErr(n, "must be a status like \"2xx\", \"200\" or \"200,201\"")
	}
	set, err := ParseStatusSet(n.Value)
	if err != nil {
		return typeErr(n, "%s", err.Error())
	}
	*s = set
	return nil
}
