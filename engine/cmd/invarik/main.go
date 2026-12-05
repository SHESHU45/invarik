// Command invarik attacks a running app with concurrent requests and judges the resulting state with SQL
// invariants. M0 ships `validate`; `run` and `replay` arrive in M1 and M5 (docs/engine_plan.md §7).
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"invarik/engine/internal/spec"
)

var version = "0.0.0-m0"

// Exit codes (docs/engine_plan.md §5). validate uses 0 (ok), 1 (errors), 64 (usage).
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 64
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "validate":
		return cmdValidate(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "invarik", version)
		return exitOK
	case "help", "--help", "-h":
		usage(stdout)
		return exitOK
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "replay", "report":
		fmt.Fprintf(stderr, "invarik %s: not implemented yet (planned for M5)\n", args[0])
		return exitUsage
	default:
		fmt.Fprintf(stderr, "invarik: unknown command %q\n\n", args[0])
		usage(stderr)
		return exitUsage
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `invarik — prove your data rules hold under concurrent traffic

Usage:
  invarik run [--trials N] [--actors 2,5] [--timeout 30s] [--out .invarik/runs] [--quiet] <scenario.yaml | dir>...
  invarik validate [--check-env] [--quiet] <scenario.yaml | dir>...
  invarik version

Commands:
  run        attack the app: sequential oracle + concurrent bursts, judge SQL invariants, write run.json evidence
  validate   check scenario files (schema, variables, SQL safety, secrets hygiene) without contacting the app
  replay     (M5) re-run one recorded trial

Exit codes (run): 0 NO_VIOLATION_FOUND · 1 VIOLATED · 2 INVARIANT_NEEDS_REVIEW · 3 UNVERIFIED · 4 could not run · 64 usage

`)
}

func cmdValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	checkEnv := fs.Bool("check-env", false, "require every ${VAR} to be set and validate the resolved target")
	quiet := fs.Bool("quiet", false, "print errors only (no warnings, no summary)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "invarik validate: give at least one scenario file or directory")
		return exitUsage
	}
	files, err := expand(fs.Args())
	if err != nil {
		fmt.Fprintln(stderr, "invarik validate:", err)
		return exitUsage
	}
	if len(files) == 0 {
		fmt.Fprintln(stderr, "invarik validate: no scenario files found (*.yaml, *.yml; step-group files are skipped)")
		return exitUsage
	}

	errs, warns, bad := 0, 0, 0
	for _, f := range files {
		_, issues := spec.Load(f, spec.LoadOptions{CheckEnv: *checkEnv})
		fileErr := false
		for _, is := range issues {
			if is.Severity == spec.Error {
				errs++
				fileErr = true
			} else {
				warns++
				if *quiet {
					continue
				}
			}
			fmt.Fprintln(stdout, is.String())
		}
		if fileErr {
			bad++
		}
	}
	if !*quiet {
		fmt.Fprintf(stdout, "%d file(s) checked: %d with errors, %d error(s), %d warning(s)\n", len(files), bad, errs, warns)
	}
	if errs > 0 {
		return exitError
	}
	return exitOK
}

// expand turns directory arguments into the scenario files they contain (recursively). Files whose top-level key is
// `groups:` are step-group files and are validated through the scenarios that include them.
func expand(args []string) ([]string, error) {
	var out []string
	for _, a := range args {
		info, err := os.Stat(a)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			out = append(out, a)
			continue
		}
		err = filepath.WalkDir(a, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" && p != a {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(p)
			if (ext == ".yaml" || ext == ".yml") && !spec.IsGroupFile(p) {
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}
