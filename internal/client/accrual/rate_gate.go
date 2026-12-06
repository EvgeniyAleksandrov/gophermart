package accrual

import (
	"context"
	"sync"
	"time"
)

type rateGate struct {
	mu    sync.Mutex
	until time.Time
}

func (g *rateGate) Wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		g.mu.Lock()
		until := g.until
		g.mu.Unlock()

		delay := time.Until(until)
		if delay <= 0 {
			return nil
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (g *rateGate) Pause(delay time.Duration) {
	until := time.Now().Add(delay)

	g.mu.Lock()
	defer g.mu.Unlock()
	if until.After(g.until) {
		g.until = until
	}
}
