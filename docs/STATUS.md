# Invarik — status and handoff (2026-11-26)

**Start here when resuming.** Work paused after engine milestone **M1**; the next step is **M2**. This page links to
everything else; nothing here requires the earlier chat.

---

## 1. Where things stand (one screen)

| Area | State | Detail |
| :--- | :--- | :--- |
| Idea & strategy | **Concept v2 agreed**: system of record for business-rule invariants, enforced on every change (human or AI). Wedge: concurrency/idempotency gate for Postgres APIs that move money or inventory. | `docs/invarik_startup_review.md` (top section + §0–12d) |
| Market research | Done (4 agent reports). Reddit/SO/LinkedIn were unreachable for agents → manual pass still yours. | `docs/research/01–04_*.md` |
| Customer discovery (Phase 0) | **Not started.** Interview script ready. | `docs/phase0_wedge.md` §5 |
| Real-app spikes (Phase 1) | **Done, gate passed.** 2 known-bug repros + 3 unknown-bug hunts. | `spike/REPORT*.md` |
| Engine (Phase 2) | **M0 + M1 done.** `invarik validate` and `invarik run` work on single-step scenarios. **M2 next.** | `docs/engine_plan.md` (§7 milestones, §11 progress log), `engine/README.md` |
| Upstream bug reports | **Drafted, not filed** (your decision). | see §4 |
| Git / CI | **Done (2026-12-05).** Public repo https://github.com/SHESHU45/invarik (branch `main`). CI (`.github/workflows/engine.yml`) runs vet + gofmt + unit tests + scenario validation, then the testapp self-test and M1 acceptance in Docker. App clones, binaries and local credentials are git-ignored. | `README.md`, `.gitignore` |

## 2. Evidence collected so far

**Known-bug reproductions (Phase 1 gate):**
- alf.io CVE-2024-45300 (promo-code limit): 20/20 repro at n=2, 0 false positives on the fixed version, setup 22 min. `spike/REPORT.md`
- Medusa #15360 (duplicate promotion adjustments): 20/20 at n=2, 0 FPs, setup ~9 min. `spike/REPORT_medusa.md`

**Unknown-bug hunts (23 scenarios, 5 concurrency violations, 1 false positive caught, 0 false findings reported):**

| App | Result | Report |
| :--- | :--- | :--- |
| Medusa 2.23.0 | 3 violations in 12 scenarios: cancel ‖ fulfill (14/20, **looks new**), duplicate fulfillment (20/20, same root cause as #17369), duplicate return-receipt confirm (20/20, phantom stock, **looks new**) | `spike/REPORT_hunt.md` |
| Lago v1.57.0 | 0 in 8 (well defended); 1 transient false positive caught (healed by Sidekiq retry) | `spike/REPORT_lago.md` |
| Saleor 3.23.50 | 2 in 3: limit-1 voucher discounts every concurrent checkout (10/10, **looks new**); oversell (10/10, known #19979, fix unmerged in PR #19996) | `spike/REPORT_saleor.md` |

**Biggest strategic lessons** (details in the review, §12–12d):
1. The bug finding is commoditizing (others mine OSS trackers with AI); the moat is the **continuous gate on the customer's own code + their invariants**, not one-off hunts.
2. Hit rate is app-dependent (Medusa 3/12, Lago 0/8, Saleor 2/3) → the product must be valuable when it finds nothing ("prove your defenses still hold").
3. Saleor's own `CLAUDE.md` tells AI agents "never check-then-act", yet ships two such races → *"Your CLAUDE.md says it. Invarik proves it."*
4. Writing correct invariants is the hard part (2 of 3 first drafts were wrong on Saleor) → oracle-checked, human-locked invariants.

## 3. The engine today (`engine/`, Go module `invarik/engine`)

**Works:** `invarik validate` (29 tested error cases with line numbers, safety rail, secret hygiene) and
`invarik run` (shared setup: `set`/`request`/`sql`/`snapshot`; same-operation bursts; `fixed`/`db_stable` settle;
differential verdicts; `run.json` evidence; exit codes 0/1/2/3/4/64).

**Proven:** 11 automated acceptance cases against the guinea-pig testapp, all passing: buggy ⇒ VIOLATED for all 3 bugs,
fixed ⇒ NO_VIOLATION_FOUND, wrong key ⇒ UNVERIFIED, async bug without settle ⇒ UNVERIFIED, broken invariant SQL ⇒ loud failure.

**Commands** (run from `engine/`):
```bash
make test          # vet + gofmt + unit tests (no Docker needed)
make validate      # validate all example scenarios
make testapp-up    # guinea pig: buggy :18081, fixed :18082, Postgres :55440 (API key: testapp-local-key)
make acceptance    # M1 acceptance (11 cases, ~1 min)
make demo          # invarik run testapp/scenarios against the buggy instance
make testapp-down  # stop the guinea pig
```

**Lessons M0–M1 added to the plan** (`docs/engine_plan.md` §11): new `set:` step; warm connections before bursts
(raised catch rate from ~80% to 95–100%); only productive trials count as evidence; bookkeeping invariants miss double
effects (check effects against known inputs); a broken invariant aborts the run.

## 4. Decisions waiting on you

| # | Decision | Options / my recommendation | Where |
| :--- | :--- | :--- | :--- |
| 1 | **File the 3 apparently-new bugs upstream?** (Medusa cancel ‖ fulfill + return-receipt; Saleor voucher) plus comments on Medusa #17369 and Saleor #19979 | Recommended before any public launch: credibility. Drafts are ready to paste. | end of `spike/REPORT_hunt.md` and `spike/REPORT_saleor.md` |
| 2 | **Open-core / license** | Recommended: open-source engine + RaceBench; commercial registry, hosted gate, agent guardrail. Needed before first public push. | `docs/engine_plan.md` §10 |
| 3 | ~~Set up git (and CI)~~ **Done 2026-12-05**: public repo, no license yet (all rights reserved until decision 2). Note: the unfiled bug details in `spike/REPORT_hunt.md` and `spike/REPORT_saleor.md` are now public, which makes decision 1 more urgent. | — |
| 4 | **Phase 0 interviews** | Still the main business risk; 15–20 interviews, ≥ 3 design partners. I can draft outreach messages and a tracking sheet. | `docs/phase0_wedge.md` §5 |

## 5. Resuming at M2 — what to do

**Goal (plan §7):** step groups (`use:`/`with:`), `setup_per_actor` (per-actor captures; arrays in invariants),
mixed roles (`burst.roles`, `orders: both|all`, `sweep`), `exec` steps. Remove the matching refusals in
`engine/internal/runner/runner.go` (`checkSupported`).

**Acceptance:** RaceBench Medusa scenarios reproduce at the hand-harness rates (±15 points):
`racebench/medusa/fulfill_dup.yaml` (20/20), `cancel_vs_fulfill.yaml` (14/20 cancel-first, 10/20 fulfill-first),
plus **`receive_dup.yaml` still to be written** (20/20; flow in `spike/harness-hunt/main.go`, scenario `receive_dup`).
Saleor `racebench/saleor/voucher_limit.yaml` also becomes runnable in M2 (it needs per-actor setup).

**Bringing Medusa back up for M2** (all stacks except the testapp are currently stopped):
```bash
cd spike/env-medusa && docker compose up -d
```
```bash
cd spike/medusa-latest && npx medusa develop
```
Medusa 2.23.0 then listens on :9002, with Postgres on :55433 (DB `medusa_latest`). The scenarios need these
environment variables: `MEDUSA_URL=http://localhost:9002`, `MEDUSA_DB_DSN=postgres://medusa:medusa@localhost:55433/medusa_latest`,
`MEDUSA_ADMIN_TOKEN` (POST `/auth/user/emailpass` with the local credentials in `spike/env-medusa/.admin_creds`),
`MEDUSA_PK` (`select token from api_key where type='publishable' and revoked_at is null limit 1`).

**Saleor (for the voucher scenario):**
```bash
cd spike/env-saleor && docker compose up -d
```
API :8010, Postgres :55435; app token in `spike/env-saleor/.app_token`.

## 6. Local environments and credentials

| Stack | Folder | Ports | Status now |
| :--- | :--- | :--- | :--- |
| Engine testapp | `engine/testapp` | 18081, 18082, 55440 | **running** (`make testapp-down` to stop) |
| Medusa DBs | `spike/env-medusa` | 55433 | stopped |
| Medusa servers | `spike/medusa-{prefix,fixed,latest}` | 9000, 9001, 9002 | stopped |
| alf.io | `spike/env` | 8080, 8081, 55432 | stopped |
| Lago | `spike/env-lago` | 3030, 55434 | stopped |
| Saleor | `spike/env-saleor` | 8010, 55435 | stopped |

All credentials are throwaway local test values, kept in git-ignored, chmod-600 files: `spike/env/.pw_*`,
`spike/env-medusa/.admin_creds`, `spike/env-lago/.env`, `spike/env-saleor/.env` and `.app_token`. The testapp key
`testapp-local-key` is documented in its compose file. Nothing was sent to external services; nothing was filed or published.

## 7. Document map
| File | What |
| :--- | :--- |
| Simple version (Claude doc) | **Start here to explain Invarik to anyone**: Part 1 what actually happens today (two buyers, one ticket), Part 2 what happens with Invarik (5 steps), without-vs-with picture, the 4 answers, a 5-box architecture picture, proof, 30-s / 2-min scripts, short Q&A. https://claude.ai/artifact/6hExXpX34KwF3VU2TXrDHm (private); local copy `docs/Invarik_Simple_Version.pdf` (7 pages) |
| Interview guide (Claude doc) | **Story-form interview prep**: pitch lengths, problem → insight → build → flow → architecture → 12 design decisions with evidence → validation → use cases → industry fit → limits → Q&A → numbers. https://claude.ai/artifact/MLEbaAAsjpNgDJ3anZeG2m (private); local copy `docs/Invarik_Interview_Guide.pdf` (15 pages, with diagrams) |
| `docs/EXPLAINER.md` | **Plain-language explainer for outsiders**: problem, full flow, verdicts, architecture, proof (page version: `docs/explainer.html`) |
| `concept_and_study_guide.md` | Original concept (pre-validation) |
| `docs/invarik_startup_review.md` | Full review: Concept v2, verdict, risks, GTM, roadmap, spike learnings §12–12d |
| `docs/phase0_wedge.md` | Narrowed pitch, verdict vocabulary, competitor matrix, interview script |
| `docs/research/01–04_*.md` | Agent research: incidents, CVEs/OSS bugs, market, developer sentiment |
| `docs/engine_plan.md` | Engine plan: requirements, spec, verdicts, architecture, milestones, progress log (§11) |
| `engine/README.md` | Engine usage, layout, scenario format, verdicts |
| `spike/REPORT*.md` | Spike reports (alf.io, Medusa, Medusa hunt, Lago, Saleor) incl. upstream drafts |
