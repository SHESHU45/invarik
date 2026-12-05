# Phase 1 Spike #3 — Hunting UNKNOWN bugs in the latest Medusa (2.23.0)

Date: 2026-11-26. Hand-written differential harness (`spike/harness-hunt`), not the Invarik engine.
Target: `@medusajs/medusa` **2.23.0** (latest, released 2026-11-20), official starter + seed, local Postgres 16.
Method: every scenario runs the same N actions **sequentially** (oracle: what the app does without races) and
**concurrently** (barrier release), checking an explicit SQL invariant. Finding = holds sequentially, breaks concurrently.
Unproductive trials (nothing succeeded / invariant would be vacuous) are marked UNVERIFIED, never "pass".

## Headline
**Round 1:** 1 previously-unreported concurrency bug in 9 scenarios (~1 hour). 8 held — storefront paths are hardened.
**Round 2 (back-office pairs, below):** 2 more violations in 3 new scenarios (~40 min), both **20/20 concurrent vs 0/20
sequential**, both triggerable by a **single admin double-click**. One looks new; one is a new symptom of #17369's root cause.
Running total on Medusa 2.23.0: **12 scenarios, 3 concurrency violations, 0 false positives after triage.**

## Scenario results (latest Medusa 2.23.0)

| Scenario | Invariant | Sequential | Concurrent | Result |
| :--- | :--- | :--- | :--- | :--- |
| lines | N adds of same variant ⇒ 1 line, qty = N | 0 viol | 0 viol | holds |
| complete | N completes of same cart ⇒ ≤1 order, ≤1 reservation/line | 0 | 0 | holds |
| oversell | stock 1, N carts complete ⇒ ≤1 order, reserved ≤ stocked | 0 | 0 | holds |
| budget (usage) | usage budget 1 ⇒ used ≤ 1 | 0 | 0 | holds (CVE-2025-69871 regression ok) |
| spend_budget | spend budget €1 ⇒ used ≤ €1 | 0 | 0 | holds |
| register | same-email sign-ups ⇒ ≤1 identity/customer | 0 | 0 | holds |
| complete_vs_add | checkout ‖ add item ⇒ order.total == authorized (delay sweep 0–150 ms) | 0 | 0 | holds (mutations wipe payment session → checkout refuses) |
| complete_vs_promo | checkout ‖ apply 50% promo ⇒ order.total == authorized (sweep) | 0 | 0 | holds |
| **cancel_vs_fulfill** | **admin cancel ‖ admin fulfill ⇒ canceled order has 0 live fulfillments and 0 live reservations** | **0/20, 0/20** | **14/20, 10/20** | **FINDING** |

## Finding: order cancel ‖ order fulfillment corrupts order + leaks stock reservations

**Reproduction:** place a normal order (1 item). Send `POST /admin/orders/:id/cancel` and
`POST /admin/orders/:id/fulfillments {items:[{id, quantity:1}], location_id}` at the same time (n=2, ~20 µs apart).

**Observed (two outcomes, both wrong):**
1. **Canceled-but-fulfilled order** — both requests return 200. Admin API shows
   `status: canceled`, `payment_status: canceled` (payment never captured), but `fulfillment_status: fulfilled` with a
   live fulfillment, and stock deducted. *The merchant's dashboard tells the warehouse to ship an order whose payment was
   canceled.*
2. **Leaked stock reservation** — cancel returns 200, fulfill fails (`already has an existing active order change`), but the
   canceled order **still holds a live reservation**. Inventory counters agree with the leaked rows, so nothing
   self-heals: after 40 trials, **26 units of one item were reserved by canceled orders** (stock unavailable to sell).

**Rates:** cancel-first 14/20 concurrent trials, fulfill-first 10/20; **sequential 0/20 in both orders** (cancel then
fulfill → fulfill rejected "has been canceled"; fulfill then cancel → cancel rejected, order stays pending).

**Why (evidence, not a full root-cause analysis):** in 2.23.0 neither `cancelOrderWorkflow` nor
`createOrderFulfillmentWorkflow` calls `acquireLockStep` (checked in `@medusajs/core-flows/dist/order/workflows`).
Each validates order state, then writes; the outcomes are consistent with check-then-act on the order plus compensation
re-creating a reservation after cancel deleted it (hypothesis for outcome 2 — the leaked reservation's timestamps are
from the race window). Because no lock is taken at all, the result does not depend on the in-memory vs Redis locking
provider used in this setup.

**Relation to known issues:** closest is medusajs/medusa#17369 (open): concurrent *fulfillment* workflows
(shipment ‖ cancel-fulfillment, etc.) without locks. This finding is a **different pair** — order **cancel** ‖
**create** fulfillment — with a **different symptom** (canceled+fulfilled order, leaked reservations). Likely the same
root-cause family; maintainers may fold it into #17369. Searches for cancel/reservation/fulfillment races found nothing else.

**Realistic trigger:** two admins/support agents; or an OMS/ERP/3PL integration auto-fulfilling on `order.placed` while
support cancels; or a double-submitted admin action. Admin-only endpoints → **not an anonymous-attacker vulnerability**;
it's a data-integrity/operations bug (normal public bug report is appropriate — your call).

**Evidence files:** `spike/harness-hunt/results/hunt_cancel_vs_fulfill_*.json` (per-trial order ids, HTTP statuses,
send spread).

## What the hunt taught us (product)
1. **Differential testing (sequential = oracle) works as a generic bug finder.** No hand-written expectation of
   "correct" was needed for cause attribution; the sequential run defines it. This is the engine's core loop.
2. **The bugs are moving from storefront to back-office.** Popular storefront paths were hardened after public reports;
   the gap is in admin/ops workflows (cancel, fulfill, ship, refund) that nobody bursts — and that integrations call
   concurrently all the time. Good wedge message: *"Your integrations are concurrent even if your admins aren't."*
3. **Triage is half the work** — I hit 3 false alarms and resolved each before reporting:
   - vacuous invariant (reservations hang off *order* items, not cart items) → guard: invariant must "see" ≥1 row;
   - 44 "orders" referenced by links that didn't exist → were soft-deleted compensation leftovers (correct behavior);
   - mixed-op trials where checkout never ran → UNVERIFIED, then a **delay sweep** (0–150 ms) to walk the window.
   The engine needs all three: non-vacuity checks, soft-delete awareness, and delay sweeps.
4. **Mixed-operation pairs** (A ‖ B on the same aggregate) found the bug; same-operation bursts (A ‖ A) found nothing on
   latest. Scenario generation should enumerate *pairs of mutating endpoints sharing an aggregate id*.
5. Cost: ~1 hour including harness writing; the engine version of this would be "pick aggregate, enumerate mutating
   endpoint pairs, run differential" — automatable.

## Round 2 — back-office pairs (same day, Medusa 2.23.0)

**How targets were picked (~5 min, automatable):** grep `@medusajs/core-flows` for `acquireLockStep`. Cart, draft-order
and order-edit workflows lock; **no order workflow outside order-edit does** — fulfillment, returns, claims, exchanges,
cancel, transfer, capture/refund. Payment capture/refund are instead serialized with a `SELECT … FOR UPDATE` on the
payment row inside the payment module. So: attack unlocked order workflows; expect payment paths to hold.

| Scenario | Invariant | Sequential | Concurrent (n=2) | n=5 | Result |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **fulfill_dup** | N fulfillments of a 1-unit item ⇒ fulfilled units ≤ 1, stock deducted ≤ 1 | 0/20 (2nd → 400 "No stock reservation found") | **20/20** (2 fulfillments, stock −2) | up to **4** fulfillments, stock −4 | **FINDING** |
| **receive_dup** | N confirmations of a 1-unit return receipt ⇒ restocked ≤ 1 | 0/20 (2nd → 400 "An active Order Change is required") | **20/20** (stock +2) | up to **+5** phantom units | **FINDING** |
| cancel_vs_capture | cancel ‖ capture ⇒ canceled order holds no captured-unrefunded money | 0/20 | 0/20; sweep 0–100 ms × both orders: 0/80 | — | holds (cancel refunds the capture; net 0) |

### Finding 2: duplicate admin fulfillment double-ships and double-deducts stock
`POST /admin/orders/:id/fulfillments {items:[{id, quantity:1}], location_id}` sent twice concurrently for a 1-unit line:
both return 200 → **two live fulfillments for one unit; `stocked_quantity` decremented twice**. Business impact: the
warehouse/3PL receives two fulfillment requests (ships twice), and inventory is understated by one unit per duplicate.
Trigger: a double-clicked "Create fulfillment", a retried integration call, or an OMS + admin acting at once.
**Triage:** #17369 (open) covers `createOrderFulfillmentWorkflow ∥ createOrderShipmentWorkflow` (duplicate order-change
version) and proposes a per-order lock in `createOrderFulfillmentWorkflow` that would fix this too — but does not list
fulfill ∥ fulfill or the double stock deduction. → **Best filed as a comment on #17369**, not a new issue.

### Finding 3: duplicate return-receipt confirmation creates phantom inventory
Return flow: begin return → request item → confirm request → begin receive → receive item → **burst
`POST /admin/returns/:id/receive/confirm`**. Concurrently, every confirmation returns 200 and runs `adjustInventoryLevelsStep`:
**one returned unit restocks N units**, while `return_item.received_quantity` correctly stays 1 (so the return looks
fine — only inventory is wrong). Phantom stock is then sellable → **oversell of goods that don't exist.**
Cause (evidence): `confirmReceiveReturnRequestWorkflow` validates "order change is active" from a snapshot and takes no
lock. **Triage:** closest is #16823 (closed 2026-10-04: concurrent *createReturn* corrupting return_requested_quantity);
its fix did not cover receive-confirm. No public issue found for double-restock. → **Looks new; would be its own issue.**

### Round 2 lessons (product)
1. **"Grep for missing locks" is a 5-minute, high-yield target selector.** 2 of 3 unlocked workflows broke at 20/20.
   The engine should rank endpoints by "mutates state × no visible serialization" (static) and then prove it (dynamic) —
   static analysis picks targets, runtime + invariant makes the claim. Neither alone is enough (spike #2: a lock existed but was misplaced).
2. **Same-op bursts are back in play on the back office.** Round 1 said A ‖ A found nothing — true for the storefront,
   false for admin endpoints, which were never hardened. Enumerate both A ‖ A and A ‖ B per aggregate.
3. **The invariant must look at the right side effect.** receive_dup is invisible in the return record
   (`received_quantity = 1`); only the inventory delta shows it. Invariants need "side-effect ledgers"
   (stock delta, money delta, messages sent), not just row counts on the touched entity.
4. **Market signal (uncomfortable):** Medusa's tracker has a dense 2026 wave of detailed, spec-backed concurrency reports
   (#16569, #16576, #16595, #16823, #17032, #17369, #17865, #18003…) — someone is already mining this systematically,
   very likely AI-assisted. "We find unknown bugs in OSS" is becoming a commodity demo; the defensible product is the
   **continuous gate on the customer's own code + their invariants**, not one-off hunting.

### Draft upstream texts (not filed — your decision)
> **Comment on #17369:** Another pair with the same root cause, on 2.23.0: `POST /admin/orders/:id/fulfillments` ×2 for
> the same 1-unit item, concurrently → both 200, two live fulfillments, `stocked_quantity` decremented twice (20/20 runs;
> sequentially the 2nd fails with "No stock reservation found"). Also `cancel` ∥ `create fulfillment` → canceled order
> with a live fulfillment, or a canceled order that keeps its reservation (14/20). The proposed per-order lock in
> `createOrderFulfillmentWorkflow` should probably also cover `cancelOrderWorkflow`.

> **New issue: [Bug]: Concurrent return receive confirmations restock the same items multiple times**
> Medusa 2.23.0, PostgreSQL 16. For a return with 1 received item, sending `POST /admin/returns/:id/receive/confirm` twice
> concurrently returns 200 for both and increases `stocked_quantity` by 2 (20/20 runs; with 5 concurrent requests, up to
> +5). `return_item.received_quantity` stays 1. Sequentially, the second call fails with "An active Order Change is
> required to proceed". `confirmReceiveReturnRequestWorkflow` validates the active order change from a snapshot and takes
> no lock (cf. #16823 for `createReturn`). **Expected:** exactly one confirmation succeeds; stock increases by the received quantity once.

## Caveats
- Single `medusa develop` process, in-memory locking/event bus, no Redis (irrelevant to this finding since no lock is
  taken, but production topology was not reproduced).
- "Unknown" = not found in public GitHub issue search on 2026-11-26; a private report could exist.
- Not yet reported upstream. A draft issue is below; filing is your decision.

## Draft upstream issue (not filed)
> **[Bug]: Concurrent order cancel and create-fulfillment leave a canceled order fulfilled, or leak stock reservations**
>
> Medusa 2.23.0, PostgreSQL 16. Sending `POST /admin/orders/:id/cancel` and `POST /admin/orders/:id/fulfillments` for the
> same order concurrently (n=2) produces, in ~60% of runs: (a) order `status=canceled`, `payment_status=canceled`,
> `fulfillment_status=fulfilled` with a live fulfillment and stock deducted; or (b) a canceled order that still owns a live
> `reservation_item`, permanently reserving stock. Run sequentially in either order, the second call is correctly rejected.
> `cancelOrderWorkflow` and `createOrderFulfillmentWorkflow` don't acquire an order lock (cf. `acquireLockStep` usage in
> cart workflows). Related to #17369 (other fulfillment workflow pairs).
> **Expected:** the two operations are serialized; exactly one succeeds; a canceled order has no live fulfillment or reservation.
