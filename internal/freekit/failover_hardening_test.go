package freekit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/hub"
)

type commentErrorStream struct {
	step atomic.Int32
}

func (s *commentErrorStream) Next() (StreamDelta, error) {
	if s.step.Add(1) == 1 {
		return StreamDelta{Error: &SanitizedError{StatusCode: http.StatusTooManyRequests, Class: ErrClassRateLimited, Message: "pre-content rate limit"}}, nil
	}
	return StreamDelta{}, io.EOF
}

func (s *commentErrorStream) Close() error { return nil }

func TestFreeKitHardeningRollbackDeadlineCloudflareAndPreStreamError(t *testing.T) {
	// 1) AcquireSlotWithRollback(false) rolls back RPM count.
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Keys:       []KeyConfig{{ID: "k1", APIKey: "sk-1"}},
		DefaultRPM: 1,
	})
	rel, ok := pool.AcquireSlotWithRollback("k1", "m1")
	if !ok {
		t.Fatal("expected first slot acquire")
	}
	rel(false)
	rel2, ok2 := pool.AcquireSlotWithRollback("k1", "m1")
	if !ok2 {
		t.Fatal("expected rolled-back slot to remain immediately acquirable within RPM=1")
	}
	rel2(true)

	// 2) Cloudflare 4006 JSON body infers HTTP 429.
	if got := inferErrorStatusFromBody([]byte(`{"errors":[{"code":4006,"message":"neuron allocation exceeded"}]}`), nil); got != http.StatusTooManyRequests {
		t.Fatalf("expected Cloudflare 4006 -> 429, got %d", got)
	}

	// 3) DeadlineExceeded breaks immediately without penalizing key.
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	exec := &stubExecutor{}
	rt, _, _ := newTestRuntime(t, spec, []byte(`{"keys":[{"id":"kd","name":"kd","api_key":"sk-d"}]}`), exec)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, _, _, _, err := rt.DoWithFailover(ctx, "m1", "", hub.ProviderKeyScope{}, false, "openai_chat", func(_ context.Context, _ *http.Client, _ string, _ KeyConfig) (*UsageInfo, error) {
		t.Fatal("should not invoke fn on already expired deadline")
		return nil, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if snaps := rt.pool.KeySnapshots(); len(snaps) != 1 || snaps[0].Status != "ok" {
		t.Fatalf("expected DeadlineExceeded not to penalize key, got %+v", snaps)
	}

	// 4) Pre-stream error before content does not commit HTTP 200 and fails over cleanly.
	var calls atomic.Int32
	exec2 := &stubExecutor{
		sendFn: func(_ context.Context, _ *http.Client, _ string, _ KeyConfig, _ *ChatRequest) (*SendResult, error) {
			if calls.Add(1) == 1 {
				return &SendResult{StatusCode: http.StatusOK, Stream: &commentErrorStream{}}, nil
			}
			return &SendResult{StatusCode: http.StatusOK, Stream: newSliceStream([]StreamDelta{{Content: "recovered"}, {FinishReason: "stop"}})}, nil
		},
	}
	rt2, _, _ := newTestRuntime(t, spec, []byte(`{"keys":[{"id":"k1","name":"k1","api_key":"sk-1"},{"id":"k2","name":"k2","api_key":"sk-2"}]}`), exec2)
	rt2.catalog.MergeUpstream([]ModelEntry{{ID: "m-stream", ProviderID: ProviderNvidiaNIM, Free: true}}, time.Now())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m-stream","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	rt2.GatewayHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "recovered") || calls.Load() != 2 {
		t.Fatalf("expected stream failover recovery (calls=2), got status=%d calls=%d body=%s", rec.Code, calls.Load(), rec.Body.String())
	}
}
