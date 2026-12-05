# Invarik — Full Startup Review (Nov 2026)

> Written for the founder. Grounded in four research reports in `docs/research/` (01–04). Where this review says
> "evidence", it points to those files; numbers marked there as unverified are still unverified here.
> Tone: no sugar-coating. The goal is to give the idea its best real shot at becoming a very large company.
>
> **Current status and next steps (updated 2026-11-26): see [`STATUS.md`](STATUS.md).**

---

## Concept v2 — the conceptual shift (agreed Nov 2026)

**From:** a testing tool that finds race-condition bugs.
**To:** the system of record for a company's business rules (invariants), plus the engine that continuously enforces them.

> **Every company has rules its data must never break. Today those rules live in people's heads and get checked by
> customer complaints. Invarik makes them explicit, executable, and enforced — against every change, from humans or AI,
> before and after it ships.**

| | Original concept | Concept v2 |
| :--- | :--- | :--- |
| What it is | Tool that finds race bugs | System of record for business rules + enforcement engine |
| Core asset | Attack scenarios | **Invariant registry**: rules written once, enforced everywhere |
| When it runs | Once, on a PR | Continuously: PR → AI-agent loop → staging → production |
| Who uses it | Backend developers | Developers, **AI coding agents**, reviewers, security/compliance |
| Output | "Bug found" | **Evidence**: violating rows, repro, proof the rule held over N trials |
| Why needed | "Your tests miss races" | "AI writes your code now; something independent must guard your data" |
| Analogy | Niche test tool | What Snyk is for dependencies / Datadog for uptime — for **business-state correctness** |

**Why v2 can be big:** the registry compounds (sticky, reused on every change); usage scales with AI-written code, not
headcount; it reaches security/compliance buyers (bigger ACV); concurrency attacks are just the first enforcement method
on a platform (tenant probes, prod monitoring, more datastores later).

**What does NOT change:** the wedge stays narrow (money-moving Postgres APIs: duplicate webhooks, double charges, limit
overruns), and validation (spike + interviews) still comes before building.

**The new #1 product problem:** v2 only works if teams actually adopt rules. **Get a company's first 10 invariants live in
under 10 minutes** — proposed from schema, code and past incidents; approved with one click. If that works, the big-company
version is credible; if not, it stays a niche test tool. Phase 0 interviews and the Phase 1 spike should measure this too.

---

## 0. The verdict in one page

**The problem is real. The original framing would not have become a big company. A sharper version might.**

| Question | Answer | Confidence |
| :--- | :--- | :--- |
| Is the bug class real and recurring? | Yes. CVEs in 2024–2026 (Sylius CVSS 8.2, Medusa, alf.io, nopCommerce, Discourse), merged fix PRs in Saleor/Medusa/Lago/Solidus, dozens of practitioner posts. | High |
| Do teams catch it before production today? | Mostly no. Dominant detection channel is "a customer complained" or a stray Sentry error. | Medium-high |
| Does anyone already sell exactly this? | No funded product found doing diff-aware concurrency + SQL invariant checks as a PR gate. | Medium (negative search) |
| Is there proven willingness to pay for *this*? | **No.** Zero direct evidence. Adjacent spend (CodeRabbit, Antithesis, Qodo) is large. | High that it's unproven |
| Is it a painkiller? | For payments / billing / booking / inventory / metered-AI teams: plausibly. For everyone else: vitamin. | Medium |
| Can it be a unicorn? | Only if the wedge grows into the **verification layer for AI-written backend code** + compliance evidence. Wedge alone tops out ~$30–100M ARR (estimate). | Low-medium |
| Biggest threats | Antithesis (moving to "verify every PR"), AI review vendors adding runtime checks, GitHub bundling, "just add a DB constraint". | High |
| Biggest killers | Setup friction, flaky/false results, nobody owning the budget. | High |

**Bottom line:** do not build the full engine yet. Spend the next 4–6 weeks proving two things with near-zero code:
(1) you can attack a real open-source app in under 30 minutes and reproduce a known CVE, and
(2) 3–5 teams will commit to being design partners. If both hold, this is worth going all-in on.

---

## 1. What the research actually found

### 1.1 Evidence FOR the idea
1. **Recurring, recent, severe.** Same shape everywhere: check-then-write on a counter/limit without a lock or constraint. Sylius coupon limit overrun (CVSS 8.2, Mar 2026), Medusa payment capture/refund + promotion budget races (fixed Jul 2026), Saleor duplicate checkout lines (fixed Oct 2026), Lago progressive-billing double credit (fixed Nov 2026), Solidus promo usage limit (fixed Nov 2026). *(02)*
2. **First fixes are often wrong.** Stripe's fee-discount race: first fix passed review, a second burst proved it still raced. Pronto salon booking: same pattern. Kill Bill's fix commit literally says it "does not handle yet the case of a race condition." **This is the single strongest argument for the product: verifying the fix, not just finding the bug.** *(01, 02)*
3. **Detection today is customers.** Support tickets, receptionists, daily Stripe reconciliation. Not one account described a CI check that asserts invariants after concurrent bursts. *(01)*
4. **App-level locks hide the problem from static checks.** Many real fixes are Redis/mutex/advisory locks, so the schema shows no constraint. A runtime SQL invariant check sees the truth; a schema linter doesn't. *(02 §6)*
5. **Bursts work.** PortSwigger's research: 20–30 parallel requests reproduce most limit-overrun races. Medusa and Saleor fix PRs include concurrent integration tests, proving the races reproduce over HTTP. *(02)*
6. **Distrust of AI-written tests is growing.** Independent verifier narrative appears across HN, Dan Luu, Stripe Sessions. Sonar survey: 96% don't fully trust AI code; only ~48% always verify (vendor survey, biased). *(03, 04)*
7. **White space + capital.** No direct competitor; Antithesis $105M, Qodo $70M, CodeRabbit ~$550M→reported $1.5B, Greptile $25M. *(03)*

### 1.2 Evidence AGAINST the idea
1. **Zero willingness-to-pay evidence.** The one relevant Ask HN had 5 comments; the responder preferred in-house. *(01, 04)*
2. **Fixes are cheap and well known.** `ON CONFLICT`, `FOR UPDATE`, unique/exclusion constraints. "Just use the DB" is the #1 objection. *(01, 04)*
3. **Dollar losses are thin in public.** Bug bounties for races are mostly $0–$5K; Flexcoin (2014) is the only large public loss. Shopify's bounty rules exclude plan-limit races. *(02)*
4. **"AI writes more races" is vendor-sourced.** CodeRabbit/Sonar say yes; the one independent study (Columbia) didn't list concurrency. The famous AI disasters (Replit, PocketOS) were permissions/environment failures — **not** what Invarik catches. Don't use them in the pitch. *(04)*
5. **Detection is probabilistic.** Saleor oversold in 10/20 runs; Medusa in 14/30. A single burst run will give false "passes". *(02)*
6. **False positives are real.** Lago #4326 was policy, not a bug. Medusa #16569 was only reachable by bypassing the public workflow. Invariants must be user-confirmed and attacks must enter through public endpoints. *(02)*
7. **Category graveyard.** Octomind wound down, Tusk sunset (2026); Mabl, Diffblue, Testsigma small after years; Keploy 17K stars on ~$1.3M. Test-automation companies rarely become unicorns; dev-security and infra/observability do. *(03)*
8. **Platform risk.** Antithesis's pricing page is titled "Verify every pull request." GitHub already gates agent PRs with CodeQL. Greptile/CodeRabbit/Qodo are drifting into runtime validation. *(03)*

### 1.3 Gaps in the research (you must close these yourself)
- **Reddit, Stack Overflow, LinkedIn, X, Discord were not reachable** by the agents. Do a manual pass (queries in §9).
- No interview has happened. All demand evidence is indirect.

---

## 2. What was wrong with the original concept (item by item)

| Original claim | Problem | Fix |
| :--- | :--- | :--- |
| "Industry-agnostic, for every software team" | No wedge. Investors and users ask "who bleeds today?" Research says: payments, billing, booking, inventory, metered-AI. | Lead with one bleeding segment; keep the horizontal engine as the long-term story. |
| "Proves code changes preserve invariants" / `VERIFIED` | Overclaim. Races are probabilistic (10/20, 14/30 repro rates). A false green destroys trust. | `VIOLATED` / `NO_VIOLATION_FOUND (N trials, confidence)` / `UNVERIFIED`. Run repeated bursts by default. |
| Oversell is the hero demo | Duplicate webhooks / double charges / idempotency is the **most common and most money-related** class (9 of 25 incidents). | Make webhook replay + idempotency the hero; oversell/quota second. |
| 5 planted bugs in a guinea-pig app as the demo | Circular. Proves nothing to a skeptic. | Demo = reproduce real CVEs (Sylius, alf.io, Medusa, Saleor) and find **new** bugs in OSS apps. Guinea pig becomes the engine's internal test suite. |
| AI planner is core | For known bug classes, rule packs suffice. AI adds the most risk (wrong invariants → false positives/negatives). | Rules first. AI proposes invariants for user approval only; measure its precision before trusting it. |
| Tree-sitter multi-language call graphs in V0.1 | Huge time sink, leaky with ORMs/DI/dynamic dispatch. | V0.1 maps diff → endpoints with a simple per-framework route map, or just runs all scenarios. Call graph later. |
| "Zero YAML fatigue" | The real friction is booting the app, fixtures, auth, webhooks secrets — not writing invariants. | Make **onboarding** the product: auto-boot via docker-compose, fixture capture, auth token helpers. |
| Self-hosted CLI as the business | Developers expect CLI tools free. Monetization unclear. | Open-source core + paid hosted/CI orchestration, history, evidence, agent integration, compliance reports. |

---

## 3. The reframed thesis (the version that can get big)

### 3.1 The one-sentence company
Vision line (Concept v2): **Invarik is the system of record for the rules your data must never break — enforced on every change, human or AI.**

Wedge pitch (what we say to first customers):
**Invarik is the safety check that runs between AI-written backend code and your production data: it attacks every change the way real traffic will — concurrent, retried, replayed — and shows the exact rows that would have been corrupted.**

### 3.2 Why now
- Agents (Cursor, Claude Code, Copilot, Codex) write a growing share of backend code; review capacity doesn't scale with it.
- Agent-written tests check the agent's own assumptions. An **independent, adversarial, state-level** checker is a different category from "AI writes more tests" (which is the category that failed: Octomind, Tusk).
- Capital is flowing to verification (Antithesis, Qodo, CodeRabbit), so the fundraising narrative exists.

### 3.3 The wedge (first 12–18 months)
**"Idempotency & concurrency gate for money-moving APIs."**
- Bug classes: duplicate webhook/retry processing, double charge/refund, coupon/credit/quota limit overrun, oversell, double booking, partial-failure state.
- Stack: Postgres + HTTP/GraphQL APIs. Languages don't matter (black-box HTTP + SQL).
- ICP: Series A–C fintech, marketplaces, booking/ticketing, billing platforms, AI products with credit/usage metering. 10–150 backend engineers, heavy AI-agent use, at least one past "data was wrong" incident.

### 3.4 How this becomes a $1B+ company (expansion path)
1. **Wedge → standard.** Become *the* way teams prove "no double-spend / no oversell / idempotent" — like Snyk became the way to prove "no vulnerable deps".
2. **Agent guardrail layer.** Ship as an MCP server / agent skill that every coding agent calls before claiming "done". Usage-based pricing per verification run. This is the multiplier: volume scales with AI-written code, not with headcount.
3. **Compliance evidence.** Row-level proof of tenant isolation, idempotency, ledger conservation mapped to SOC 2 / PCI DSS / SOX controls. Moves the buyer from developer to security/compliance; ACV goes from ~$20K to $100K+.
4. **Production invariant monitoring.** Same invariants run continuously against prod replicas ("did reality violate the rule?"). Converges toward Datadog/Sentry territory — where dev-tool unicorns actually live.
5. **More stores and transports.** MySQL, queues (Kafka/SQS), Stripe-style webhook semantics, event-sourced systems.

Honest odds: getting to $1B needs (2) + (3) to work on top of a successful wedge. Research estimate: low single digits to ~10%, which is normal for venture outcomes. A strong $100–500M acquisition (Datadog, GitHub, Snyk, Antithesis, a payments company) is the realistic good case.

### 3.5 Moat (what makes this defensible, since the core idea is copyable)
1. **Invariant + attack library ("rule packs")** for payments, booking, inventory, quotas, webhooks — battle-tested across many real apps. Hard to replicate quickly.
2. **Public benchmark ("RaceBench")**: a reproducible corpus of real OSS race/idempotency bugs (alf.io, Sylius, Medusa, Saleor, Solidus, Lago…). You define the scoreboard; competitors get measured on it. This is the Jepsen playbook: credibility through public, rigorous findings.
3. **Onboarding automation**: whoever makes "attack my real app in 10 minutes" work wins. This is hard engineering and the actual differentiator vs Antithesis.
4. **Evidence format as a standard**: the violation report (rows, seed, replay, N trials) becomes the artifact auditors and PR reviewers expect.
5. **Agent distribution**: being the default verification tool inside coding agents is a distribution moat if achieved early.

### 3.6 Positioning against the biggest threat (Antithesis)
| | Antithesis | Invarik |
| :--- | :--- | :--- |
| Scope | Any distributed system, unknown unknowns | Business-state invariants of money/inventory APIs |
| Setup | Heavy (deterministic hypervisor, SDK, containers) | Minutes (docker-compose + DB URL + rule pack) |
| Price anchor | $2,999/mo Teams, enterprise $20–100K+ | Free OSS core; team plan well below Antithesis |
| Output | Bug found + exact replay | Exact violating rows + business-language invariant + fix suggestion |
| Buyer | Infra / distributed-systems teams | App/backend teams, later compliance |

Message: *"Antithesis is for your database cluster. Invarik is for your checkout, billing and booking code."* Also consider Antithesis as a potential acquirer, not only a competitor.

---

## 4. Product principles (non-negotiable)

1. **Never a false green.** Report N trials and coverage. `UNVERIFIED` must fail or warn in CI, never pass silently.
2. **Precision over recall.** A gate that cries wolf gets disabled. Every violation must come with rows + replay command.
3. **Public entry points only.** Attack via the app's real API, not internal services (avoids Medusa #16569-style false positives).
4. **User-approved invariants.** AI may propose; humans approve; provenance tags (`DB_SCHEMA`, `TEAM_LOCKED`, `AI_PROPOSED`). Lago #4326 shows "violations" can be policy.
5. **Isolated environments only.** Never burst a shared staging DB. Ephemeral DB per run (Testcontainers / template DB).
6. **Recommend the durable fix.** Each violation suggests the DB-level fix (constraint, atomic UPDATE, ON CONFLICT). Turn "just use the DB" from an objection into the product's output.
7. **Black-box first.** HTTP + SQL work for any language; deep code analysis is an enhancement, not a prerequisite.

---

## 5. Go-to-market

### 5.1 Motion
- **Open-source CLI** (Go, single binary) for local and CI use → bottom-up adoption, GitHub stars, trust (self-hosted, code never leaves).
- **Paid cloud/CI tier**: GitHub App with PR comments, run history, flake tracking, hosted runners, team rule management, SSO.
- **Paid enterprise**: compliance evidence exports, self-hosted control plane, agent fleet integration, support.

### 5.2 Demand generation (the Jepsen/PortSwigger playbook)
1. Reproduce 5 public CVEs/bugs on RaceBench; publish write-ups: "Reproducing Sylius CVE-2026-31824 in 40 seconds."
2. Run Invarik against the **latest** versions of Medusa, Saleor, Sylius, Solidus, Spree, Lago, alf.io. Responsibly disclose new findings. Every confirmed new bug = a blog post + credibility with maintainers + inbound.
3. Spree #11284 / #11286 and Saleor #19979 were closed unfixed — demonstrate them, offer fixes upstream. Maintainers become advocates.
4. Content for the AI-agent era: "We ran 50 agent-written checkout endpoints through Invarik; here's how many double-charge."(Run it honestly; publish the number whatever it is.)

### 5.3 Pricing hypotheses to test (not decisions)
- OSS CLI: free forever.
- Team: ~$500–1,500/month per org (or per protected repo), includes hosted runs and PR app.
- Enterprise: $30–150K/year with compliance evidence + agent integration.
- Agent usage: per verification run once the MCP/agent path exists.
Test willingness to pay in interviews with real numbers ("would you pay $1K/month if…?").

### 5.4 First 10 customers — where they come from
- Maintainers and contributors who fixed these bugs (Medusa, Saleor, Sylius, Solidus, Lago, alf.io) — they know the pain and know the ecosystem's users.
- Agencies building on Medusa/Saleor/Sylius for merchants (they ship checkout code for many clients).
- Authors of the incident blog posts found in research 01/04 (payments/webhook post-mortems).
- Fintech/booking/AI-credit startups using Cursor/Claude Code heavily (YC batches, Indie Hackers for the low end).
- Your own network (your current employer's internal teams are not the ICP, but former colleagues at fintechs/marketplaces are).

---

## 6. Risks and kill criteria

| Risk | Early signal | Mitigation | Kill / pivot criterion |
| :--- | :--- | :--- | :--- |
| Setup friction | Spike takes > 1 day per app | Compose auto-detect, fixture capture, auth helpers | Can't get under ~30–60 min on 2 of 3 real apps after 4 weeks |
| Flakiness / false greens | Repro rate < 80% at N=20 | Repeated bursts, single-packet style timing, adaptive N | Can't reliably reproduce known CVEs |
| False positives | Violations that turn out to be policy | User-approved invariants, public endpoints only | > 1 in 5 reported violations are not real bugs |
| No buyer | Interviews: "nice", no budget, no follow-up | Re-target to compliance/security buyer | < 3 of 15 interviewees agree to a design-partner pilot |
| Bundling (Antithesis/GitHub/AI reviewers) | Competitor ships invariant packs | Move faster on rule library + benchmark + agent distribution | A free bundled feature matches the core within your first year |
| AI makes it unnecessary | Agents reliably self-test races | Position as *independent* verifier; evidence for auditors | Measured agent-written code shows near-zero violations on RaceBench |

---

## 7. Investor lens (what you'll be asked and need answers to)
1. Who has paid or committed? → Need design partners / LOIs before raising.
2. Why won't Antithesis / GitHub / CodeRabbit do this? → Focus, setup time, business-invariant library, benchmark.
3. How big? → Wedge $30–100M ARR, platform expansion beyond. Show the path in §3.4.
4. Why you? → You need a credible founding story: deep Postgres/concurrency skill (study pillars 1–2), public RaceBench results, and ideally a co-founder with payments/fintech or dev-tools GTM background.
5. Traction proxy before revenue: OSS stars, real bugs found/disclosed, design partners running it in CI weekly.

**Co-founder note:** devtools companies that scale usually have one deeply technical founder and one who owns GTM/community. Start looking now.

---

## 8. Revised roadmap

### Phase 0 — Customer discovery (weeks 1–4, parallel to Phase 1)
- 15–20 interviews (script in `phase0_wedge.md` §5). Target list in §5.4.
- Ask for **commitments**, not opinions: "Can we run this on your staging app next month?"
- Success: ≥ 3 design partners agree to a pilot.

### Phase 1 — Real-app spike, hand-written Go harness (weeks 1–4)
Targets (from research 02, ranked):
1. **alf.io** CVE-2024-45300 — Java, Postgres-only, docker-compose, pre-fix `2.0-M4-2402`, fix in `2.0-M5`. Invariant: promo usage ≤ limit.
2. **Medusa #15360 / PR #15363** — TS, Postgres, concurrent cart promotions. Invariant: ≤1 adjustment per (line item, promotion).
3. **Saleor PR #19889** (duplicate checkout line) and **#19979** (oversell, unfixed) — Python/GraphQL, Postgres.
4. Stretch: **Sylius** CVE-2026-31824 (needs MySQL→Postgres switch), **Spree #11284** (unfixed).

For each, measure: setup minutes, repro rate at N=20 runs, false positives on the fixed version.
Success gate: setup < ~30–60 min, repro ≥ 80%, ~0 FPs on fixed versions for at least 2 apps.

### Phase 2 — Minimal engine (weeks 5–10), only if Phase 0 + 1 pass
Go single binary: config, ephemeral DB reset, scenario runner (barrier burst, replay, repeated trials), SQL invariants with provenance, evidence report, `invarik replay`, GitHub Action. Rule packs: webhooks/idempotency, limits/quotas, inventory, bookings.
**Detailed plan (Nov 26, after the spikes): `docs/engine_plan.md`.** 13 requirements, each traced to spike evidence;
YAML scenarios; differential verdicts incl. TRANSIENT and INVARIANT_NEEDS_REVIEW; M0–M5 (~3 weeks) with RaceBench
(the 5 hunt findings + 2 known repros + hold cases) as the acceptance suite.

### Phase 3 — RaceBench + public launch (weeks 10–14)
Publish benchmark, CVE reproduction write-ups, any new disclosures. Open-source CLI launch (HN, Postgres community).

### Phase 4 — Design partner pilots → paid (months 4–6)
GitHub App, PR comments, run history. Convert ≥ 2 partners to paid. Then raise pre-seed/seed with evidence.

### Phase 5 — Agent guardrail (months 6–12)
MCP server / agent skill; invariant proposal from diff with measured precision.

---

## 9. Your manual research to-do (gaps the agents couldn't reach)
Search these on Reddit, Stack Overflow, LinkedIn, X; save links + one-line notes into `docs/research/05_manual.md`:
- `"oversold" race condition` · `"double booking" postgres` · `"webhook" "processed twice"` · `"charged twice" idempotency`
- `"race condition" production "stripe"` · `"credits" bypass concurrent requests` · `"FOR UPDATE" fixed our`
- `"how do you test" race conditions CI` · `"concurrency testing" backend`
- LinkedIn: posts by payments/fintech engineers about double charges, idempotency incidents; note people to contact.
Subreddits: r/ExperiencedDevs, r/webdev, r/PostgreSQL, r/node, r/golang, r/django, r/rails, r/SaaS, r/stripe, r/ecommerce.

---

## 10. What NOT to do (traps)
- Don't build the AI planner, Tree-sitter call graph, or dashboard before Phase 1 passes.
- Don't pitch "every industry" or "proves correctness."
- Don't use Replit/PocketOS incidents as evidence.
- Don't hit any shared staging/prod DB with bursts.
- Don't mistake GitHub stars or compliments for demand — count pilots and payments.
- Don't compete with Antithesis on generality; compete on focus and time-to-first-finding.

---

## 11. Decisions for you now
1. Approve the reframed one-liner (§3.1) and wedge (§3.3) — or edit.
2. Which spike target first: alf.io (recommended: Postgres-only, clean CVE) or Medusa (TS, larger community)?
3. Commit to Phase 0 interviews in parallel (you do outreach; I can draft messages and the tracking sheet).

---

## 12. Phase 1 spike learnings (Nov 26, 2026) — see `spike/REPORT.md`, `spike/REPORT_medusa.md`

| | alf.io CVE-2024-45300 | Medusa #15360 |
| :--- | :--- | :--- |
| Setup → verified repro | 22 min, 9 obstacles | ~9 min, 4 obstacles |
| Repro (pre-fix) | 20/20 (even n=2) | 20/20 (even n=2) |
| False positives (fixed) | 0 | 0 |

Strategy-relevant learnings:
1. **Trigger on dependency upgrades, not just first-party diffs.** The Medusa race lived in `@medusajs/core-flows`;
   merchants get the bug and the fix via `npm update`. Pitch: *"Prove your framework upgrade didn't break checkout."*
2. **Framework adapters are the onboarding shortcut.** Seeded starters + token auth (Medusa) took minutes; bespoke
   session/CSRF apps (alf.io) took 3× longer. Ship adapters for Medusa/Saleor/Spree-class ecosystems first.
3. **Engine primitive confirmed:** per-actor setup steps → one burst on a shared key → SQL invariant, plus automatic
   sequential control (cause attribution) and an UNVERIFIED guard (no false greens).
4. **"A lock exists" ≠ safe** (Medusa locked after reading) — runtime evidence beats static review here.
5. **Report availability side-effects of fixes** (fixed Medusa: 60% HTTP 500 at n=20 from lock timeouts).
Open: still untested on an *unknown* bug, and on the webhook/idempotency class.

### 12b. Unknown-bug hunt (latest Medusa 2.23.0) — see `spike/REPORT_hunt.md`
- **1 apparently unreported bug in 9 scenarios (~1 hour):** admin order *cancel ‖ create fulfillment* → canceled orders
  marked fulfilled (payment canceled, stock deducted) or permanently leaked stock reservations; 14/20 and 10/20 concurrent,
  0/20 sequential. Neither workflow takes a lock. Not yet reported upstream (founder's decision).
- 8 storefront scenarios held: popular paths are hardened; **back-office/integration workflows are the soft spot**.
- Differential testing (sequential run = oracle) + mutating-endpoint *pairs* + delay sweeps = the engine's core loop.
- This is the first "found something nobody reported" data point. One is an anecdote, not a hit rate: repeat on 3–5 more apps.
- **Round 2 (+40 min):** grepping core-flows for `acquireLockStep` showed no order workflow outside order-edit locks.
  3 back-office scenarios → 2 more violations at 20/20 vs 0/20 sequential, each triggerable by one double-click:
  duplicate fulfillment (ships twice, stock −2; same root cause as #17369) and duplicate return-receipt confirm
  (phantom restock, +N units; looks new). Cancel ‖ capture held (payment row lock). Medusa total: 12 scenarios, 3 violations.
- **Engine implications:** static "missing serialization" scan to *pick* targets + runtime differential to *prove*;
  enumerate A ‖ A and A ‖ B per aggregate; invariants over side-effect ledgers (stock/money deltas), not just the touched row.
- **Uncomfortable market signal:** Medusa's tracker shows a dense 2026 wave of detailed concurrency reports — others
  (likely AI-assisted) already mine OSS this way. One-off "we found bugs" is commoditizing; the moat must be the
  continuous gate on the customer's own code and invariants.

### 12c. Second app: Lago v1.57.0 (billing) — see `spike/REPORT_lago.md`
- **0 confirmed bugs in 8 scenarios.** Boot took 40 s with 0 obstacles. Defenses: per-customer locks, `lock_version`
  optimistic locking, unique indexes, re-validation under the lock. Credit notes and manual payments are license-gated (untestable on OSS).
- **1 convincing false positive caught:** "invoice paid, 0 credits" in 12/20 concurrent trials at a 2 s check; it healed
  via Sidekiq retry within ~30 s. **Engine requirement: quiescence-aware / eventual invariants for async systems**, or
  billing customers get false alarms on day 1.
- **Hit rate is app-dependent** (Medusa 3/12, Lago 0/8). Most mature teams will see `NO_VIOLATION_FOUND`, so the product's
  value has to be the **regression gate that proves existing defenses still hold** on every PR (including AI-written
  ones), not novelty bug-finding. This strengthens Concept v2 and weakens a "we find bugs" pitch.
- Static lock scan predicted both outcomes (Medusa: unlocked → broke; Lago: locked → held); use it to rank targets.
- Differential runs also surface API-contract divergence (upsert 200 sequentially vs 422 concurrently): a cheap "warning" tier.

### 12d. Third app: Saleor 3.23.50 (GraphQL e-commerce) — see `spike/REPORT_saleor.md`
- **2 violations in 3 scenarios, both 10/10 concurrent vs 0/10 sequential, on the latest release:**
  a limit-1 voucher discounted **every** concurrent checkout (5/5) while its counter said 1–2, with orphaned discounts
  that carry no voucher reference (**appears new**); and oversell (1 unit → 2 orders), a known root cause (#19979) still
  shipped, with the fix in an unmerged PR (#19996). The gift card held, but the loser got a raw "deadlock detected".
- **Strongest Concept v2 evidence yet:** Saleor's own `CLAUDE.md` instructs AI agents "assume every operation runs
  concurrently with itself; never check-then-act", and the release still ships two check-before-lock races.
  Instructions don't enforce; execution plus invariants does. Pitch: *"Your CLAUDE.md says it. Invarik proves it."*
- **Invariant authoring is the hard part:** 2 of my 3 first-draft invariants were wrong (vacuous, or failing the
  sequential oracle). Rule for the engine: an invariant that fails sequentially is quarantined as "needs review", never reported.
- **Count effects, not the app's bookkeeping:** the voucher counter under-reported the abuse 2.5×.
- **Static signal that predicts breaks:** "decision made before the lock" (Medusa #15360, Saleor voucher), not lock density.
- **Running tally (3 hunts, 23 scenarios):** 5 concurrency violations (Medusa 3, Lago 0, Saleor 2), of which 3 look
  new and 2 are known-but-unfixed or same-root-cause; 1 transient false positive caught (Lago); 0 false findings reported.
