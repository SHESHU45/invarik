// Phase 1 "unknown bug" hunt #3: Saleor 3.23.50 (Python/Django, GraphQL). Hand-written differential harness,
// NOT the engine: each scenario runs N actions sequentially (oracle) and concurrently (barrier), then checks an
// SQL invariant. Finding = holds sequentially, breaks concurrently. UNVERIFIED if no attacked request succeeded.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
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
	base   = flag.String("base", "http://localhost:8010/graphql/", "Saleor GraphQL URL")
	dsn    = flag.String("db", "postgres://saleor:saleor@localhost:55435/saleor", "Postgres DSN")
	tokf   = flag.String("token", "../env-saleor/.app_token", "file with local app token")
	only   = flag.String("scenario", "all", "scenario to run")
	n      = flag.Int("n", 2, "parallel actors")
	trials = flag.Int("trials", 10, "trials per mode")
	vIdx   = flag.Int("variant", 0, "index of the variant to use for checkouts")

	ctx   = context.Background()
	db    *pgx.Conn
	token string
	hc    = &http.Client{Timeout: 120 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 128}}
)

// ---------- GraphQL ----------

type gqlResp struct {
	Status int
	Data   map[string]any
	Raw    string
}

func gql(query string, vars map[string]any) gqlResp {
	b, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, _ := http.NewRequest("POST", *base, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	r, err := hc.Do(req)
	if err != nil {
		return gqlResp{Raw: err.Error()}
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	var out struct {
		Data   map[string]any `json:"data"`
		Errors []any          `json:"errors"`
	}
	_ = json.Unmarshal(raw, &out)
	res := gqlResp{Status: r.StatusCode, Data: out.Data, Raw: string(raw)}
	if len(out.Errors) > 0 {
		res.Status = 590 // transport-level GraphQL error
	}
	return res
}

// mutation returns the payload of a top-level mutation and whether its `errors` list is empty.
func mutation(r gqlResp, name string) (map[string]any, bool) {
	p, _ := r.Data[name].(map[string]any)
	if p == nil {
		return nil, false
	}
	errs, _ := p["errors"].([]any)
	return p, r.Status == 200 && len(errs) == 0
}

func must(r gqlResp, name, what string) map[string]any {
	p, ok := mutation(r, name)
	if !ok {
		fatal(fmt.Errorf("%s: %s", what, trunc(r.Raw, 400)))
	}
	return p
}

func dig(m any, path ...string) any {
	for _, k := range path {
		mm, ok := m.(map[string]any)
		if !ok {
			return nil
		}
		m = mm[k]
	}
	return m
}

func s(m any, path ...string) string { v, _ := dig(m, path...).(string); return v }
func f(m any, path ...string) float64 { v, _ := dig(m, path...).(float64); return v }

func trunc(x string, k int) string {
	if len(x) > k {
		return x[:k]
	}
	return x
}

func dbID(globalID string) string {
	raw, _ := base64.StdEncoding.DecodeString(globalID)
	parts := strings.SplitN(string(raw), ":", 2)
	return parts[len(parts)-1]
}

func f1(sql string, args ...any) float64 {
	var v float64
	fatalIf(db.QueryRow(ctx, sql, args...).Scan(&v))
	return v
}

// ---------- fixtures ----------

var addr = map[string]any{"firstName": "Spike", "lastName": "Test", "streetAddress1": "1 Test St", "city": "New York",
	"postalCode": "10001", "country": "US", "countryArea": "NY"}

var variantID string

func pickVariant() string {
	r := gql(`{ productVariants(first: 20, channel: "default-channel") { edges { node { id trackInventory
		product { productType { isShippingRequired } } } } } }`, nil)
	edges, _ := dig(r.Data, "productVariants", "edges").([]any)
	k := 0
	for _, e := range edges {
		node := dig(e, "node")
		if dig(node, "trackInventory") == true && dig(node, "product", "productType", "isShippingRequired") == true {
			if k == *vIdx {
				return s(node, "id")
			}
			k++
		}
	}
	fatal(fmt.Errorf("no suitable variant"))
	return ""
}

// readyCheckout creates a checkout with one unit, addresses and the first delivery method; returns id and total.
func readyCheckout(variant string) (string, float64) {
	p := must(gql(`mutation($in: CheckoutCreateInput!) { checkoutCreate(input: $in) {
		checkout { id shippingMethods { id } } errors { field code message } } }`,
		map[string]any{"in": map[string]any{"channel": "default-channel", "email": fmt.Sprintf("b%d@example.test", time.Now().UnixNano()),
			"lines": []any{map[string]any{"variantId": variant, "quantity": 1}}, "shippingAddress": addr, "billingAddress": addr}}),
		"checkoutCreate", "checkoutCreate")
	id := s(p, "checkout", "id")
	sms, _ := dig(p, "checkout", "shippingMethods").([]any)
	if len(sms) == 0 {
		fatal(fmt.Errorf("no shipping methods for checkout"))
	}
	must(gql(`mutation($id: ID!, $m: ID!) { checkoutDeliveryMethodUpdate(id: $id, deliveryMethodId: $m) { errors { code message } } }`,
		map[string]any{"id": id, "m": s(sms[0], "id")}), "checkoutDeliveryMethodUpdate", "delivery method")
	return id, checkoutTotal(id)
}

func checkoutTotal(id string) float64 {
	r := gql(`query($id: ID!) { checkout(id: $id) { totalPrice { gross { amount } } } }`, map[string]any{"id": id})
	return f(r.Data, "checkout", "totalPrice", "gross", "amount")
}

func addCode(id, code string) {
	must(gql(`mutation($id: ID!, $c: String!) { checkoutAddPromoCode(id: $id, promoCode: $c) { errors { field code message } } }`,
		map[string]any{"id": id, "c": code}), "checkoutAddPromoCode", "add promo code")
}

// payInFull records an external charge for the checkout's current total (transaction flow; no real PSP).
func payInFull(id string) {
	amt := checkoutTotal(id)
	must(gql(`mutation($id: ID!, $t: TransactionCreateInput!) { transactionCreate(id: $id, transaction: $t) { errors { field code message } } }`,
		map[string]any{"id": id, "t": map[string]any{"name": "spike", "pspReference": fmt.Sprintf("psp-%d", time.Now().UnixNano()),
			"amountCharged": map[string]any{"amount": amt, "currency": "USD"}}}), "transactionCreate", "transactionCreate")
}

func complete(id string) gqlResp {
	return gql(`mutation($id: ID!) { checkoutComplete(id: $id) { order { id } errors { field code message } } }`,
		map[string]any{"id": id})
}

func newGiftCard(amount float64) string {
	p := must(gql(`mutation($in: GiftCardCreateInput!) { giftCardCreate(input: $in) { giftCard { code } errors { field code message } } }`,
		map[string]any{"in": map[string]any{"balance": map[string]any{"amount": amount, "currency": "USD"}, "isActive": true,
			"channel": "default-channel"}}), "giftCardCreate", "giftCardCreate")
	return s(p, "giftCard", "code")
}

// ---------- burst ----------

func burst(k int, seq bool, action func(i int) gqlResp) ([]gqlResp, time.Duration) {
	out := make([]gqlResp, k)
	if seq {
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
	for _, t := range sent {
		if t.Before(lo) {
			lo = t
		}
		if t.After(hi) {
			hi = t
		}
	}
	return out, hi.Sub(lo)
}

func outcome(rs []gqlResp, name string) (ok int, firstErr string, hist map[string]int) {
	hist = map[string]int{}
	for _, r := range rs {
		p, good := mutation(r, name)
		switch {
		case good:
			ok++
			hist["ok"]++
		default:
			code := "transport"
			if errs, _ := p["errors"].([]any); len(errs) > 0 {
				code = s(errs[0], "code")
			}
			hist[code]++
			if firstErr == "" {
				firstErr = trunc(r.Raw, 220)
			}
		}
	}
	return
}

// ---------- scenarios ----------

type trialOut struct {
	Violated, Unverif bool
	Detail            string
	Hist              map[string]int
	Spread            time.Duration
	Err               string
}

type scenario struct {
	name, invariant string
	run             func(seq bool) trialOut
}

func ordersFor(checkoutIDs []string) []string {
	var ids []string
	for _, c := range checkoutIDs {
		rows, err := db.Query(ctx, `select id::text from order_order where checkout_token::text=$1`, dbID(c))
		fatalIf(err)
		for rows.Next() {
			var id string
			fatalIf(rows.Scan(&id))
			ids = append(ids, id)
		}
		rows.Close()
	}
	return ids
}

var scenarios = []scenario{
	{
		name:      "giftcard_shared",
		invariant: "gift card G covers 1.5 checkouts; 2 checkouts use it, no other payment ⇒ every created order is fully covered (Σ order totals ≤ G − remaining balance)",
		run: func(seq bool) trialOut {
			a, total := readyCheckout(variantID)
			b, _ := readyCheckout(variantID)
			g := total * 1.5
			code := newGiftCard(g)
			addCode(a, code)
			addCode(b, code)
			ids := []string{a, b}
			rs, sp := burst(2, seq, func(i int) gqlResp { return complete(ids[i]) })
			ok, e, h := outcome(rs, "checkoutComplete")
			orders := ordersFor(ids)
			undisc, due := 0.0, 0.0
			for _, o := range orders {
				undisc += f1(`select undiscounted_total_gross_amount::float8 from order_order where id::text=$1`, o)
				// amount still owed on the order after gift cards, minus what was actually charged
				due += f1(`select greatest(total_gross_amount - total_charged_amount, 0)::float8 from order_order where id::text=$1`, o)
			}
			remaining := f1(`select current_balance_amount::float8 from giftcard_giftcard where code=$1`, code)
			used := g - remaining
			// Violation: an order was created that is not fully paid, or orders consumed more value than the card gave.
			return trialOut{Violated: due > 0.001 || used > g+0.001, Unverif: ok == 0, Hist: h, Spread: sp, Err: e,
				Detail: fmt.Sprintf("orders=%d undiscounted=%.2f unpaid=%.2f giftcard_used=%.2f", len(orders), undisc, due, used)}
		},
	},
	{
		name:      "oversell",
		invariant: "variant with 1 sellable unit, N paid checkouts complete ⇒ ≤ 1 order, allocated ≤ quantity in every stock row",
		run: func(seq bool) trialOut {
			vid := dbID(variantID)
			_, err := db.Exec(ctx, `update warehouse_stock set quantity = quantity_allocated + 50 where product_variant_id=$1`, vid)
			fatalIf(err)
			ids := make([]string, *n)
			for i := range ids {
				ids[i], _ = readyCheckout(variantID)
				payInFull(ids[i])
			}
			// Exactly one sellable unit across all warehouses.
			_, err = db.Exec(ctx, `update warehouse_stock set quantity = quantity_allocated where product_variant_id=$1`, vid)
			fatalIf(err)
			// The single unit goes to the warehouse that serves this channel + US address (where earlier orders allocated).
			_, err = db.Exec(ctx, `update warehouse_stock set quantity = quantity_allocated + 1 where id =
				(select a.stock_id from warehouse_allocation a join warehouse_stock s on s.id=a.stock_id
				 where s.product_variant_id=$1 group by 1 order by count(*) desc limit 1)`, vid)
			fatalIf(err)
			rs, sp := burst(*n, seq, func(i int) gqlResp { return complete(ids[i]) })
			ok, e, h := outcome(rs, "checkoutComplete")
			orders := len(ordersFor(ids))
			over := f1(`select count(*)::float8 from warehouse_stock where product_variant_id=$1 and quantity_allocated > quantity`, vid)
			return trialOut{Violated: orders > 1 || over > 0, Unverif: ok == 0, Hist: h, Spread: sp, Err: e,
				Detail: fmt.Sprintf("orders=%d overallocated_rows=%.0f", orders, over)}
		},
	},
	{
		name:      "voucher_limit",
		invariant: "voucher usage limit 1, N paid checkouts with it complete ⇒ ≤ 1 order uses it AND code.used ≤ 1",
		run: func(seq bool) trialOut {
			code := fmt.Sprintf("SPK%d", time.Now().UnixNano()%1e9)
			p := must(gql(`mutation($in: VoucherInput!) { voucherCreate(input: $in) { voucher { id } errors { field code message } } }`,
				map[string]any{"in": map[string]any{"name": code, "addCodes": []string{code}, "type": "ENTIRE_ORDER",
					"discountValueType": "PERCENTAGE", "usageLimit": 1}}), "voucherCreate", "voucherCreate")
			vid := s(p, "voucher", "id")
			var chID string
			fatalIf(db.QueryRow(ctx, `select id::text from channel_channel where slug='default-channel'`).Scan(&chID))
			must(gql(`mutation($id: ID!, $in: VoucherChannelListingInput!) { voucherChannelListingUpdate(id: $id, input: $in) { errors { field code message } } }`,
				map[string]any{"id": vid, "in": map[string]any{"addChannels": []any{map[string]any{
					"channelId": base64.StdEncoding.EncodeToString([]byte("Channel:" + chID)), "discountValue": 10}}}}),
				"voucherChannelListingUpdate", "voucher listing")
			ids := make([]string, *n)
			for i := range ids {
				ids[i], _ = readyCheckout(variantID)
				addCode(ids[i], code)
				payInFull(ids[i])
			}
			rs, sp := burst(*n, seq, func(i int) gqlResp { return complete(ids[i]) })
			ok, e, h := outcome(rs, "checkoutComplete")
			withCode := f1(`select count(*)::float8 from order_order where voucher_code=$1`, code)
			used := f1(`select coalesce(sum(used),0)::float8 from discount_vouchercode where code=$1`, code)
			// Every order created from these checkouts that carries a voucher-type discount (with or without a code).
			discounted := 0.0
			for _, o := range ordersFor(ids) {
				discounted += f1(`select count(*)::float8 from discount_orderdiscount where order_id::text=$1 and type='voucher'`, o)
			}
			return trialOut{Violated: withCode > 1 || used > 1 || discounted > 1, Unverif: ok == 0, Hist: h, Spread: sp, Err: e,
				Detail: fmt.Sprintf("discounted_orders=%.0f with_code=%.0f code_used=%.0f completed=%d", discounted, withCode, used, ok)}
		},
	},
}

func main() {
	flag.Parse()
	raw, err := os.ReadFile(*tokf)
	fatalIf(err)
	token = strings.TrimSpace(string(raw))
	db, err = pgx.Connect(ctx, *dsn)
	fatalIf(err)
	defer db.Close(ctx)
	variantID = pickVariant()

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
		su := sum{Scenario: sc.name, Invariant: sc.invariant, Trials: *trials}
		for _, seq := range []bool{true, false} {
			mode := map[bool]string{true: "sequential", false: "concurrent"}[seq]
			for t := 1; t <= *trials; t++ {
				// Fixture: plenty of sellable stock before each trial (scenarios that need scarcity lower it themselves).
				_, err := db.Exec(ctx, `update warehouse_stock set quantity = quantity_allocated + 100 where product_variant_id=$1`, dbID(variantID))
				fatalIf(err)
				o := sc.run(seq)
				tag := "ok"
				if o.Violated {
					tag = "VIOLATED"
				} else if o.Unverif {
					tag = "UNVERIFIED"
				}
				fmt.Printf("  %-10s trial %2d  %-62s %v spread=%s  %s\n", mode, t, o.Detail, o.Hist, o.Spread.Round(time.Microsecond), tag)
				if o.Err != "" && t == 1 {
					fmt.Printf("               first error: %s\n", o.Err)
				}
				if seq {
					su.Seq = append(su.Seq, o)
					if o.Violated {
						su.SeqViol++
					} else if o.Unverif {
						su.SeqUnv++
					}
				} else {
					su.Con = append(su.Con, o)
					if o.Violated {
						su.ConViol++
					} else if o.Unverif {
						su.ConUnv++
					}
				}
			}
		}
		all = append(all, su)
	}
	fmt.Printf("\n%-16s | %-20s | %-20s | %s\n", "scenario", "seq viol/unv", "conc viol/unv", "classification")
	for _, x := range all {
		cls := "no finding"
		switch {
		case x.SeqViol > 0:
			cls = "breaks sequentially too — triage"
		case x.ConViol > 0:
			cls = "FINDING: concurrency-caused"
		case x.ConUnv == x.Trials:
			cls = "UNVERIFIED"
		}
		fmt.Printf("%-16s | %6d / %-11d | %6d / %-11d | %s\n", x.Scenario, x.SeqViol, x.SeqUnv, x.ConViol, x.ConUnv, cls)
	}
	os.MkdirAll("results", 0o755)
	out, _ := json.MarshalIndent(all, "", "  ")
	fatalIf(os.WriteFile(fmt.Sprintf("results/saleor_%s_%d.json", *only, time.Now().Unix()), out, 0o644))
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
