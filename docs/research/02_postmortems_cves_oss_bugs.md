# 02 - Postmortems, CVEs, and OSS bugs: concurrency / idempotency invariant violations

Research date: 2026-11-26. Method: WebSearch + WebFetch + `gh` CLI (GitHub API) against public repos.
Convention: **[VERIFIED]** = I opened the page / queried the API and read the content. **[UNVERIFIED]** = seen only in a search snippet or third-party summary. Only URLs that appeared in my tool output are listed.

---

## 0. Headline takeaways (skeptical read)

1. The bug class is real, recurring, and recent. Sylius (CVSS 8.2, Mar 2026), Medusa (CVE-2025-69871 plus a cluster of 2026 issues), alf.io (CVE-2024-45300), nopCommerce (CVE-2024-58248), Discourse and others all have the same shape: check-then-write on a counter/limit with no lock, atomic UPDATE, or unique constraint.
2. Every fix I could inspect was one of four things: (a) `SELECT ... FOR UPDATE` / row or advisory lock, (b) conditional atomic `UPDATE ... WHERE used < limit`, (c) unique constraint / idempotency key, (d) an app-level mutex (Redis/cart lock). None needed anything exotic.
3. **Caution on commercial signal.** Public dollar costs are thin. Bounties are tiny (many HackerOne race reports in the list below paid $0; Stripe paid $5,000; Dropbox $216). Race-condition CVEs are usually rated Medium. Shopify's own bounty rules exclude race conditions that only bypass plan limits. The strongest "cost" evidence is old (Flexcoin 2014, ~$600K and shutdown) or is hypothetical exposure ("$600,000 of fee-free transactions" at Stripe was a PoC, not realized loss). I found NO public postmortem with a verified, large dollar loss from a modern business-logic race at an established SaaS. Pain is real but mostly "caught by researchers / filed as issues", not "company lost $X".
4. **Many of the 2026 Medusa and Saleor issues look LLM-assisted/automated (very structured, "reproduced 14/30 runs", often filed by new accounts) and several were closed stale/EOL without a fix.** They prove the bug class exists in the code, but not that real users hit it in production. Treat issue counts as a weak signal of demand and a strong signal that the bugs are findable by an automated tool (which is the product's thesis).
5. Whether a runtime concurrency+invariant test would have caught each: for almost all, yes, provided the tool can (i) fire N parallel requests at the same endpoint with the same business key (same coupon / same stock item / same payment), and (ii) check a simple SQL invariant (`used <= limit`, `allocated <= quantity`, `count(*) per business key = 1`). Exceptions are noted per item.

---

## 1. Authoritative research on the bug class

### PortSwigger - "Limit overrun race conditions" [VERIFIED page fetched]
- https://portswigger.net/web-security/race-conditions
- Defines limit overrun as the best-known race type, a subtype of TOCTOU. Examples: redeem a gift card multiple times, reuse a one-time discount code, withdraw/transfer more than balance, reuse a CAPTCHA, bypass brute-force rate limit. "Race window" is the gap between check and update, often milliseconds.
- Prevention guidance: make state changes atomic via a single DB transaction; defense in depth with DB integrity features (e.g., unique constraints); do not rely on sessions for limit enforcement.
- Related pages seen in search results (not individually opened): https://portswigger.net/web-security/race-conditions/lab-race-conditions-limit-overrun (lab: race between applying a discount code and the DB recording its use) [UNVERIFIED beyond snippet].

### PortSwigger - "Smashing the state machine" (Kettle, 2023) [VERIFIED page fetched]
- https://portswigger.net/research/smashing-the-state-machine
- Names real targets but gives no bounty amounts. GitLab invitations: six concurrent invites produced two emails (limit-overrun / object masking). GitLab email-change collision tracked as CVE-2022-4037 (fixed 15.7.2). Facebook 2016 email-change finding. Also an unnamed online shop basket/payment race.
- Single-packet attack: https://portswigger.net/research/the-single-packet-attack-making-remote-race-conditions-local [UNVERIFIED snippet]. Kettle says ~20-30 requests per packet is enough for most races (per a GMO Flatt snippet). Implication for the product: a CI tool with a modest burst (20-50 concurrent requests, HTTP/2 single-packet style or plain asyncio) already reproduces most of these; network jitter in CI can be avoided by running against localhost/compose.
- Flatt Security extension (10,000 requests in ~166 ms, for limit overruns needing huge N): https://flatt.tech/research/posts/beyond-the-limit-expanding-single-packet-race-condition-with-first-sequence-sync [UNVERIFIED snippet].

### Stripe engineering - idempotency keys (Brandur Leach)
- https://stripe.com/blog/idempotency [UNVERIFIED beyond search snippet]. Canonical reference for Idempotency-Key header design. Also https://docs.stripe.com/api/idempotent_requests and https://stripe.dev/blog/because-nobody-likes-being-charged-twice (snippets only).

### Shopify engineering - inventory reservations [partly verified via search summary; page not opened]
- https://shopify.engineering/scaling-inventory-reservations
- Reported: Redis counter per item + separate ledger could drift (oversell/undersell); moved reservations into the same MySQL as the ledger so reserve+claim are one ACID transaction; per-unit rows with composite PK to avoid a single hot lock. The "dated May 12, 2026" detail came from a third-party summary - [UNVERIFIED].
- Relevance: even a top-tier engineering org treats "reservation and ledger must agree" as an invariant worth redesigning for.

---

## 2. Public incidents and disclosures with dollar or business impact

| Incident | What happened | Cost evidence | Fix | Would runtime concurrency+invariant test catch it? |
|---|---|---|---|---|
| Flexcoin (Mar 2014) | Attacker took 896 BTC from hot wallet; company blamed a flaw in the user-to-user transfer code. A German report (pcwelt) says thousands of simultaneous transfer requests were used. | ~$600K; Flexcoin shut down (said it could not cover the loss). Sources: https://www.pcworld.com/article/444202/withdrawal-vulnerabilities-enabled-bitcoin-theft-from-flexcoin-and-poloniex.html , https://www.computerworld.com/article/1611360/bitcoin-bank-flexcoin-shuts-down-after-massive-theft.html , https://www.pcwelt.de/news/Bitcoin-Bank_Flexcoin_schliesst_nach_Diebstahl-Ausgeraubt-8586922.html [all UNVERIFIED - snippets only; none explicitly says "race condition", PCWorld headline says "withdrawal vulnerabilities"; Poloniex also affected per PCWorld title] | Not published | Yes in principle (invariant: sum(balances) conserved / balance >= 0), but this is a 2014 anecdote |
| Starbucks gift cards (2015, Egor Homakov / Sakurity) | Transfer card balance to two cards at once from two sessions; turned $15 into $20 (PoC). | No loss quantified; no bounty confirmed (a search snippet said Starbucks accused him of fraud). https://sakurity.com/blog/2015/05/21/starbucks.html , https://www.schneier.com/blog/archives/2015/05/race_condition_.html , https://www.theregister.com/2015/05/22/hacker_uses_starbucks_infinite_money_for_free_chicken_sandwich/ [UNVERIFIED snippets] | Not published | Yes: invariant sum(card balances) == sum(funded amount) |
| Stripe fee-discount redemption (HackerOne) | Accepting a $20,000 fee discount offer 30 parallel times via Turbo Intruder applied it each time, yielding $600,000 of fee-free processing. First fix was a check; researcher showed a race still existed; second fix worked. | **$5,000 bounty**, severity Medium. https://www.hackerone.com/blog/how-business-logic-vulnerability-led-unlimited-discount-redemption [VERIFIED] | Not detailed in post ("second iteration") | Yes (invariant: one redemption row per discount id). Notable: a first fix passed, a second burst test would have shown it was incomplete - regression value. |
| Instacart coupon redemption | Same promo redeemed multiple times, stackable. HackerOne #157996, 33 upvotes, $0 per aggregator. https://www.hackerone.com/reports/157996 (URL as listed in aggregator; I did not open the report) | $0 per list | unknown | Yes |
| Reverb gift card | Multiple redemption -> "free money". HackerOne #759247, 274 upvotes, $0 per aggregator list. [report page not opened] | $0 per list | unknown | Yes |
| Dropbox coupon codes | Race redeeming coupon. HackerOne #59179, $216. [not opened] | $216 | unknown | Yes |
| Krisp seats | Race on /v2/seats bypasses seat limit. HackerOne #1418419, $0. [not opened] | $0 | unknown | Yes (invariant: seats_used <= seat_limit) |
| Helium credits transfer | Race allows free data credits. HackerOne #974892, $250. [not opened] | $250 | unknown | Yes (conservation of credits) |
| HackerOne itself | "Race condition leads to duplicate payouts" (#220445) and "duplicated payments" on retest (#429026). Both $0 listed. [not opened] | $0 | unknown | Yes |
| Aggregator of all of the above | https://www.github.com/AlittleXYZ/hackerone-reports/blob/master/tops_by_bug_type/TOPRACECONDITION.md | **[VERIFIED fetched]** 62 entries; the pattern is that most are $0 / low. Use as evidence of *frequency*, not *willingness to pay*. | | |
| nopCommerce gift cards | CVE-2024-58248: no locking on order placement, duplicate gift-card redemption. Fixed in 4.80.0. https://nvd.nist.gov/vuln/detail/CVE-2024-58248 , GHSA https://github.com/advisories/GHSA-m83v-mmqj-7jrm [GHSA metadata VERIFIED via API]. Maintainers' tracking issue https://github.com/nopSolutions/nopCommerce/issues/7325 [VERIFIED: "Allow to enable lock for order placement" - fix is an optional, default-off app-level lock; closed] | No $ | Optional global lock around order placement (app-level mutex, not DB constraint) | Yes (invariant: gift_card used amount <= initial) |
| Mattermost | CVE-2024-48872 / GHSA-826h-p4c3-477p: race lets attacker bypass max-failed-login limit using concurrent logins. https://advisories.gitlab.com/golang/github.com/mattermost/mattermost/server/v8/CVE-2024-48872/ [UNVERIFIED snippet] | CVSS 4.8 | patched in 10.0.3+ | Partially: rate-limit counters are not always in the SQL DB |
| Discourse | CVE-2025-24808: parallel requests exceed group DM user limit; fix wraps add-users service in a lock; fixed 3.3.4 / 3.4.0.beta5. https://nvd.nist.gov/vuln/detail/CVE-2025-24808 [UNVERIFIED snippet; GHSA id I guessed was not found in the API so I list only the NVD link] | none | DistributedMutex-style lock | Yes (invariant: group members <= max) |

---

## 3. CVEs / advisories for business-logic races in OSS commerce/booking/billing

| App | ID | Violated invariant | Fix style | Link |
|---|---|---|---|---|
| Sylius (PHP/Symfony/Doctrine) | GHSA-7mp4-25j8-hp5q / CVE-2026-31824, High (CVSS 8.2), published 2026-03-09 | promotion.used <= promotion.usage_limit; coupon.used <= coupon.usage_limit; per-customer coupon limit | Atomic conditional increment (`UPDATE ... SET used = used+1 WHERE used < limit`), new `AtomicOrderPromotionsUsageModifier`; advisory also suggests `FOR UPDATE` and 409 on optimistic-lock conflict | https://github.com/Sylius/Sylius/security/advisories/GHSA-7mp4-25j8-hp5q [VERIFIED] ; fix commit https://github.com/Sylius/Sylius/commit/9b57e87c23271b0d45b620fa2b6e4f1e5fb65221 [VERIFIED via API] |
| alf.io (Java/Spring/Postgres) | GHSA-67jg-m6f3-473g / CVE-2024-45300, published 2024-09-06, fixed 2.0-M5 | promo code usage count <= limit (validity checked twice: two races needed) | Reworked PromoCodeRequestManager / TicketReservationManager / PromoCodeDiscountRepository + a DB view (afterMigrate__018_VIEW_promocode_count.sql); added DiscountIntegrationTest | advisory text fetched via API [VERIFIED]; fix commit https://github.com/alfio-event/alf.io/commit/53b3309e26e8acec6860d1e045df3046153a3245 [VERIFIED files + message start]; release https://github.com/alfio-event/alf.io/releases/tag/2.0-M5 |
| Medusa (TS/Node/Postgres) | CVE-2025-69871 / GHSA-6r9h-3c6p-4chm: registerUsage TOCTOU, "v2.12.2 and earlier" | campaign budget used <= limit; promo usage <= limit | Row locks, see 4.1 | https://github.com/advisories/GHSA-6r9h-3c6p-4chm ; refs include https://github.com/EthanKim88/ethan-cve-disclosures/blob/main/CVE-2025-69871-MedusaJS-TOCTOU.md [GHSA metadata VERIFIED]. **Version conflict**: one aggregator said fixed in 2.12.0 while the CVE says <=2.12.2 affected - don't rely on versions, use the commit/PR below. The usage-limit feature PR https://github.com/medusajs/medusa/pull/13760 merged 2025-11-30 [VERIFIED] so the CVE's version range looks inconsistent. |
| FOSSBilling (PHP) | CVE-2026-43927, fixed in 0.8.0 (promo-code limit race) | promo uses <= max | unknown | https://nvd.nist.gov/vuln/detail/CVE-2026-43927 [UNVERIFIED snippet; API lookup returned nothing] |
| shopper/cart (PHP Composer) | GHSA-9rh9-hf3w-9fgg, published 2026-05-18 | Discount.usage_limit; per-user check always read 0 | unknown | https://advisories.gitlab.com/composer/shopper/cart/GHSA-9rh9-hf3w-9fgg/ [UNVERIFIED snippet] |
| Hi.Events | CVE-2026-57959 promo code race | promo limit | unknown | https://www.sentinelone.com/vulnerability-database/cve-2026-57959/ [UNVERIFIED] |

---

## 4. GitHub issues/PRs in popular Postgres-backed OSS apps (fixed vs. not fixed)

### 4.1 Medusa (github.com/medusajs/medusa) - TypeScript, Postgres + Redis
- **FIXED, merged:** #16012 "Check-then-act races bypass amount guards in payment capture/refund and promotion budgets" -> PR https://github.com/medusajs/medusa/pull/16097 merged 2026-07-22 (commit https://github.com/medusajs/medusa/commit/0b678b4c8b3f22d5fa1a63d1cfefd2bb78cdef47). Issue: https://github.com/medusajs/medusa/issues/16012 [VERIFIED]. Fix: lock rows for the rest of the transaction and re-read totals under lock; stable lock ordering to avoid deadlocks; tests "reproduce each race". Invariants: sum(captures) <= authorized; sum(refunds) <= captured; budget.used <= limit. Issue text says earlier narrower fix #13588 for #13301 (double trigger of complete-cart) - [mentioned inside issue body, not opened].
- **FIXED, merged:** #15360 "Race condition in cart promotions can create duplicate line item adjustments" -> PR https://github.com/medusajs/medusa/pull/15363 merged 2026-05-21 [VERIFIED]. Fix: acquire cart lock *before* fetching cart in updateCartPromotionsWorkflow; adds integration test with concurrent `POST /store/carts/:id/promotions`. Invariant: at most one line_item_adjustment per (item, promotion).
- Closed (state unclear / no linked merged PR): #17032 concurrent carts oversell inventory held on >1 line (reports 14/30 runs oversold; closed 2026-10-18) https://github.com/medusajs/medusa/issues/17032 ; #16502 closed stale; #16997 missing row locks in revertUsage (PR #17018 closed unmerged) https://github.com/medusajs/medusa/issues/16997 .
- Open: #16569 concurrent createReservationItems can oversubscribe (PR #16575 closed unmerged; reporter notes standard flows lock by inventory_item_id so the exposure is direct service callers) https://github.com/medusajs/medusa/issues/16569 ; #17369 concurrent fulfillment duplicates SHIP_ITEM https://github.com/medusajs/medusa/issues/17369 ; #17036 retrying idempotency_key sends again https://github.com/medusajs/medusa/issues/17036 ; #17200 cart completion can leave captured payment without order https://github.com/medusajs/medusa/issues/17200 .
- Skeptic note: maintainers' locking story (Redis/in-memory locking module) means "standard flows" are protected and issues are often about edge paths; some of these issue reports are clearly machine-generated.

### 4.2 Saleor (github.com/saleor/saleor) - Python/Django/GraphQL, Postgres
- **FIXED, merged (with tests):** PR https://github.com/saleor/saleor/pull/19889 "Fix duplicate checkout line created by concurrent adds of the same variant" merged 2026-10-09 (port to 3.x: https://github.com/saleor/saleor/pull/19891; files: saleor/checkout/utils.py, graphql/checkout/mutations/utils.py, test_checkout_lines_add.py) [VERIFIED metadata; no linked issue; body is a one-liner]. Invariant: <=1 checkout line per (checkout, variant).
- **FIXED, merged:** PR https://github.com/saleor/saleor/pull/17776 "Fix race condition with checkout complete process and TransactionEventReport mutation" merged 2025-06-03 [VERIFIED metadata]; PR https://github.com/saleor/saleor/pull/15956 "Handle concurrency checkoutPaymentCreate and checkoutComplete" merged 2024-05-16 - added `Checkout.completing_started_at` lock field + migration; originally caused an order with two payments (inactive charged, active uncharged) [VERIFIED]. Also race-condition test PRs for TransactionProcess https://github.com/saleor/saleor/pull/17970 and price recalculation races (#18115, #18615).
- **NOT fixed / closed EOL:** #19979 "Stock overselling under concurrent checkoutComplete (3.20)": stock 5, 50 concurrent checkoutComplete, 10/20 runs oversold (orders 5-8, remaining_stock down to -3). Reporter suspects `allocate_stocks` passes a single-use generator to two queries (so Allocation query sees empty list). Closed in <8h by a maintainer: "3.20 is end of life, reopen if you reproduce on 3.23" - no fix commit. https://github.com/saleor/saleor/issues/19979 [VERIFIED]. Great *reproduction recipe*, but you would need to confirm on a supported version.
- Closed without linked fix: #19220 duplicate Stripe PaymentIntent in concurrent webhook + checkoutComplete https://github.com/saleor/saleor/issues/19220 [VERIFIED]. Open: #19957 deallocate_stock loses decrements https://github.com/saleor/saleor/issues/19957 ; #19919 voucher usage not released on failure https://github.com/saleor/saleor/issues/19919 ; #19854 overlapping transaction reports overwrite newer charged total https://github.com/saleor/saleor/issues/19854 [titles from search, bodies not read].
- Docs: Saleor stock reservation https://docs.saleor.io/developer/stock/stock-reservation [snippet].

### 4.3 Kill Bill (killbill/killbill) - Java, MySQL/Postgres
- #795 concurrent bundle creations lead to multiple active bundles with same external key (2017-09 to 2017-10) https://github.com/killbill/killbill/issues/795 ; fix commits https://github.com/killbill/killbill/commit/d3352f1e8807006e2a73c03eae4c8035c1e8c913 and https://github.com/killbill/killbill/commit/2f738c1075800436c9768aa97ef14d9da8de7b40 - the first commit message says it only handles the non-race case and "does not handle yet the case of a race condition" -> **partial fix**. Invariant: unique active bundle per (tenant, external_key) [VERIFIED].
- #801 race in createExternalCharges (payInvoice competes with commit event) https://github.com/killbill/killbill/issues/801 [VERIFIED]. #1599 race during invoice payment and Janitor (open) https://github.com/killbill/killbill/issues/1599 [title only].
- Hard to boot (Java, Maven, plugins); lower priority.

### 4.4 Lago (getlago/lago-api) - Ruby/Rails, Postgres, Redis, Sidekiq
- **FIXED, merged 2026-11-18:** PR https://github.com/getlago/lago-api/pull/6798 "Serialize progressive billing invoices per subscription": two concurrent invoice builds both credit the same previous invoice, customer overbilled; fix = Postgres advisory lock on subscription joined to the idempotency transaction [VERIFIED]. Invariant: each prior progressive invoice credited exactly once.
- Merged: PR https://github.com/getlago/lago-api/pull/6911 (idempotency key for x402 credit-purchase replay) [VERIFIED metadata].
- Open: #5870 duplicate wallet top-ups accepted with no idempotency protection https://github.com/getlago/lago-api/issues/5870 ; #6900 same transaction_id on two subscriptions https://github.com/getlago/lago-api/issues/6900 [VERIFIED partially].
- Counter-example (skeptic): #4326 "Potential race condition ... credit before payment confirmation" closed by maintainer as expected behaviour (configurable `invoice_requires_successful_payment`) https://github.com/getlago/lago-api/issues/4326 [VERIFIED]. Shows false-positive risk: some "violations" are policy, not bugs; a tool needs user-declared invariants.

### 4.5 Spree (spree/spree) and Solidus (solidusio/solidus) - Ruby/Rails
- Spree #11284 store credit used twice with two tabs (2021) and #11286 checkout vs add-to-cart race (shipments deleted, order completed with wrong payment) - both **closed 2026-01-16 with a "PRs welcome" comment, not fixed** https://github.com/spree/spree/issues/11284 , https://github.com/spree/spree/issues/11286 [VERIFIED]. Strong evidence the bugs persist for years in a major OSS store; also a reproduction source (unfixed).
- Solidus PR https://github.com/solidusio/solidus/pull/6728 "Improve promotion usage limit tracking" merged 2026-11-17: adds a counter column so the value can be updated atomically; says concurrent orders could bypass the usage limit; adds backfill rake tasks [VERIFIED]. Also issue #4041 store-credit authorization_code duplicates with UUID https://github.com/solidusio/solidus/issues/4041 [title only].

### 4.6 Others checked
- Cal.com: `gh search` on calcom/cal.com failed ("repository may not exist or no permission") - possibly no longer publicly searchable; web search found only generic blog posts (https://cal.com/blog/double-booking), no race-fix PR. [Nothing usable.]
- Zitadel: #10932 "Race conditions when running multiple Zitadel replicas" (closed) https://github.com/zitadel/zitadel/issues/10932 ; #12598 projection race, user grant stuck AlreadyExists https://github.com/zitadel/zitadel/issues/12598 [titles only; event-sourced architecture, harder to apply simple SQL invariants].
- Odoo: #62139 stock unreserve issue; no clean fixed race found in time budget.
- Mastodon / Hyperswitch / BTCPay: searches returned no useful fixed race.

---

## 5. Reproduction candidates (pre-fix version boots, fixed bug, clear invariant)

Ranked by (fix is verifiable) x (ease of boot) x (SQL invariant clarity). All use Postgres unless noted.

| # | App | Repo | Issue / fix | Lang/framework | Boot difficulty | Invariant violated |
|---|---|---|---|---|---|---|
| 1 | **alf.io** | https://github.com/alfio-event/alf.io | CVE-2024-45300 advisory https://github.com/alfio-event/alf.io/security/advisories/GHSA-67jg-m6f3-473g ; fix https://github.com/alfio-event/alf.io/commit/53b3309e26e8acec6860d1e045df3046153a3245 ; pre-fix = release 2.0-M4-2402 (advisory says `<= 2.0-M4-2402`), fixed 2.0-M5 | Java 17 / Spring Boot, **Postgres-only** | Easy-medium: repo has `docker-compose.yml` (listed at repo root) and published docker image `alfio/alf.io` named in advisory; needs an admin user + event + promo code (limit 1) created via UI/API. Requires reservation flow over HTTP with sessions. | `count(ticket_reservation using promo code) <= promo_code.max_usage` (validity checked at two steps, both racy) |
| 2 | **Medusa** (payment/promotion modules) | https://github.com/medusajs/medusa | Issue #16012 https://github.com/medusajs/medusa/issues/16012 ; fix PR https://github.com/medusajs/medusa/pull/16097 (commit 0b678b4c...) | TypeScript / Node, Postgres (+Redis for locking module) | Medium: no root docker-compose; `integration-tests/` dir exists with jest + DB setup; easier via `create-medusa-app` on a pre-fix version + `medusa db:migrate` + seed. Capture/refund needs a payment provider (system provider works). | `sum(capture.amount) <= payment.amount`; `sum(refund.amount) <= sum(capture.amount)`; `campaign_budget.used <= limit` |
| 3 | **Medusa** (cart promotions) | same repo | Issue https://github.com/medusajs/medusa/issues/15360 ; fix PR https://github.com/medusajs/medusa/pull/15363 (merged 2026-05-21, includes concurrent-promotions integration test) | TS / Node, Postgres | Medium (same as above) | `count(line_item_adjustment) per (line_item_id, promotion_id) <= 1`; cart total consistent |
| 4 | **Sylius** | https://github.com/Sylius/Sylius | GHSA-7mp4-25j8-hp5q ; fix https://github.com/Sylius/Sylius/commit/9b57e87c23271b0d45b620fa2b6e4f1e5fb65221 ; affected up to 2.2.2 (2.2.3 fixes) | PHP 8 / Symfony / Doctrine; MySQL default in compose, Postgres is a commented-out option in `docker-compose.yml` (lines seen) | Medium: `docker-compose.yml` + Makefile exist; fixtures via `sylius:fixtures:load`; API-driven repro: `PATCH /api/v2/shop/orders/{token}/complete` concurrently for N carts with same limited coupon. Need to flip compose to Postgres. | `promotion_coupon.used <= usage_limit`; `promotion.used <= used limit`; per-customer coupon uses |
| 5 | **Saleor** | https://github.com/saleor/saleor | PR https://github.com/saleor/saleor/pull/19889 (concurrent add-to-checkout duplicate line) merged 2026-10-09; also PR https://github.com/saleor/saleor/pull/17776 and #15956 (checkout complete races). Unfixed-but-reproducible: issue #19979 (oversell) | Python 3 / Django / Graphene, Postgres | Medium: `.devcontainer/docker-compose.yml` + Dockerfile present; populatedb for seed; GraphQL API (checkoutCreate / checkoutLinesAdd / checkoutComplete) | #19889: `count(checkout_line) per (checkout_id, variant_id) = 1`. #19979: `warehouse_stock.quantity_allocated <= quantity` and `count(orders) <= stock` |
| 6 | **Lago** | https://github.com/getlago/lago-api | PR https://github.com/getlago/lago-api/pull/6798 (progressive billing, advisory lock, merged 2026-11-18) | Ruby on Rails, Postgres, Redis, Sidekiq, Clickhouse for events | Hard-ish: Dockerfile/Dockerfile.dev only in api repo; full stack lives in separate `lago` repo (docker-compose) [not opened]; billing triggers are job-driven, not simple HTTP bursts | each previous progressive-billing invoice credited by at most one later invoice |
| 7 | **Solidus** | https://github.com/solidusio/solidus | PR https://github.com/solidusio/solidus/pull/6728 (atomic usage counter, merged 2026-11-17) | Ruby on Rails, Postgres supported | Medium: `docker-compose.yml`, `.dockerdev` present; sandbox app generation via `bin/sandbox` [not verified] | promotion/promo-code `usage_count <= usage_limit` under concurrent order completion |
| 8 (bonus, unfixed) | **Spree** | https://github.com/spree/spree | #11284 https://github.com/spree/spree/issues/11284 (store credit used twice) - closed, unfixed. Reproduction without fix gives "true positive for the tool" demo | Ruby on Rails, Postgres | Medium (rails app, `spree_cmd` sandbox) | `sum(store_credit applied) <= store_credit.amount` |
| 9 (bonus) | **nopCommerce** | https://github.com/nopSolutions/nopCommerce | CVE-2024-58248 https://nvd.nist.gov/vuln/detail/CVE-2024-58248 ; issue https://github.com/nopSolutions/nopCommerce/issues/7325 ; fixed 4.80.0 | C# / ASP.NET Core; repo has `postgresql-docker-compose.yml` (listed at root) | Easy-medium on paper (compose for Postgres exists); install wizard + gift card setup needed | gift card `used amount <= initial` |

Recommendation for the next step: start with **alf.io #1** (single-purpose Postgres-only Java app, compose file exists, clean advisory, exact version boundary, and the fix commit contains its own regression test to compare against), **Medusa #3 and #2** (fastest to script via HTTP, and fixes include integration tests that prove the race is reproducible), and **Sylius #4** (high-severity CVE; the PHP image + MySQL->Postgres switch is the only friction). Saleor #5 is good for demonstrating a GraphQL-based burst. I have NOT booted any of them; "boot difficulty" is inferred from file listings only.

---

## 6. Fix pattern distribution (from items I inspected)

- Row lock / `SELECT FOR UPDATE` + re-read: Medusa #16097, Sylius workaround, Discourse (lock), Spree (partial in code, too narrow).
- Conditional atomic UPDATE / counter column: Sylius atomic modifier, Solidus #6728.
- Advisory lock / mutex: Lago #6798 (Postgres advisory lock), Medusa #15363 (cart lock via Redis/locking module), nopCommerce (optional global lock), Saleor #15956 (`completing_started_at` timestamp lock).
- Unique constraint / idempotency key: Lago #6911 (idempotency_key digest + DB checks), Stripe idempotency keys, Killbill (unique external key attempt, only partly fixed).

Note for product design: a large share of fixes are app-level locks (Redis/cart/mutex), so the DB may show no constraint at all - the tool's value is the SQL invariant check after the burst, not detecting a missing constraint statically.

## 7. Would a runtime concurrency + invariant test have caught these?

- Plausibly YES (single endpoint or two endpoints, same Postgres row keys, 10-50 parallel requests, post-run SQL check): Sylius, alf.io, Medusa #15360/#16012, Saleor #19889/#19979, Solidus, nopCommerce, Spree store credit, Stripe discount, Starbucks, Instacart, Reverb, Krisp.
- Harder / needs more than HTTP burst: Lago #6798 (triggered by background jobs and thresholds, needs job-level orchestration); Saleor Stripe duplicate PaymentIntent #19220 (the duplicate lives at the external provider, not in the DB - needs a stub provider that counts calls); Mattermost login-attempt counter (may be in cache); Zitadel projection races (eventual consistency; invariant timing-sensitive); Kill Bill (JVM plugin stack, partly timing/bus-event ordering).
- Detection is probabilistic: Saleor #19979 oversold in 10 of 20 runs; Medusa #17032 in 14 of 30. A CI tool needs repeated bursts or higher N to avoid flaky "pass".
- False-positive risk: Lago #4326 (policy not bug); Medusa #16569 (only reachable by calling the service directly, bypassing the locking step used by shipped workflows). Invariants should be user-confirmed, and the harness should enter through public HTTP endpoints.

## 8. Gaps / not found

- No verified HackerOne/Bugcrowd report page was opened (hackerone.com pages themselves were not fetched except the Stripe blog post); report IDs/bounties above come from the aggregator list and are labelled accordingly. Bugcrowd: found no specific race report in my searches (only a Bugcrowd intro blog https://www.bugcrowd.com/blog/racing-against-time-an-introduction-to-race-conditions/ seen in results, not opened).
- No public double-withdrawal postmortem with a verified dollar figure from a modern fintech; Kraken's 2024 case (https://coindesk.com/business/2024/06/19/kraken-says-hackers-turned-to-extortion-after-exploiting-bug-for-3m) was a bounty-rule dispute over a different bug, not a race condition [snippet].
- Practitioner postmortems on duplicate webhooks/double charges exist (DEV Community, Stackademic, e.g. https://blog.stackademic.com/your-payment-webhook-charged-4-200-twice-because-nobody-sent-idempotency-key-ba5186baa2df , https://dev.to/johalputt/postmortem-how-a-stripe-webhook-misconfiguration-caused-100-duplicate-payments-5ggf ) but these are personal/anecdotal blogs, not authoritative; numbers (e.g., "$4,200", "87% of incidents") are UNVERIFIED and likely illustrative.
- Cal.com, Mastodon, Hyperswitch, Odoo: no usable fixed race found in this pass.
