package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func TestSendWebToolUpgradeRequiredLogsAndSkipsFailover(t *testing.T) {
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"error":{"code":"upgrade_required","message":"Please upgrade CLI","minVersion":"1.97.0"}}`))
	}))
	defer upstream.Close()

	var logs []string
	pool := NewAccountPool([]AccountConfig{
		{Name: "a1", APIKey: "wt-key-1", Enabled: boolPtr(true)},
		{Name: "a2", APIKey: "wt-key-2", Enabled: boolPtr(true)},
	})
	client := NewCCClientWithPool(pool, upstream.URL)
	client.Logf = func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}

	_, err := client.sendWebTool(context.Background(), "/v1/web-search", []byte(`{"query":"go"}`), AccountScope{})
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) {
		t.Fatalf("err = %v, want *upstreamAPIError", err)
	}
	if upErr.Code != "upgrade_required" || upErr.MinVersion != "1.97.0" {
		t.Fatalf("upErr = %+v, want upgrade_required / 1.97.0", upErr)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.Load())
	}
	for _, k := range []string{"wt-key-1", "wt-key-2"} {
		acct := pool.Get(accountID(k))
		if acct.Errors.Load() != 0 || acct.View().LastError != "" {
			t.Fatalf("account %s recorded unexpected failure: errors=%d view=%+v", acct.NameValue(), acct.Errors.Load(), acct.View())
		}
	}
	foundWarn := false
	for _, line := range logs {
		if strings.Contains(line, "[CmdCode] [WARN]") && strings.Contains(line, "1.97.0") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected [CmdCode] [WARN] log on webtool 426, got logs=%v", logs)
	}
}
