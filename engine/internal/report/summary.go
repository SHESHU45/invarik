package report

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// PrintSummary writes the human-readable verdict block for one run.
func PrintSummary(w io.Writer, r *Run, evidencePath string) {
	fmt.Fprintf(w, "\n%s  →  %s   (%s, %d trials per mode)\n", r.Scenario, r.Verdict, r.Duration.Round(10*time.Millisecond), r.Trials)
	for _, g := range r.Groups {
		for _, iv := range g.Invariants {
			fmt.Fprintf(w, "  %-34s n=%-3d %-22s seq %d/%d violated (%d productive) · conc %d/%d violated (%d productive)\n",
				iv.ID, g.N, iv.Verdict, iv.Sequential.Violated, iv.Sequential.Trials, iv.Sequential.Productive,
				iv.Concurrent.Violated, iv.Concurrent.Trials, iv.Concurrent.Productive)
		}
	}
	for _, g := range r.Groups {
		for _, iv := range g.Invariants {
			if iv.Verdict == "NO_VIOLATION_FOUND" {
				continue
			}
			fmt.Fprintf(w, "  · %s (n=%d): %s\n", iv.ID, g.N, iv.Reason)
			if iv.Example != nil {
				fmt.Fprintf(w, "      example: %s trial %d · %s\n", iv.Example.Mode, iv.Example.Trial, varsLine(iv.Example.Vars))
				for _, row := range iv.Example.Rows {
					fmt.Fprintf(w, "      violating row: %s\n", rowLine(row))
				}
			}
		}
	}
	for _, g := range r.Groups {
		for _, set := range []struct {
			mode   string
			trials []Trial
		}{{"seq ", g.Sequential}, {"conc", g.Concurrent}} {
			if line := requestLine(set.trials); line != "" {
				fmt.Fprintf(w, "  requests n=%-3d %s  %s\n", g.N, set.mode, line)
			}
			if failed, first := setupFailures(set.trials); failed > 0 {
				fmt.Fprintf(w, "  setup failed n=%d %s in %d/%d trials; first: %s\n", g.N, strings.TrimSpace(set.mode), failed,
					len(set.trials), first)
			}
		}
	}
	if evidencePath != "" {
		fmt.Fprintf(w, "  evidence: %s\n", evidencePath)
	}
}

// requestLine summarises burst outcomes: status histogram, success count, spread.
func requestLine(trials []Trial) string {
	hist := map[string]int{}
	ok, total := 0, 0
	var spreads []time.Duration
	for _, tr := range trials {
		if tr.SetupError != "" {
			continue
		}
		for _, rq := range tr.Burst {
			total++
			key := fmt.Sprint(rq.Status)
			if rq.Status == 0 {
				key = "transport-error"
			}
			hist[key]++
			if rq.OK {
				ok++
			}
		}
		spreads = append(spreads, tr.Spread)
	}
	if total == 0 {
		return ""
	}
	keys := make([]string, 0, len(hist))
	for k := range hist {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s×%d", k, hist[k])
	}
	line := fmt.Sprintf("%d/%d ok · %s", ok, total, strings.Join(parts, " "))
	if len(spreads) > 0 && spreads[len(spreads)-1] > 0 {
		sort.Slice(spreads, func(a, b int) bool { return spreads[a] < spreads[b] })
		line += fmt.Sprintf(" · send spread p50 %s max %s", spreads[len(spreads)/2].Round(time.Microsecond),
			spreads[len(spreads)-1].Round(time.Microsecond))
	}
	return line
}

func setupFailures(trials []Trial) (int, string) {
	n, first := 0, ""
	for _, tr := range trials {
		if tr.SetupError != "" {
			n++
			if first == "" {
				first = tr.SetupError
			}
		}
	}
	return n, first
}

func varsLine(vars map[string]any) string {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		if k != "before" && k != "trial" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", k, vars[k]))
	}
	if b, ok := vars["before"].(map[string]any); ok && len(b) > 0 {
		parts = append(parts, fmt.Sprintf("before=%v", b))
	}
	return strings.Join(parts, " ")
}

func rowLine(row map[string]any) string {
	keys := make([]string, 0, len(row))
	for k := range row {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%v", k, row[k])
	}
	return "{" + strings.Join(parts, ", ") + "}"
}
