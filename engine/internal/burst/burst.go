// Package burst releases N prepared requests at the same instant (barrier) or one after another (the oracle).
package burst

import (
	"context"
	"sync"
	"time"

	"invarik/engine/internal/driver"
)

// Sender sends one prepared request.
type Sender func(ctx context.Context, p *driver.Prepared) driver.Result

// Outcome is the result of one burst.
type Outcome struct {
	Results []driver.Result
	Offsets []time.Duration // send time of each request relative to the earliest one
	Spread  time.Duration   // latest send - earliest send (0 for sequential)
}

// Fire sends reqs concurrently (all goroutines parked on a barrier, then released together) or sequentially
// (each request waits for the previous response).
func Fire(ctx context.Context, reqs []*driver.Prepared, send Sender, sequential bool) Outcome {
	n := len(reqs)
	out := Outcome{Results: make([]driver.Result, n), Offsets: make([]time.Duration, n)}
	if n == 0 {
		return out
	}
	if sequential {
		for i, p := range reqs {
			out.Results[i] = send(ctx, p)
		}
		t0 := out.Results[0].Start
		for i := range reqs {
			out.Offsets[i] = out.Results[i].Start.Sub(t0)
		}
		return out
	}
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(n)
	done.Add(n)
	for i, p := range reqs {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			out.Results[i] = send(ctx, p)
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()

	lo, hi := out.Results[0].Start, out.Results[0].Start
	for _, r := range out.Results {
		if r.Start.Before(lo) {
			lo = r.Start
		}
		if r.Start.After(hi) {
			hi = r.Start
		}
	}
	for i, r := range out.Results {
		out.Offsets[i] = r.Start.Sub(lo)
	}
	out.Spread = hi.Sub(lo)
	return out
}
