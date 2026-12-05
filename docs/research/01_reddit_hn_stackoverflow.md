# 01 - Real-world pain: concurrency / idempotency / invariant bugs (Reddit, HN, SO, adjacent)

Research date: 2026-11-26. Method: ~35 searches and ~45 page fetches.

## READ THIS FIRST: coverage limits (honest disclosure)

- **Reddit and Stack Overflow / Stack Exchange were NOT directly accessible.** WebSearch rejected `reddit.com` and `stackoverflow.com` as domains; WebFetch refused www.reddit.com, old.reddit.com, api.stackexchange.com and dba.stackexchange.com. So the Reddit/SO portion of the brief is essentially **unfulfilled**. The only Reddit item below is a r/Supabase post seen through a Supabase mirror page (I did not open Reddit itself).
- **Hacker News was reachable** (item pages via WebFetch; dates are often only relative, e.g. "9 months ago"; I estimate from today = 2026-11-26 and mark as "~").
- To compensate, most incidents below come from **dev.to, IndieHackers, Medium, vendor forums, Elixir Forum**. Caveats: (a) these are self-published blogs, not threads with a community challenging them; (b) several look **illustrative or marketing-driven** (the author sells a product) and some may be AI-assisted. Each entry is tagged with a confidence flag. Impact numbers are the authors' claims, unverified.
- WebFetch summaries come from a small model; details (esp. year of dev.to posts, which often omit it) may be imperfect. Where a year was not shown I say so.
- Treat the "demand" conclusions as **directional, not statistically meaningful**.

Confidence key: **[FP]** = first-person account of an incident that appears real; **[FP-promo]** = first-person but author sells a related product/service; **[HYP]** = reasoning about a bug / near-miss, no confirmed production impact; **[CTX]** = context/background, not an incident.

---

## 1. Incidents / threads

### Oversell / negative inventory

**1. "We sold the same item 47 times" (Medium / Stackademic)**
- URL: https://blog.stackademic.com/i-trusted-the-database-transaction-it-wasnt-atomic-we-sold-the-same-item-47-times-cd597a85301c
- Date: 2026-04-23 | Platform: Medium | Confidence: [FP-promo], numbers possibly dramatized (author promotes a debugging product)
- Paraphrase: Black Friday; Slack reports of duplicate confirmations for a limited SKU; querying inventory showed -44 units (3 in stock, 47 orders). Default READ COMMITTED + read-then-decrement with no row lock.
- Bug class: oversell / negative inventory. Stack: Java, Spring Boot, JPA, Postgres.
- Found by: duplicate-confirmation chatter in Slack, then a manual inventory query.
- Cost: claims ~$47k refunds, ~$80k all-in.
- Fix: `FOR UPDATE`, then optimistic locking (version column), negative-inventory alerting, concurrent load test.
- Testing tool: Apache Bench (`ab`, 1,000 req at concurrency 100) then a negative-quantity query - i.e. exactly the burst-then-SQL-invariant pattern, done by hand.

**2. Elixir Forum: race conditions in an event-ticketing system with Oban**
- URL: https://elixirforum.com/t/handling-race-conditions-in-an-event-ticketing-system-with-oban/75295
- Date: latest activity 2026-05-13 (original date not shown) | Platform: Elixir Forum | Confidence: [HYP] (builder pre-launch)
- Paraphrase: Builder worries about overselling, inconsistent remaining-quantity counters, payment-vs-expiry races, and non-idempotent restore jobs. Two replies recommend row locking, optimistic locking, and one-row-per-ticket modelling.
- Bug class: oversell, partial failure. Stack: Elixir, Oban, (Ecto/Postgres implied).
- Found by: design review, not an incident. Cost: none. Fix: per-ticket rows, `FOR UPDATE`, optimistic locks. Testing tool: none mentioned.

**3. HN: Shopify "replaced Redis with MySQL for inventory reservations" discussion**
- URL: https://news.ycombinator.com/item?id=49226536 (article: https://shopify.engineering/scaling-inventory-reservations)
- Date: ~Aug 2026 (relative "3 months ago"; the article itself dated May 2026 by a secondary source - unverified) | Platform: HN | Confidence: [CTX]
- Paraphrase: Shopify moved reservations into the ledger DB because the old split (Redis + DB) let payment succeed while inventory was not claimed (or vice versa). Commenters report 200+ purchases/sec on one SKU in flash sales and many insist plain transactions / `FOR UPDATE SKIP LOCKED` already prevent oversell.
- Bug class: oversell, partial failure. Stack: MySQL, Redis. Testing tool: none mentioned. Notable: this is both pain evidence and disconfirming evidence (see section 3).

### Double booking

**4. "The booking system that created 47 double bookings in one morning" (dev.to)**
- URL: https://dev.to/faraz_farhan_83ed23a154a2/the-booking-system-that-created-47-double-bookings-in-one-morning-ad1
- Date: Jan 21 (year not shown; author account created Dec 2025, so probably 2026) | Platform: dev.to | Confidence: [FP]
- Paraphrase: WhatsApp booking bot for a clinic; the slow calendar write let concurrent requests all see the slot as free. 47 double/triple bookings in ~3 hours on launch morning, receptionist noticed.
- Bug class: double booking. Stack: WhatsApp bot + Google Calendar + unnamed DB.
- Found by: receptionist complaint in production. Cost: angry patients, manual verification; no money figure.
- Fix: short-lived DB lock held across the calendar write. Testing tool: none; author says pre-launch testing at ~1 req/min hid the race (real traffic ~10/min).

**5. Pronto salon booking: "two customers almost booked the same slot" (IndieHackers) + dev.to follow-up**
- URLs: https://www.indiehackers.com/post/two-customers-almost-booked-the-same-appointment-slot-in-my-saas-heres-the-one-line-bug-that-caused-it-c3db6243d6 and https://dev.to/prontodev/how-i-solved-double-booking-race-conditions-in-a-multi-tenant-saas-no-redis-no-distributed-locks-3gfa
- Date: ~2026-07-29 (edited Aug 12) | Platform: IndieHackers / dev.to | Confidence: [HYP], good detail
- Paraphrase: Author's "fix" (check-then-insert trigger) was shown by commenters to be racy under READ COMMITTED; a unique key also missed overlaps and NULL staff. Corrected to advisory locks; later found unassigned bookings had no capacity check at all.
- Bug class: double booking. Stack: Postgres/PLpgSQL, Supabase, Next.js, built with Claude Code.
- Found by: commenters + own deliberate testing, no customer impact.
- Fix: `pg_advisory_xact_lock`. Testing tool: hand-rolled concurrency test (5 concurrent requests failed before fix, passed after); a commenter proposed a two-session barrier test. Strong evidence that a "plausible-looking fix" was wrong and only a concurrency test exposed it.

**6. Seat double-booked on a bus-ticket platform (dev.to)**
- URL: https://dev.to/jeremiah_dek/how-i-fixed-a-race-condition-in-a-live-seat-booking-system-and-lost-sleep-over-it-48ii
- Date: Mar 29 (year not shown) | Platform: dev.to | Confidence: [FP]
- Paraphrase: Support ticket said two passengers got one seat. Availability check and write were separate; collapsed into one atomic conditional update plus a Socket.io lock broadcast.
- Bug class: double booking. Stack: Node/JS, MongoDB, Socket.io. Found by: customer support ticket. Cost: not stated. Testing tool: none.

**7. Sentry alert: duplicate overlapping room bookings (blog)**
- URL: https://yunjeongiya.github.io/posts/032-en
- Date: 2026-02-06 | Platform: personal blog | Confidence: [FP]
- Paraphrase: A JPA query expecting one row got two (`NonUniqueResultException`, 96 Sentry events), which took the booking-status dashboard down. Two overlapping bookings were created 6 ms apart by parallel requests; per-slot overlap checks ran in separate transactions.
- Bug class: double booking. Stack: Spring Boot, JPA, MySQL (REPEATABLE READ), Sentry.
- Found by: the exception as a side effect (not by an invariant check). Fix: defensive code, then a single-transaction multi-slot API. Testing tool: none beyond Sentry. Note: the author did not add a DB exclusion constraint.

### Quota / credits / rate-limit bypass, balance races

**8. "The race condition hiding in every SaaS AI feature" (Medium / Level Up Coding)**
- URL: https://levelup.gitconnected.com/the-race-condition-hiding-in-every-saas-ai-feature-00d7b9db7016
- Date: 2026-03-30 | Platform: Medium | Confidence: [FP]
- Paraphrase: Plan limit (prompts/month) was checked, then usage counted after the paid LLM call; five requests in the same second all passed and all triggered paid model calls.
- Bug class: quota bypass. Stack: TypeScript, Claude API, SSE. Cost: unstated (real LLM spend). Fix: increment first, generate second. Testing: none described.

**9. "How I stopped a race condition from creating free money in my wallet system" (dev.to)**
- URL: https://dev.to/tochi27/how-i-stopped-a-race-condition-from-creating-free-money-in-my-wallet-system-5hhc
- Date: Jun 3 (year not shown) | Platform: dev.to | Confidence: [HYP] (reasoned scenario; found by thinking, not incident)
- Paraphrase: Two concurrent debits on a 5,000 balance both succeed for 3,000. Fixed with per-user Redis lock (token + Lua release) rather than a DB-level atomic update.
- Bug class: lost update / negative balance. Stack: Node, Express, Prisma, Postgres, Redis, BullMQ, GitHub Actions CI.
- Testing: has a 103-test suite, fully mocked with no database - i.e. cannot catch this class. Good illustration that CI exists but doesn't exercise concurrency on a real DB.

**10. Starbucks gift-card transfer race (Sakurity)**
- URL: https://sakurity.com/blog/2015/05/21/starbucks.html (coverage: https://www.schneier.com/blog/archives/2015/05/race_condition_.html)
- Date: 2015-05-21 | Platform: security blog | Confidence: [FP], old but canonical
- Paraphrase: Two simultaneous confirm requests from two sessions turned one $5 balance into two $5 transfers; researcher got $16.70 of purchases from $15, succeeded on 6th attempt. Starbucks reacted with fraud accusations.
- Bug class: double-spend / limit overrun. Found by: manual parallel-request attack. Fix: not detailed. Testing tool: two browsers (manual); author notes race bugs need persistence to find. Pre-LLM era; included as a reference case.

### Double charge / duplicate webhooks / missing idempotency

**11. "Stripe webhook race condition that silently charged users twice" (dev.to)**
- URL: https://dev.to/siddhant_jain_18/the-stripe-webhook-race-condition-that-silently-charged-users-twice-and-the-nodejs-fix-36k5
- Date: Mar 20 (year not shown) | Platform: dev.to | Confidence: [FP-promo] (sells KeelStack boilerplate)
- Paraphrase: Slow handler -> Stripe retries -> second run charged/recorded again; surfaced via support tickets, traced through logs.
- Bug class: duplicate webhook / double charge. Stack: Node/TS, Stripe, job queue. Cost: one user billed twice (no $). Fix: atomic idempotency guard keyed on event ID. Testing tool: none named.

**12. Dual-path duplicate credits + lost purchases (dev.to)**
- URL: https://dev.to/belazy/the-race-condition-youre-probably-shipping-right-now-with-stripe-webhooks-mj4
- Date: Jan 14 (year not shown) | Platform: dev.to | Confidence: [FP]
- Paraphrase: Webhook handler and an "eager sync" on the checkout-return page could both credit the same purchase; out-of-order events and Redis outages left subscriptions stuck. Postmortem led to a single enqueue-and-worker path.
- Bug class: duplicate processing, partial failure. Stack: TS, BullMQ/Redis, MongoDB, Stripe. Found by: user reports and daily incidents. Fix: BullMQ job id = Stripe event id, one writer. Testing tool: none.

**13. "Mistakes that cost me real money" (dev.to)**
- URL: https://dev.to/alexcloudstar/stripe-webhooks-in-production-idempotency-retries-and-the-mistakes-that-cost-me-real-money-5haf
- Date: May 15 (2026 likely) | Platform: dev.to | Confidence: [FP]
- Paraphrase: Handler outran Stripe's timeout; retry ~9 s later created a second workspace for one customer, who later cancelled.
- Bug class: duplicate webhook. Stack: Node/TS, Postgres, Stripe. Found by: customer cancelled a week later. Fix: event-id idempotency table in same txn, queue + worker, daily reconciliation. Testing tools: Stripe CLI (`listen`/`trigger`), signed fake payloads - these do not do concurrent replays or invariant checks.

**14. "Stripe sent the same purchase webhook 4 times" (dev.to)**
- URL: https://dev.to/davekurian/stripe-sent-the-same-purchase-webhook-4-times-idempotency-saved-us-4-emails-2k02
- Date: Jun 5 (year not shown) | Platform: dev.to | Confidence: [FP-promo]
- Paraphrase: One event id delivered 4 times; author states 63 of 1,847 stored webhook rows were duplicates, which would have meant 63 duplicate fulfillments without dedupe.
- Bug class: duplicate webhook. Stack: Next.js-style TS, Postgres `ON CONFLICT DO NOTHING`. Fix: PK on event id. Testing: none. Useful data point: duplicate delivery rate ~3.4% by the author's count.

**15. Square developer forum: duplicate payments despite idempotency keys**
- URL: https://developer.squareup.com/forums/t/idempotency-issue-causing-duplicate-payment-attempts-through-the-square-payments-api-integration/27006
- Date: 2026-07-28 (replies to 2026-08-05) | Platform: vendor forum | Confidence: [FP]
- Paraphrase: Site owner sees intermittent duplicate payments on timeouts/refresh/double-click, hard to reproduce even in sandbox; responder says likely a new idempotency key generated per retry.
- Bug class: double charge. Stack: Square Payments API. Impact: duplicate orders, manual reconciliation. Fix: persist key per checkout; no confirmed resolution. Testing: only logging; "hard to reproduce" is the pain.

**16. Ask HN: How do you test payment webhook edge cases?**
- URL: https://news.ycombinator.com/item?id=46949828
- Date: ~Feb 2026 (relative "9 months ago") | Platform: HN | Confidence: [FP]
- Paraphrase: Payment-provider engineer: a payment succeeded but their system did not update because the webhook arrived 45 s late; retries also created duplicate charges. Stripe test mode does not simulate delays/timeouts/failures; team wrote tedious internal mocks. 5 comments total.
- Bug class: duplicate webhook, partial failure. Testing tools: Stripe test mode (insufficient), custom mocks, one commenter's custom proxy that encodes delay/failure/replay in transaction IDs. Only one respondent said they'd rather build in-house than use a hosted tool.

**17. Ask HN: How do you handle duplicate side effects when jobs/workflows retry?**
- URL: https://news.ycombinator.com/item?id=47175746
- Date: ~Feb 2026 (relative) | Platform: HN | 11 points / 11 comments | Confidence: [FP]
- Paraphrase: OP "learned the hard way" that a DB flag check is racy (process can stall between check and act), e.g. duplicated refund + email. Replies: idempotency keys, outbox, processed-requests table, Temporal. No one described how they detect or test it.
- Bug class: duplicate processing. Testing tool: none mentioned; discussion is design-only.

**18. HN comment thread on "Idempotency is easy until the second request is different"**
- URL: https://news.ycombinator.com/item?id=48084085
- Date: ~May 2026 (relative "6 months ago") | Platform: HN | Confidence: [FP] (brief)
- Paraphrase: A commenter says they have literally received duplicate products in the mail from this kind of failure; another says naive step ordering failed for them in practice with processors that return 500 mid-payment. Debate on 409 vs replay; several say a unique constraint is enough for many e-commerce APIs.
- Bug class: double charge/duplicate order. Testing tool: none.

**19. Show HN: Sentinel - prevent duplicate execution using Postgres**
- URL: https://github.com/Sreejay-reddy/Sentinel (HN item https://news.ycombinator.com/item?id=48557569)
- Date: ~Jun 2026 (HN search metadata said 2026-06-16) | Platform: HN | 2 points, 0 comments | Confidence: [FP], tiny
- Paraphrase: Author says they hit customers charged twice / ETL processed twice; idempotency table + `select for update` was missed on some code paths, leaving races. Built a library to enforce it.
- Bug class: duplicate processing. Signal: builders solve it with libraries, but almost no community engagement.

### Partial failure / inconsistent state

**20. Ask HN: When do you need a ledger runtime instead of a database?**
- URL: https://news.ycombinator.com/item?id=46586215
- Date: ~Jan 2026 (search metadata 2026-01-12) | Platform: HN | 1 point, only the OP's own comment | Confidence: [FP], vague
- Paraphrase: Team reports retries breaking balances, races across microservices, and difficulty tracing where money went after incidents; no concrete incident or fix given and nobody else replied.
- Bug class: partial failure / lost updates. Testing tool: none.

**21. HN: "A routine gem update ended up creating $73k worth of subscriptions"**
- URL: https://news.ycombinator.com/item?id=29845724
- Date: 2022-01-07 | Platform: HN | Confidence: [CTX], only tangential (ORM semantic change, not a race)
- Paraphrase: Mongoid `or` semantics changed in a minor version and wrongly billed customers (~$73k). Commenters split: some say integration tests against a production-like DB would have caught it, others say bugs charging unrelated users are hard to test for.
- Included because it is a real money-impact invariant violation ("wrong accounts charged") that a SQL-invariant check could plausibly flag; but it is not concurrency.

### Cross-tenant data leaks

**22. Rails vector search leaked across tenants (Medium / Level Up Coding)**
- URL: https://levelup.gitconnected.com/one-tenant-just-saw-another-tenants-documents-61a35a44f3cb
- Date: 2026-07-29 | Platform: Medium | Confidence: [FP], detection not described
- Paraphrase: RAG vector search did not scope by tenant; tenant filters were also easy to omit in console/jobs/raw SQL. Fixed with NOT NULL `tenant_id` + forced RLS.
- Bug class: cross-tenant leak. Stack: Rails, Postgres RLS, pgvector-style search. Testing: none described.

**23. "Postgres RLS for a multi-tenant SaaS ... and the bug that slipped past it anyway" (IndieHackers)**
- URL: https://www.indiehackers.com/post/postgres-row-level-security-for-a-multi-tenant-saas-what-i-set-up-and-the-bug-that-slipped-past-it-anyway-be5ce43b78
- Date: 2026-09-14 | Platform: IndieHackers | Confidence: [FP]
- Paraphrase: Auth library's user-update endpoint let users write their own `orgId`/`role`, so a user could move into another tenant and RLS would then enforce the new org.
- Bug class: cross-tenant / privilege. Stack: Postgres RLS, Prisma. Fix: mark fields non-writable + before-update guard. Testing: connect as runtime role with no org set and assert zero rows. (Note: this is a logic bug an HTTP-level probe would catch, not a concurrency bug.)

**24. r/Supabase: "Tenant-leak audit in multi-tenant SaaS apps"** (seen via mirror, Reddit not opened)
- URL (mirror): https://supabase.com/contribute/t/860-66969-11493-reddit_post_1swgmtp
- Date: comments 2026-04-27 and 2026-05-09 | Platform: Reddit (r/Supabase) | Confidence: [CTX] / promo
- Paraphrase: Educational post listing five RLS leak patterns (RLS off, `using (true)`, wrong column, SECURITY DEFINER, exposed service key) while promoting the author's MCP audit tool. No incident reported. One commenter moved to per-tenant databases; another promoted a free Supabase auditor.
- Signal: there are already many (free, AI-agent) static auditors for tenant leaks; static schema audit != behavioral testing.

### Academic context (not first-person)

**25. ACIDRain (Warszawski and Bailis, SIGMOD 2017) and Feral Concurrency Control (Bailis et al., SIGMOD 2015)**
- URLs: https://blog.acolyer.org/2017/08/07/acidrain-concurrency-related-attacks-on-database-backed-web-applications/ and https://blog.acolyer.org/2015/09/04/feral-concurrency-control-an-empirical-investigation-of-modern-application-integrity/
- Confidence: [CTX], read via secondary summaries (not the papers)
- Paraphrase: 12 self-hosted e-commerce apps yielded 22 vulnerabilities (inventory corruption, gift-card overspend); most from improper transaction scoping, some from default isolation. Rails apps rely on app-level validations that are unsafe under weak isolation. Notably the detection method uses DB traces, similar in spirit to the proposed tool; and the papers say anomalies rarely trigger under normal low concurrency, so simple observation fails.

---

## 2. Pattern summary

**Frequency by bug class (of the 24 non-academic items above; some items count in 2 classes)**

| Class | Count | Notes |
|---|---|---|
| Duplicate webhook / double charge / missing idempotency | 9 (#11-19) | Most common, and most "real money" |
| Double booking | 4 (#4-7) | Mostly small SaaS builders |
| Oversell / negative inventory | 3 (#1-3) | One dramatic story, one design question, one big-co discussion |
| Quota / credit / balance race | 3 (#8-10) | Includes the AI-spend variant, plausibly growing |
| Partial failure / inconsistent state | 3 (#3, 16, 20) | Often described vaguely |
| Cross-tenant leak | 3 (#22-24) | Mostly RLS misconfiguration, not concurrency |
| Lost updates | ~1-2 | Described as sub-case of #9, #20 |

**How teams detect them today (from these accounts)**
- Support tickets / customer or receptionist complaints (#4, #6, #11, #12, #13) - dominant.
- Exceptions as side effect (Sentry `NonUnique...` in #7), Slack chatter then manual SQL (#1).
- Reviewer/commenter pointing out the race (#5).
- Hand-written concurrent test or `ab` burst plus a SQL check (#1, #5); manual two-browser attack (#10).
- Daily reconciliation against Stripe (#13). Not described anywhere: a CI check that asserts invariants after concurrent bursts.
- Testing in dev is low-concurrency so it hides the bug (#4); mocked-DB test suites cannot catch it (#9); Stripe test mode does not simulate delays/retries (#16).

**Common fixes**
- `INSERT ... ON CONFLICT` on an event-id table (webhooks), by far the most common.
- `SELECT ... FOR UPDATE`, atomic conditional `UPDATE ... WHERE qty > 0`, optimistic version columns, advisory locks, Redis locks, exclusion constraints (bookings), "increment first" for quotas, queue + single worker.
- Fixes are well known and short (often one line to a few dozen). The pain is *knowing which endpoints are unsafe*, and the fixes themselves being subtly wrong (#5).

**Notable pattern:** several first-person fixes were themselves racy until someone tested concurrently (#5, #17's "DB flag check", #19's missed code paths). This is the strongest support for a tool that verifies rather than trusts.

---

## 3. Disconfirming / skeptical evidence

1. **The fixes are cheap and widely known.** Nearly every incident ends in a standard primitive (unique constraint, `FOR UPDATE`, atomic UPDATE). HN commenters on the Shopify thread (#3) assert transactions + row locks simply prevent oversell; on #18 a commenter says a unique constraint "often satisfies" the idempotency contract. Teams may view this as a design-review problem rather than a testing-tool problem.
2. **Heavy tutorial saturation.** Searches returned dozens of dev.to/Medium explainers per bug class, so developers already have free education; a lot of the "incidents" are content marketing (authors selling boilerplates, debugging tools, audits - #1, #11, #14, #24). That weakens it as evidence of buyers.
3. **Frequency of real incidents with $ impact is thin.** Only #1 (possibly dramatized) states a dollar cost; #11, #13, #4 describe one customer or small clinics. Many items are near-misses or reasoning exercises (#5, #8, #9).
4. **Existing partial tools/habits.** Hand-rolled barrier/`Promise.all` tests plus SQL asserts (#1, #5, HN comment "a few well crafted tests that hit the DB from parallel threads then verify invariants"), `race-the-web` (Go, has a CI API, but last push ~Mar 2022, per search snippet), Nuclei race templates, Turbo Intruder (Burp, security-research oriented), Frontrun (Python, Show HN, 2 pts / 1 comment: https://news.ycombinator.com/item?id=49191664), Stripe CLI replay. Also the 2017 ACIDRain 2AD research approach. The category has tools, just none that is a popular CI product (I found no evidence either way on adoption).
5. **Nobody in HN threads asked for this product.** #16 (webhook testing) had 5 comments and the one responder preferred in-house, code-driven proxies over a hosted tool. #17 (11 comments) discussed design patterns only; nobody mentioned testing. #19, #20 got 0-1 comments. Interest is low in these threads.
6. **Setup friction is a real risk (inferred, not stated by users).** The tool needs a running app, seeded data, auth, a DB the tool can query, and a way to know which invariants matter. Mocked-DB suites (#9) and DB-per-test pools show teams run tests in many different ways; HN thread 34602318 shows opinions diverging on test DB realism. A commenter there notes containers do not emulate real clusters well.
7. **Flakiness argument.** Search results note that naive concurrent tests (`Promise.all`) cannot deterministically reproduce races; a probabilistic burst tool risks false negatives (race missed -> false confidence) and developers dislike flaky CI. Deterministic barrier tests need code access.
8. **Many bugs are not found by endpoint bursts:** #4 (external calendar latency), #7 (frontend parallel requests), #12 (two code paths), #15 (client key regeneration), #16 (delayed webhook) need specific timing/topology; a generic burst on changed endpoints may miss them. Cross-tenant leaks (#22-24) are mostly logic/policy bugs not requiring concurrency.
9. **Competing path: static/AI-agent auditors** (e.g. the Supabase tenant-leak MCP tool in #24; AI code review) and DB-level enforcement (exclusion constraints, Postgres 18 temporal constraints) may absorb the demand.
10. **Reddit/SO untested:** I could not check whether those communities say "nobody tests this" or the reverse, so absence of evidence there is a gap, not a finding.

---

## 4. Candid verdict on demand signal

**Pain is real and common; demand for this specific product is unproven and, from what I could see, weak-to-moderate.**

For:
- The bug classes show up repeatedly in first-person accounts, every few weeks of publication, across payments, bookings, and a growing AI-quota variant (#8).
- Detection today is mostly "a customer told us", which is a genuine gap in CI.
- Several fixes were wrong until a concurrency test was run (#5), supporting verification over trust. Writers repeatedly say low-traffic staging hides the race (#4, #1's review) and that test modes do not replay webhooks realistically (#16).
- Vibe-coded / AI-generated backends (several accounts mention Claude Code or AI helpers) probably increase the number of check-then-write bugs.

Against:
- No one in the evidence base asked for or described using a tool like this; the closest, #16, is lukewarm and prefers in-house.
- The dollar impact in verifiable accounts is small; the large-company threads (Shopify) rely on well-understood DB features and in-house engineering.
- Buyers are mostly solo/small-team builders who are price-sensitive, and who fix a bug once with a known pattern. Larger teams that can pay have mature DB practices and in-house harnesses.
- Reliability risk (false negatives, flaky CI) and setup friction (auth, seeded data, which invariants to assert) are the likely adoption killers, and nothing here shows teams would write the invariants.

**Strength of signal: 3/10 as direct evidence of willingness to pay; 6/10 as evidence of a real recurring problem.** I would not treat this research as validation. Next steps that would produce real signal: (1) re-run this with Reddit/SO access (r/ExperiencedDevs, r/PostgreSQL, r/stripe and Stack Overflow "[race-condition]" questions) from a machine that can browse them; (2) interview 10-15 teams with Stripe + Postgres backends about their last duplicate/oversell incident and whether they would run a PR-time burst check; (3) test with a free open-source prototype on real repos and count real violations found (the ACIDRain study found 22 across 12 apps, a useful benchmark).
