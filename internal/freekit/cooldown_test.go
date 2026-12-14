package freekit

import (
	"net/http"
	"testing"
	"time"
)

// TestNvidiaDegradedOnlyAppliesToNvidia pins the dead provider guard: a 400
// body that mentions a degraded function must only become model_capacity for
// NVIDIA NIM. An OpenRouter/Cloudflare payload that merely contains those words
// must not mark the model unscoped-unavailable.
func TestNvidiaDegradedOnlyAppliesToNvidia(t *testing.T) {
	body := []byte(`{"error":{"message":"Function 'chat' is DEGRADED for this deployment"}}`)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	for _, providerID := range []string{ProviderOpenRouter, ProviderCloudflare, ProviderGemini} {
		classified := ClassifyUpstreamError(providerID, http.StatusBadRequest, nil, body, now, time.Hour)
		if classified.Class == ErrClassModelCapacity || classified.ModelScoped {
			t.Fatalf("provider %q classified as %+v, want a non-capacity 400", providerID, classified)
		}
	}

	nvidia := ClassifyUpstreamError(ProviderNvidiaNIM, http.StatusBadRequest, nil, body, now, time.Hour)
	if nvidia.Class != ErrClassModelCapacity || !nvidia.ModelScoped {
		t.Fatalf("nvidia classified as %+v, want model_capacity and model-scoped", nvidia)
	}
}

func TestParseRateLimitResetReturnsMaxAcrossHeaders(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	h := http.Header{}
	h.Set("x-ratelimit-reset-requests", "200ms")
	h.Set("x-ratelimit-reset-tokens", "45s")
	h.Set("ratelimit-reset", "10")

	d, ok := ParseRateLimitReset(h, now, 5*time.Minute)
	if !ok || d != 45*time.Second {
		t.Fatalf("ParseRateLimitReset = (%v, %v), want (45s, true)", d, ok)
	}

	h2 := http.Header{}
	h2.Set("x-ratelimit-reset-requests", "5s")
	h2.Set("ratelimit-reset", "90")
	d2, ok := ParseRateLimitReset(h2, now, 5*time.Minute)
	if !ok || d2 != 90*time.Second {
		t.Fatalf("ParseRateLimitReset ratelimit-reset = (%v, %v), want (90s, true)", d2, ok)
	}

	hOverflow := http.Header{}
	hOverflow.Set("x-ratelimit-reset", "99999999999999999999999")
	dOv, ok := ParseRateLimitReset(hOverflow, now, 5*time.Minute)
	if !ok || dOv != 5*time.Minute {
		t.Fatalf("ParseRateLimitReset overflow = (%v, %v), want (5m, true)", dOv, ok)
	}
}

func TestClassifyUpstreamErrorOpenRouterAndCloudflareScope(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

	orDaily := ClassifyUpstreamError(
		ProviderOpenRouter,
		http.StatusTooManyRequests,
		nil,
		[]byte(`{"error":{"message":"Rate limit exceeded: free-models-per-day"}}`),
		now,
		5*time.Minute,
	)
	if orDaily.Class != ErrClassQuotaExhausted || !orDaily.DailyQuota || orDaily.ModelScoped {
		t.Fatalf("openrouter daily = %+v, want quota_exhausted daily_quota=true model_scoped=false", orDaily)
	}
	wantMidnight := NextMidnightUTC(now)
	if !orDaily.ResetsAt.Equal(wantMidnight) {
		t.Fatalf("openrouter daily ResetsAt = %v, want %v", orDaily.ResetsAt, wantMidnight)
	}

	or429 := ClassifyUpstreamError(
		ProviderOpenRouter,
		http.StatusTooManyRequests,
		http.Header{"Retry-After": {"20"}},
		[]byte(`{"error":{"message":"Rate limit exceeded: free-models-per-min"}}`),
		now,
		5*time.Minute,
	)
	if or429.Class != ErrClassRateLimited || or429.DailyQuota || or429.ModelScoped {
		t.Fatalf("openrouter non-daily 429 = %+v, want account-scoped model_scoped=false", or429)
	}

	cf429 := ClassifyUpstreamError(
		ProviderCloudflare,
		http.StatusTooManyRequests,
		http.Header{"Retry-After": {"20"}},
		[]byte(`{"errors":[{"code":10000,"message":"Too many requests"}]}`),
		now,
		5*time.Minute,
	)
	if cf429.Class != ErrClassRateLimited || cf429.DailyQuota || cf429.ModelScoped {
		t.Fatalf("cloudflare non-daily 429 = %+v, want account-scoped model_scoped=false", cf429)
	}
}
