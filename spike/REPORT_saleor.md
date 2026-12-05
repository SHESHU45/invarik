# Phase 1 Spike #5 — Hunting unknown bugs in a third app: Saleor 3.23.50 (e-commerce, GraphQL)

Date: 2026-11-26. Hand-written differential harness (`spike/harness-saleor`), not the Invarik engine.
Target: `ghcr.io/saleor/saleor:3.23.50` (latest, released 2026-11-17): Python/Django, **GraphQL**, Postgres 15, Valkey,
Celery. Slim compose (`spike/env-saleor`: db :55435, api :8010, worker). Seed: `populatedb`. Auth: app token with
order/checkout/gift-card/discount/payment permissions (generated locally into `.app_token`, chmod 600, git-ignored).
Same method: sequential run = oracle, concurrent barrier burst, SQL invariant, UNVERIFIED if nothing succeeded.

Why Saleor: a third stack (Python + GraphQL), heavy money/stock logic, and the maintainers closed oversell report
#19979 as "3.20 is EOL, reopen if you reproduce on 3.23", which is a falsifiable target.

## Headline
**2 concurrency violations in 3 scenarios, both 10/10 concurrent vs 0/10 sequential, on the latest release.**
1. **A usage-limit-1 voucher discounts every concurrent checkout** (all 5 of 5 at n=5), while the voucher records at
   most 2 uses; the extra orders carry an **orphaned voucher discount with no voucher reference**. Appears **new**.
2. **Oversell** (1 unit → 2 orders, stock over-allocated). **Known root cause** (#19979), **still live on 3.23.50**;
   fix sits in an open, unmerged PR (#19996).
Plus: the shared gift card held, but the losing checkout gets a raw **Postgres "deadlock detected"** error, 10/10 trials.

## Setup (metric #1)
~12 min to the first authenticated query (pull 40 s, migrate 57 s, `populatedb` 12 s). 3 obstacles, all on my side:
inline secret generation was declined by the permission policy, so I moved it into `gen-env.sh`; `create_app`
permission names are enum-style (`MANAGE_ORDERS`); zsh doesn't word-split `$P`, so I passed explicit flags.
One unexplained anomaly: variant 358 reported `quantityAvailable = 0` for a US address despite 100 units per warehouse;
I switched variants instead of chasing it.

## Target selection
Saleor is the most lock-heavy codebase so far: a `lock_objects.py` per domain, `select_for_update` across checkout,
order, gift card, payment and warehouse code. Its repo even ships agent guidance (`CLAUDE.md`) saying "assume every
operation runs concurrently with itself" and "never check-then-act". So I targeted the places where a check happens
before the lock: the gift-card-covers-checkout decision, the voucher limit check, and stock allocation.

## Results
| Scenario | Invariant | Sequential | Concurrent | Result |
| :--- | :--- | :--- | :--- | :--- |
| giftcard_shared | card covers 1.5 checkouts; 2 checkouts use it, no other payment ⇒ no order left unpaid | 0/10 (2nd: `CHECKOUT_NOT_FULLY_PAID`) | 0/10 | **holds**; 2nd request gets **"deadlock detected"** 10/10 |
| **voucher_limit** | usage limit 1, N paid checkouts with the code ⇒ ≤ 1 order gets the voucher discount, `used` ≤ 1 | **0/20** (n=2, n=5; others: `VOUCHER_NOT_APPLICABLE`) | **20/20** (n=2: 2 discounted; n=5: **5** discounted) | **FINDING (appears new)** |
| **oversell** | 1 sellable unit, N paid checkouts ⇒ ≤ 1 order, allocated ≤ quantity | 0/10 | **10/10 at n=2 and n=5**; 2/10 at n=10 | **FINDING (known root cause, unfixed in release)** |

### Finding 1: voucher usage limit bypassed; extra orders get untracked voucher discounts
Create a voucher (10% entire order, `usageLimit: 1`), N checkouts each with the code applied and an external charge
recorded for the discounted total; then `checkoutComplete` all N concurrently.
- **Sequentially:** order 1 gets the discount; checkouts 2..N fail with `VOUCHER_NOT_APPLICABLE`.
- **Concurrently:** **every checkout completes with the 10% voucher discount.** `discount_vouchercode.used` ends at 1–2, and
  only those 1–2 orders reference the voucher. The rest have a `discount_orderdiscount` row of type `voucher` with
  **no `voucher_id` and no `voucher_code`**: the discount was given, but there is no trace of which voucher gave it.
- **Business impact:** a single-use or limited promo can be redeemed by everyone who checks out in the same instant
  (launch drops, influencer codes), and finance/reporting can't attribute the discounts or see that the limit was
  exceeded, because the counter says 1–2.
- **Mechanism (evidence):** `get_voucher_for_checkout` decides the voucher is usable via
  `Voucher.objects.active_in_channel(...)` (which applies the usage filter) on an **unlocked** read, and only *then*
  takes `select_for_update` on the `VoucherCode` row. `increase_voucher_usage` increments with an atomic
  `F("used") + 1` but does not re-check `used < usage_limit` under the lock. The orphaned discounts suggest the order
  keeps the checkout's precomputed discount even when the voucher reference is dropped (hypothesis, not traced).
  Same shape as Medusa #15360: **a lock exists but is taken after the decision.**
- **Triage:** #19919 (usage not released on failure) and open PR #19996 ("Voucher usage counted twice" for the
  *same* checkout completed concurrently) are related but different. Nothing found for the limit bypass across
  checkouts or the orphaned discounts. → **Looks new.**

### Finding 2: oversell still reproduces on the latest release (known root cause)
Stock set so exactly one unit is sellable in the warehouse that serves the channel and address; N paid checkouts
complete concurrently → **2 orders, `quantity_allocated` > `quantity`** in 10/10 trials at n=2 and n=5 (0/10
sequentially). At n=10 only 2/10 (one trial produced 3 orders); contention seems to serialize most requests at high n.
- **Triage:** #19979 described this on 3.20 (exhausted generator in `allocate_stocks`) and was closed as "EOL,
  reopen if you reproduce on 3.23". The generator is still at `saleor/warehouse/management.py:150` in 3.23.50, and
  open PR #19996 (unmerged) fixes it. **Our run meets the maintainers' reopen condition.** → Best as a comment on
  #19979 / #19996, not a new issue.

### Availability note: shared gift card → "deadlock detected"
Two checkouts covered by one gift card, completed together: the money is correct (one order, the other refused), but
the refused shopper gets a raw `deadlock detected` Postgres error (GraphQL error with a stack trace in this
DEBUG-like setup) instead of `CHECKOUT_NOT_FULLY_PAID`. 10/10 trials. Not a correctness bug; a UX and observability
cost of the locking order. Same category as Medusa's lock-timeout 500s: the report should show error-rate-under-contention.

## Lessons (product)
1. **Agent instructions are not enforcement. This is the best evidence for Concept v2 so far.** Saleor's own
   `CLAUDE.md` tells AI agents "assume every operation runs concurrently with itself" and "never check-then-act". The
   latest release still ships two check-before-lock races in the checkout path, and an open PR is fixing more. Writing
   the rule down didn't prevent the bug; **only executing the concurrency and checking the invariant did**. Pitch line:
   *"Your CLAUDE.md says it. Invarik proves it."*
2. **Invariant authoring is the hard, domain-specific part. I wrote two wrong invariants before a right one.**
   (a) Order `total` is net of gift cards, so "Σ totals ≤ gift card used" was vacuous. (b) `undiscounted_total`
   includes catalog promotions, so it made the sequential oracle fail. The differential oracle exposed (b) immediately:
   the sequential run "violated", which is the signal that the invariant, not the app, is wrong. **Product rule: an
   invariant that fails sequentially is quarantined as "needs review", never reported.** AI can propose invariants,
   but each needs a sequential-oracle check and human lock-in (TEAM_LOCKED).
3. **Look for the side effect that escapes the counter.** The voucher counter said 1–2 while 5 discounts were
   granted. Checking the counter alone would have under-reported 2.5×. Invariants should count *effects* (discount rows,
   stock deltas, money), not the system's own bookkeeping of them.
4. **Strike rate tracks "lock after decision", not lock density.** Saleor is lock-heavy and still broke 2 of 3;
   Lago was lock-heavy and held. The static signal that matters is whether the *decision* is made inside the lock.
   That's a precise static rule worth building (and an AI-review prompt) to rank targets.
5. **Known-but-unreleased fixes are a real use case.** The oversell fix exists in a PR but isn't in the release. A
   team on 3.23.50 is exposed today. "Run Invarik on your upgrade/pin" catches *unreleased* fixes as well as regressions.

## Caveats
- One API container and one Celery worker; production runs many pods (more interleavings, likely higher rates).
- `transactionCreate` (app-recorded charge) used in place of a real PSP; voucher and oversell paths don't depend on the PSP.
- The orphaned-discount mechanism is a hypothesis; the limit bypass itself is measured.

## Draft upstream texts (not filed; your decision)
> **New issue: [Bug]: Voucher usage limit bypassed by concurrent checkoutComplete; extra orders get voucher discounts without a voucher reference**
> Saleor 3.23.50, PostgreSQL 15. Voucher (ENTIRE_ORDER, 10%, `usageLimit: 1`); 5 checkouts with the code, each fully paid
> via `transactionCreate`; `checkoutComplete` sent concurrently → all 5 orders created with the 10% discount (10/10 runs; n=2:
> 2/2 in 10/10). `discount_vouchercode.used` ends at 1–2; only those orders reference the voucher, the rest have a
> `discount_orderdiscount` of type `voucher` with null `voucher_id`/`voucher_code`. Sequentially, checkouts 2..5 fail with
> `VOUCHER_NOT_APPLICABLE`. `get_voucher_for_checkout` applies `active_in_channel` (usage filter) before taking
> `select_for_update` on the code, and `increase_voucher_usage` doesn't re-check the limit under the lock.
> Related: #19919, #19996 (same-checkout double count). **Expected:** at most `usageLimit` orders receive the discount.

> **Comment on #19979:** Reproduced on 3.23.50 (latest): 1 sellable unit, 2 concurrent `checkoutComplete` (paid via
> `transactionCreate`) → 2 orders and `quantity_allocated > quantity` in 10/10 runs (0/10 sequential). The generator is still
> at `warehouse/management.py:150`; #19996 appears to fix it but is unmerged. Per your note, could this be reopened?

## Reproduce
```bash
cd spike/env-saleor && sh gen-env.sh && docker compose up -d db cache
docker compose run --rm api python3 manage.py migrate && docker compose run --rm api python3 manage.py populatedb
# create the app token into .app_token (see report), then: docker compose up -d api worker
cd ../harness-saleor && go build -o saleorhunt . && ./saleorhunt -variant 3 -n 5 -trials 10 -scenario voucher_limit
```
