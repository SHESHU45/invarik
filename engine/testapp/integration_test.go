package main

// Integration test for the guinea pig itself: each bug must reproduce on the buggy instance at natural timing and
// never on the fixed one, and the sequential control must hold on both. Runs only against a live stack:
//
//	docker compose -f testapp/docker-compose.yml up -d --build --wait
//	TESTAPP_IT=1 go test ./testapp -run Integration -v
//
// This is deliberately a hand-written barrier burst (like the spikes); the engine reproduces the same in M1.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type instance struct {
	name, url, dsn string
	buggy          bool
}

var instances = []instance{
	{"buggy", "http://localhost:18081", "postgres://testapp:testapp@localhost:55440/testapp_buggy", true},
	{"fixed", "http://localhost:18082", "postgres://testapp:testapp@localhost:55440/testapp_fixed", false},
}

func post(t *testing.T, url string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer testapp-local-key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// burst sends k copies of fn at once (barrier release) or one after another.
func burst(k int, sequential bool, fn func()) {
	if sequential {
		for i := 0; i < k; i++ {
			fn()
		}
		return
	}
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	for i := 0; i < k; i++ {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			fn()
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
}

func count(t *testing.T, db *pgx.Conn, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIntegration(t *testing.T) {
	if os.Getenv("TESTAPP_IT") == "" {
		t.Skip("set TESTAPP_IT=1 with the compose stack running")
	}
	const trials, n = 10, 2
	type bug struct {
		name  string
		trial func(t *testing.T, in instance, db *pgx.Conn, seq bool) bool // returns violated
	}
	bugs := []bug{
		{"limit", func(t *testing.T, in instance, db *pgx.Conn, seq bool) bool {
			code := fmt.Sprintf("it-%d", time.Now().UnixNano())
			if st, _ := post(t, in.url+"/coupons", map[string]any{"code": code, "limit": 1}); st != 201 {
				t.Fatalf("create coupon: %d", st)
			}
			burst(n, seq, func() { post(t, in.url+"/coupons/"+code+"/redeem", map[string]any{"user": "u"}) })
			return count(t, db, `select count(*) from redemptions where code = $1`, code) > 1
		}},
		{"dupcreate", func(t *testing.T, in instance, db *pgx.Conn, seq bool) bool {
			ext := fmt.Sprintf("it-%d", time.Now().UnixNano())
			burst(n, seq, func() { post(t, in.url+"/accounts", map[string]any{"external_id": ext}) })
			return count(t, db, `select count(*) from accounts where external_id = $1`, ext) > 1
		}},
		{"doublecredit", func(t *testing.T, in instance, db *pgx.Conn, seq bool) bool {
			_, wl := post(t, in.url+"/wallets", nil)
			wid := fmt.Sprint(wl["id"])
			_, tp := post(t, in.url+"/wallets/"+wid+"/topups", map[string]any{"amount": 1000})
			tid := fmt.Sprint(tp["id"])
			burst(n, seq, func() { post(t, in.url+"/topups/"+tid+"/paid", nil) })
			// Credits land asynchronously: wait until no job for this top-up is pending (settle), max 10 s.
			deadline := time.Now().Add(10 * time.Second)
			for count(t, db, `select count(*) from jobs where topup_id = $1 and not done`, tid) > 0 && time.Now().Before(deadline) {
				time.Sleep(100 * time.Millisecond)
			}
			if count(t, db, `select count(*) from credits where topup_id = $1`, tid) == 0 {
				t.Fatalf("top-up %s was never credited (worker not running?)", tid)
			}
			return count(t, db, `select count(*) from credits where topup_id = $1`, tid) > 1
		}},
	}
	for _, in := range instances {
		db, err := pgx.Connect(context.Background(), in.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close(context.Background())
		for _, b := range bugs {
			t.Run(in.name+"/"+b.name, func(t *testing.T) {
				seqViol, conViol := 0, 0
				for i := 0; i < trials; i++ {
					if b.trial(t, in, db, true) {
						seqViol++
					}
					if b.trial(t, in, db, false) {
						conViol++
					}
				}
				t.Logf("%s %s: sequential %d/%d, concurrent %d/%d (n=%d)", in.name, b.name, seqViol, trials, conViol, trials, n)
				if seqViol != 0 {
					t.Errorf("sequential control violated %d/%d: the oracle must hold", seqViol, trials)
				}
				// Observed at natural timing (M0, laptop + Docker): limit ~80%, dupcreate 100%, doublecredit 100%.
				// The engine's VIOLATED verdict needs only one violating trial in 20, so >= 50% keeps CI stable
				// while still catching a guinea pig that stopped reproducing.
				if in.buggy && conViol*2 < trials {
					t.Errorf("bug reproduced only %d/%d at n=%d; need >= 50%% for a reliable guinea pig", conViol, trials, n)
				}
				if !in.buggy && conViol != 0 {
					t.Errorf("fixed instance violated %d/%d: false positive", conViol, trials)
				}
			})
		}
	}
}
