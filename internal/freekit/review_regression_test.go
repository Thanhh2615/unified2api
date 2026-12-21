package freekit

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestInBandStreamErrorKeepsRoutingDisposition(t *testing.T) {
	body := io.NopCloser(strings.NewReader(`data: {"error":{"code":429,"message":"free-models-per-day limit reached"}}` + "\n\n"))
	stream := NewOpenAISSEStream(body, ProviderOpenRouter, nil)
	delta, err := stream.Next()
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	se := delta.Error
	if se == nil {
		t.Fatal("delta.Error is nil, want sanitized error")
	}
	if se.Classification == nil {
		t.Fatal("SanitizedError lost classification disposition")
	}
	if !se.Classification.Retryable || !se.Classification.DailyQuota {
		t.Fatalf("disposition = %+v, want retryable daily quota", *se.Classification)
	}
	ce, _ := unwrapUpstreamError(se, nil)
	if !ce.Retryable || !ce.DailyQuota {
		t.Fatalf("unwrapped ClassifiedError = %+v, want retryable daily quota", ce)
	}
	if ce.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("unwrapped status = %d, want 429", ce.StatusCode)
	}
}

func TestAcquireNextAdvancesRoutingStateOncePerRequest(t *testing.T) {
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Strategy:   StrategyRoundRobin,
		Keys: []KeyConfig{
			{ID: "k1", APIKey: "sk-1"},
			{ID: "k2", APIKey: "sk-2"},
			{ID: "k3", APIKey: "sk-3"},
		},
		DefaultRPM: 10,
	})

	first, ok, _ := pool.AcquireNext(AcquireOptions{}, map[string]bool{})
	if !ok {
		t.Fatal("expected first key")
	}
	second, ok, _ := pool.AcquireNext(AcquireOptions{}, map[string]bool{first.ID: true})
	if !ok {
		t.Fatal("expected failover key")
	}
	if first.ID == second.ID {
		t.Fatalf("failover returned excluded key %q", first.ID)
	}
	if pool.rrCursor != 1 {
		t.Fatalf("rrCursor = %d, want 1 (one advance per request)", pool.rrCursor)
	}
}
