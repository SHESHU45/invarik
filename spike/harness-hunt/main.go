// Phase 1 "unknown bug" hunt against the LATEST Medusa (hand-written harness, not the engine).
//
// Method: differential testing. Every scenario runs the same N actions twice per trial setup:
//   - sequential (the oracle: what the app does when nothing races), and
//   - concurrent (all N released at a barrier).
// Each scenario has an explicit SQL invariant. A finding = invariant holds sequentially but breaks concurrently.
// A trial where no attacked request succeeded is UNVERIFIED (never counted as a pass).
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
	base   = flag.String("base", "http://localhost:9002", "Medusa base URL")
	dsn    = flag.String("db", "postgres://medusa:medusa@localhost:55433/medusa_latest", "Postgres DSN")
	creds  = flag.String("creds", "../env-medusa/.admin_creds", "file: admin email, password (2 lines)")
	only   = flag.String("scenario", "all", "scenario to run (all|lines|complete|oversell|budget|register)")
	n      = flag.Int("n", 5, "parallel actors")
	trials = flag.Int("trials", 10, "trials per mode")
	swapRoles = flag.Bool("swap", false, "cancel_vs_fulfill: actor 0 fulfills and the others cancel")
	mutDelay = flag.Duration("mutdelay", 0, "mixed scenarios: delay before non-checkout actors fire (walks the race window)")

	ctx    = context.Background()
	db     *pgx.Conn
	pk     string
	region string
	shipOp string
	admTok string
	hc     = &http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 128}}
)

// ---------- HTTP helpers ----------

type resp struct {
	Status int
	Body   map[string]any
	Raw    string
}

func do(method, path, auth string, body any) resp {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if strings.HasPrefix(path, "/store") {
		req.Header.Set("x-publishable-api-key", pk)
	}
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	r, err := hc.Do(req)
	if err != nil {
		return resp{Status: 0, Raw: err.Error()}
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	out := resp{Status: r.StatusCode, Raw: string(raw)}
	_ = json.Unmarshal(raw, &out.Body)
	return out
}

func store(method, path string, body any) resp { return do(method, path, "", body) }
func admin(method, path string, body any) resp { return do(method, path, admTok, body) }

func get(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}
func str(m map[string]any, path ...string) string { s, _ := get(m, path...).(string); return s }

func expect(r resp, what string) resp {
	if r.Status < 200 || r.Status >= 300 {
		fatal(fmt.Errorf("%s: HTTP %d %s", what, r.Status, trunc(r.Raw, 300)))
	}
	return r
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ---------- store flow helpers ----------

var addr = map[string]any{"first_name": "Spike", "last_name": "Test", "address_1": "1 Test St", "city": "Berlin",
	"country_code": "de", "postal_code": "10115"}

func newCart(email string) string {
	r := expect(store("POST", "/store/carts", map[string]any{"region_id": region, "email": email}), "create cart")
	return str(r.Body, "cart", "id")
}

func addItem(cart, variant string, qty int) resp {
	return store("POST", "/store/carts/"+cart+"/line-items", map[string]any{"variant_id": variant, "quantity": qty})
}

// readyCart builds a cart that can be completed: item, address, shipping, payment session.
func readyCart(variant, promo string) string {
	cart := newCart(fmt.Sprintf("buyer+%d@example.test", time.Now().UnixNano()))
	expect(addItem(cart, variant, 1), "add item")
	expect(store("POST", "/store/carts/"+cart, map[string]any{"shipping_address": addr, "billing_address": addr}), "set address")
	expect(store("POST", "/store/carts/"+cart+"/shipping-methods", map[string]any{"option_id": shipOp}), "shipping method")
	if promo != "" {
		expect(store("POST", "/store/carts/"+cart+"/promotions", map[string]any{"promo_codes": []string{promo}}), "apply promo")
	}
	pc := expect(store("POST", "/store/payment-collections", map[string]any{"cart_id": cart}), "payment collection")
	pcID := str(pc.Body, "payment_collection", "id")
	expect(store("POST", "/store/payment-collections/"+pcID+"/payment-sessions",
		map[string]any{"provider_id": "pp_system_default"}), "payment session")
	return cart
}

func complete(cart string) resp { return store("POST", "/store/carts/"+cart+"/complete", nil) }

// ---------- burst ----------

func burst(k int, sequential bool, action func(i int) resp) ([]resp, time.Duration) {
	out := make([]resp, k)
	if sequential {
		for i := 0; i < k; i++ {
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

func okCount(rs []resp) int {
	c := 0
	for _, r := range rs {
		if r.Status >= 200 && r.Status < 300 {
			c++
		}
	}
	return c
}

func statusHist(rs []resp) map[int]int {
	h := map[int]int{}
	for _, r := range rs {
		h[r.Status]++
	}
	return h
}

func firstErr(rs []resp) string {
	for _, r := range rs {
		if r.Status < 200 || r.Status >= 300 {
			return trunc(r.Raw, 180)
		}
	}
	return ""
}

func q1(sql string, args ...any) int {
	var v int
	fatalIf(db.QueryRow(ctx, sql, args...).Scan(&v))
	return v
}

// ---------- scenarios ----------

type trialOut struct {
	Violated bool           `json:"violated"`
	Unverif  bool           `json:"unverified"`
	Detail   string         `json:"detail"`
	Status   map[int]int    `json:"status_histogram"`
	Spread   time.Duration  `json:"spread_ns"`
	Err      string         `json:"first_error,omitempty"`
	Extra    map[string]any `json:"extra,omitempty"`
}

type scenario struct {
	name, invariant string
	run             func(sequential bool) trialOut
}

func variantByIndex(i int) string {
	var id string
	fatalIf(db.QueryRow(ctx, `select v.id from product_variant v where v.deleted_at is null and v.manage_inventory
		order by v.created_at, v.id offset $1 limit 1`, i).Scan(&id))
	return id
}

// orderMoney returns the live order for a cart (if any) with its total and the authorized payment amount.
func orderMoney(cart string) (orderID string, total, authorized float64, items int, found bool) {
	err := db.QueryRow(ctx, `select oc.order_id from order_cart oc join "order" o on o.id = oc.order_id
		where oc.cart_id=$1 and oc.deleted_at is null and o.deleted_at is null limit 1`, cart).Scan(&orderID)
	if err != nil {
		return "", 0, 0, 0, false
	}
	r := expect(admin("GET", "/admin/orders/"+orderID+"?fields=id,total,*items,*payment_collections", nil), "get order")
	o, _ := r.Body["order"].(map[string]any)
	total, _ = o["total"].(float64)
	if its, ok := o["items"].([]any); ok {
		for _, it := range its {
			q, _ := it.(map[string]any)["quantity"].(float64)
			items += int(q)
		}
	}
	if pcs, ok := o["payment_collections"].([]any); ok {
		for _, pc := range pcs {
			a, _ := pc.(map[string]any)["authorized_amount"].(float64)
			authorized += a
		}
	}
	return orderID, total, authorized, items, true
}

// placeOrder completes a 1-item cart and returns the order, its single item id, and a stock location.
func placeOrder(variant string) (oid, itemID, loc string) {
	cart := readyCart(variant, "")
	expect(complete(cart), "complete")
	oid, _, _, _, found := orderMoney(cart)
	if !found {
		fatal(fmt.Errorf("no order for cart %s", cart))
	}
	o := expect(admin("GET", "/admin/orders/"+oid+"?fields=id,*items", nil), "get order").Body["order"].(map[string]any)
	itemID = o["items"].([]any)[0].(map[string]any)["id"].(string)
	fatalIf(db.QueryRow(ctx, `select id from stock_location where deleted_at is null order by created_at limit 1`).Scan(&loc))
	return
}

func fulfillReq(oid, itemID, loc string) resp {
	return admin("POST", "/admin/orders/"+oid+"/fulfillments", map[string]any{
		"items": []map[string]any{{"id": itemID, "quantity": 1}}, "location_id": loc})
}

// stocked returns the stocked quantity of the variant's inventory item at a location.
func stocked(variant, loc string) int {
	return q1(`select il.stocked_quantity::int from inventory_level il join product_variant_inventory_item pvi
		on pvi.inventory_item_id = il.inventory_item_id and pvi.deleted_at is null
		where pvi.variant_id=$1 and il.location_id=$2 and il.deleted_at is null`, variant, loc)
}

func liveFulfilledUnits(oid string) int {
	return q1(`select coalesce(sum(fi.quantity),0)::int from order_fulfillment ofl
		join fulfillment f on f.id = ofl.fulfillment_id and f.deleted_at is null and f.canceled_at is null
		join fulfillment_item fi on fi.fulfillment_id = f.id and fi.deleted_at is null
		where ofl.order_id=$1 and ofl.deleted_at is null`, oid)
}

var huntPromo string

func ensurePromo() string {
	if huntPromo != "" {
		return huntPromo
	}
	huntPromo = fmt.Sprintf("MIX%d", time.Now().UnixNano()%1e9)
	expect(admin("POST", "/admin/promotions", map[string]any{"code": huntPromo, "type": "standard", "status": "active",
		"is_automatic": false, "application_method": map[string]any{"type": "percentage", "target_type": "items",
			"allocation": "each", "max_quantity": 100, "value": 50, "currency_code": "eur"}}), "create mix promo")
	return huntPromo
}

func scenarios() []scenario {
	vLines := variantByIndex(0)
	vMix := variantByIndex(4)
	vSpend := variantByIndex(5)
	vComplete := variantByIndex(1)
	vOversell := variantByIndex(2)
	vBudget := variantByIndex(3)

	return []scenario{
		{
			name:      "lines",
			invariant: "N adds of the same variant to one cart ⇒ exactly 1 line for that variant AND its quantity == N",
			run: func(seq bool) trialOut {
				cart := newCart("lines@example.test")
				rs, sp := burst(*n, seq, func(int) resp { return addItem(cart, vLines, 1) })
				lines := q1(`select count(*) from cart_line_item where cart_id=$1 and variant_id=$2 and deleted_at is null`, cart, vLines)
				qty := q1(`select coalesce(sum(quantity),0)::int from cart_line_item where cart_id=$1 and variant_id=$2 and deleted_at is null`, cart, vLines)
				ok := okCount(rs)
				return trialOut{Violated: lines > 1 || qty != ok, Unverif: ok == 0, Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("lines=%d quantity=%d successful_adds=%d", lines, qty, ok)}
			},
		},
		{
			name:      "complete",
			invariant: "N completions of the SAME cart ⇒ at most 1 order, at most 1 reservation per line item",
			run: func(seq bool) trialOut {
				cart := readyCart(vComplete, "")
				rs, sp := burst(*n, seq, func(int) resp { return complete(cart) })
				orders := q1(`select count(*) from order_cart where cart_id=$1 and deleted_at is null`, cart)
				// Reservations hang off ORDER line items in Medusa v2 (not cart line items).
				resv := q1(`select coalesce(max(c),0)::int from (select count(*) c from reservation_item r
					where r.deleted_at is null and r.line_item_id in (select oi.item_id from order_item oi
					join order_cart oc on oc.order_id = oi.order_id where oc.cart_id=$1) group by r.line_item_id) x`, cart)
				// Guard against a vacuous invariant: an order must have produced at least one reservation.
				return trialOut{Violated: orders > 1 || resv > 1, Unverif: orders == 0 || resv == 0, Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("orders=%d max_reservations_per_line=%d", orders, resv)}
			},
		},
		{
			name:      "oversell",
			invariant: "stock S=1, N different carts complete ⇒ orders containing the variant <= 1 AND reserved <= stocked",
			run: func(seq bool) trialOut {
				var item, level string
				fatalIf(db.QueryRow(ctx, `select pvi.inventory_item_id, il.id from product_variant_inventory_item pvi
					join inventory_level il on il.inventory_item_id = pvi.inventory_item_id and il.deleted_at is null
					where pvi.variant_id=$1 and pvi.deleted_at is null limit 1`, vOversell).Scan(&item, &level))
				var reserved int
				var loc string
				fatalIf(db.QueryRow(ctx, `select reserved_quantity::int, location_id from inventory_level where id=$1`, level).Scan(&reserved, &loc))
				setStock := func(q int) {
					expect(admin("POST", "/admin/inventory-items/"+item+"/location-levels/"+loc,
						map[string]any{"stocked_quantity": q}), "set stock")
				}
				// Carts can only be built while stock is available (add-to-cart checks it), so: plenty of stock,
				// build N ready carts, then drop availability to exactly one unit right before the burst.
				setStock(reserved + *n + 10)
				carts := make([]string, *n)
				for i := range carts {
					carts[i] = readyCart(vOversell, "")
				}
				setStock(reserved + 1)
				before := q1(`select count(*) from reservation_item where inventory_item_id=$1 and deleted_at is null`, item)
				rs, sp := burst(*n, seq, func(i int) resp { return complete(carts[i]) })
				orders := 0
				for _, c := range carts {
					orders += q1(`select count(*) from order_cart where cart_id=$1 and deleted_at is null`, c)
				}
				var stocked, resvd int
				fatalIf(db.QueryRow(ctx, `select stocked_quantity::int, reserved_quantity::int from inventory_level where id=$1`, level).Scan(&stocked, &resvd))
				newResv := q1(`select count(*) from reservation_item where inventory_item_id=$1 and deleted_at is null`, item) - before
				return trialOut{Violated: orders > 1 || resvd > stocked || newResv > 1, Unverif: orders == 0, Status: statusHist(rs), Spread: sp,
					Err: firstErr(rs), Detail: fmt.Sprintf("orders=%d new_reservations=%d reserved=%d stocked=%d", orders, newResv, resvd, stocked)}
			},
		},
		{
			name:      "budget",
			invariant: "campaign usage budget limit=1, N carts with the code complete ⇒ budget.used <= 1 AND orders using it <= 1",
			run: func(seq bool) trialOut {
				code := fmt.Sprintf("HUNT%d", time.Now().UnixNano()%1e9)
				camp := expect(admin("POST", "/admin/campaigns", map[string]any{"name": code, "campaign_identifier": code,
					"budget": map[string]any{"type": "usage", "limit": 1}}), "create campaign")
				campID := str(camp.Body, "campaign", "id")
				expect(admin("POST", "/admin/promotions", map[string]any{"code": code, "type": "standard", "status": "active",
					"is_automatic": false, "campaign_id": campID,
					"application_method": map[string]any{"type": "percentage", "target_type": "items", "allocation": "each",
						"max_quantity": 100, "value": 10, "currency_code": "eur"}}), "create promotion")
				carts := make([]string, *n)
				for i := range carts {
					carts[i] = readyCart(vBudget, code)
				}
				rs, sp := burst(*n, seq, func(i int) resp { return complete(carts[i]) })
				var used, limit int
				fatalIf(db.QueryRow(ctx, `select b.used::int, b."limit"::int from promotion_campaign_budget b where b.campaign_id=$1`, campID).Scan(&used, &limit))
				withPromo := q1(`select count(distinct o.id) from "order" o join order_item oi on oi.order_id=o.id
					join order_line_item_adjustment a on a.item_id = oi.item_id where a.code=$1 and o.deleted_at is null`, code)
				orders := 0
				for _, c := range carts {
					orders += q1(`select count(*) from order_cart where cart_id=$1 and deleted_at is null`, c)
				}
				return trialOut{Violated: used > limit || withPromo > limit, Unverif: orders == 0, Status: statusHist(rs), Spread: sp,
					Err: firstErr(rs), Detail: fmt.Sprintf("orders=%d orders_with_promo=%d budget_used=%d limit=%d", orders, withPromo, used, limit)}
			},
		},
		{
			name:      "complete_vs_add",
			invariant: "complete ‖ add-to-cart on the same cart ⇒ order.total == authorized payment amount",
			run: func(seq bool) trialOut {
				cart := readyCart(vMix, "")
				rs, sp := burst(*n, seq, func(i int) resp {
					if i == 0 {
						return complete(cart)
					}
					time.Sleep(*mutDelay)
					return addItem(cart, vMix, 1)
				})
				oid, total, auth, items, found := orderMoney(cart)
				return trialOut{Violated: found && total != auth, Unverif: !found, Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("order=%v total=%.2f authorized=%.2f order_items=%d", found, total, auth, items),
					Extra:  map[string]any{"order_id": oid, "cart_id": cart}}
			},
		},
		{
			name:      "complete_vs_promo",
			invariant: "complete ‖ apply 50% promo on the same cart ⇒ order.total == authorized payment amount",
			run: func(seq bool) trialOut {
				code := ensurePromo()
				cart := readyCart(vMix, "")
				rs, sp := burst(*n, seq, func(i int) resp {
					if i == 0 {
						return complete(cart)
					}
					time.Sleep(*mutDelay)
					return store("POST", "/store/carts/"+cart+"/promotions", map[string]any{"promo_codes": []string{code}})
				})
				oid, total, auth, items, found := orderMoney(cart)
				return trialOut{Violated: found && total != auth, Unverif: !found, Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("order=%v total=%.2f authorized=%.2f order_items=%d", found, total, auth, items),
					Extra:  map[string]any{"order_id": oid, "cart_id": cart}}
			},
		},
		{
			name:      "spend_budget",
			invariant: "campaign SPEND budget limit=€1, 10% off a €10 item, N carts complete ⇒ budget.used <= 1",
			run: func(seq bool) trialOut {
				code := fmt.Sprintf("SPEND%d", time.Now().UnixNano()%1e9)
				camp := expect(admin("POST", "/admin/campaigns", map[string]any{"name": code, "campaign_identifier": code,
					"budget": map[string]any{"type": "spend", "limit": 1, "currency_code": "eur"}}), "create spend campaign")
				campID := str(camp.Body, "campaign", "id")
				expect(admin("POST", "/admin/promotions", map[string]any{"code": code, "type": "standard", "status": "active",
					"is_automatic": false, "campaign_id": campID,
					"application_method": map[string]any{"type": "percentage", "target_type": "items", "allocation": "each",
						"max_quantity": 100, "value": 10, "currency_code": "eur"}}), "create spend promotion")
				carts := make([]string, *n)
				for i := range carts {
					carts[i] = readyCart(vSpend, code)
				}
				rs, sp := burst(*n, seq, func(i int) resp { return complete(carts[i]) })
				var used, limit float64
				fatalIf(db.QueryRow(ctx, `select b.used::float8, b."limit"::float8 from promotion_campaign_budget b where b.campaign_id=$1`, campID).Scan(&used, &limit))
				orders := 0
				for _, c := range carts {
					if _, _, _, _, ok := orderMoney(c); ok {
						orders++
					}
				}
				return trialOut{Violated: used > limit, Unverif: orders == 0, Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("orders=%d budget_used=%.2f limit=%.2f", orders, used, limit)}
			},
		},
		{
			name:      "cancel_vs_fulfill",
			invariant: "admin cancel ‖ admin fulfill on the same order ⇒ a canceled order has 0 live fulfillments and 0 live reservations",
			run: func(seq bool) trialOut {
				cart := readyCart(vMix, "")
				expect(complete(cart), "complete")
				oid, _, _, _, found := orderMoney(cart)
				if !found {
					fatal(fmt.Errorf("no order for cart %s", cart))
				}
				o := expect(admin("GET", "/admin/orders/"+oid+"?fields=id,*items", nil), "get order").Body["order"].(map[string]any)
				itemID := o["items"].([]any)[0].(map[string]any)["id"].(string)
				var loc string
				fatalIf(db.QueryRow(ctx, `select id from stock_location where deleted_at is null limit 1`).Scan(&loc))
				cancel := func() resp { return admin("POST", "/admin/orders/"+oid+"/cancel", nil) }
				fulfill := func() resp {
					return admin("POST", "/admin/orders/"+oid+"/fulfillments", map[string]any{
						"items": []map[string]any{{"id": itemID, "quantity": 1}}, "location_id": loc})
				}
				first, second := cancel, fulfill
				if *swapRoles {
					first, second = fulfill, cancel
				}
				rs, sp := burst(*n, seq, func(i int) resp {
					if i == 0 {
						return first()
					}
					time.Sleep(*mutDelay)
					return second()
				})
				var status string
				fatalIf(db.QueryRow(ctx, `select status from "order" where id=$1`, oid).Scan(&status))
				live := q1(`select count(*) from order_fulfillment of join fulfillment f on f.id = of.fulfillment_id
					where of.order_id=$1 and of.deleted_at is null and f.deleted_at is null and f.canceled_at is null`, oid)
				liveResv := q1(`select count(*) from reservation_item where deleted_at is null and line_item_id in
					(select item_id from order_item where order_id=$1)`, oid)
				// Two invariants: a canceled order has no live fulfillment, and holds no live stock reservation.
				viol := status == "canceled" && (live > 0 || liveResv > 0)
				return trialOut{Violated: viol, Unverif: okCount(rs) == 0, Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("status=%s live_fulfillments=%d live_reservations=%d", status, live, liveResv),
					Extra:  map[string]any{"order_id": oid}}
			},
		},
		{
			name:      "cancel_vs_capture",
			invariant: "admin cancel ‖ admin capture on the same order ⇒ a canceled order keeps no captured-but-unrefunded money",
			run: func(seq bool) trialOut {
				oid, _, _ := placeOrder(vMix)
				var payID string
				fatalIf(db.QueryRow(ctx, `select p.id from payment p join order_payment_collection opc
					on opc.payment_collection_id = p.payment_collection_id and opc.deleted_at is null
					where opc.order_id=$1 and p.deleted_at is null limit 1`, oid).Scan(&payID))
				cancel := func() resp { return admin("POST", "/admin/orders/"+oid+"/cancel", nil) }
				capture := func() resp { return admin("POST", "/admin/payments/"+payID+"/capture", map[string]any{}) }
				first, second := cancel, capture
				if *swapRoles {
					first, second = capture, cancel
				}
				rs, sp := burst(*n, seq, func(i int) resp {
					if i == 0 {
						return first()
					}
					time.Sleep(*mutDelay)
					return second()
				})
				var status string
				fatalIf(db.QueryRow(ctx, `select status from "order" where id=$1`, oid).Scan(&status))
				captured := q1(`select coalesce(sum(amount),0)::int from capture where payment_id=$1 and deleted_at is null`, payID)
				refunded := q1(`select coalesce(sum(amount),0)::int from refund where payment_id=$1 and deleted_at is null`, payID)
				var canceledPay bool
				fatalIf(db.QueryRow(ctx, `select canceled_at is not null from payment where id=$1`, payID).Scan(&canceledPay))
				viol := status == "canceled" && captured-refunded > 0
				return trialOut{Violated: viol, Unverif: okCount(rs) == 0, Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("status=%s captured=%d refunded=%d payment_canceled=%v", status, captured, refunded, canceledPay),
					Extra:  map[string]any{"order_id": oid, "payment_id": payID}}
			},
		},
		{
			name:      "fulfill_dup",
			invariant: "N admin fulfillments of the same 1-unit item ⇒ live fulfilled units <= 1 AND stock deducted <= 1",
			run: func(seq bool) trialOut {
				oid, itemID, loc := placeOrder(vMix)
				before := stocked(vMix, loc)
				rs, sp := burst(*n, seq, func(int) resp { return fulfillReq(oid, itemID, loc) })
				units := liveFulfilledUnits(oid)
				deducted := before - stocked(vMix, loc)
				return trialOut{Violated: units > 1 || deducted > 1, Unverif: okCount(rs) == 0, Status: statusHist(rs), Spread: sp,
					Err: firstErr(rs), Detail: fmt.Sprintf("live_fulfilled_units=%d stock_deducted=%d", units, deducted),
					Extra: map[string]any{"order_id": oid}}
			},
		},
		{
			name:      "receive_dup",
			invariant: "N confirmations of the same 1-unit return receipt ⇒ stock restocked <= 1 AND received_quantity <= 1",
			run: func(seq bool) trialOut {
				oid, itemID, loc := placeOrder(vMix)
				expect(fulfillReq(oid, itemID, loc), "fulfill")
				ret := expect(admin("POST", "/admin/returns", map[string]any{"order_id": oid, "location_id": loc}), "begin return")
				rid := str(ret.Body, "return", "id")
				items := map[string]any{"items": []map[string]any{{"id": itemID, "quantity": 1}}}
				expect(admin("POST", "/admin/returns/"+rid+"/request-items", items), "request items")
				expect(admin("POST", "/admin/returns/"+rid+"/request", map[string]any{}), "confirm return request")
				expect(admin("POST", "/admin/returns/"+rid+"/receive", map[string]any{}), "begin receive")
				expect(admin("POST", "/admin/returns/"+rid+"/receive-items", items), "receive items")
				before := stocked(vMix, loc)
				rs, sp := burst(*n, seq, func(int) resp {
					return admin("POST", "/admin/returns/"+rid+"/receive/confirm", map[string]any{})
				})
				restocked := stocked(vMix, loc) - before
				recv := q1(`select coalesce(sum(received_quantity),0)::int from return_item where return_id=$1 and deleted_at is null`, rid)
				return trialOut{Violated: restocked > 1 || recv > 1, Unverif: okCount(rs) == 0 || (restocked == 0 && recv == 0),
					Status: statusHist(rs), Spread: sp, Err: firstErr(rs),
					Detail: fmt.Sprintf("restocked=%d return_received_qty=%d", restocked, recv),
					Extra:  map[string]any{"order_id": oid, "return_id": rid}}
			},
		},
		{
			name:      "register",
			invariant: "N sign-ups with the same email ⇒ at most 1 auth identity and at most 1 registered customer for it",
			run: func(seq bool) trialOut {
				email := fmt.Sprintf("dup+%d@example.test", time.Now().UnixNano())
				pw := fmt.Sprintf("Hunt-%d-pw", time.Now().UnixNano()%1e7) // throwaway test password, local app only
				rs, sp := burst(*n, seq, func(int) resp {
					reg := do("POST", "/auth/customer/emailpass/register", "", map[string]any{"email": email, "password": pw})
					tok := str(reg.Body, "token")
					if tok == "" {
						return reg
					}
					return do("POST", "/store/customers", tok, map[string]any{"email": email, "first_name": "Dup", "last_name": "User"})
				})
				ids := q1(`select count(*) from provider_identity where entity_id=$1 and provider='emailpass'`, email)
				custs := q1(`select count(*) from customer where email=$1 and has_account and deleted_at is null`, email)
				return trialOut{Violated: ids > 1 || custs > 1, Unverif: okCount(rs) == 0, Status: statusHist(rs), Spread: sp,
					Err: firstErr(rs), Detail: fmt.Sprintf("provider_identities=%d registered_customers=%d", ids, custs)}
			},
		},
	}
}

// ---------- main ----------

func main() {
	flag.Parse()
	var err error
	db, err = pgx.Connect(ctx, *dsn)
	fatalIf(err)
	defer db.Close(ctx)
	fatalIf(db.QueryRow(ctx, `select token from api_key where type='publishable' and revoked_at is null limit 1`).Scan(&pk))
	fatalIf(db.QueryRow(ctx, `select id from region order by created_at limit 1`).Scan(&region))
	fatalIf(db.QueryRow(ctx, `select id from shipping_option where deleted_at is null order by created_at limit 1`).Scan(&shipOp))

	raw, err := os.ReadFile(*creds)
	fatalIf(err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	login := do("POST", "/auth/user/emailpass", "", map[string]any{"email": lines[0], "password": lines[1]})
	admTok = str(login.Body, "token")
	if admTok == "" {
		fatal(fmt.Errorf("admin login failed: %d", login.Status))
	}

	type summary struct {
		Scenario, Invariant         string
		SeqViol, SeqUnv, SeqTrials  int
		ConViol, ConUnv, ConTrials  int
		SeqTrialsOut, ConTrialsOut  []trialOut
	}
	var all []summary
	for _, sc := range scenarios() {
		if *only != "all" && *only != sc.name {
			continue
		}
		fmt.Printf("\n### %s — %s\n", sc.name, sc.invariant)
		s := summary{Scenario: sc.name, Invariant: sc.invariant}
		for _, seq := range []bool{true, false} {
			mode := "concurrent"
			if seq {
				mode = "sequential"
			}
			for t := 1; t <= *trials; t++ {
				o := sc.run(seq)
				tag := "ok"
				if o.Violated {
					tag = "VIOLATED"
				} else if o.Unverif {
					tag = "UNVERIFIED"
				}
				fmt.Printf("  %-10s trial %2d  %-60s http=%v spread=%s  %s\n", mode, t, o.Detail, o.Status, o.Spread.Round(time.Microsecond), tag)
				if o.Err != "" && t == 1 {
					fmt.Printf("               first non-2xx: %s\n", o.Err)
				}
				if seq {
					s.SeqTrials++
					s.SeqTrialsOut = append(s.SeqTrialsOut, o)
					if o.Violated {
						s.SeqViol++
					} else if o.Unverif {
						s.SeqUnv++
					}
				} else {
					s.ConTrials++
					s.ConTrialsOut = append(s.ConTrialsOut, o)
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

	fmt.Printf("\n%-10s | %-24s | %-24s | %s\n", "scenario", "sequential (viol/unverif)", "concurrent (viol/unverif)", "classification")
	for _, s := range all {
		cls := "no finding"
		switch {
		case s.SeqViol > 0 && s.ConViol > 0:
			cls = "LOGIC BUG / by-design (breaks even sequentially) — needs triage"
		case s.ConViol > 0:
			cls = "FINDING: concurrency-caused violation"
		case s.ConUnv == s.ConTrials:
			cls = "UNVERIFIED (attack never succeeded)"
		}
		fmt.Printf("%-10s | %10d / %-11d | %10d / %-11d | %s\n", s.Scenario, s.SeqViol, s.SeqUnv, s.ConViol, s.ConUnv, cls)
	}
	os.MkdirAll("results", 0o755)
	out, _ := json.MarshalIndent(all, "", "  ")
	fatalIf(os.WriteFile(fmt.Sprintf("results/hunt_%s_%d.json", *only, time.Now().Unix()), out, 0o644))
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
