# Invarik — Phase 0: Wedge, Verdicts, Competitors, Interviews

> Status: draft for review. Competitor claims are from memory and must be verified before any external use.

## 1. Narrowed pitch

> Superseded framing: see "Concept v2" in `invarik_startup_review.md`. Vision = system of record for business-state
> invariants, enforced on every change (human or AI). The wedge below is still the go-to-market entry point.

**Invarik is a concurrency and idempotency regression gate for Postgres-backed APIs that move money or inventory.**
On each PR it attacks the changed endpoints with concurrent bursts and request replays, then checks SQL invariants
against the database and reports exact row-level evidence.

Out of scope for V0.x: UI testing, non-Postgres stores, microservice fan-out, multi-language call graphs,
auto-generated unit tests, LLM-decided verdicts.

Target buyers (where one violated invariant costs real money): fintech/billing, marketplaces, booking/ticketing,
inventory/commerce, usage-metered SaaS (credits/quotas).

## 2. Verdict vocabulary (replaces VERIFIED/proves)

| Verdict | Meaning |
| :--- | :--- |
| `VIOLATED` | An invariant query returned rows, or an assertion failed. Evidence + repro inputs attached. Definitive. |
| `NO_VIOLATION_FOUND (N trials)` | Nothing broke across N attack iterations. Explicitly *not* a proof; confidence grows with N and jitter. |
| `UNVERIFIED` | Could not run (app failed to boot, no scenario mapped to the change, setup error). Never green. |

Rules: UNVERIFIED must never pass a CI gate silently; every report states N, concurrency factor, and what was NOT covered.
"Replay" means re-running the same inputs and seed; it does not guarantee the same interleaving, and the report says so.

## 3. Competitor matrix (verify before use)

| Alternative | What it does well | Gap Invarik targets |
| :--- | :--- | :--- |
| Antithesis | Deterministic simulation testing, finds deep concurrency bugs | Heavy, platform-level, not diff-scoped SQL-invariant evidence for typical web APIs |
| Jepsen / Elle | Rigorous isolation-anomaly checking on databases | Tests databases, not your application's handlers |
| Schemathesis / EvoMaster | API fuzzing from OpenAPI | Checks responses/crashes, not business state invariants |
| Hypothesis stateful / property tests | Great for invariants in-process | Requires writing the model; not wired to PR diff + real DB |
| Semgrep / AI code review | Cheap static flags for read-modify-write without lock | Static: no runtime proof, high noise, no evidence |
| DB constraints (CHECK, EXCLUDE, UNIQUE) | The correct fix for many cases | Invarik should *recommend* these; a schema gap is itself a finding |
| k6 / JMeter | Volume load | Random load, no invariant oracle |

Positioning: concrete, low-false-positive evidence per PR, with schema-gap findings as the cheap on-ramp.

## 4. Validation metrics (gate for Phase 2)

1. Setup time on a real app: target < 30 min from clone to first attack.
2. Reproduction: known historical race reproduced reliably (report trials-to-reproduce).
3. False positives on the fixed version: target ~0.

## 5. Customer interview script (aim: 10 engineers)

Who: engineers/EMs at fintech, billing, booking, marketplace, metered-SaaS teams who have had a state-corruption incident.

1. Tell me about the last incident where data ended up wrong (oversell, double charge, double booking, quota bypass).
2. How was it found, how long until found, what did it cost?
3. Did tests/CI pass beforehand? Why didn't they catch it?
4. What did you do afterward (constraint, lock, test, process)? Is it still guarded?
5. How do you test concurrency or retries today, if at all?
6. If a tool ran in CI and showed the exact rows that broke, what would it need to work on your stack? What would stop you adopting it?
7. How long would you tolerate setup? Who owns that budget?
8. Would this be a team purchase? Who signs? What would you pay for?
9. Who else should I talk to?

Concept v2 probes (add to every interview):
10. Where are your "data must never break" rules written today (docs, tests, constraints, heads)? Who owns them?
11. If a tool proposed your first 10 rules from your schema and past incidents, would you approve them? What would make you trust them?
12. Would security/compliance value row-level evidence that those rules held (SOC 2 / PCI / audits)?

Log per interview: domain, stack, incident type, current guard, adoption blockers, willingness to try.

## 6. Open items for you
- Names of 10 candidates (or channels to find them).
- Confirm the narrowed pitch and verdict names.
