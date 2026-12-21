package freekit

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOpenAIChatStreamEmitsCachedTokens(t *testing.T) {
	stream := newSliceStream([]StreamDelta{
		{Role: "assistant", Content: "hi"},
		{
			FinishReason: "stop",
			Usage:        &UsageInfo{PromptTokens: 120, CompletionTokens: 7, TotalTokens: 127, CachedTokens: 42},
		},
	})
	rec := httptest.NewRecorder()
	if _, err := writeProtocolStream(rec, protocolOpenAIChat, stream, "test-model"); err != nil {
		t.Fatalf("writeProtocolStream: %v", err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"cached_tokens":42`) {
		t.Fatalf("cached_tokens missing from OpenAI SSE usage:\n%s", body)
	}
	if !strings.Contains(body, `"prompt_tokens":120`) {
		t.Fatalf("prompt_tokens missing from OpenAI SSE usage:\n%s", body)
	}
}

func TestOpenAIChatStreamOmitsCachedTokensWhenZero(t *testing.T) {
	stream := newSliceStream([]StreamDelta{{
		FinishReason: "stop",
		Usage:        &UsageInfo{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12},
	}})
	rec := httptest.NewRecorder()
	if _, err := writeProtocolStream(rec, protocolOpenAIChat, stream, "test-model"); err != nil {
		t.Fatalf("writeProtocolStream: %v", err)
	}
	if strings.Contains(rec.Body.String(), "cached_tokens") {
		t.Fatalf("cached_tokens should be omitted when zero:\n%s", rec.Body.String())
	}
}

func TestClassifyForbiddenIsEntitlementNotAuth(t *testing.T) {
	ce := ClassifyUpstreamError(ProviderNvidiaNIM, http.StatusForbidden, nil, []byte(`{"error":"model not allowed"}`), time.Now(), time.Minute)
	if ce.Class != ErrClassForbidden {
		t.Fatalf("class = %q, want %q", ce.Class, ErrClassForbidden)
	}
	if !ce.Retryable {
		t.Fatal("403 must stay retryable so another key is tried")
	}
	if !ce.PenalizeKey || ce.RetryAfter != 5*time.Minute {
		t.Fatalf("403 must cool down key for 5m without escalating auth strike: %+v", ce)
	}
}

func TestClassifyUnauthorizedStaysAuth(t *testing.T) {
	ce := ClassifyUpstreamError(ProviderNvidiaNIM, http.StatusUnauthorized, nil, []byte(`{"error":"bad key"}`), time.Now(), time.Minute)
	if ce.Class != ErrClassAuth {
		t.Fatalf("class = %q, want %q", ce.Class, ErrClassAuth)
	}
	if !ce.PenalizeKey {
		t.Fatal("401 must penalize the key")
	}
}

func TestClassifyCloudflareForbiddenDailyQuotaStillQuota(t *testing.T) {
	body := []byte(`{"errors":[{"code":4006,"message":"daily request limit exceeded"}]}`)
	ce := ClassifyUpstreamError(ProviderCloudflare, http.StatusForbidden, nil, body, time.Now(), time.Minute)
	if ce.Class != ErrClassQuotaExhausted {
		t.Fatalf("class = %q, want %q", ce.Class, ErrClassQuotaExhausted)
	}
	if !ce.DailyQuota {
		t.Fatal("cloudflare 403 daily quota must set DailyQuota")
	}
}
