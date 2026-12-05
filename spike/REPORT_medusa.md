# Phase 1 Spike #2 — Medusa #15360 (duplicate promotion adjustments)

Date: 2026-11-26. Hand-written Go harness (`spike/harness-medusa`), not the Invarik engine.
Bug: concurrent `POST /store/carts/:id/promotions` with the same code → each request reads the same pre-promotion
cart and writes its own adjustment. Pre-fix `@medusajs/core-flows` **2.15.2** acquires the cart lock *after* reading
the cart (a lock exists but guards a stale snapshot); **2.15.3** (PR #15363) locks *before* reading.

## Result: GATE PASSED for this app

| Metric | Target | Result |
| :--- | :--- | :--- |
| Setup time (start → first verified repro) | < 30–60 min | **~9 min** wall clock (incl. 2 × `npm install` ≈ 2 min) |
| Reproduction rate (pre-fix) | ≥ 80% | **100%** — 20/20 at n=5, **20/20 at n=2** |
| False positives (fixed) | ~0 | **0** — 0/20 at n=5, 0/20 at n=20, 0/5 sequential |
| Sequential control (pre-fix) | must NOT violate | 0/20 → concurrency-caused |

**Evidence in business terms (pre-fix, one trial):** cart with one €10 item, 10% code `SPIKE10` applied by 5
simultaneous requests → 5 live adjustments for the same (item, promotion). The store API itself reports
`item_subtotal 10, discount_total 5, total 5` while `promotions` lists `SPIKE10` once — **the customer pays €5 instead
of €9; the discount scales with the number of parallel clicks.**

Invariant:
```sql
select a.item_id, a.promotion_id, count(*) from cart_line_item_adjustment a
join cart_line_item i on i.id = a.item_id
where i.cart_id = $1 and a.deleted_at is null and i.deleted_at is null
group by 1, 2 having count(*) > 1;   -- must return 0 rows
```

## New insights (beyond spike #1)

### 1. The bug shipped inside a dependency, not the app's code
The race lives in `@medusajs/core-flows`. A merchant's own repo never changed — the bug (and its fix) arrive via a
version bump. **A diff-scoped tool watching only first-party code would never run.** Invarik must also trigger on
dependency-upgrade PRs (Dependabot/Renovate) for frameworks that own business logic (Medusa, Saleor, Spree, Rails
engines…). This is a strong, concrete wedge story: *"Prove your `npm update` didn't break checkout."*

### 2. "A lock exists" ≠ "it's safe"
Pre-fix code already had `acquireLockStep` — just in the wrong order. Static review/linters that look for the presence of
a lock would pass it. Only a runtime attack + state invariant exposes it. Good evidence against the "a linter/AI review
would catch this" objection.

### 3. Fixes can trade correctness for availability — and the tool should show it
On the fixed version with n=20, the invariant held but **240/400 requests returned HTTP 500** (`unknown_error`): lock
acquisition timeouts in the default in-memory locking provider (no Redis configured). Exactly 8 per trial succeeded.
Not a correctness bug, and production setups with Redis may differ — but a verification report should include
**error rate under contention** next to the invariant result, so teams see both sides of a fix.

### 4. Setup friction was far lower than alf.io (4 small obstacles vs 9)
1. Pre-fix `@medusajs/medusa` 2.15.2 didn't pull `@medusajs/draft-order`; install needed `--legacy-peer-deps`.
2. Promotion API requires `max_quantity` for `allocation: each` (one validation round-trip).
3. Admin user via `medusa user` CLI (generated local creds), JWT via `/auth/user/emailpass`.
4. Store API needs the publishable key header (read from DB).
Reasons it was easy: an official starter with a seed script, stateless header-based store auth (no CSRF dance), and
JSON REST. **Takeaway:** onboarding cost varies 10× across apps; frameworks with seeds + token auth are the easy
beachhead. Building per-framework "adapters" (Medusa, Saleor, Spree…) could make setup near-instant for those ecosystems.

## Cross-spike pattern (alf.io + Medusa)
- Both reproduce at **n=2, 100%** with a plain goroutine barrier. Burst mechanics are not the hard part.
- Both need **per-actor setup before the burst** (reserve → contact → confirm; create cart → add item → apply promo).
  Engine primitive: `setup steps (sequential) → one burst step on a shared key → SQL invariant`.
- Both needed the **sequential control** to attribute cause, and the **UNVERIFIED guard** caught harness failures in #1.
- Both invariants are short SQL over the app's own schema — writing them took minutes once the schema was understood.
  The hard part is knowing *which* invariant matters and *which state* it applies to (pending vs paid).

## Caveats
- Again guided by the upstream issue + fix diff. Not yet a test of finding an *unknown* bug.
- In-memory locking provider (no Redis); multi-instance deployments with Redis locking were not tested.

## Reproduce
```bash
cd spike/env-medusa && docker compose up -d                       # Postgres 16 on :55433
cd ../medusa-prefix && npx medusa develop &                        # 2.15.2 on :9000  (after npm install, db:migrate, seed)
cd ../medusa-fixed  && npx medusa develop &                        # 2.15.3 on :9001
# promotion SPIKE10 created via admin API (see spike notes); then:
cd ../harness-medusa && go build -o harness .
./harness -label prefix -trials 20 -n 5                           # VIOLATED 20/20
./harness -label prefixseq -trials 20 -n 5 -sequential            # control 0/20
./harness -base http://localhost:9001 -db postgres://medusa:medusa@localhost:55433/medusa_fixed -label fixed -trials 20 -n 5
```
Raw per-trial JSON in `spike/harness-medusa/results/`.
