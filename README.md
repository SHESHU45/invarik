# Invarik

**Invarik checks that an app never breaks its own rules when many people click at the same moment.**

Apps have rules: a seat is sold once, a coupon is used once, a payment is credited once. When requests arrive
together (double-clicks, retries, payment webhooks, background jobs), apps often break those rules, and normal tests
never see it because they run one request at a time. Invarik writes the rules down as database checks, fires
requests at the app at the exact same instant, compares the result with a one-at-a-time run, and reports either
"the rule held" or the rows that prove it broke.

New here? Read [docs/EXPLAINER.md](docs/EXPLAINER.md) (plain language, with diagrams) or the short PDF
[docs/Invarik_Simple_Version.pdf](docs/Invarik_Simple_Version.pdf).

## Status

Early stage. Engine milestones **M0 + M1 are done**: `invarik validate` and `invarik run` work on single-step
scenarios, proven by 11 acceptance cases against a deliberately buggy test app. **M2** (step groups, per-actor setup,
mixed roles, `exec`) is next. See [docs/STATUS.md](docs/STATUS.md).

## What's in this repository

| Folder | What |
| :--- | :--- |
| [`engine/`](engine/) | The Go command-line tool, its guinea-pig `testapp`, and RaceBench scenarios. Start with [engine/README.md](engine/README.md). |
| [`docs/`](docs/) | Strategy review, engine plan, status/handoff, explainers, market research. |
| [`spike/`](spike/) | Phase 1 experiments: hand-written harnesses and reports for alf.io, Medusa, Lago and Saleor. The third-party app clones themselves are not committed. |

## Quick start (engine)

Needs Go 1.27+ and Docker.

```bash
cd engine
make test         # vet + gofmt + unit tests
make testapp-up   # buggy app :18081, fixed app :18082, Postgres :55440
make demo         # run the example scenarios against the buggy app
make testapp-down
```

## Verdicts

| Verdict | Meaning |
| :--- | :--- |
| `NO_VIOLATION_FOUND` | Many concurrent trials; the rule always held. |
| `VIOLATED` | Held one at a time, broke under concurrency: a real race. |
| `INVARIANT_NEEDS_REVIEW` | Broke even one at a time: the rule (or plain logic) is wrong, not a race. |
| `UNVERIFIED` | The test never really ran (e.g. auth failed). Never counted as a pass. |

## License

No license has been chosen yet, so all rights are reserved for now.
