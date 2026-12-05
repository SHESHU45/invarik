# Phase 1 Spike #4 — Hunting unknown bugs in a second app: Lago v1.57.0 (usage billing)

Date: 2026-11-26. Hand-written differential harness (`spike/harness-lago`), not the Invarik engine.
Target: `getlago/api:v1.57.0` (latest, released 2026-11-05): Rails + Postgres 15 + Redis + Sidekiq, slim compose
(`spike/env-lago`: db :55434, api :3030, worker; no front/pdf/clock). Same method as the Medusa hunt: every scenario runs
sequentially (oracle) and concurrently (barrier), checked by an SQL invariant; UNVERIFIED if nothing succeeded.

Why Lago: closest open-source match to the ICP ("APIs that move money"), different stack (Rails, not Node), and
async jobs (Sidekiq), so it tests whether the method generalizes beyond Medusa.

## Headline
**0 confirmed concurrency bugs in 8 scenarios.** One apparent finding was a **false positive** (a transient state that a
Sidekiq retry healed ~30 s later), caught by re-checking after quiescence. One policy question and one API-contract
divergence. Lago's OSS money paths are well defended. That is a real result, not a failed spike.

## Setup (metric #1)
| Step | Time | Notes |
| :--- | :--- | :--- |
| Compose (slimmed from upstream) + local secrets | ~5 min | Generated RSA key, encryption keys, org API key into `.env` (chmod 600, git-ignored) |
| `docker compose up` → healthy API | **40 s** | `LAGO_CREATE_ORG=true` seeds an org + API key; no obstacles |
| First verified request | +1 min | Bearer API key; plain JSON REST |
Fastest boot so far (alf.io 22 min with 9 obstacles, Medusa ~9 min with 4, Lago ~7 min with 0). The official compose and
the org-bootstrap env vars did the work.

## Target selection (~20 min of code reading)
`grep` for `with_lock|lock!|advisory_lock|FOR UPDATE` across `app/` plus reading the money services:
- **Defended:** coupons and wallet voids run inside `Customers::LockService` (per-customer lock); `wallets` and
  `wallet_transactions` carry `lock_version` (Rails optimistic locking); events dedupe on a unique index
  `(organization_id, external_subscription_id, transaction_id)`; customers on `(external_id, organization_id)`; invoice
  void/finalize/retry take locks.
- **License-gated (not testable on OSS):** manual credit notes, manual payments, payment requests (`License.premium?`).
- **Candidates:** wallet void validates the balance *before* taking the lock (Medusa #15360 shape); wallet grant/top-up
  balance updates are read-modify-write; paid top-ups settle in an async job enqueued on every "paid" update.

## Results
| Scenario | Invariant | Seq | Concurrent | Result |
| :--- | :--- | :--- | :--- | :--- |
| wallet_grant (n=5, 20 trials) | N grants of 1 ⇒ balance == ledger == successes | 0 | 0 | holds (optimistic locking) |
| wallet_void (n=5) | 10 credits, N voids of 10 ⇒ balance ≥ 0, voided ≤ 10 | 0 | 0 | holds: pre-lock check is stale, but a second check under the lock rejects (`exceeds_available_amount`) |
| wallet_grant_vs_void | void 10 ‖ grant 5 ⇒ balance == ledger ≥ 0 | 0 | 0 | holds |
| terminate_vs_grant | terminate wallet ‖ grant ⇒ no grant after termination | 0 | 0 | holds (window not swept with delays; not exhausted) |
| paid_topup_dup (n=5) | N "invoice paid" updates ⇒ credited once | 0 | 0 | holds (job is idempotent on `settled`) |
| **paid_vs_failed** | "succeeded" ‖ "failed" ⇒ paid ⇔ credited | see triage | see triage | **false positive (transient) + policy question** |
| coupon_nonreusable (n=5) | non-reusable coupon ⇒ ≤ 1 active per customer | 0 | 0 | holds (customer lock) |
| customer_create (n=5) | same external_id ⇒ ≤ 1 customer | 0 | 0 | holds (unique index), **but API contract diverges** (below) |

### Triage of paid_vs_failed (the instructive one)
- **Oracle:** failed→succeeded sequentially ⇒ paid + credited (consistent). succeeded→failed ⇒ invoice `failed` but credits
  kept: **policy**, documented in Lago's code ("if a wallet transaction is settled, but they mark payment as failed, they
  need to void credits manually"). Not counted.
- **Concurrent, at the 2 s check:** 12/20 trials showed a state *no sequential order produces*: invoice **paid**, top-up
  transaction **failed**, **0 credits**. In other words, the customer paid and got nothing.
- **After quiescence (~30 s+):** every one of those wallets was **credited and settled**. Both jobs raced on the same
  `wallet_transactions` row; the loser hit optimistic-lock `StaleObjectError`, and Sidekiq's retry re-ran it and fixed
  the state. Worker logs show the `PrepaidCreditJob` retries. **Transient, self-healing → not a bug** (at most a ~30 s
  window where the wallet shows 0 and a `wallet_transaction.updated: failed` webhook goes out; arguably a downstream
  notification issue, too weak to report).

### API contract divergence (minor, not reported)
`POST /api/v1/customers` is an upsert: sequentially, repeated calls with the same `external_id` all return **200**.
Concurrently (n=5), **2 of 5 get 422 `value_already_exist`**. Data stays correct; a client that retries a valid upsert
sees a validation error only under concurrency. Differential testing catches this for free; worth a "warning" tier in
the product, not a "violation".

## Lessons (product), the important part
1. **Hit rate is app-dependent, and the tool must be valuable when it finds nothing.** Medusa: 3 violations in 12
   scenarios. Lago: 0 in 8. Teams that already invest in locks and constraints (Lago: per-customer locks, `lock_version`,
   unique indexes, re-validation under the lock) will mostly see `NO_VIOLATION_FOUND`. The pitch can't be "we find bugs";
   it must be **"we prove the defenses hold and catch the PR that removes one"** (a regression gate). The Lago defenses are
   exactly what a careless refactor or AI-generated change could delete.
2. **Async systems need quiescence-aware invariants.** A fixed sleep produced a convincing false positive (12/20, "paid
   but not credited"). The engine needs either queue-drain detection (Sidekiq/BullMQ/Celery adapters) or
   *eventual* invariants ("must hold within T after queues drain"), and must report "transient violation healed in X s"
   separately. **This is the most important engine requirement found so far:** without it, a billing customer would
   get false alarms on day 1.
3. **The static lock scan predicts holds as well as breaks.** On Medusa it pointed to unlocked workflows (2/3 broke); on
   Lago it showed locks around coupons and wallets, and they held. Use it to rank and budget runtime, not to conclude.
4. **"Locked but validated before the lock" is not always a bug.** Lago's wallet void has the Medusa #15360 shape but
   re-checks under the lock. Shape-matching alone would have produced a false positive; runtime proof is required.
5. **Open-core gating limits public demos.** The most interesting Lago money paths (credit notes, manual payments) are
   license-gated. For customers it's moot (their own app), but RaceBench/demo targets should be fully OSS.
6. **Setup cost keeps falling with official compose + bootstrap env vars** (40 s here). Adapters for popular frameworks
   remain the onboarding lever; for custom apps, setup will look more like alf.io (hours).

## Caveats
- Single API + single worker container, default Sidekiq concurrency; production runs many workers (more interleavings).
- Wallet scenarios only (OSS-reachable money paths); subscriptions/billing runs (clock/job-driven) were not attacked.
- terminate_vs_grant had no delay sweep; "holds" means "not found at 0 ms offset".

## Reproduce
```bash
cd spike/env-lago && sh gen-env.sh && docker compose up -d
cd ../harness-lago && go build -o lagohunt . && ./lagohunt -scenario all -n 2 -trials 10
./lagohunt -scenario paid_vs_failed -trials 10 -swap   # then re-check wallets after ~60 s: transient states heal
```
