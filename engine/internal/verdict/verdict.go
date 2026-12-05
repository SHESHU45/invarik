// Package verdict classifies an invariant's sequential (oracle) and concurrent results (docs/engine_plan.md §5).
package verdict

import "fmt"

// Kind is a verdict.
type Kind string

const (
	Violated         Kind = "VIOLATED"               // holds sequentially, breaks concurrently
	NeedsReview      Kind = "INVARIANT_NEEDS_REVIEW" // breaks even sequentially: the rule or the app logic is wrong, not a race
	Unverified       Kind = "UNVERIFIED"             // no trial exercised the code path, or the oracle didn't
	NoViolationFound Kind = "NO_VIOLATION_FOUND"     // every productive trial held
)

// Exit codes for CI. Error (the scenario couldn't run at all) is 4; usage errors are 64.
var exitCodes = map[Kind]int{NoViolationFound: 0, Violated: 1, NeedsReview: 2, Unverified: 3}

const ExitError = 4

// severity orders verdicts for "worst of".
var severity = map[Kind]int{NoViolationFound: 0, Unverified: 1, NeedsReview: 2, Violated: 3}

func (k Kind) ExitCode() int { return exitCodes[k] }

// Worst returns the most severe verdict (NoViolationFound for none).
func Worst(ks ...Kind) Kind {
	w := NoViolationFound
	for _, k := range ks {
		if severity[k] > severity[w] {
			w = k
		}
	}
	return w
}

// Counts summarises one mode (sequential or concurrent) for one invariant.
type Counts struct {
	Trials     int `json:"trials"`
	Productive int `json:"productive"` // setup ok, ≥1 burst request succeeded, witness saw rows
	Violated   int `json:"violated"`   // invariant returned rows in a productive trial
	// ViolatedUnproductive counts trials where the invariant returned rows but the trial wasn't productive (e.g. the
	// witness saw nothing yet). They are never evidence either way: usually judged before the effect landed.
	ViolatedUnproductive int `json:"violated_unproductive,omitempty"`
}

// Classify applies the differential rule. The sequential run is the oracle: a violation is only attributed to
// concurrency when the oracle exercised the same code path and held. Only productive trials count.
func Classify(seq, con Counts) (Kind, string) {
	early := seq.ViolatedUnproductive + con.ViolatedUnproductive
	switch {
	case seq.Productive == 0 && con.Productive == 0 && early > 0:
		return Unverified, fmt.Sprintf("the invariant fired in %d trials where the witness saw nothing: it was "+
			"probably judged before the effect landed (add or lengthen `settle`), or the witness and invariant "+
			"disagree about what the scenario does", early)
	case seq.Violated > 0:
		return NeedsReview, fmt.Sprintf("breaks sequentially in %d/%d trials: the invariant is wrong, or this is a "+
			"logic/policy bug rather than a race (quarantined, not reported as a race)", seq.Violated, seq.Trials)
	case seq.Productive == 0 && con.Violated > 0:
		return Unverified, fmt.Sprintf("concurrent run violated in %d/%d trials, but no sequential trial exercised "+
			"the code path, so the cause can't be attributed to concurrency", con.Violated, con.Trials)
	case seq.Productive == 0:
		return Unverified, fmt.Sprintf("no sequential trial exercised the code path (0/%d productive)", seq.Trials)
	case con.Violated > 0:
		return Violated, fmt.Sprintf("held in %d/%d sequential trials, broke in %d/%d concurrent trials",
			seq.Productive, seq.Trials, con.Violated, con.Trials)
	case con.Productive == 0:
		return Unverified, fmt.Sprintf("no concurrent trial exercised the code path (0/%d productive)", con.Trials)
	default:
		return NoViolationFound, fmt.Sprintf("held in all %d productive concurrent trials (%d sequential)",
			con.Productive, seq.Productive)
	}
}
