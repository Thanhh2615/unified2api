package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCmdCodeHardeningUnion403StaleQuotaAndEarlySSEError(t *testing.T) {
	// 1) PoolUnionModels keeps Pro/Max models visible when at least one account allows them.
	minPro := "individual-pro"
	catalog := []ModelInfo{
		{ID: "go-model"},
		{ID: "pro-model", MinimumPlan: &minPro, MinimumPlanSet: true},
	}
	union := PoolUnionModels([]*QuotaSnapshot{snapWithPlan("individual-go"), snapWithPlan("individual-pro")}, catalog)
	if !union["go-model"] || !union["pro-model"] {
		t.Fatalf("expected PoolUnionModels to expose both models, got %+v", union)
	}

	// 2) HTTP 403 cools down account instead of incrementing permanent authFailures.
	acct := newAccount("a403", "key-403", true, 0)
	for i := 0; i < authErrorThreshold+2; i++ {
		acct.RecordFailure(&upstreamAPIError{Status: http.StatusForbidden, Message: "forbidden"})
	}
	if acct.authFailures.Load() != 0 {
		t.Fatalf("403 must not increment authFailures, got %d", acct.authFailures.Load())
	}
	if !acct.RateLimited(time.Now()) {
		t.Fatal("expected 403 to apply temporary cooldown")
	}

	// 3) Stale BlockedAt snapshot without ResetAt expires after 15m.
	oldCheck := time.Now().Add(-20 * time.Minute)
	stale := &QuotaSnapshot{Limited: true, LastChecked: &oldCheck}
	if blocked, _ := stale.BlockedAt(time.Now()); blocked {
		t.Fatal("expected stale snapshot without ResetAt to stop blocking after 15m")
	}

	// 4) Early SSE error event on HTTP 200 fails over with fresh ThreadID before RecordSuccess.
	var calls atomic.Int32
	var seenThreads [2]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idx := calls.Add(1) - 1
		if idx < 2 {
			seenThreads[idx] = r.Header.Get("x-session-id")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if idx == 0 {
			_, _ = w.Write([]byte("data: {\"type\":\"error\",\"message\":\"upstream boom\"}\n\n"))
			return
		}
		_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	pool := poolWithKeys("key-first", "key-second")
	client := NewCCClientWithPool(pool, srv.URL)
	ctx := withSessionID(context.Background(), "sess-abc")
	resp, okAcct, err := client.Send(ctx, chatRequestForTest(), AccountScope{})
	if err != nil {
		t.Fatalf("expected failover past early SSE error, got err=%v", err)
	}
	_ = resp.Body.Close()
	if calls.Load() != 2 {
		t.Fatalf("expected 2 calls, got %d", calls.Load())
	}
	if okAcct == nil || okAcct.KeyValue() == "key-first" {
		t.Fatalf("expected failover to second account, got %v", okAcct)
	}
	if seenThreads[0] != "" && seenThreads[1] != "" && seenThreads[0] == seenThreads[1] {
		t.Fatalf("expected fresh session/thread id on failover attempt, both were %q", seenThreads[0])
	}
	if strings.TrimSpace(okAcct.KeyValue()) == "" {
		t.Fatal("unexpected empty key")
	}
}

func TestCmdCodeModelNotInPlanIsNotReportedAsRateLimit(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"model_not_in_plan","message":"model is not in your plan"}}`))
	}))
	defer srv.Close()

	pool := poolWithKeys("key-1", "key-2")
	client := NewCCClientWithPool(pool, srv.URL)
	_, _, err := client.Send(context.Background(), chatRequestForTest(), AccountScope{})
	if err == nil {
		t.Fatal("expected model_not_in_plan error, got nil")
	}
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) {
		t.Fatalf("expected upstreamAPIError, got %T: %v", err, err)
	}
	if upErr.Status == http.StatusTooManyRequests {
		t.Fatalf("model_not_in_plan must not be collapsed into 429 rate_limit: %+v", upErr)
	}
	if upErr.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 model_not_in_plan passthrough, got status=%d code=%q message=%q", upErr.Status, upErr.Code, upErr.Message)
	}
	if !strings.Contains(strings.ToLower(upErr.Code+" "+upErr.Message), "model_not_in_plan") {
		t.Fatalf("expected model_not_in_plan error details, got code=%q message=%q", upErr.Code, upErr.Message)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected failover across both accounts, got %d calls", calls.Load())
	}
}
