package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"invarik/engine/internal/report"
	"invarik/engine/internal/runner"
	"invarik/engine/internal/spec"
	"invarik/engine/internal/verdict"
)

func cmdRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	trials := fs.Int("trials", 0, "trials per mode (default: the scenario's, usually 20)")
	actorsFlag := fs.String("actors", "", "comma-separated actor counts, overrides burst.actors (e.g. 2,5)")
	timeout := fs.Duration("timeout", 30*time.Second, "per-request HTTP timeout")
	outDir := fs.String("out", ".invarik/runs", "directory for run evidence (run.json per scenario)")
	quiet := fs.Bool("quiet", false, "no live progress, summary only")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "invarik run: give at least one scenario file or directory")
		return exitUsage
	}
	var actors []int
	if *actorsFlag != "" {
		for _, p := range strings.Split(*actorsFlag, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil || n < 2 {
				fmt.Fprintf(stderr, "invarik run: --actors needs integers >= 2, got %q\n", p)
				return exitUsage
			}
			actors = append(actors, n)
		}
	}
	files, err := expand(fs.Args())
	if err != nil || len(files) == 0 {
		fmt.Fprintln(stderr, "invarik run: no scenario files found", err)
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var progress io.Writer = stdout
	if *quiet {
		progress = nil
	}
	exit, kinds := exitOK, []verdict.Kind{}
	for _, f := range files {
		sc, issues := spec.Load(f, spec.LoadOptions{CheckEnv: true})
		if issues.HasErrors() {
			for _, is := range issues {
				if is.Severity == spec.Error {
					fmt.Fprintln(stderr, is.String())
				}
			}
			fmt.Fprintf(stderr, "%s: not run (fix the errors above; `invarik validate --check-env` shows them too)\n", f)
			exit = verdict.ExitError
			continue
		}
		run, err := runner.Run(ctx, sc, runner.Options{Trials: *trials, Actors: actors, Timeout: *timeout, Progress: progress})
		if err != nil {
			fmt.Fprintf(stderr, "%s: could not run: %v\n", f, err)
			exit = verdict.ExitError
			continue
		}
		dir := filepath.Join(*outDir, run.RunID+"-"+sc.Name)
		path, werr := run.Write(dir)
		if werr != nil {
			fmt.Fprintf(stderr, "%s: writing evidence: %v\n", f, werr)
			path = ""
		}
		report.PrintSummary(stdout, run, path)
		kinds = append(kinds, run.Verdict)
	}
	if exit == verdict.ExitError {
		return exit
	}
	return verdict.Worst(kinds...).ExitCode()
}
