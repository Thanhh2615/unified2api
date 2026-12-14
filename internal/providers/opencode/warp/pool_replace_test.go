package warp

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestPoolReplaceDoesNotRestoreRateLimitedOrBlockedExit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{name: "http_429", status: http.StatusTooManyRequests},
		{name: "http_403", status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var calls atomic.Int32
			p, err := newPool(ctx, nil, 1, func(context.Context) (*exit, error) {
				if calls.Add(1) == 1 {
					return &exit{
						id:     "exit-1",
						egress: netip.MustParseAddr("2001:db8::1"),
						stack:  StackIPv6,
					}, nil
				}
				return nil, errors.New("replacement registration failed")
			})
			if err != nil {
				t.Fatalf("newPool: %v", err)
			}
			defer p.Close()

			lease, err := p.Acquire(ctx)
			if err != nil {
				t.Fatalf("Acquire: %v", err)
			}
			firstExit := lease.exit
			egressKey := lease.EgressKey()
			p.ReportWithRetryAfter(lease, tc.status, nil, 45*time.Minute)
			lease.Release()

			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				firstExit.mu.Lock()
				retired := firstExit.retired
				firstExit.mu.Unlock()
				if retired && calls.Load() >= 2 {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}

			p.mu.Lock()
			activeCount := len(p.active)
			_, stillCooling := p.cooling[egressKey]
			p.mu.Unlock()

			if activeCount != 0 {
				t.Fatalf("active exits = %d, want 0 (must not restore %d exit)", activeCount, tc.status)
			}
			if !stillCooling {
				t.Fatalf("expected egress %q to remain in cooling map after failed replacement", egressKey)
			}
		})
	}
}
