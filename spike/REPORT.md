# Phase 1 Spike #1 — alf.io CVE-2024-45300 (promo code limit overrun)

Date: 2026-11-26. Hand-written Go harness, not the Invarik engine. Goal: test the Phase 1 gate on a real app:
setup time, reproduction rate, and false positives on the fixed version.

## Result: GATE PASSED for this app

| Metric | Target | Result |
| :--- | :--- | :--- |
| Setup time (clone → first verified repro) | < 30–60 min | **22 min** wall clock (AI-driven, with the fix diff as a guide; see caveats) |
| Reproduction rate on pre-fix (2.0-M4-2407) | ≥ 80% | **100%** — 20/20 trials at n=5, **20/20 at n=2** |
| False positives on fixed (2.0-M5) | ~0 | **0** — 0/20 (n=5), 0/10 (n=20) at confirm stage; 0/40 at reserve stage |
| Sequential control on pre-fix | must NOT violate | 0/20 violations → violation is concurrency-caused |

**Concrete evidence (pre-fix, one trial):** promo code with `max_usage = 1`, 5 buyers each holding a pending
reservation, all 5 payment confirmations released at once (send spread ~10–230 µs) → **5 confirmed discounted
tickets** (`OFFLINE_PAYMENT`), limit exceeded 5×. Same flow sequentially → exactly 1.

Invariant (SQL, business-level):
```sql
select pc.max_usage, count(t.id) from promo_code pc
left join tickets_reservation tr on tr.promo_code_id_fk = pc.id
     and tr.status in ('OFFLINE_PAYMENT','DEFERRED_OFFLINE_PAYMENT','COMPLETE','STUCK')
left join ticket t on t.tickets_reservation_id = tr.id
where pc.promo_code = $1 group by pc.max_usage;   -- violation if count > max_usage
```

## What the spike taught us (product-shaping insights)

### 1. Onboarding friction is real and highly app/version-specific — 9 obstacles in one app
| # | Obstacle | Kind |
| :-- | :--- | :--- |
| 1 | Published arm64 image of the pre-fix release ships an x86 JDK → crashes on Apple Silicon (rebuilt on native JRE) | Environment |
| 2 | Event API requires system config `BASE_URL` normally set by a setup wizard | Fixtures |
| 3 | Admin API needs an API-key user + org membership (created via SQL) | Auth/fixtures |
| 4 | Event API fetches an image from a URL (served a local PNG) | Fixtures |
| 5 | Promo-code part of the API errors out and has no `max_usage` field → SQL fixture | Fixtures |
| 6 | M4 CSRF: first cookie token isn't the session token; header name is `X-CSRF-TOKEN` not `X-XSRF-TOKEN` | Auth handshake |
| 7 | M5 CSRF: token comes as a response header, not a cookie | Auth handshake (version-specific) |
| 8 | M5: public GET doesn't create a session; must call `/api/v2/info` first | Auth handshake (version-specific) |
| 9 | M5: contact form keys tickets by `public_uuid`, M4 by `uuid` | API drift (version-specific) |

**Implication:** the "setup in 10 minutes" promise can't come from hand-written scenarios. The engine must
**learn the session/auth handshake from recorded real traffic** (HAR from a browser session or the app's own E2E
tests) and seed fixtures via SQL when APIs are incomplete. Onboarding automation is the core product problem
(confirms the startup review).

### 2. The first invariant I wrote was a false positive (attributed to the wrong cause)
At the *reservation* step, pre-fix alf.io let 5 pending reservations exceed the limit — but **also sequentially**.
That's by-design in M4 (enforced at payment), not a race. Without a sequential control, the tool would have reported
"race condition at reserve-tickets" — wrong root cause, the kind of report that destroys trust.
**Implication:** every attack should auto-run a **sequential control** and report one of:
`VIOLATED (concurrency-caused)`, `VIOLATED (logic bug, also sequential)`, `NO_VIOLATION_FOUND`, `UNVERIFIED`.
Also: invariants must state *which lifecycle state* they constrain (pending vs paid) — needs human confirmation.

### 3. The false-green guard caught two harness failures
Twice the harness "passed" because nothing worked (0/5 requests succeeded due to CSRF; 0 attackers reached payment on
M5 due to API drift). A naive tool would have printed NO_VIOLATION_FOUND. The `UNVERIFIED` rule (no successful
attacked request ⇒ not verified) is mandatory in the engine.

### 4. Real bugs live in multi-step workflows, not single endpoints
The exploitable race is at step 3 of reserve → contact form → confirm payment. A "burst the changed endpoint" design
would fail: each attacker must first be driven into the right state. **Scenario = setup steps (sequential, per actor)
+ one burst step + invariant**. This is a core engine design requirement.

### 5. Race windows are wide; simple barriers suffice
n=2 reproduced 20/20. Goroutine barrier + pre-warmed connections gave 10–230 µs spread on localhost. No single-packet
HTTP/2 tricks needed for this class (consistent with PortSwigger's guidance).

### 6. Observed, not investigated
During the M5 runs the app briefly logged Hikari pool exhaustion (10/10 active, DB-side idle) while my malformed
contact-form requests were failing with 500s. It recovered on its own. Possible connection-handling issue on an
exception path — **unconfirmed**; worth a separate look before claiming anything.

## Caveats (be honest about what this does NOT prove)
- 22 min was an AI agent with full source access and the **upstream fix diff + regression test** pointing at the bug.
  A human on an unknown bug would take longer; finding an *unknown* bug is a different, harder test.
- One app, one bug class (limit overrun). Not yet tested: webhooks/idempotency, oversell, booking.
- Fixtures were partially SQL-seeded; a customer environment may not permit that.

## Next spikes
1. Medusa #15360 (TS, duplicate promotion adjustments; fix PR has a concurrent test) — second stack, GraphQL-less REST.
2. Run the same harness against **latest alf.io** with different flows (other limits, ticket categories) to try to
   find something *unknown* — the real credibility test.
3. A webhook/idempotency target (the most common bug class in research).

## Reproduce
```bash
cd spike/env && docker compose up -d --build           # Postgres + alf.io pre-fix (:8080) and fixed (:8081)
(cd img && python3 -m http.server 8099 &)              # event image for the admin API
./seed.sh 8080 alfio_prefix && ./seed.sh 8081 alfio_fixed
cd ../harness && go build -o harness .
./harness -label prefix -stage confirm -trials 20 -n 5                 # VIOLATED 20/20
./harness -label prefixseq -stage confirm -trials 20 -n 5 -sequential  # control: 0/20
./harness -base http://localhost:8081 -db postgres://alfio:alfio@localhost:55432/alfio_fixed \
          -label fixed -stage confirm -trials 20 -n 5                  # NO_VIOLATION_FOUND
```
Raw per-trial JSON (statuses, send offsets, reservation ids) is in `spike/harness/results/`.
