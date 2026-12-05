// Phase 1 spike #2 harness (hand-written, NOT the Invarik engine).
//
// Target: Medusa #15360 — concurrent POST /store/carts/:id/promotions with the same code creates duplicate
// line item adjustments (pre-fix 2.15.2 acquires the cart lock AFTER reading the cart; 2.15.3 locks first).
// Per trial:
//  1. Setup (sequential): create a cart in the seeded region, add 1 line item.
//  2. Attack: N concurrent "apply promo code" requests on that same cart, released at a barrier.
//  3. Invariant (SQL): each line item has at most one live adjustment per promotion.
//
// Verdicts: VIOLATED / NO_VIOLATION_FOUND (N trials) / UNVERIFIED (no attacked request succeeded).
package main

import (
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

type attackResult struct {
	Status int           `json:"status"`
	SentAt time.Duration `json:"sent_offset_ns"`
	Err    string        `json:"error,omitempty"`
}

type trialResult struct {
	Trial          int            `json:"trial"`
	CartID         string         `json:"cart_id"`
	HTTPSuccesses  int            `json:"http_successes"`
	MaxAdjPerPromo int            `json:"max_adjustments_per_item_promotion"`
	DiscountTotal  float64        `json:"sum_adjustment_amount"`
	Violated       bool           `json:"violated"`
	Unverified     bool           `json:"unverified"`
	SendSpread     time.Duration  `json:"send_spread_ns"`
	Attacks        []attackResult `json:"attacks"`
}

var client = &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64}}

func call(method, url, pk, body string) (int, []byte, error) {
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-publishable-api-key", pk)
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, nil
}

func main() {
	base := flag.String("base", "http://localhost:9000", "Medusa base URL")
	dsn := flag.String("db", "postgres://medusa:medusa@localhost:55433/medusa_prefix", "Postgres DSN")
	code := flag.String("code", "SPIKE10", "promotion code")
	n := flag.Int("n", 5, "concurrent requests per trial")
	trials := flag.Int("trials", 20, "number of trials")
	label := flag.String("label", "prefix", "label for output file")
	sequential := flag.Bool("sequential", false, "control: send the N requests one after another")
	flag.Parse()

	ctx := context.Background()
	db, err := pgx.Connect(ctx, *dsn)
	must(err)
	defer db.Close(ctx)

	var pk, region, variant string
	must(db.QueryRow(ctx, `select token from api_key where type = 'publishable' and revoked_at is null limit 1`).Scan(&pk))
	must(db.QueryRow(ctx, `select id from region order by created_at limit 1`).Scan(&region))
	must(db.QueryRow(ctx, `select id from product_variant where deleted_at is null order by created_at limit 1`).Scan(&variant))

	runID := fmt.Sprintf("%06d", time.Now().UnixMilli()%1000000)
	var results []trialResult
	violations, unverified := 0, 0

	for t := 1; t <= *trials; t++ {
		// Setup (outside the attack window).
		st, raw, err := call("POST", *base+"/store/carts", pk, fmt.Sprintf(`{"region_id":%q}`, region))
		must(err)
		var cr struct{ Cart struct{ ID string } }
		_ = json.Unmarshal(raw, &cr)
		if st != 200 || cr.Cart.ID == "" {
			must(fmt.Errorf("create cart: %d %s", st, raw))
		}
		cart := cr.Cart.ID
		st, raw, err = call("POST", *base+"/store/carts/"+cart+"/line-items", pk, fmt.Sprintf(`{"variant_id":%q,"quantity":1}`, variant))
		must(err)
		if st != 200 {
			must(fmt.Errorf("add line item: %d %s", st, raw))
		}

		// Attack.
		body := fmt.Sprintf(`{"promo_codes":[%q]}`, *code)
		attack := func() attackResult {
			st, raw, err := call("POST", *base+"/store/carts/"+cart+"/promotions", pk, body)
			r := attackResult{Status: st}
			if err != nil {
				r.Err = err.Error()
			} else if st != 200 {
				r.Err = strings.TrimSpace(string(raw))
				if len(r.Err) > 200 {
					r.Err = r.Err[:200]
				}
			}
			return r
		}
		res := make([]attackResult, *n)
		var t0 time.Time
		if *sequential {
			t0 = time.Now()
			for i := range res {
				sent := time.Since(t0)
				res[i] = attack()
				res[i].SentAt = sent
			}
		} else {
			start := make(chan struct{})
			var ready, done sync.WaitGroup
			for i := range res {
				ready.Add(1)
				done.Add(1)
				go func(i int) {
					defer done.Done()
					ready.Done()
					<-start
					sent := time.Since(t0)
					res[i] = attack()
					res[i].SentAt = sent
				}(i)
			}
			ready.Wait()
			t0 = time.Now()
			close(start) // barrier release
			done.Wait()
		}

		// Invariant: at most one live adjustment per (line item, promotion).
		var maxAdj int
		var sumAmt float64
		must(db.QueryRow(ctx, `
			select coalesce(max(c), 0), coalesce(sum(s), 0) from (
			  select a.item_id, a.promotion_id, count(*) c, sum(a.amount)::float8 s
			  from cart_line_item_adjustment a join cart_line_item i on i.id = a.item_id
			  where i.cart_id = $1 and a.deleted_at is null and i.deleted_at is null
			  group by a.item_id, a.promotion_id) x`, cart).Scan(&maxAdj, &sumAmt))

		tr := trialResult{Trial: t, CartID: cart, MaxAdjPerPromo: maxAdj, DiscountTotal: sumAmt, Attacks: res}
		var minS, maxS time.Duration = 1 << 62, 0
		for _, r := range res {
			if r.Status == 200 {
				tr.HTTPSuccesses++
			}
			minS, maxS = min(minS, r.SentAt), max(maxS, r.SentAt)
		}
		tr.SendSpread = maxS - minS
		tr.Violated = maxAdj > 1
		tr.Unverified = !tr.Violated && (tr.HTTPSuccesses == 0 || maxAdj == 0)
		status := "ok"
		switch {
		case tr.Violated:
			violations++
			status = "VIOLATED"
		case tr.Unverified:
			unverified++
			status = "UNVERIFIED (promotion never applied)"
		}
		results = append(results, tr)
		fmt.Printf("trial %2d  cart=%s  http_200=%d/%d  max_adj_per_item_promo=%d  discount_sum=%.2f  spread=%s  %s\n",
			t, cart, tr.HTTPSuccesses, *n, maxAdj, sumAmt, tr.SendSpread.Round(time.Microsecond), status)
	}

	mode := "concurrent"
	if *sequential {
		mode = "sequential"
	}
	fmt.Println(strings.Repeat("-", 100))
	switch {
	case violations > 0:
		fmt.Printf("VERDICT [%s, %s]: VIOLATED — duplicate promotion adjustments in %d/%d trials (n=%d)\n",
			*label, mode, violations, *trials, *n)
	case unverified == *trials:
		fmt.Printf("VERDICT [%s, %s]: UNVERIFIED — no trial exercised the code path\n", *label, mode)
	default:
		fmt.Printf("VERDICT [%s, %s]: NO_VIOLATION_FOUND (%d trials, %d unverified, n=%d)\n", *label, mode, *trials, unverified, *n)
	}
	os.MkdirAll("results", 0o755)
	out, _ := json.MarshalIndent(map[string]any{"label": *label, "base": *base, "mode": mode, "n": *n, "trials": *trials,
		"violations": violations, "unverified": unverified, "results": results}, "", "  ")
	must(os.WriteFile(fmt.Sprintf("results/%s_%s.json", *label, runID), out, 0o644))
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}
