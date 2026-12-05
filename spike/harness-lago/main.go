// Phase 1 "unknown bug" hunt #2: Lago v1.57.0 (open-source usage billing; Rails + Postgres + Sidekiq).
// Hand-written differential harness (NOT the engine): each scenario runs N actions sequentially (oracle) and
// concurrently (barrier), then checks an SQL invariant. Finding = holds sequentially, breaks concurrently.
// Trials where no attacked request succeeded are UNVERIFIED.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	base   = flag.String("base", "http://localhost:3030", "Lago API base URL")
	dsn    = flag.String("db", "postgres://lago:lago@localhost:55434/lago", "Postgres DSN")
	envf   = flag.String("env", "../env-lago/.env", "file holding LAGO_ORG_API_KEY (local test key)")
	only   = flag.String("scenario", "all", "scenario to run")
	n      = flag.Int("n", 2, "parallel actors")
	trials = flag.Int("trials", 10, "trials per mode")
	swap   = flag.Bool("swap", false, "paid_vs_failed: actor 0 sends 'failed', actor 1 'succeeded'")

	ctx    = context.Background()
	db     *pgx.Conn
	apiKey string
	hc     = &http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 128}}
)

type resp struct {
	Status int
	Body   map[string]any
	Raw    string
}

func call(method, path string, body any) resp {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	r, err := hc.Do(req)
	if err != nil {
		return resp{Raw: err.Error()}
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	out := resp{Status: r.StatusCode, Raw: string(raw)}
	_ = json.Unmarshal(raw, &out.Body)
	return out
}

func expect(r resp, what string) resp {
	if r.Status < 200 || r.Status >= 300 {
		fatal(fmt.Errorf("%s: HTTP %d %s", what, r.Status, trunc(r.Raw, 300)))
	}
	return r
}

func trunc(s string, k int) string {
	if len(s) > k {
		return s[:k]
	}
	return s
}

func str(m map[string]any, path ...string) string {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = mm[p]
	}
	s, _ := cur.(string)
	return s
}

func burst(k int, sequential bool, action func(i int) resp) ([]resp, time.Duration) {
	out := make([]resp, k)
	if sequential {
		for i := range out {
			out[i] = action(i)
		}
		return out, 0
	}
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	sent := make([]time.Time, k)
	for i := 0; i < k; i++ {
		ready.Add(1)
		done.Add(1)
		go func(i int) {
			defer done.Done()
			ready.Done()
			<-start
			sent[i] = time.Now()
			out[i] = action(i)
		}(i)
	}
	ready.Wait()
	close(start)
	done.Wait()
	lo, hi := sent[0], sent[0]
	for _, s := range sent {
		if s.Before(lo) {
			lo = s
		}
		if s.After(hi) {
			hi = s
		}
	}
	return out, hi.Sub(lo)
}

func okCount(rs []resp) (c int) {
	for _, r := range rs {
		if r.Status >= 200 && r.Status < 300 {
			c++
		}
	}
	return
}

func hist(rs []resp) map[int]int {
	h := map[int]int{}
	for _, r := range rs {
		h[r.Status]++
	}
	return h
}

func firstErr(rs []resp) string {
	for _, r := range rs {
		if r.Status < 200 || r.Status >= 300 {
			return trunc(r.Raw, 200)
		}
	}
	return ""
}

func f1(sql string, args ...any) float64 {
	var v float64
	fatalIf(db.QueryRow(ctx, sql, args...).Scan(&v))
	return v
}

// ---------- fixtures ----------

func uid(p string) string { return fmt.Sprintf("%s-%d", p, time.Now().UnixNano()) }

func newCustomer() string {
	ext := uid("cust")
	expect(call("POST", "/api/v1/customers", map[string]any{"customer": map[string]any{
		"external_id": ext, "name": "Spike Customer", "currency": "EUR"}}), "create customer")
	return ext
}

// newWallet creates a wallet with `granted` free credits (rate 1 credit = 1 EUR) and waits until it's settled.
func newWallet(cust string, granted string) string {
	r := expect(call("POST", "/api/v1/wallets", map[string]any{"wallet": map[string]any{
		"external_customer_id": cust, "rate_amount": "1", "currency": "EUR", "name": "spike",
		"granted_credits": granted}}), "create wallet")
	wid := str(r.Body, "wallet", "lago_id")
	if wid == "" {
		fatal(fmt.Errorf("no wallet id: %s", trunc(r.Raw, 200)))
	}
	want := 0.0
	fmt.Sscanf(granted, "%g", &want)
	for i := 0; i < 100; i++ {
		if f1(`select credits_balance::float8 from wallets where id=$1`, wid) >= want {
			return wid
		}
		time.Sleep(100 * time.Millisecond)
	}
	fatal(fmt.Errorf("wallet %s never reached granted balance %s", wid, granted))
	return ""
}

// ledger: settled inbound credits minus settled outbound credits for the wallet.
func ledger(wid string) float64 {
	return f1(`select coalesce(sum(case when transaction_type=0 then credit_amount else -credit_amount end),0)::float8
		from wallet_transactions where wallet_id=$1 and status=1`, wid)
}

func balance(wid string) float64 {
	return f1(`select credits_balance::float8 from wallets where id=$1`, wid)
}

// paidTopup creates a wallet and buys 10 paid credits; returns the wallet and the (unpaid) top-up invoice.
func paidTopup() (wid, inv string) {
	wid = newWallet(newCustomer(), "0")
	expect(call("POST", "/api/v1/wallet_transactions", map[string]any{"wallet_transaction": map[string]any{
		"wallet_id": wid, "paid_credits": "10.0"}}), "buy paid credits")
	for i := 0; i < 100; i++ {
		err := db.QueryRow(ctx, `select i.id from wallet_transactions wt join invoices i on i.id = wt.invoice_id
			where wt.wallet_id=$1 and i.status=1 limit 1`, wid).Scan(&inv)
		if err == nil && inv != "" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	fatal(fmt.Errorf("no finalized top-up invoice for wallet %s", wid))
	return
}

func setPaid(inv, status string) resp {
	return call("PUT", "/api/v1/invoices/"+inv, map[string]any{"invoice": map[string]any{"payment_status": status}})
}

// waitJobs waits until the wallet has had no balance change for ~2s (async Sidekiq jobs done), max 20s.
func waitJobs(wid string) {
	last, stable := -1.0, 0
	for i := 0; i < 80 && stable < 8; i++ {
		b := balance(wid) + ledger(wid)*1000
		if b == last {
			stable++
		} else {
			stable, last = 0, b
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// settle waits briefly for async jobs (wallet refresh, webhooks) to finish touching the wallet.
func settle() { time.Sleep(1500 * time.Millisecond) }

// ---------- scenarios ----------

type trialOut struct {
	Violated bool          `json:"violated"`
	Unverif  bool          `json:"unverified"`
	Detail   string        `json:"detail"`
	Status   map[int]int   `json:"status_histogram"`
	Spread   time.Duration `json:"spread_ns"`
	Err      string        `json:"first_error,omitempty"`
}

type scenario struct {
	name, invariant string
	run             func(seq bool) trialOut
}

var scenarios = []scenario{
	{
		name:      "wallet_grant",
		invariant: "N grants of 1 credit ⇒ wallet.credits_balance == ledger (settled in − out) == successful grants",
		run: func(seq bool) trialOut {
			wid := newWallet(newCustomer(), "0")
			rs, sp := burst(*n, seq, func(int) resp {
				return call("POST", "/api/v1/wallet_transactions", map[string]any{"wallet_transaction": map[string]any{
					"wallet_id": wid, "granted_credits": "1.0"}})
			})
			settle()
			b, l, ok := balance(wid), ledger(wid), okCount(rs)
			return trialOut{Violated: b != l || l != float64(ok), Unverif: ok == 0, Status: hist(rs), Spread: sp, Err: firstErr(rs),
				Detail: fmt.Sprintf("balance=%.2f ledger=%.2f successful=%d", b, l, ok)}
		},
	},
	{
		name:      "wallet_void",
		invariant: "wallet with 10 credits, N voids of 10 ⇒ credits_balance >= 0 AND credits voided <= 10 AND balance == ledger",
		run: func(seq bool) trialOut {
			wid := newWallet(newCustomer(), "10")
			rs, sp := burst(*n, seq, func(int) resp {
				return call("POST", "/api/v1/wallet_transactions", map[string]any{"wallet_transaction": map[string]any{
					"wallet_id": wid, "voided_credits": "10.0"}})
			})
			settle()
			b, l := balance(wid), ledger(wid)
			voided := f1(`select coalesce(sum(credit_amount),0)::float8 from wallet_transactions
				where wallet_id=$1 and transaction_type=1 and transaction_status=2`, wid)
			return trialOut{Violated: b < 0 || voided > 10 || b != l, Unverif: okCount(rs) == 0, Status: hist(rs), Spread: sp,
				Err: firstErr(rs), Detail: fmt.Sprintf("balance=%.2f ledger=%.2f voided=%.2f", b, l, voided)}
		},
	},
	{
		name:      "wallet_grant_vs_void",
		invariant: "10 credits; void 10 ‖ grant 5 ⇒ balance == ledger AND balance >= 0",
		run: func(seq bool) trialOut {
			wid := newWallet(newCustomer(), "10")
			rs, sp := burst(2, seq, func(i int) resp {
				p := map[string]any{"wallet_id": wid, "voided_credits": "10.0"}
				if i == 1 {
					p = map[string]any{"wallet_id": wid, "granted_credits": "5.0"}
				}
				return call("POST", "/api/v1/wallet_transactions", map[string]any{"wallet_transaction": p})
			})
			settle()
			b, l := balance(wid), ledger(wid)
			return trialOut{Violated: b != l || b < 0, Unverif: okCount(rs) == 0, Status: hist(rs), Spread: sp, Err: firstErr(rs),
				Detail: fmt.Sprintf("balance=%.2f ledger=%.2f", b, l)}
		},
	},
	{
		name:      "paid_topup_dup",
		invariant: "paid top-up of 10 credits, N concurrent 'invoice paid' updates ⇒ balance == ledger == 10 (credited once)",
		run: func(seq bool) trialOut {
			wid, inv := paidTopup()
			rs, sp := burst(*n, seq, func(int) resp { return setPaid(inv, "succeeded") })
			waitJobs(wid)
			b, l := balance(wid), ledger(wid)
			return trialOut{Violated: b != l || b > 10, Unverif: okCount(rs) == 0 || b == 0, Status: hist(rs), Spread: sp,
				Err: firstErr(rs), Detail: fmt.Sprintf("balance=%.2f ledger=%.2f", b, l)}
		},
	},
	{
		name:      "paid_vs_failed",
		invariant: "paid top-up: 'succeeded' ‖ 'failed' ⇒ credits granted <=> invoice ends paid, and balance == ledger",
		run: func(seq bool) trialOut {
			wid, inv := paidTopup()
			rs, sp := burst(2, seq, func(i int) resp {
				order := map[int]string{0: "succeeded", 1: "failed"}
				if *swap {
					order = map[int]string{0: "failed", 1: "succeeded"}
				}
				return setPaid(inv, order[i])
			})
			waitJobs(wid)
			b, l := balance(wid), ledger(wid)
			var st string
			fatalIf(db.QueryRow(ctx, `select payment_status::text from invoices where id=$1`, inv).Scan(&st))
			var wtStatus int
			fatalIf(db.QueryRow(ctx, `select status from wallet_transactions where invoice_id=$1`, inv).Scan(&wtStatus))
			// Inconsistent end states: credits granted but invoice not paid, or ledger/balance mismatch.
			// Symmetric: invoice paid (payment_status=1) <=> credits granted.
			return trialOut{Violated: b != l || (b > 0) != (st == "1"), Unverif: okCount(rs) == 0, Status: hist(rs), Spread: sp,
				Err: firstErr(rs), Detail: fmt.Sprintf("balance=%.2f ledger=%.2f invoice_payment_status=%s wt_status=%d", b, l, st, wtStatus)}
		},
	},
	{
		name:      "terminate_vs_grant",
		invariant: "terminate wallet ‖ grant 5 credits ⇒ a terminated wallet gets no grant after termination, and balance == ledger",
		run: func(seq bool) trialOut {
			cust := newCustomer()
			wid := newWallet(cust, "0")
			rs, sp := burst(2, seq, func(i int) resp {
				if i == 0 {
					return call("DELETE", "/api/v1/wallets/"+wid, nil)
				}
				return call("POST", "/api/v1/wallet_transactions", map[string]any{"wallet_transaction": map[string]any{
					"wallet_id": wid, "granted_credits": "5.0"}})
			})
			waitJobs(wid)
			b, l := balance(wid), ledger(wid)
			var terminated bool
			fatalIf(db.QueryRow(ctx, `select terminated_at is not null from wallets where id=$1`, wid).Scan(&terminated))
			late := f1(`select count(*)::float8 from wallet_transactions wt join wallets w on w.id=wt.wallet_id
				where w.id=$1 and w.terminated_at is not null and wt.transaction_type=0 and wt.created_at > w.terminated_at`, wid)
			return trialOut{Violated: late > 0 || b != l, Unverif: okCount(rs) == 0, Status: hist(rs), Spread: sp, Err: firstErr(rs),
				Detail: fmt.Sprintf("terminated=%v balance=%.2f ledger=%.2f grants_after_termination=%.0f", terminated, b, l, late)}
		},
	},
	{
		name:      "coupon_nonreusable",
		invariant: "non-reusable coupon applied N times to one customer ⇒ <= 1 active applied coupon",
		run: func(seq bool) trialOut {
			cust := newCustomer()
			code := uid("cpn")
			expect(call("POST", "/api/v1/coupons", map[string]any{"coupon": map[string]any{"name": code, "code": code,
				"coupon_type": "fixed_amount", "amount_cents": 500, "amount_currency": "EUR", "frequency": "once",
				"reusable": false, "expiration": "no_expiration"}}), "create coupon")
			rs, sp := burst(*n, seq, func(int) resp {
				return call("POST", "/api/v1/applied_coupons", map[string]any{"applied_coupon": map[string]any{
					"external_customer_id": cust, "coupon_code": code}})
			})
			c := f1(`select count(*)::float8 from applied_coupons ac join coupons cp on cp.id=ac.coupon_id
				join customers cu on cu.id=ac.customer_id where cp.code=$1 and cu.external_id=$2 and ac.status=0`, code, cust)
			return trialOut{Violated: c > 1, Unverif: okCount(rs) == 0, Status: hist(rs), Spread: sp, Err: firstErr(rs),
				Detail: fmt.Sprintf("active_applied=%.0f", c)}
		},
	},
	{
		name:      "customer_create",
		invariant: "N creates with the same external_id ⇒ <= 1 live customer (and report 5xx = availability cost)",
		run: func(seq bool) trialOut {
			ext := uid("dup")
			rs, sp := burst(*n, seq, func(int) resp {
				return call("POST", "/api/v1/customers", map[string]any{"customer": map[string]any{
					"external_id": ext, "name": "Dup", "currency": "EUR"}})
			})
			c := f1(`select count(*)::float8 from customers where external_id=$1 and deleted_at is null`, ext)
			return trialOut{Violated: c > 1, Unverif: okCount(rs) == 0, Status: hist(rs), Spread: sp, Err: firstErr(rs),
				Detail: fmt.Sprintf("customers=%.0f", c)}
		},
	},
}

func main() {
	flag.Parse()
	raw, err := os.ReadFile(*envf)
	fatalIf(err)
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(l, "LAGO_ORG_API_KEY=") {
			apiKey = strings.TrimPrefix(l, "LAGO_ORG_API_KEY=")
		}
	}
	db, err = pgx.Connect(ctx, *dsn)
	fatalIf(err)
	defer db.Close(ctx)

	type sum struct {
		Scenario, Invariant                      string
		SeqViol, SeqUnv, ConViol, ConUnv, Trials int
		Seq, Con                                 []trialOut
	}
	var all []sum
	for _, sc := range scenarios {
		if *only != "all" && *only != sc.name {
			continue
		}
		fmt.Printf("\n### %s — %s\n", sc.name, sc.invariant)
		s := sum{Scenario: sc.name, Invariant: sc.invariant, Trials: *trials}
		for _, seq := range []bool{true, false} {
			mode := map[bool]string{true: "sequential", false: "concurrent"}[seq]
			for t := 1; t <= *trials; t++ {
				o := sc.run(seq)
				tag := "ok"
				if o.Violated {
					tag = "VIOLATED"
				} else if o.Unverif {
					tag = "UNVERIFIED"
				}
				fmt.Printf("  %-10s trial %2d  %-48s http=%v spread=%s  %s\n", mode, t, o.Detail, o.Status, o.Spread.Round(time.Microsecond), tag)
				if o.Err != "" && t == 1 {
					fmt.Printf("               first non-2xx: %s\n", o.Err)
				}
				if seq {
					s.Seq = append(s.Seq, o)
					if o.Violated {
						s.SeqViol++
					} else if o.Unverif {
						s.SeqUnv++
					}
				} else {
					s.Con = append(s.Con, o)
					if o.Violated {
						s.ConViol++
					} else if o.Unverif {
						s.ConUnv++
					}
				}
			}
		}
		all = append(all, s)
	}
	fmt.Printf("\n%-20s | %-22s | %-22s | %s\n", "scenario", "sequential viol/unv", "concurrent viol/unv", "classification")
	for _, s := range all {
		cls := "no finding"
		switch {
		case s.SeqViol > 0:
			cls = "breaks sequentially too — logic bug or by-design, triage"
		case s.ConViol > 0:
			cls = "FINDING: concurrency-caused"
		case s.ConUnv == s.Trials:
			cls = "UNVERIFIED"
		}
		fmt.Printf("%-20s | %8d / %-11d | %8d / %-11d | %s\n", s.Scenario, s.SeqViol, s.SeqUnv, s.ConViol, s.ConUnv, cls)
	}
	os.MkdirAll("results", 0o755)
	out, _ := json.MarshalIndent(all, "", "  ")
	fatalIf(os.WriteFile(fmt.Sprintf("results/lago_%s_%d.json", *only, time.Now().Unix()), out, 0o644))
}

func fatalIf(err error) {
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "fatal:", err)
	os.Exit(1)
}
