# Invarik engine

Invarik attacks a running app with concurrent requests and judges the resulting database state with SQL invariants.
It runs every scenario **sequentially** (the oracle) and **concurrently**, and reports a violation only when the rule
holds sequentially and breaks concurrently. Plan and rationale: [`../docs/engine_plan.md`](../docs/engine_plan.md).
Project status and handoff: [`../docs/STATUS.md`](../docs/STATUS.md).

**Status: M1.** `invarik run` attacks single-step scenarios (shared setup, same-operation bursts, `fixed`/`db_stable`
settle) and returns differential verdicts with `run.json` evidence. Step groups, per-actor setup, mixed roles and
sweeps arrive in M2 (the runner refuses them with a clear message until then).

## Layout
```
cmd/invarik/          CLI: run, validate, version
internal/spec/        scenario format: types, strict YAML loading with positions, semantic validation
internal/runner/      trial loop: setup → burst → settle → judge; sequential oracle then concurrent
internal/driver/      HTTP/GraphQL requests, success predicates, JSONPath captures, redaction, connection warm-up
internal/burst/       barrier release and send-spread measurement
internal/sqlrun/      :param binding, read-only REPEATABLE READ judging
internal/verdict/     differential classification and exit codes
internal/report/      run.json evidence model and console summary
testapp/              guinea pig: Go + Postgres API with 3 switchable concurrency bugs (engine CI target)
testapp/scenarios/    scenarios for the testapp (coupon limit, duplicate account, double credit)
racebench/            scenarios reproducing real findings (Medusa 2.23.0, Saleor 3.23.50) — acceptance suite
```

## Quick start
```bash
make test          # vet + gofmt check + unit tests
make validate      # validate every example scenario
make testapp-it    # boot the guinea pig (buggy :18081, fixed :18082) and prove its bugs reproduce
make acceptance    # the engine against the guinea pig: 11 cases (VIOLATED / NO_VIOLATION_FOUND / UNVERIFIED / errors)
make demo          # invarik run testapp/scenarios against the buggy instance
```

## Verdicts and exit codes (`invarik run`)
| Verdict | Meaning | Exit |
| :--- | :--- | :--- |
| `NO_VIOLATION_FOUND` | every productive concurrent trial held | 0 |
| `VIOLATED` | held in the sequential oracle, broke concurrently | 1 |
| `INVARIANT_NEEDS_REVIEW` | breaks even sequentially: the rule or the app logic is wrong, not a race | 2 |
| `UNVERIFIED` | no productive trial (nothing succeeded, the witness saw nothing, or judged before the effect landed) | 3 |
| could not run | bad env, unreachable DB/target, invalid scenario, invariant SQL error | 4 |

A trial is *productive* when setup succeeded, at least one burst request met its success predicate, and the
invariant's witness returned rows. Only productive trials count as evidence, in either direction.

## Scenario format in one screen
```yaml
name: testapp.coupon_limit
target: { base_url: ${TESTAPP_URL}, db: ${TESTAPP_DB} }     # secrets/URLs come from the environment
setup:                                                     # once per trial
  - request: { method: POST, path: /coupons, json: { code: "c-{{ uniq }}", limit: 1 } }
    capture: { code: $.code }                              # JSONPath into the response
burst:                                                     # fired by N actors at the same instant
  actors: [2, 5]
  step:
    request: { method: POST, path: "/coupons/{{ .code }}/redeem", json: { user: "user-{{ .actor }}" } }
    success: { status: "200" }
invariants:                                                # must return 0 rows
  - id: redemptions-within-limit
    must_be_empty: select ... having count(r.id) > c.usage_limit
    witness: select 1 from redemptions where code = :code  # proves the trial exercised the code path
```
Step kinds: `set` (define variables), `use` (step group), `request`, `sql` (fixture or lookup), `snapshot` (before-values,
used as `:before.name`), `exec` (escape hatch). Mixed operations use `burst.roles` with `orders: both|all` and
`sweep: [0ms, 5ms, …]`. Per-actor state goes in `setup_per_actor` (those variables are arrays in invariants:
`= any(:checkout_token)`). `settle` waits for async work (`fixed`, `db_stable`, `queue_drained`).

## What `validate` checks
- Schema: unknown fields (with "did you mean"), types, durations, status patterns, one action per step.
- Variables: every `{{ .var }}` and SQL `:param` is defined earlier (captures, `set`, snapshots, group outputs);
  `actor` only where actors exist.
- SQL safety: invariants, witnesses, snapshots and settle queries must be single read-only statements.
- Safety rail: the target must be local/private unless listed in `target.allowed_hosts`.
- Hygiene warnings: literal secrets in auth/DSN, invariants without a witness, GraphQL mutations without a
  payload-error check.

Exit codes: 0 ok (warnings allowed), 1 errors, 64 usage.

## The guinea pig
| Bug flag | Shape | Observed (n=2, natural timing) |
| :--- | :--- | :--- |
| `limit` | coupon: load, count, compare, insert | ~80% of trials |
| `dupcreate` | account upsert: select, then insert; no unique index | 100% |
| `doublecredit` | "paid" webhook: check status, enqueue credit job; async worker | 100% (after settle) |

Sequential controls hold 0/10 on both instances; the fixed instance (:18082) never violates.
