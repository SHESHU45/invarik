# Invarik, explained simply

*A crash test for your data.*

---

## 1. The problem, in one story

A shop sells the **last ticket** to a concert. Two people press **Buy** at the same moment.

The shop's code does what any careful developer would write:

1. Check: "Is there still a ticket left?" → **yes**
2. Then: "Sell it."

But both requests do step 1 **before** either does step 2. Both see "yes". **Both get the ticket.** The shop has
sold one ticket twice.

The same mistake appears everywhere money or stock moves:

| What should happen | What happens when requests arrive together |
| :--- | :--- |
| A "use once" coupon is used once | 5 people use it at the same instant → 5 discounts |
| A payment confirmation credits a wallet once | The payment provider sends the confirmation twice → the wallet is credited twice |
| 1 item in stock → 1 order | 2 orders for 1 item → one customer gets a cancellation email |
| One account per email | Double-click on "Sign up" → two accounts |

These bugs are called **race conditions**. They are hard to find because:

- **The code looks correct** when you read it line by line.
- **Normal tests do one thing at a time**, so they never see it.
- **Real traffic is simultaneous**: double-clicks, retries, mobile networks, payment webhooks, background jobs.
- They are usually found by **customers and accountants**, weeks later.

## 2. Why this matters more now

AI tools now write a large share of backend code. More code ships, faster, and human review can't keep up.
Race conditions are exactly the kind of bug that slips through review.

A real example we found: the e-commerce platform Saleor has instructions for AI coding assistants inside its own code
repository saying *"never check-then-act"*. Its latest release still contains two check-then-act bugs. One of them lets
a **single-use discount code be used by everyone who checks out at the same moment.**

**Writing a rule down doesn't enforce it. Testing it does.**

## 3. What Invarik does (one sentence)

> **Invarik writes down the rules your data must never break, attacks your app the way real traffic does (many
> requests at the exact same moment), and checks the database to prove the rules still hold.**

Like a car crash test: you don't trust the drawing, you crash the car and measure.

## 4. Five words you need

| Word | Plain meaning | Example |
| :--- | :--- | :--- |
| **Rule** (invariant) | Something your data must never break | "A coupon with limit 1 is used at most once." |
| **Scenario** | The recipe for one test: what to prepare, what to fire, which rules to check | "Create a coupon, then 5 users redeem it at once." |
| **Burst** | Many requests released at the *exact same instant* (within microseconds) | 5 "redeem" requests, sent together |
| **Oracle run** | The same scenario done *one request at a time*, as the "correct behaviour" reference | 5 redeems, one after another |
| **Verdict** | The result, with proof | `VIOLATED`: the coupon was used 4 times |

## 5. The full flow, step by step

Running example: **a coupon that may be used only once.**

```mermaid
flowchart LR
    A["1 · Write the rule<br/>'coupon used at most once'"] --> B["2 · Prepare<br/>create a fresh coupon"]
    B --> C["3 · Attack<br/>5 users redeem at the same instant"]
    C --> D["4 · Wait<br/>let background work finish"]
    D --> E["5 · Check the database<br/>is the rule broken?"]
    E --> F["6 · Compare with<br/>one-at-a-time run"]
    F --> G["7 · Verdict + evidence"]
```

**Step 1. Write the rule.** As a database question that lists the rule-breakers:
*"Show me every coupon that was used more times than its limit."* If the answer is empty, the rule held.

**Step 2. Prepare.** Through the app's normal API, Invarik creates a brand-new coupon with limit 1. A fresh one every
time, so tests never interfere with each other or with real data.

**Step 3. Attack.** Invarik sends 5 "redeem" requests, held back until all are ready, then released together. They
leave within microseconds of each other (we measure this).

**Step 4. Wait.** Some apps finish work in the background (for example, crediting a wallet a moment later). Invarik
waits until the database stops changing before judging.

**Step 5. Check the database.** Invarik asks the rule's question in **read-only** mode. It never changes your data
while judging. Answer: *"coupon c-42 → limit 1, used 4 times."*

**Step 6. Compare with the one-at-a-time run.** Invarik runs the exact same recipe with the 5 requests sent one
after another. There, the coupon is used once and the other 4 are politely refused. So the app's logic is right,
and **only simultaneous traffic breaks it**. That's a true race condition, not a mistake in the rule.

**Step 7. Verdict and evidence.** It repeats steps 2–6 many times (20 by default), because races don't happen every
single time, then reports:

```
testapp.coupon_limit  →  VIOLATED
  one at a time:  rule held in 20/20 runs
  all at once:    rule broke in 20/20 runs
  example:        coupon c-42 → limit 1, used 4 times
  evidence:       run.json (every request, timing, and the rule-breaking rows)
```

## 6. Why the one-at-a-time comparison matters

It is what makes a result **trustworthy**. Every result falls into one of four buckets:

| Verdict | What it means in plain words | What you do |
| :--- | :--- | :--- |
| ✅ **NO_VIOLATION_FOUND** | We attacked it many times; the rule always held. | Ship. |
| ❌ **VIOLATED** | Fine one at a time, broken when simultaneous. A real race bug. | Fix before shipping. |
| ⚠️ **INVARIANT_NEEDS_REVIEW** | Broken even one at a time. The *rule* is wrong, or it's an ordinary logic bug. | Check the rule. Never reported as a race. |
| ❔ **UNVERIFIED** | The test never really ran (e.g. login failed, nothing succeeded). | Fix the test setup. Never counted as a pass. |

The last two exist because **a testing tool that cries wolf, or quietly passes when it tested nothing, is worse than
no tool.** We hit both traps during research and built guards against them.

## 7. Architecture

```mermaid
flowchart TB
    S["Scenario file<br/>(the recipe + the rules)"] --> V["Validator<br/>catches mistakes before anything runs"]
    V --> R

    subgraph R["Runner: repeats for every trial"]
        direction LR
        R1["Prepare"] --> R2["Burst"] --> R3["Wait"] --> R4["Judge"]
    end

    R2 -- "HTTP requests" --> APP["Your app<br/>(test environment)"]
    R1 -- "HTTP requests" --> APP
    APP --> DB[("Your database")]
    R4 -- "read-only questions" --> DB

    R --> VER["Verdict engine<br/>one-at-a-time vs all-at-once"]
    VER --> OUT["Report + evidence file"]
    OUT --> CI["Pass / fail in CI<br/>(blocks a risky change)"]
```

| Part | Job | Simple analogy |
| :--- | :--- | :--- |
| **Scenario file** | Describes the test: what to set up, what to fire, which rules to check. Short, readable text. | The recipe |
| **Validator** | Checks the recipe before running: typos, undefined values, unsafe database queries, secrets written into files. | Spell-checker |
| **Runner** | Prepares fresh data, fires the burst, waits for the app to settle, asks the database. | The crash-test machine |
| **Burst engine** | Holds all requests back, then releases them together; measures how close together they left. | Starting pistol |
| **Judge** | Runs the rule's question in a read-only snapshot of the database. | The inspector with a clipboard |
| **Verdict engine** | Compares one-at-a-time with all-at-once and picks the right bucket. | The referee |
| **Report** | Human summary plus a full evidence file (every request, timing, rule-breaking rows). | The crash-test video |

**Safety built in:**
- Runs only against **test environments** (local or explicitly allowed). It refuses public servers by default.
- Judging is **read-only**; it never edits your data.
- Passwords and keys come from the environment, are **never written into files**, and are blanked out in reports.

## 8. Where it runs: today and next

```mermaid
flowchart LR
    T["Today<br/>command-line tool<br/>laptop or CI"] --> N["Next<br/>check on every pull request<br/>incl. AI-written code and dependency upgrades"]
    N --> L["Later<br/>shared library of your company's rules<br/>guardrail for AI coding agents<br/>monitoring in production"]
```

The long-term idea: **one place where a company's data rules live**, checked automatically against every change,
whether a human or an AI wrote it.

## 9. Proof so far

We tested real, popular open-source apps (latest versions, no inside knowledge):

| App | What it is | What we found |
| :--- | :--- | :--- |
| **Medusa** | Online-store platform | Cancel and ship the same order at the same time → canceled order still ships, or stock stays locked forever. Duplicate "ship" click → item shipped twice. Duplicate "return received" → stock counted twice. |
| **Saleor** | Online-store platform | Single-use discount used by every simultaneous checkout. Last item sold twice. |
| **Lago** | Billing platform | Nothing broke: well-protected. *(Also valuable: proof the protections work.)* |
| **alf.io** | Event ticketing | Reproduced a known promo-code security bug (CVE) in 20 out of 20 tries. |

Every finding held in the one-at-a-time run and broke only when simultaneous, so each one is caused by
simultaneous traffic, not by the test. Three look previously unreported (public issue search; not yet reported to
the projects).

## 10. What Invarik is not

- **Not load testing.** It doesn't flood your app with thousands of requests to see if it's slow. It sends a
  *handful* at the *same instant* to see if the data stays **correct**.
- **Not code review or a linter.** It doesn't read your code; it tests what the running app actually does.
  (One bug we reproduced had a lock in the code, just in the wrong place. A code reader would have approved it.)
- **Not a replacement for your tests.** It adds the one thing normal tests can't do: simultaneous traffic.

---

### The 30-second version

> Apps break their own rules when requests arrive at the same moment: double-sold stock, reused coupons, double
> payments. Normal tests and code review miss it, and AI-written code makes it more common. Invarik writes the rules
> down, attacks the app with perfectly simultaneous requests, compares that with a one-at-a-time run, and reports
> proof: either "the rule held" or "here are the rows that broke it."
