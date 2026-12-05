// Package report holds the evidence model (run.json) and the console summary.
package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"invarik/engine/internal/verdict"
)

// Run is everything one `invarik run` of one scenario produced. It is written as run.json and is the source for
// summaries, upstream bug reports and (M5) replay.
type Run struct {
	Schema   string        `json:"schema"` // "invarik.run/v1"
	RunID    string        `json:"run_id"`
	Scenario string        `json:"scenario"`
	File     string        `json:"file"`
	Target   string        `json:"target"`
	Started  time.Time     `json:"started"`
	Finished time.Time     `json:"finished"`
	Trials   int           `json:"trials_per_mode"`
	Groups   []Group       `json:"groups"` // one per actor count N
	Verdict  verdict.Kind  `json:"verdict"`
	ExitCode int           `json:"exit_code"`
	Error    string        `json:"error,omitempty"`
	Duration time.Duration `json:"duration_ns"`
}

// Group is all trials for one actor count.
type Group struct {
	N          int                `json:"n"`
	Invariants []InvariantVerdict `json:"invariants"`
	Sequential []Trial            `json:"sequential"`
	Concurrent []Trial            `json:"concurrent"`
}

// InvariantVerdict is the classification of one invariant at one N.
type InvariantVerdict struct {
	ID         string         `json:"id"`
	Provenance string         `json:"provenance"`
	Verdict    verdict.Kind   `json:"verdict"`
	Reason     string         `json:"reason"`
	Sequential verdict.Counts `json:"sequential"`
	Concurrent verdict.Counts `json:"concurrent"`
	Example    *Example       `json:"example,omitempty"` // first violating trial
}

// Example points at concrete evidence.
type Example struct {
	Mode  string           `json:"mode"`
	Trial int              `json:"trial"`
	Rows  []map[string]any `json:"rows"`
	Vars  map[string]any   `json:"vars"`
}

// Trial is one setup → burst → settle → judge cycle.
type Trial struct {
	Trial      int              `json:"trial"`
	Mode       string           `json:"mode"`
	Vars       map[string]any   `json:"vars"`
	Setup      []Step           `json:"setup"`
	SetupError string           `json:"setup_error,omitempty"`
	Burst      []Request        `json:"burst"`
	Spread     time.Duration    `json:"spread_ns"`
	Settle     *Settle          `json:"settle,omitempty"`
	Invariants []InvariantTrial `json:"invariants"`
	Duration   time.Duration    `json:"duration_ns"`
}

// Step is a setup step outcome.
type Step struct {
	Index    int           `json:"index"`
	Kind     string        `json:"kind"`
	Detail   string        `json:"detail"`
	Status   int           `json:"status,omitempty"`
	OK       bool          `json:"ok"`
	Error    string        `json:"error,omitempty"`
	Duration time.Duration `json:"duration_ns"`
}

// Request is one burst request outcome.
type Request struct {
	Actor    int           `json:"actor"`
	Request  string        `json:"request"`
	Status   int           `json:"status"`
	OK       bool          `json:"ok"`
	Reason   string        `json:"reason,omitempty"`
	Offset   time.Duration `json:"offset_ns"`
	Duration time.Duration `json:"duration_ns"`
	Body     string        `json:"body,omitempty"` // truncated, redacted
}

// Settle records how long the trial waited for the app to quiesce.
type Settle struct {
	Strategy string        `json:"strategy"`
	Waited   time.Duration `json:"waited_ns"`
	Stable   bool          `json:"stable"` // false: timed out while still changing
}

// InvariantTrial is one invariant's result in one trial.
type InvariantTrial struct {
	ID          string           `json:"id"`
	Violated    bool             `json:"violated"`
	RowCount    int              `json:"row_count"`
	Rows        []map[string]any `json:"rows,omitempty"` // first 5 violating rows
	WitnessRows int              `json:"witness_rows"`   // -1: no witness defined
	Productive  bool             `json:"productive"`
}

// Write stores the run as <dir>/run.json.
func (r *Run) Write(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "run.json")
	return p, os.WriteFile(p, b, 0o644)
}
