// Command testapp is Invarik's guinea pig: a tiny Postgres-backed API with three real-world concurrency bugs that
// can be switched on or off. The engine's own CI attacks a buggy and a fixed instance and must report VIOLATED on
// the first and NO_VIOLATION_FOUND on the second. Bugs are realistic shapes, not sleeps: each one is a
// check-then-act across a database round trip, the same pattern found in alf.io, Medusa, Saleor.
//
//	limit         coupon redemption counts rows, then inserts                 (alf.io CVE-2024-45300 shape)
//	dupcreate     account upsert selects, then inserts; no unique index        (duplicate-create shape)
//	doublecredit  "paid" webhook checks status, then enqueues a credit job;     (duplicate-webhook shape;
//	              a background worker applies credits ~300 ms later              async, needs settle)
//
// Configuration (env): TESTAPP_DB (Postgres DSN), TESTAPP_ADDR (default :8080),
// TESTAPP_BUGS (comma list of the names above, "all" or "none"; default none),
// TESTAPP_WINDOW_MS (optional extra delay inside each check-then-act window; default 0 = natural timing).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var allBugs = []string{"limit", "dupcreate", "doublecredit"}

type app struct {
	db     *pgxpool.Pool
	bugs   map[string]bool
	window time.Duration
}

func main() {
	dsn := os.Getenv("TESTAPP_DB")
	if dsn == "" {
		log.Fatal("TESTAPP_DB is required")
	}
	addr := envOr("TESTAPP_ADDR", ":8080")
	bugs, err := parseBugs(os.Getenv("TESTAPP_BUGS"))
	if err != nil {
		log.Fatal(err)
	}
	windowMS, _ := strconv.Atoi(os.Getenv("TESTAPP_WINDOW_MS"))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		log.Fatal(err)
	}
	cfg.MaxConns = 64 // bursts of up to ~50 concurrent requests must not queue on the pool
	db, err := connect(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	a := &app{db: db, bugs: bugs, window: time.Duration(windowMS) * time.Millisecond}
	if err := a.migrate(ctx); err != nil {
		log.Fatal("migrate: ", err)
	}
	for i := 0; i < 4; i++ {
		go a.worker(ctx, i)
	}

	handler := a.routes()
	if key := os.Getenv("TESTAPP_API_KEY"); key != "" {
		handler = requireKey(key, handler)
	}
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Printf("testapp listening on %s, bugs=%v, window=%s", addr, keys(bugs), a.window)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func connect(ctx context.Context, cfg *pgxpool.Config) (*pgxpool.Pool, error) {
	var lastErr error
	for i := 0; i < 30; i++ { // Postgres may still be starting under compose
		db, err := pgxpool.NewWithConfig(ctx, cfg)
		if err == nil {
			if err = db.Ping(ctx); err == nil {
				return db, nil
			}
			db.Close()
		}
		lastErr = err
		time.Sleep(time.Second)
	}
	return nil, fmt.Errorf("connect to Postgres: %w", lastErr)
}

func parseBugs(s string) (map[string]bool, error) {
	out := map[string]bool{}
	s = strings.TrimSpace(strings.ToLower(s))
	switch s {
	case "", "none":
		return out, nil
	case "all":
		for _, b := range allBugs {
			out[b] = true
		}
		return out, nil
	}
	for _, b := range strings.Split(s, ",") {
		b = strings.TrimSpace(b)
		known := false
		for _, k := range allBugs {
			known = known || k == b
		}
		if !known {
			return nil, fmt.Errorf("unknown bug %q (known: %s, all, none)", b, strings.Join(allBugs, ", "))
		}
		out[b] = true
	}
	return out, nil
}

func (a *app) migrate(ctx context.Context) error {
	stmts := []string{
		`create table if not exists coupons (code text primary key, usage_limit int not null, used int not null default 0)`,
		`create table if not exists redemptions (id bigserial primary key, code text not null references coupons(code),
			user_id text not null, created_at timestamptz not null default now())`,
		`create table if not exists accounts (id bigserial primary key, external_id text not null, name text,
			created_at timestamptz not null default now())`,
		`create table if not exists wallets (id bigserial primary key, balance bigint not null default 0)`,
		`create table if not exists topups (id bigserial primary key, wallet_id bigint not null references wallets(id),
			amount bigint not null, status text not null default 'pending')`,
		`create table if not exists jobs (id bigserial primary key, topup_id bigint not null references topups(id),
			run_after timestamptz not null default now(), done boolean not null default false)`,
		`create table if not exists credits (id bigserial primary key, wallet_id bigint not null, topup_id bigint not null,
			amount bigint not null, created_at timestamptz not null default now())`,
	}
	// The fixed build has the constraint that makes duplicate accounts impossible (provenance: DB_SCHEMA).
	if !a.bugs["dupcreate"] {
		stmts = append(stmts, `create unique index if not exists accounts_external_id_key on accounts (external_id)`)
	}
	for _, s := range stmts {
		if _, err := a.db.Exec(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "bugs": keys(a.bugs)})
	})
	mux.HandleFunc("POST /coupons", a.createCoupon)
	mux.HandleFunc("POST /coupons/{code}/redeem", a.redeemCoupon)
	mux.HandleFunc("POST /accounts", a.upsertAccount)
	mux.HandleFunc("POST /wallets", a.createWallet)
	mux.HandleFunc("GET /wallets/{id}", a.getWallet)
	mux.HandleFunc("POST /wallets/{id}/topups", a.createTopup)
	mux.HandleFunc("POST /topups/{id}/paid", a.markPaid)
	return mux
}

// pause widens a check-then-act window when TESTAPP_WINDOW_MS is set (0 by default: natural DB round-trip timing).
func (a *app) pause() {
	if a.window > 0 {
		time.Sleep(a.window)
	}
}

// ---------- coupons (bug: limit) ----------

func (a *app) createCoupon(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code  string `json:"code"`
		Limit int    `json:"limit"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Code == "" || in.Limit < 1 {
		writeErr(w, 422, "code and limit >= 1 are required")
		return
	}
	if _, err := a.db.Exec(r.Context(), `insert into coupons (code, usage_limit) values ($1, $2)`, in.Code, in.Limit); err != nil {
		writeErr(w, 409, "coupon exists")
		return
	}
	writeJSON(w, 201, map[string]any{"code": in.Code, "limit": in.Limit})
}

func (a *app) redeemCoupon(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	var in struct {
		User string `json:"user"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if a.bugs["limit"] {
		// BUG: load the coupon, count its redemptions, compare, insert — the way ORM code typically reads it:
		// separate statements, no lock, no constraint.
		var limit, used int
		if err := a.db.QueryRow(ctx, `select usage_limit from coupons where code = $1`, code).Scan(&limit); err != nil {
			writeErr(w, 404, "no such coupon")
			return
		}
		if err := a.db.QueryRow(ctx, `select count(*) from redemptions where code = $1`, code).Scan(&used); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if used >= limit {
			writeErr(w, 409, "limit_reached")
			return
		}
		a.pause()
		var id int64
		if err := a.db.QueryRow(ctx, `insert into redemptions (code, user_id) values ($1, $2) returning id`, code, in.User).Scan(&id); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		_, _ = a.db.Exec(ctx, `update coupons set used = $2 where code = $1`, code, used+1) // stale counter too
		writeJSON(w, 200, map[string]any{"redemption_id": id})
		return
	}
	// FIXED: conditional atomic increment decides; the insert happens in the same transaction.
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update coupons set used = used + 1 where code = $1 and used < usage_limit`, code)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errLimit
		}
		var id int64
		if err := tx.QueryRow(ctx, `insert into redemptions (code, user_id) values ($1, $2) returning id`, code, in.User).Scan(&id); err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"redemption_id": id})
		return nil
	})
	switch {
	case errors.Is(err, errLimit):
		writeErr(w, 409, "limit_reached")
	case err != nil:
		writeErr(w, 500, err.Error())
	}
}

var errLimit = errors.New("limit_reached")

// ---------- accounts (bug: dupcreate) ----------

func (a *app) upsertAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ExternalID string `json:"external_id"`
		Name       string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.ExternalID == "" {
		writeErr(w, 422, "external_id is required")
		return
	}
	ctx := r.Context()
	var id int64
	if a.bugs["dupcreate"] {
		// BUG: look up, then insert; nothing stops two requests from both missing the row.
		err := a.db.QueryRow(ctx, `select id from accounts where external_id = $1 order by id limit 1`, in.ExternalID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			a.pause()
			err = a.db.QueryRow(ctx, `insert into accounts (external_id, name) values ($1, $2) returning id`, in.ExternalID, in.Name).Scan(&id)
		}
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"id": id, "external_id": in.ExternalID})
		return
	}
	// FIXED: unique index + ON CONFLICT; same 200 contract for first and repeated calls.
	err := a.db.QueryRow(ctx, `insert into accounts (external_id, name) values ($1, $2)
		on conflict (external_id) do update set external_id = excluded.external_id returning id`, in.ExternalID, in.Name).Scan(&id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "external_id": in.ExternalID})
}

// ---------- wallets, top-ups, async credits (bug: doublecredit) ----------

func (a *app) createWallet(w http.ResponseWriter, r *http.Request) {
	var id int64
	if err := a.db.QueryRow(r.Context(), `insert into wallets default values returning id`).Scan(&id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "balance": 0})
}

func (a *app) getWallet(w http.ResponseWriter, r *http.Request) {
	var balance int64
	if err := a.db.QueryRow(r.Context(), `select balance from wallets where id = $1`, r.PathValue("id")).Scan(&balance); err != nil {
		writeErr(w, 404, "no such wallet")
		return
	}
	writeJSON(w, 200, map[string]any{"id": r.PathValue("id"), "balance": balance})
}

func (a *app) createTopup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Amount int64 `json:"amount"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Amount <= 0 {
		writeErr(w, 422, "amount must be > 0")
		return
	}
	var id int64
	if err := a.db.QueryRow(r.Context(), `insert into topups (wallet_id, amount) values ($1, $2) returning id`,
		r.PathValue("id"), in.Amount).Scan(&id); err != nil {
		writeErr(w, 404, "no such wallet")
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "status": "pending", "amount": in.Amount})
}

// markPaid is the payment provider's "payment succeeded" webhook. Providers retry and duplicate these.
func (a *app) markPaid(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	if a.bugs["doublecredit"] {
		// BUG: read status, then write and enqueue; duplicate webhooks both see "pending".
		var status string
		if err := a.db.QueryRow(ctx, `select status from topups where id = $1`, id).Scan(&status); err != nil {
			writeErr(w, 404, "no such topup")
			return
		}
		if status != "pending" {
			writeErr(w, 409, "already_paid")
			return
		}
		a.pause()
		err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `update topups set status = 'paid' where id = $1`, id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `insert into jobs (topup_id, run_after) values ($1, now() + interval '100 milliseconds')`, id)
			return err
		})
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"status": "paid"})
		return
	}
	// FIXED: the conditional update decides who enqueues; the loser gets the same 409 a sequential retry gets.
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update topups set status = 'paid' where id = $1 and status = 'pending'`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errAlreadyPaid
		}
		_, err = tx.Exec(ctx, `insert into jobs (topup_id, run_after) values ($1, now() + interval '100 milliseconds')`, id)
		return err
	})
	switch {
	case errors.Is(err, errAlreadyPaid):
		writeErr(w, 409, "already_paid")
	case err != nil:
		writeErr(w, 500, err.Error())
	default:
		writeJSON(w, 200, map[string]any{"status": "paid"})
	}
}

var errAlreadyPaid = errors.New("already_paid")

// worker claims due jobs and credits wallets. Each job's credit is atomic; the bug is only in how many jobs exist.
func (a *app) worker(ctx context.Context, n int) {
	for ctx.Err() == nil {
		processed, err := a.runOneJob(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("worker %d: %v", n, err)
		}
		if !processed {
			select {
			case <-ctx.Done():
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
}

func (a *app) runOneJob(ctx context.Context) (bool, error) {
	processed := false
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		var jobID, topupID, walletID, amount int64
		err := tx.QueryRow(ctx, `select j.id, j.topup_id, t.wallet_id, t.amount from jobs j join topups t on t.id = j.topup_id
			where not j.done and j.run_after <= now() order by j.id for update of j skip locked limit 1`).
			Scan(&jobID, &topupID, &walletID, &amount)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		time.Sleep(200 * time.Millisecond) // simulated payment-provider confirmation call
		if _, err := tx.Exec(ctx, `insert into credits (wallet_id, topup_id, amount) values ($1, $2, $3)`, walletID, topupID, amount); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update wallets set balance = balance + $2 where id = $1`, walletID, amount); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `update jobs set done = true where id = $1`, jobID)
		processed = err == nil
		return err
	})
	return processed, err
}

// ---------- helpers ----------

// requireKey enforces "Authorization: Bearer <key>" on every route except /health (TESTAPP_API_KEY).
func requireKey(key string, next http.Handler) http.Handler {
	want := "Bearer " + key
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" && r.Header.Get("Authorization") != want {
			writeErr(w, 401, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength == 0 {
		return true
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func keys(m map[string]bool) []string {
	out := []string{}
	for _, b := range allBugs {
		if m[b] {
			out = append(out, b)
		}
	}
	return out
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
