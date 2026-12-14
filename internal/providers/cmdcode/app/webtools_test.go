package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWebToolsValidationForwardingAndFailover(t *testing.T) {
	var attempts atomic.Int32
	var gotHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.Header.Get("Authorization") == "Bearer key-1" {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down","code":"rate_limited"}}`))
			return
		}
		gotHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Go","url":"https://go.dev"}]}`))
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL: upstream.URL,
			ZDR:     ZDRPassthrough,
			Accounts: []AccountConfig{
				{Name: "a1", APIKey: "key-1", Enabled: boolPtr(true)},
				{Name: "a2", APIKey: "key-2", Enabled: boolPtr(true)},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Validation: bad numResults -> 400.
	rec := httptest.NewRecorder()
	rt.HandleWebSearch(rec, httptest.NewRequest(http.MethodPost, "/v1/web-search", strings.NewReader(`{"query":"go","numResults":11}`)), AccountScope{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad numResults status = %d, want 400", rec.Code)
	}

	// Validation: bad format -> 400.
	rec = httptest.NewRecorder()
	rt.HandleWebFetch(rec, httptest.NewRequest(http.MethodPost, "/v1/web-fetch", strings.NewReader(`{"url":"https://go.dev","format":"pdf"}`)), AccountScope{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad format status = %d, want 400", rec.Code)
	}

	// Failover from key-1 (429) to key-2 (200) with ZDR passthrough & X-Session-Id.
	req := httptest.NewRequest(http.MethodPost, "/v1/web-search", strings.NewReader(`{"query":"go","numResults":3}`))
	req.Header.Set("X-Cmd-Zdr", "1")
	req.Header.Set("X-Session-Id", "11111111-2222-3333-4444-555555555555")
	rec = httptest.NewRecorder()
	rt.HandleWebSearch(rec, req, AccountScope{})
	if rec.Code != http.StatusOK || attempts.Load() != 2 {
		t.Fatalf("failover search status=%d attempts=%d body=%s", rec.Code, attempts.Load(), rec.Body.String())
	}
	if gotHeaders.Get("X-Cmd-Zdr") != "1" || gotHeaders.Get("x-session-id") != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("unexpected forwarded headers: zdr=%q sid=%q", gotHeaders.Get("X-Cmd-Zdr"), gotHeaders.Get("x-session-id"))
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode web-search response: %v", err)
	}
}
