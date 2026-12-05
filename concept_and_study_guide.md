# Invarik — Pinpoint Concept & Technical Study Guide

> [!IMPORTANT]
> **Core Thesis (Horizontal Developer Infrastructure):** We are building **industry-agnostic verification infrastructure**—like Sentry, Postman, or Temporal, built for *every* software team. Instead of another generic AI unit-test generator or browser-clicking bot, we are building an **adversarial backend & state verification engine** that proves code changes preserve critical application invariants (inventory, bookings, multi-tenant permissions, usage quotas, state machines, and transactions) under real-world concurrency, retries, and partial failures.

---

## 1. The Pinpoint Concept

### Product & CLI Identity
- **Product Name:** **Invarik**
- **CLI Command:** `invarik` (`invarik init`, `invarik check`, `invarik replay`)
- **Config Directory:** `.invarik/`

### One-Line Pitch
**Invarik** is an automated change-verification engine (CLI + CI/PR Gate) for **any backend application** that analyzes code changes, executes adversarial runtime scenarios (concurrent bursts, duplicate retries, mid-flight failures), and proves against the database that application rules and state invariants still hold.

### Why This Is a Universal Tech Problem Across All Industries
When a developer—or an AI coding agent like Cursor, Copilot, or Claude Code—modifies an API or workflow, traditional unit tests and AI browser E2E tools only check **surface behavior**:
- Did the mocks pass?
- Did the API return `HTTP 200 OK`?
- Did the UI show a green `"Success"` toast?

Across **every industry**, all three can be **true** while underlying application state silently corrupts:

| Industry / Domain | Classic Escaped Production Bug | Underlying State Invariant (Same Engine!) |
| :--- | :--- | :--- |
| **E-Commerce & Retail** | 5 buyers checkout the last 1 item simultaneously; 3 orders confirm | `inventory.stock >= 0` and `sold <= initial_stock` |
| **Healthcare / Travel / Booking** | Two users reserve the exact same 10:00 AM doctor slot or flight seat | `COUNT(active_bookings_per_slot) <= 1` |
| **B2B SaaS & AI Platforms** | Parallel API calls bypass a 100-credit plan quota, or expose Tenant B's rows to Tenant A | `credits_used <= plan_limit` and `row.tenant_id == actor.tenant_id` |
| **Logistics & Operations** | Network webhook retry assigns the same driver or warehouse bin twice | Idempotency: `1 event_id == 1 state transition` |
| **Gaming & Loyalty** | Double-tapping "Claim Reward" duplicates rare items or promo codes | One-time transition: `UNCLAIMED` → `CLAIMED` (never twice) |
| **Fintech & Billing** | Concurrent withdrawals or partial crashes corrupt account balances | Conservation: `opening + credits - debits == closing` |

### Scope Discipline: What Is In vs. Out

| Dimension | Included in Pinpoint Concept | Explicitly Cut (Avoid the Tar Pit) |
| :--- | :--- | :--- |
| **Primary Target** | Universal Backend APIs + Relational/Transactional State (e.g., PostgreSQL) | Arbitrary CSS / visual UI layout testing |
| **Core Asset** | Executable State Invariants (SQL + API + Auth rules) & Regression Scenarios | Auto-generated mock-heavy unit tests |
| **Execution Style** | Adversarial runtime checks (concurrency barriers, replay, boundary & auth inputs) | Blind locator/assertion "self-healing" |
| **Environment** | Runs inside developer CLI or existing CI runner (Testcontainers / Docker DB) | Universal auto-orchestrator for arbitrary cloud infra |
| **AI's Role** | Reads `git diff` + schema to **propose** impact, invariants, and attack plans | Deciding `PASS`/`FAIL` (deterministic code & SQL own the verdict) |

---

## 2. System Architecture & Trust Boundary

```mermaid
flowchart TD
    PR["Code Change (Git Diff + Repo + DB Schema)"] --> Analyzer["1. Change & Dependency Analyzer (AST + Call Graph)"]
    Analyzer --> Contracts["2. Invariant Registry (Approved SQL, State & Auth Rules)"]
    Analyzer --> Planner["3. AI Adversarial Planner (Structured Output)"]
    Contracts --> Planner
    Planner --> Harness["4. Deterministic Execution Harness"]

    subgraph Execution["Adversarial Runtime Checks"]
        Harness --> Conc["Barrier-Synchronized Concurrent Bursts"]
        Harness --> Idemp["Duplicate Request & Webhook Replays"]
        Harness --> Fault["Boundary, Quota, Tenant & Rollback Scenarios"]
    end

    Conc --> Inspector["5. DB State & Differential Inspector"]
    Idemp --> Inspector
    Fault --> Inspector
    Contracts --> Inspector

    Inspector --> Verdict["Deterministic Verdict Engine (VERIFIED / VIOLATED / UNVERIFIED)"]
    Verdict --> Report["Evidence Report (Exact SQL Diff, Traces & Repro Seed)"]
```

### Sequence of a Single Verification Run

```mermaid
sequenceDiagram
    participant Dev as Developer / CI
    participant Engine as Invarik Engine
    participant LLM as AI Planner
    participant API as Target App API
    participant DB as Application DB (Isolated)

    Dev->>Engine: Trigger check on git diff
    Engine->>DB: Introspect tables, keys & constraints
    Engine->>LLM: Send changed code + call graph + schema + active invariants
    LLM-->>Engine: Return structured Adversarial Test Plan (JSON)
    Engine->>DB: Seed clean fixture state & snapshot baseline (T0)
    par Concurrent / Replay / Cross-Tenant Execution
        Engine->>API: Worker A (Barrier released at t=0ms)
        Engine->>API: Worker B (Barrier released at t=0ms)
    end
    Engine->>DB: Snapshot post-execution state (T1) & run SQL invariant queries
    Engine-->>Dev: Deterministic Verdict + Exact Row/State Violation Proof
```

> [!CAUTION]
> **The Golden Trust Boundary:** An LLM must **never** be allowed to silently modify an approved invariant or mark a failed assertion as "acceptable." AI proposes hypotheses and attack inputs; deterministic code executes requests, queries database state, and computes the final verdict.

---

## 3. Technical Study Curriculum (What to Research & Master)

To build a universal verification engine with deep engineering credibility, study these **five pillars** in order.

### Pillar 1: Database Concurrency, Isolation & Universal State Invariants
This is your computer science foundation. Every stateful application—whether managing stock, seats, SaaS quotas, or balances—relies on the same database guarantees.

- **Concepts to Study:**
  - **ACID Anomalies:** Dirty Reads, Non-Repeatable Reads, Phantom Reads, **Lost Updates** (classic oversell/quota bypass), and **Write Skew** (classic double-booking anomaly where two transactions read overlapping empty slots and both insert).
  - **PostgreSQL Isolation Levels:** Why PostgreSQL defaults to `READ COMMITTED` (where read-modify-write in application memory causes race conditions) vs. `REPEATABLE READ` vs. `SERIALIZABLE`.
  - **Locking & Exclusion Patterns:** Pessimistic row locking (`SELECT ... FOR UPDATE`), atomic conditional updates (`UPDATE products SET stock = stock - $1 WHERE id = $2 AND stock >= $1`), Optimistic Concurrency Control (`version` columns), and PostgreSQL `EXCLUDE` constraints (for preventing overlapping time bookings).
  - **The 4 Universal Classes of State Invariants:**
    1. **Conservation & Bounds:**
       $$\text{Remaining Quota/Stock} = \text{Initial Capacity} - \sum \text{Allocated} \ge 0$$
    2. **Exclusivity / Cardinality:** At most $K$ active assignments per resource/slot (`COUNT(*) <= K`).
    3. **State Machine Validity:** Legal directed transitions only (e.g., `DRAFT` → `CONFIRMED` → `CANCELLED`, never `CANCELLED` → `SHIPPED`).
    4. **Multi-Tenant & Auth Isolation:** A request authenticated as `Tenant A` must yield $\Delta \text{rows} = 0$ across all records belonging to `Tenant B`.
- **Mini-Lab Exercise:** Build a 50-line `/reserve-seat` or `/buy-item` endpoint under `READ COMMITTED`, fire 10 simultaneous requests for 1 remaining item, watch 4 orders succeed with `-3` stock, and fix it using `FOR UPDATE`, atomic `WHERE`, and `SERIALIZABLE`.

---

### Pillar 2: Distributed API & Workflow Failure Modes
Beyond concurrency, real-world regressions happen when networks fail, clients retry, or background events arrive out of order.

- **Concepts to Study:**
  - **Idempotency Keys:** How `Idempotency-Key` headers work across order creation, job scheduling, and webhooks—including concurrent race conditions *between* two identical retry requests.
  - **Webhook Replay & Out-of-Order Events:** Handling `order.completed` or `job.finished` arriving twice, or arriving *before* the initial creation event commits.
  - **Partial Failures (Dual-Write Problem):** What happens when an endpoint mutates table A, throws an unhandled error before mutating table B (missing database transaction wrapper), or triggers an external side-effect before DB rollback (**Transactional Outbox Pattern**).

---

### Pillar 3: Static Code Analysis & Change Impact Mapping
Your engine must work cleanly on large codebases by extracting only the exact slice of code and schema affected by a change.

- **Concepts to Study:**
  - **Git Diff Parsing:** Parsing unified diffs (`git diff main...HEAD`) to locate exact modified line ranges and enclosing functions/classes.
  - **Tree-sitter (Multi-Language AST Parsing):** Fast, language-agnostic syntax tree parsing (supports TypeScript, Python, Java, Go, Rust, C#) to extract API routes, service dependencies, and ORM/SQL queries.
  - **Reverse Call-Graph Traversal:** Tracing a change in a shared helper (e.g., `QuotaService.canConsume()` or `InventoryRepo.decrement()`) upward to every API endpoint that calls it.
  - **Database Schema Introspection:** Querying `information_schema` and `pg_catalog` (`pg_constraint`, foreign keys, `CHECK` constraints, `UNIQUE` indexes) to discover what the DB enforces natively vs. what relies fragilely on application code.

---

### Pillar 4: Deterministic Adversarial Execution & State Diffing
Load testing tools (`k6`, `JMeter`) generate random volume. A verification engine executes **surgical, deterministic** fault scenarios.

- **Concepts to Study:**
  - **Barrier Synchronization (Exact-Millisecond Bursts):** Holding $N$ worker threads/coroutines at an in-memory barrier and releasing all $N$ HTTP requests at the exact same instant so they collide inside the target endpoint's transaction window.
  - **Fast Ephemeral State Reset:** Using Testcontainers + fast table reset (`TRUNCATE ... RESTART IDENTITY CASCADE` or PostgreSQL template DBs) to run 10 isolated scenarios in seconds.
  - **Before/After State Diffing:** Snapshotting relevant tables at $T_0$ and $T_1$ to compute exact state deltas ($\Delta \text{stock}$, $\Delta \text{bookings}$, orphaned child records, cross-tenant mutations).
  - **Property-Based Edge Generation:** Inspired by Hypothesis / QuickCheck—testing boundary values (`0`, `-1`, `MAX_INT`, empty arrays, expired timestamps, unauthorized tenant IDs) against fixed invariants.

---

### Pillar 5: Structured LLM Reasoning & Guardrails
How to make AI an accurate planner without letting hallucinations corrupt test verdicts.

- **Concepts to Study:**
  - **Schema-Constrained Structured Outputs:** Forcing the LLM to emit strict JSON (affected workflows, candidate SQL invariant queries, adversarial HTTP payloads, concurrency factor).
  - **Provenance Tagging:** Marking every rule's origin:
    - `DB_SCHEMA` (100% deterministic from DB constraints)
    - `TEAM_LOCKED` (approved by developer in repo)
    - `AI_PROPOSED` (new hypothesis surfaced on PR for 1-click approval)
  - **Compile Once, Execute Deterministically:** AI designs the scenario when code changes; deterministic code executes it and checks strict SQL/HTTP predicates.

---

## 4. V0.1 Hands-On Prototype Blueprint (Multi-Domain Showcase)

To prove your engine is **industry-agnostic** right from V0.1, build two clean projects side-by-side:

### Part A: The "Guinea Pig" SaaS & Commerce Platform (Deliberately Vulnerable)
Build a compact, realistic backend app (5 endpoints backed by PostgreSQL) that spans universal SaaS, e-commerce, and booking patterns, with **5 real-world bugs** on separate git branches:
1. `bug/inventory-oversell` *(E-Commerce)*: Concurrent `POST /orders` oversells limited product stock below `0`.
2. `bug/slot-double-booking` *(Booking / Healthcare)*: Concurrent `POST /bookings` assigns two users to the same resource & time window (Write Skew).
3. `bug/saas-quota-bypass` *(B2B SaaS / AI)*: Parallel `POST /projects/generate` calls exceed a workspace's `max_monthly_credits` limit.
4. `bug/duplicate-webhook` *(Integrations / Logistics)*: Replaying `POST /webhooks/fulfillment` dispatches two shipments for a single order.
5. `bug/partial-tx-corruption` *(Core Backend)*: Cancelling an order marks `orders.status = 'CANCELLED'` without restoring `inventory.stock` when an error occurs mid-handler.

### Part B: The V0.1 Invarik CLI
Build the CLI (`invarik check --base main`) that inspects any of those 5 branches and automatically catches the state corruption:

1. **Ingest:** Parses `git diff main...HEAD`, identifies affected routes/models, and introspects PostgreSQL tables (`products`, `orders`, `bookings`, `workspaces`, `shipments`).
2. **Load or Propose Invariants:** Evaluates SQL/state invariants stored in `.invarik/invariants.json` (and suggests missing ones):
   - `non_negative_stock`: `SELECT id, stock FROM products WHERE stock < 0;` (`0 rows`)
   - `unique_slot_booking`: `SELECT resource_id, slot_time FROM bookings WHERE status = 'CONFIRMED' GROUP BY 1, 2 HAVING COUNT(*) > 1;` (`0 rows`)
   - `workspace_quota_cap`: `SELECT id FROM workspaces WHERE credits_used > credit_limit;` (`0 rows`)
   - `single_shipment_per_order`: `SELECT order_id FROM shipments GROUP BY order_id HAVING COUNT(*) > 1;` (`0 rows`)
3. **Attack:** Fires baseline sanity request → 5-way barrier-synchronized burst → duplicate webhook/request replay → boundary & unauthorized-tenant probes.
4. **Report:** Outputs a crisp Markdown / PR Evidence Table:

```markdown
## Verification Verdict: VIOLATED (1 Critical State Invariant Broken)

Changed Endpoint: `POST /api/v1/orders`
Scenario Triggered: `5x Barrier-Synchronized Checkout Burst (Item Stock: 1, Requested Qty: 1 each)`

| Metric / Invariant | Expected | Observed | Status |
| :--- | :--- | :--- | :--- |
| HTTP 200 Confirmations | <= 1 | 4 | FAILED |
| `products.stock >= 0` | >= 0 | -3 | VIOLATED |
| Confirmed Orders == Stock Deducted | 4 == 4 | 4 == 4 | PASSED |

Deterministic Replay: `invarik replay --run-id 7c4e91`
```

> [!TIP]
> **Why This Demo Convinces Any Industry:** Whether you show this to an e-commerce CTO, a SaaS founder, a healthcare booking team, or a fintech lead, they immediately see a bug where unit tests and Playwright UI tests were **100% green**, while your engine caught silent database corruption in seconds.

---

## 5. Strategic Guardrails (For Turning It Into a Company)

1. **Horizontal Engine, Domain Rule Packs:** Keep the core product 100% industry-agnostic, and ship optional built-in "Rule Packs" (e.g., *SaaS Multi-Tenancy & Quotas*, *Inventory & Orders*, *Scheduling & Bookings*, *Ledgers & Billing*) for instant 5-minute onboarding.
2. **Zero "YAML Fatigue":** Auto-infer plain SQL/JSON invariants from DB schemas + code diffs, letting developers approve rules in one click rather than writing custom DSLs from scratch.
3. **Self-Hosted Runner Model:** Run inside the developer's local Docker or the company's own GitHub Actions runner so proprietary code and test databases stay inside their infrastructure.

---

## 6. Decisions to Lock Down Next

With **Invarik** locked in as the product and CLI name, decide on **two things** when you're ready to start building:

1. **Invarik Engine Language:**
   - **TypeScript (Node/Bun) or Python:** Fastest LLM structured-output ecosystem + Tree-sitter bindings.
   - **Go:** Best single-binary CLI distribution + native goroutine barriers (`sync.WaitGroup`) for concurrent request bursts.
   - **Java / Kotlin:** Strong if you prefer JVM ecosystems.
2. **Target "Guinea Pig" App Stack:** Pick whichever backend framework + PostgreSQL you code fastest in (Node/Express/NestJS, Python/FastAPI, Go, or Java/Spring Boot)—since Invarik talks over **HTTP + SQL + Git/Tree-sitter**, your engine works across stacks!
