package verdict

import "testing"

func TestClassify(t *testing.T) {
	c := func(trials, prod, viol int) Counts { return Counts{Trials: trials, Productive: prod, Violated: viol} }
	cases := []struct {
		name     string
		seq, con Counts
		want     Kind
	}{
		{"race", c(20, 20, 0), c(20, 20, 17), Violated},
		{"one violating trial is enough", c(20, 20, 0), c(20, 20, 1), Violated},
		{"breaks sequentially -> quarantine", c(20, 20, 3), c(20, 20, 20), NeedsReview},
		{"oracle never ran the path", c(20, 0, 0), c(20, 20, 5), Unverified},
		{"nothing productive", c(20, 0, 0), c(20, 0, 0), Unverified},
		{"concurrent unproductive", c(20, 20, 0), c(20, 0, 0), Unverified},
		{"clean", c(20, 20, 0), c(20, 18, 0), NoViolationFound},
		{"fired only before the effect landed", Counts{Trials: 5, ViolatedUnproductive: 5}, Counts{Trials: 5, ViolatedUnproductive: 5}, Unverified},
	}
	for _, tc := range cases {
		if got, reason := Classify(tc.seq, tc.con); got != tc.want {
			t.Errorf("%s: got %s (%s), want %s", tc.name, got, reason, tc.want)
		}
	}
	if Worst(NoViolationFound, Unverified, Violated, NeedsReview) != Violated || Worst() != NoViolationFound {
		t.Error("Worst ordering")
	}
	if Violated.ExitCode() != 1 || NeedsReview.ExitCode() != 2 || Unverified.ExitCode() != 3 || NoViolationFound.ExitCode() != 0 {
		t.Error("exit codes")
	}
}
