# Invarik minimal engine — Phase 2 plan

Date: 2026-11-26. Status: **M0 and M1 done (2026-11-26); M2 next.** See §11 for notes. Handoff: `docs/STATUS.md`. Builds on five hand-written spikes
(`spike/REPORT*.md`): alf.io and Medusa known-bug repros, and unknown-bug hunts on Medusa 2.23.0, Lago v1.57.0 and
Saleor 3.23.50 (23 scenarios, 5 concurrency violations, 1 transient false positive caught).

## 1. What the engine must do (one paragraph)
Given a running app, a Postgres connection and a scenario file, Invarik builds per-actor state through the app's own
API, fires one step from many actors at the same instant, waits until the app has settled, and checks SQL invariants.
It runs the **same** scenario **sequentially** (the oracle) and **concurrently**, and reports VIOLATED only when the
invariant holds sequentially and breaks concurrently. Every claim ships with evidence: trial IDs, HTTP outcomes,
violating rows and a replay command.

This is exactly the loop the hand harnesses ran 5 times. The engine replaces ~600 lines of bespoke Go per app with a
YAML file per scenario.

## 2. Requirements, each traced to a spike
| # | Requirement | Why (evidence) |
| :--- | :--- | :--- |
| R1 | **Differential verdicts**: sequential oracle + concurrent run per scenario | Every finding needed it for cause attribution; the alf.io reservation stage overran sequentially *by design* |
| R2 | **Quarantine invariants that fail sequentially** ("INVARIANT_NEEDS_REVIEW"), never report them | Saleor: 2 of 3 first-draft invariants were wrong; the sequential run exposed one instantly |
| R3 | **UNVERIFIED guard**: no attacked request succeeded, or the invariant saw no rows (non-vacuity) | alf.io false green (CSRF); Medusa vacuous reservation invariant; Saleor gift card total net of the card |
| R4 | **Setup steps per actor with captures** (JSONPath from responses, SQL lookups), then one burst | All 5 spikes: create cart → add item → pay → burst |
| R5 | **Mixed pairs (A ‖ B) and same-op (A ‖ A)**, with **both send orders** and a **delay sweep** | Medusa cancel ‖ fulfill (14/20 vs 10/20 by order); storefront needed 0–150 ms sweeps |
| R6 | **Configurable success predicate per step** (HTTP status *and* body checks) | Saleor GraphQL returns 200 with `errors`; Lago 422s; Medusa 400s |
| R7 | **Before/after snapshots**: invariants over **effects** (stock delta, money delta, rows created) | Medusa receive_dup was invisible in the return row; Saleor's voucher counter under-reported 2.5× |
| R8 | **Quiescence before judging** + re-check; classify "transient, healed in X s" separately | Lago paid ‖ failed: 12/20 "violations" healed by a Sidekiq retry ~30 s later |
| R9 | **Availability side**: error rate under contention, 5xx/deadlock/timeouts, status divergence seq vs conc | Medusa fixed version: 240/400 500s; Saleor deadlocks 10/10; Lago upsert 200 vs 422 |
| R10 | **Evidence + replay**: per-trial JSON, markdown report, `invarik replay <run> --trial k` | Needed to write every upstream draft |
| R11 | **Secrets out of scenario files** (env vars / files), never echoed | Local creds in `.pw_*`, `.admin_creds`, `.env`, `.app_token` |
| R12 | **Fixtures by API or SQL** (e.g. set stock to exactly 1) | Medusa oversell, Saleor oversell: scarcity had to be set right before the burst |
| R13 | **Fast to author**: a new scenario in < 15 min once the API is understood | Hand harness scenarios took 10–20 min each, mostly boilerplate |

## 3. Scope

**In (minimal engine):** single Go binary; REST and GraphQL over HTTP; Postgres invariants; YAML scenarios; local or
CI use against a test environment; Markdown + JSON evidence; exit codes for CI; replay.

**Out (later, deliberately):**
- LLM invariant/scenario proposer (Phase 2b; only proposes, never judges).
- Static "decision-before-lock" scanner for ranking targets (Phase 2b).
- Framework adapters (Medusa/Saleor/Lago auto-setup) and the invariant registry service.
- GitHub App / PR comments, hosted runs, production monitoring, non-Postgres stores.
- Booting the app: the user's compose / CI brings the app up; Invarik only attacks and judges.

## 4. Scenario spec (YAML)
Deliberately boring: steps, captures, a burst and invariants. Templating is `{{ .var }}` (Go `text/template`), with
built-ins `{{ .actor }}`, `{{ .trial }}`, `{{ uniq }}`.

```yaml
# scenarios/medusa/fulfill_dup.yaml — reproduces the Medusa duplicate-fulfillment finding
name: medusa.fulfill_dup
description: Same 1-unit item fulfilled N times concurrently must ship at most once.
target:
  base_url: ${MEDUSA_URL}               # env var, never a literal secret
  db: ${MEDUSA_DB_DSN}                  # read-only role is enough for invariants
auth:
  admin: { header: Authorization, value: "Bearer ${MEDUSA_ADMIN_TOKEN}" }
  store: { header: x-publishable-api-key, value: "${MEDUSA_PK}" }

setup:                                   # runs once per trial (shared), before the burst
  - use: medusa.place_order              # reusable step group (see §4.2)
    capture: { order_id: order_id, item_id: item_id, location_id: location_id, variant_id: variant_id }
  - snapshot:                            # before-values for effect invariants (R7)
      stocked: "select il.stocked_quantity from inventory_level il join product_variant_inventory_item p
                on p.inventory_item_id = il.inventory_item_id where p.variant_id = :variant_id
                and il.location_id = :location_id"

burst:
  actors: [2, 5]                         # run each N
  step:
    request: { auth: admin, method: POST, path: "/admin/orders/{{ .order_id }}/fulfillments",
               json: { items: [{ id: "{{ .item_id }}", quantity: 1 }], location_id: "{{ .location_id }}" } }
    success: { status: 2xx }

settle: { strategy: db_stable, timeout: 10s }   # R8

invariants:
  - id: one_fulfillment
    provenance: TEAM_LOCKED
    must_be_empty: |                      # violating rows; must return 0 rows
      select sum(fi.quantity) as fulfilled from order_fulfillment ofl
      join fulfillment f on f.id = ofl.fulfillment_id and f.canceled_at is null and f.deleted_at is null
      join fulfillment_item fi on fi.fulfillment_id = f.id and fi.deleted_at is null
      where ofl.order_id = :order_id having sum(fi.quantity) > 1
    witness: "select 1 from order_fulfillment where order_id = :order_id"   # non-vacuity (R3)
  - id: stock_deducted_once
    must_be_empty: |
      select :before.stocked - il.stocked_quantity as deducted from inventory_level il ...
      where :before.stocked - il.stocked_quantity > 1

trials: 20
```

Mixed pairs (R5) replace `step` with `roles`:
```yaml
burst:
  roles:
    - { name: cancel,  count: 1, request: { auth: admin, method: POST, path: "/admin/orders/{{ .order_id }}/cancel" } }
    - { name: fulfill, count: 1, request: { ... } }
  orders: both                 # run cancel-first and fulfill-first
  sweep: [0ms, 5ms, 20ms, 50ms, 150ms]   # delay applied to the second role
```

GraphQL (R6) is the same step with a body predicate:
```yaml
request: { method: POST, path: /graphql/, graphql: { query: "mutation($id: ID!) { checkoutComplete(id: $id) { order { id } errors { code } } }",
           variables: { id: "{{ .checkout_id }}" } } }
success: { status: 200, jsonpath_empty: "$.data.checkoutComplete.errors", jsonpath_absent: "$.errors" }
```

### 4.1 Per-actor setup
`setup_per_actor:` runs once per actor before the burst (N carts for oversell, N checkouts for the voucher limit);
captures are indexed by actor (`{{ .checkout_id }}` resolves to the actor's own value inside the burst).

### 4.2 Reusable step groups
`steps/medusa.yaml` defines `medusa.place_order`, `saleor.ready_checkout`, etc. Groups are plain YAML, are versioned
alongside scenarios, and become the seed of framework adapters later.

## 5. Verdicts (per scenario × N × order × delay)
| Verdict | Rule | Exit code |
| :--- | :--- | :--- |
| `VIOLATED` | sequential: 0 violating trials (with ≥ 1 productive trial) AND concurrent: ≥ 1 violating trial that **persists after settle** | 1 |
| `TRANSIENT` | concurrent violation seen at the first check but gone after settle (report heal time) | 0 (warn) |
| `INVARIANT_NEEDS_REVIEW` | the invariant fails sequentially: either the rule is wrong or it's a logic/policy bug. Never reported as a race | 2 |
| `NO_VIOLATION_FOUND` | all productive trials hold; report trial count, N values, orders and delays covered | 0 |
| `UNVERIFIED` | no productive trial (no success, or the witness query saw nothing) | 3 |

Every verdict also carries **warnings** (R9): error rate under contention by class (5xx, deadlock, timeout, 409/422),
and **status divergence** (the sequential vs concurrent outcome histograms differ for the same request).

## 6. Architecture (Go, single binary)
```
engine/
  cmd/invarik/            CLI: run, replay, validate, report
  internal/spec/          YAML schema, validation, step groups, templating, env/secret resolution
  internal/driver/        HTTP client (REST + GraphQL), auth injection, success predicates, JSONPath captures
  internal/burst/         barrier release, roles, per-role delay, send-spread measurement
  internal/runner/        trial loop: setup → snapshot → burst → settle → judge; sequential vs concurrent; orders; sweeps
  internal/invariant/     read-only tx, named params (:x, :before.x), witness/non-vacuity, violating-row capture
  internal/settle/        strategies: fixed, db_stable (watched queries unchanged for T), queue_drained (Redis: Sidekiq/Celery/BullMQ)
  internal/verdict/       classification of §5, warnings, aggregation
  internal/report/        run.json (full evidence) + report.md; replay
  testapp/                tiny Go + Postgres guinea pig with bug flags (engine's own fast CI)
  racebench/              scenarios for alf.io, Medusa, Lago, Saleor + expected verdicts (acceptance suite)
```
Dependencies: `pgx/v5`, `gopkg.in/yaml.v3`, a JSONPath lib, `go-redis` (queue_drained only). No web framework, no DB for
results (files only).

Design rules:
- **The engine never writes to the app DB during judging.** Invariants run in `BEGIN READ ONLY`. SQL fixtures (R12) are
  a separate, explicit `sql:` step type, flagged in the report.
- **Safety rail:** refuse to run unless the target host is local/private or listed in `allowed_hosts` in the config. It
  generates bursts by design; it must never be pointed at someone else's production.
- **Determinism where possible:** seedable `{{ uniq }}`, recorded send offsets, full request/response capture (with
  secret redaction) for replay.

## 7. Milestones (each ends with a demo and its own acceptance test)
| M | Deliverable | Acceptance |
| :--- | :--- | :--- |
| **M0** (1–2 days) | Module skeleton, spec parser + `invarik validate`, testapp with 3 bug flags (check-then-act limit, duplicate create, async double-credit) | `validate` catches schema errors with line numbers; testapp boots in CI via compose |
| **M1** (2–3 days) | driver + burst + single-step scenario + SQL invariant + sequential/concurrent + verdicts (VIOLATED / NO_VIOLATION_FOUND / UNVERIFIED) | testapp: bug flag on ⇒ VIOLATED 20/20 at n=2; off ⇒ NO_VIOLATION_FOUND 0/20; broken auth ⇒ UNVERIFIED |
| **M2** (3 days) | setup + per-actor setup + captures + step groups; roles, both orders, delay sweep; SQL fixtures | RaceBench: Medusa fulfill_dup, receive_dup, cancel ‖ fulfill reproduce at hand-harness rates (±15 pts) |
| **M3** (2–3 days) | before/after snapshots, witness queries, INVARIANT_NEEDS_REVIEW quarantine, GraphQL predicates | RaceBench: Saleor voucher_limit + oversell VIOLATED; gift card NO_VIOLATION_FOUND; the vacuous gift card draft invariant ⇒ UNVERIFIED; the "undiscounted" draft ⇒ NEEDS_REVIEW |
| **M4** (2–3 days) | settle strategies (fixed, db_stable, queue_drained for Sidekiq) + TRANSIENT | RaceBench: Lago paid ‖ failed ⇒ TRANSIENT (not VIOLATED); the Lago hold scenarios ⇒ NO_VIOLATION_FOUND; testapp async bug ⇒ VIOLATED |
| **M5** (2–3 days) | report.md + run.json, warnings (error rate, divergence), `replay`, exit codes, GitHub Action wrapper | Any RaceBench violation replays from run.json; the report alone is enough to write an upstream issue |

≈ 2.5–3 weeks of focused work. Order matters: M1 proves the core loop on a toy before any real app; M2–M4 each
retire one spike lesson against real evidence.

## 8. Phase 2 exit criteria (go/no-go for design-partner pilots)
1. **RaceBench agreement:** the engine reproduces all 5 hunt violations and the 2 known-bug repros (alf.io, Medusa
   #15360) at ≥ 80% of the hand-harness rate, and returns NO_VIOLATION_FOUND on every hold scenario and fixed version.
2. **Zero false VIOLATED** across the whole RaceBench at 20 trials (TRANSIENT and NEEDS_REVIEW don't count as false).
3. **Authoring time:** a new scenario for an app already in RaceBench in ≤ 15 min (measured on 3 new scenarios).
4. **Runtime:** ≤ 3 min per scenario for 20 trials × (seq + conc) at n=2, on a laptop.
5. **Docs:** a stranger can run RaceBench Medusa from the README in ≤ 30 min.

## 9. Risks and how the plan handles them
| Risk | Mitigation |
| :--- | :--- |
| YAML becomes a bad programming language | Keep logic in SQL + step groups; escape hatch `exec:` step (run a script) instead of growing the DSL |
| Invariants are hard to write (the real bottleneck) | Quarantine + witness checks make bad invariants loud; Phase 2b adds AI proposals checked against the oracle |
| Flaky verdicts (timing) | Report rates, not single outcomes; sweeps; recorded spread; a VIOLATED needs persistence after settle |
| Running against shared envs | Host allowlist, read-only judging, explicit SQL-fixture flag |
| RaceBench stacks are heavy for CI | testapp covers engine CI; RaceBench runs nightly / on demand |

## 10. Decisions (defaults chosen; change any before M0)
1. **Scenario format: YAML** (CI-friendly, reviewable, AI-generatable) with an `exec:` escape hatch, instead of a Go DSL.
2. **Repo layout:** `engine/` as its own Go module in this folder; spikes stay as reference and are not imported.
3. **Guinea pig:** tiny Go testapp for engine CI (the original Phase 3 app, shrunk); real apps live in RaceBench.
4. **License / open-core: undecided — founder decision.** Recommendation: open-source the engine + RaceBench
   (distribution, trust, HN launch), keep the invariant registry, hosted CI gate and agent guardrail commercial.
   Not needed until the first public push.
5. **Upstream filing** of the 3 apparently-new findings is still pending and independent of this plan. Filing them
   before the RaceBench launch strengthens credibility.

## 11. Progress log

### M0 — done 2026-11-26 (`engine/`, Go module `invarik/engine`)
**Acceptance met:**
- `invarik validate` reports schema and semantic errors as `file:line:col: error: message (at path)`; 29 table-driven
  cases pin message *and* line (unknown fields with "did you mean", undefined `{{ .var }}` / `:param` with
  suggestions, read-only SQL incl. writes hidden in CTEs, safety rail, one-actor bursts, step/roles conflicts, group
  outputs, multiple documents, …). Exit codes 0 / 1 / 64.
- testapp boots via compose in **26 s** (image build included): buggy :18081, fixed :18082, Postgres :55440.
  Integration test, 3 runs: `limit` 8/10, `dupcreate` 10/10, `doublecredit` 10/10 concurrent at n=2 (natural timing,
  no sleeps); every sequential control 0/10; fixed instance 0/60.
- 6 example scenarios validate clean: testapp ×3, RaceBench Medusa fulfill_dup + cancel_vs_fulfill (with a shared
  `steps.yaml` group file), Saleor voucher_limit (GraphQL, per-actor setup).

**Changes to the plan found while building:**
1. **New step kind `set`** (define per-trial variables from templates). Writing the duplicate-account scenario showed
   there was no way to share one fresh value across all actors; `{{ uniq }}` alone gives each actor a different value
   and nothing races. The hand harnesses always had this (`uid()` per trial).
2. **Per-actor variables are arrays in invariants** (`= any(:checkout_token)`), scalars inside the burst. Needed for
   the Saleor and oversell shapes.
3. **The validator already catches the spike-class mistakes:** while porting the Saleor scenario it flagged an
   undefined `:checkout_pk` (suggesting `checkout_id`) — the same class of invariant bug I made by hand in the spike.
4. **Guinea-pig rates are not 100%** at natural timing (`limit` ~80%). That's realistic, and it's why the engine must
   report rates over trials, never a single outcome. CI threshold for the guinea pig: ≥ 50%.

**Not done in M0 (by design):** no CI workflow yet (this folder isn't a git repo); `run`/`replay` print "not
implemented". JSONPath support is a declared subset (`$.a.b`, `[n]`, `[*]`), implemented in M1.

### M1 — done 2026-11-26
**Delivered:** `invarik run` (shared setup with `set`/`request`/`sql`/`snapshot`, same-operation bursts, `fixed` and
`db_stable` settle, differential verdicts, console summary, `run.json` evidence, exit codes 0/1/2/3/4/64). New packages:
`runner`, `driver`, `burst`, `sqlrun`, `verdict`, `report`, `tmpl`, `jsonpath`, each with unit tests.

**Acceptance (automated, `make acceptance`, 11 cases, all pass):**
| Case | Result |
| :--- | :--- |
| buggy coupon_limit / account_dup / topup_double_credit | VIOLATED (seq 0/10; conc 9/10, 9/10, 10/10 at n=2) |
| fixed, same three | NO_VIOLATION_FOUND (0/10 everywhere, all productive) |
| wrong API key | UNVERIFIED (401 on every request; never a pass) |
| async double-credit judged without settle | UNVERIFIED (witness saw no credit yet) |
| invariant SQL error | run fails loudly with the table name (exit 4) |
| unsupported feature (per-actor setup) / public target | refused with a clear error |
By hand at 20 trials: buggy 18–20/20 concurrent at n=2, 20/20 at n=5; full scenario runs take 0.2–0.3 s (sync bugs) and ~1 min
per N (async bug, dominated by the 1 s settle window). Evidence files checked: no secret values.

**What building it taught (changes to the plan):**
1. **Warm the connection pool before bursts.** Concurrent trial 1 never violated: the first burst paid TCP setup per
   actor, which spread the requests apart. Pre-opening N keep-alive connections raised the coupon rate from ~80%
   (hand harness) to 95–100%. The spikes had this blind spot too; their rates were probably understated.
2. **Only productive trials count, in both directions.** Judging the async bug without settle first produced
   INVARIANT_NEEDS_REVIEW (the wallet "grew by 0" in the sequential run). A violation in a trial whose witness saw
   nothing is not evidence; it's now counted separately and explained ("judged before the effect landed? add settle").
3. **Bookkeeping invariants miss double effects.** `balance-matches-ledger` held on the double-credit bug (balance and
   ledger both doubled); the effect invariant `wallet-grew-by-topup-amount` caught it 20/20. Same lesson as the Saleor
   voucher counter. Candidate validator hint for M3: warn when every invariant compares the app's own tables to each
   other and none compares against a known input (a captured amount, a limit, a `:before` value).
4. **A broken invariant must abort, not degrade.** An invariant query error now fails the run instead of becoming
   "unproductive", which would have hidden a scenario bug behind UNVERIFIED.
