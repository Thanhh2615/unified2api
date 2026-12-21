package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"unified2api/internal/providers/claude/repository"
)

func TestClaudeFallbackProxyNormalizesPoolMarkersAndConnect502FailsClosed(t *testing.T) {
	t.Cleanup(func() { SetAccountProxyResolver(nil) })

	// 1. Global fallback proxy with pool+ / #pool markers must normalize cleanly and construct TLSClient.
	resolved, err := ResolveAccountProxy(&repository.Account{Email: "global@example.com"}, "pool+http://alice:pw@127.0.0.1:8888#pool")
	if err != nil {
		t.Fatalf("ResolveAccountProxy returned unexpected error: %v", err)
	}
	if resolved != "http://alice:pw@127.0.0.1:8888" {
		t.Fatalf("ResolveAccountProxy = %q, want http://alice:pw@127.0.0.1:8888", resolved)
	}
	client := NewClaudeAI("sk-test", resolved, "global@example.com")
	if client.proxyErr != nil {
		t.Fatalf("NewClaudeAI rejected normalized fallback proxy %q: %v", resolved, client.proxyErr)
	}

	// 2. socks:// shorthand must normalize to socks5h:// for tls-client.
	socksResolved, err := ResolveAccountProxy(&repository.Account{Email: "socks@example.com"}, "socks://alice:pw@127.0.0.1:1080")
	if err != nil {
		t.Fatalf("ResolveAccountProxy(socks) error: %v", err)
	}
	if socksResolved != "socks5h://alice:pw@127.0.0.1:1080" {
		t.Fatalf("ResolveAccountProxy(socks) = %q, want socks5h://alice:pw@127.0.0.1:1080", socksResolved)
	}
	if c2 := NewClaudeAI("sk-test", socksResolved, "socks@example.com"); c2.proxyErr != nil {
		t.Fatalf("NewClaudeAI rejected normalized socks5h proxy: %v", c2.proxyErr)
	}

	// 3. CONNECT 502 via NewClaudeAI and ProxyRoundTripper fails closed without direct fallback.
	var proxyHits atomic.Int32
	proxy502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy502.Close()

	cl502 := NewClaudeAI("sk-test", proxy502.URL, "502@example.com")
	if cl502.proxyErr != nil {
		t.Fatalf("NewClaudeAI(proxy502) init error: %v", cl502.proxyErr)
	}
	if _, err := cl502.GetUserInfo(context.Background()); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("GetUserInfo via 502 CONNECT proxy = %v, want non-200 502 error", err)
	} else if classifyRefreshFailure(err) != refreshOutcomeTransient {
		t.Fatalf("classifyRefreshFailure(CONNECT 502) = %v, want refreshOutcomeTransient", classifyRefreshFailure(err))
	}

	SetAccountProxyResolver(func(proxyID string) (string, error) {
		if proxyID == "px-502" {
			return proxy502.URL, nil
		}
		return "", errors.New("not found")
	})
	rt := NewProxyRoundTripper()
	defer rt.Close()
	req := httptest.NewRequest(http.MethodGet, "https://127.0.0.1:1/api/account", nil)
	req = req.WithContext(WithAccountProxyID(req.Context(), "px-502"))
	if _, err := rt.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("ProxyRoundTripper via 502 CONNECT proxy = %v, want 502 proxy error", err)
	}
	if proxyHits.Load() < 2 {
		t.Fatalf("expected both NewClaudeAI and ProxyRoundTripper to attempt CONNECT on proxy502, hits=%d", proxyHits.Load())
	}
}
