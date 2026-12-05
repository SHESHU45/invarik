package burst

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"invarik/engine/internal/driver"
	"invarik/engine/internal/spec"
	"invarik/engine/internal/tmpl"
)

// The server records how many requests were in flight at once: concurrent bursts must overlap fully,
// sequential ones never.
func TestFireConcurrentVsSequential(t *testing.T) {
	var inFlight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		inFlight.Add(-1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := driver.New(srv.URL, nil, tmpl.NewRenderer(tmpl.NewUniq()), 5*time.Second, 64)
	const n = 8
	prep := func() []*driver.Prepared {
		var ps []*driver.Prepared
		for i := 0; i < n; i++ {
			p, err := c.Prepare(&spec.Request{Method: "POST", Path: "/x"}, nil, map[string]any{})
			if err != nil {
				t.Fatal(err)
			}
			ps = append(ps, p)
		}
		return ps
	}

	out := Fire(context.Background(), prep(), c.Send, false)
	if peak.Load() != n {
		t.Fatalf("concurrent: peak in-flight %d, want %d", peak.Load(), n)
	}
	if out.Spread > 20*time.Millisecond {
		t.Fatalf("concurrent spread too large: %s", out.Spread)
	}
	for _, r := range out.Results {
		if !r.OK {
			t.Fatalf("request failed: %s", r.Reason)
		}
	}

	peak.Store(0)
	Fire(context.Background(), prep(), c.Send, true)
	if peak.Load() != 1 {
		t.Fatalf("sequential: peak in-flight %d, want 1", peak.Load())
	}
}
