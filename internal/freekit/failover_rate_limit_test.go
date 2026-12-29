package freekit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"unified2api/internal/hub"
)

func TestDoWithFailoverDoesNotAbortOnCumWaitAndReturnsMinRetryAfter(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	raw := json.RawMessage(`{
		"strategy": "fill_first",
		"keys": [
			{"id": "k1", "name": "Key 1", "api_key": "nvapi-key-one-111111"},
			{"id": "k2", "name": "Key 2", "api_key": "nvapi-key-two-222222"},
			{"id": "k3", "name": "Key 3", "api_key": "nvapi-key-three-333"}
		]
	}`)
	rt, _, _ := newTestRuntime(t, spec, raw, &stubExecutor{})
	_ = rt.sharedHub.UpdateResilience(ResilienceConfig{
		BaseCooldownSec:      15,
		MaxBackoffSteps:      4,
		RetryAfterMaxSec:     300,
		AuthFailureThreshold: 2,
		CBFailureThreshold:   5,
		CBResetSec:           60,
		RecoveryProbeSec:     60,
	})

	// Part 1: k1 and k2 each report Retry-After: 240s (sum=480s > 300s) without sleeping;
	// failover MUST still reach healthy k3.
	hops, keyName, _, _, err := rt.DoWithFailover(
		context.Background(),
		"meta/llama-3.3-70b-instruct",
		"",
		hub.ProviderKeyScope{},
		false,
		"openai_chat",
		func(_ context.Context, _ *http.Client, _ string, key KeyConfig) (*UsageInfo, error) {
			if key.ID == "k1" || key.ID == "k2" {
				ce := ClassifiedError{
					Class:       ErrClassRateLimited,
					StatusCode:  http.StatusTooManyRequests,
					Retryable:   true,
					PenalizeKey: true,
					ModelScoped: true,
					RetryAfter:  240 * time.Second,
					Message:     "rate limited",
				}
				return nil, &UpstreamCallError{
					Classified: ce,
					Sanitized: &SanitizedError{
						StatusCode: http.StatusTooManyRequests,
						Class:      ErrClassRateLimited,
						Code:       "rate_limit_exceeded",
						Message:    "rate limited",
						RetryAfter: 240 * time.Second,
					},
				}
			}
			return &UsageInfo{}, nil
		},
	)
	if err != nil {
		t.Fatalf("expected failover to succeed on k3 despite large RetryAfter sum, got err=%v", err)
	}
	if hops != 3 || keyName != "Key 3" {
		t.Fatalf("expected 3 hops ending at Key 3, got hops=%d key=%q", hops, keyName)
	}

	// Part 2: all 3 keys fail with Retry-After 3600s, 12s, 45s -> client Retry-After MUST be MIN (12s), NOT MAX (3600s).
	rt.pool.ClearCooldown("", "")
	waits := map[string]time.Duration{
		"k1": 3600 * time.Second,
		"k2": 12 * time.Second,
		"k3": 45 * time.Second,
	}
	_, _, _, retryAfter, err := rt.DoWithFailover(
		context.Background(),
		"meta/llama-3.3-70b-instruct",
		"",
		hub.ProviderKeyScope{},
		false,
		"openai_chat",
		func(_ context.Context, _ *http.Client, _ string, key KeyConfig) (*UsageInfo, error) {
			w := waits[key.ID]
			ce := ClassifiedError{
				Class:       ErrClassRateLimited,
				StatusCode:  http.StatusTooManyRequests,
				Retryable:   true,
				PenalizeKey: true,
				ModelScoped: true,
				RetryAfter:  w,
				Message:     "rate limited",
			}
			return nil, &UpstreamCallError{
				Classified: ce,
				Sanitized: &SanitizedError{
					StatusCode: http.StatusTooManyRequests,
					Class:      ErrClassRateLimited,
					Code:       "rate_limit_exceeded",
					Message:    "rate limited",
					RetryAfter: w,
				},
			}
		},
	)
	if err == nil {
		t.Fatal("expected error when all 3 keys are rate limited")
	}
	if retryAfter <= 11*time.Second || retryAfter > 12*time.Second {
		t.Fatalf("retryAfter = %v, want MIN positive ~12s (11s < d <= 12s)", retryAfter)
	}

	// Verify HTTP handler also writes MIN Retry-After (12s), not last key's 45s.
	rt.pool.ClearCooldown("", "")
	exec := &stubExecutor{
		sendFn: func(_ context.Context, _ *http.Client, _ string, key KeyConfig, _ *ChatRequest) (*SendResult, error) {
			w := waits[key.ID]
			ce := ClassifiedError{
				Class:       ErrClassRateLimited,
				StatusCode:  http.StatusTooManyRequests,
				Retryable:   true,
				PenalizeKey: true,
				ModelScoped: true,
				RetryAfter:  w,
				Message:     "rate limited",
			}
			return nil, &UpstreamCallError{
				Classified: ce,
				Sanitized: &SanitizedError{
					StatusCode: http.StatusTooManyRequests,
					Class:      ErrClassRateLimited,
					Code:       "rate_limit_exceeded",
					Message:    "rate limited",
					RetryAfter: w,
				},
			}
		},
	}
	rt2, _, _ := newTestRuntime(t, spec, raw, exec)
	rt2.catalog.MergeUpstream([]ModelEntry{{ID: "meta/llama-3.3-70b-instruct", ProviderID: ProviderNvidiaNIM, Free: true}}, time.Now())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"meta/llama-3.3-70b-instruct","messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	rt2.GatewayHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("gateway status = %d, want 429", rec.Code)
	}
	if got := strings.TrimSpace(rec.Header().Get("Retry-After")); got != "12" {
		t.Fatalf("gateway Retry-After header = %q, want %q", got, "12")
	}
}

func TestSendOpenAIChatRespectsContextRetryAfterCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
	}))
	defer srv.Close()

	ctx := withRetryAfterMaxCap(context.Background(), 42*time.Second)
	_, err := SendOpenAIChat(ctx, srv.Client(), srv.URL, nil, []byte(`{}`), ProviderNvidiaNIM, "meta/llama-3.3-70b-instruct", false, nil)
	if err == nil {
		t.Fatal("expected 429 error")
	}
	ce, _ := unwrapUpstreamError(err, nil)
	if ce.RetryAfter != 42*time.Second {
		t.Fatalf("SendOpenAIChat RetryAfter = %v, want 42s cap from context", ce.RetryAfter)
	}
}

func TestWriteTaskCallErrorUsesMinPositiveRetryAfter(t *testing.T) {
	spec, _ := DefaultSpec(ProviderCloudflare)
	rt, _, _ := newTestRuntime(t, spec, json.RawMessage(`{}`), &stubExecutor{})

	rec1 := httptest.NewRecorder()
	rt.writeTaskCallError(rec1, &SanitizedError{
		StatusCode: http.StatusTooManyRequests,
		Class:      ErrClassRateLimited,
		Code:       "rate_limit_exceeded",
		Message:    "rate limited",
		RetryAfter: 300 * time.Second,
	}, 12*time.Second)
	if got := strings.TrimSpace(rec1.Header().Get("Retry-After")); got != "12" {
		t.Fatalf("writeTaskCallError(SanitizedError) Retry-After = %q, want %q", got, "12")
	}

	rec2 := httptest.NewRecorder()
	rt.writeTaskCallError(rec2, &UpstreamCallError{
		Sanitized: &SanitizedError{
			StatusCode: http.StatusTooManyRequests,
			Class:      ErrClassRateLimited,
			Code:       "rate_limit_exceeded",
			Message:    "rate limited",
			RetryAfter: 300 * time.Second,
		},
	}, 12*time.Second)
	if got := strings.TrimSpace(rec2.Header().Get("Retry-After")); got != "12" {
		t.Fatalf("writeTaskCallError(UpstreamCallError) Retry-After = %q, want %q", got, "12")
	}
}
