package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCodeBuddyAccountProbeLocalProxyBadGateway(t *testing.T) {
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("proxy received %s, want CONNECT", r.Method)
		}
		if r.Host != "www.codebuddy.ai:443" {
			t.Errorf("CONNECT target = %q, want CodeBuddy", r.Host)
		}
		connects.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "fixture", Enabled: true, Region: RegionIntl, Domain: "www.codebuddy.ai", AuthKind: AuthKindOAuth, AccessToken: "fixture-token", Proxy: proxy.URL}}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, IsEnabled: func() bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	result, err := rt.TestAccount(context.Background(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	message, _ := result["error"].(string)
	if result["ok"] != false || !strings.Contains(message, "Bad Gateway") || !strings.Contains(message, "/console/enterprises/personal/models") || connects.Load() != 2 {
		t.Fatalf("expected the screenshot symptom from two rejected CONNECT requests: result=%v CONNECTs=%d", result, connects.Load())
	}
}

func TestCodeBuddyProxyMatrix_DirectHostValidationAndErrorDistinction(t *testing.T) {
	cfg := DefaultPersistedConfig()
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, IsEnabled: func() bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())

	// 1. Hostless/invalid proxy URLs fail closed in both TestProxyConnection and httpClientForProxy.
	for _, bad := range []string{"http://:8080", "http://bad%zz", "ftp://127.0.0.1:21"} {
		res := rt.TestProxyConnection(context.Background(), bad)
		if res["ok"] != false || res["status"] != 0 {
			t.Fatalf("TestProxyConnection(%q) = %+v, want fail-closed error", bad, res)
		}
		cl := rt.httpClientForProxy(bad, 0)
		resp, reqErr := cl.Get("http://127.0.0.1:1/test")
		if resp != nil {
			resp.Body.Close()
		}
		if reqErr == nil {
			t.Fatalf("httpClientForProxy(%q) unexpectedly succeeded", bad)
		}
	}

	// 2. TestProxyConnection via CONNECT 502 proxy preserves "Bad Gateway" diagnostic rather than "<invalid>"
	// while httpClientForProxy disables ForceAttemptHTTP2 for proxied connections.
	var proxyHits atomic.Int32
	proxy502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy502.Close()

	testRes := rt.TestProxyConnection(context.Background(), "pool+http://u:secretpass@"+strings.TrimPrefix(proxy502.URL, "http://")+"#pool")
	errMsg, _ := testRes["error"].(string)
	if testRes["ok"] != false || !strings.Contains(errMsg, "Bad Gateway") || strings.Contains(errMsg, "<invalid>") || strings.Contains(errMsg, "secretpass") {
		t.Fatalf("TestProxyConnection via CONNECT-502 proxy = %+v, want sanitized Bad Gateway diagnostic", testRes)
	}

	clientThroughProxy := rt.httpClientForProxy(proxy502.URL, 0)
	if tr, ok := clientThroughProxy.Transport.(*http.Transport); !ok || tr.ForceAttemptHTTP2 {
		t.Fatalf("expected proxied CodeBuddy transport to disable ForceAttemptHTTP2, got %T", clientThroughProxy.Transport)
	}

	// 3. When a working tunnel receives HTTP 502 from upstream itself, TestAccount reports "model discovery returned HTTP 502".
	cfg2 := DefaultPersistedConfig()
	cfg2.Accounts = []Account{{ID: "upstream-502", Enabled: true, Region: RegionIntl, Domain: "www.codebuddy.ai", AuthKind: AuthKindAPIKey, APIKey: "ck_test_1", Proxy: proxy502.URL}}
	rt2, err := NewRuntime(RuntimeOptions{
		InitialConfig: cfg2,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusBadGateway, map[string]any{"error": "upstream bad gateway"}), nil
		})},
		IsEnabled: func() bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt2.Shutdown(context.Background())

	upstreamRes, err := rt2.TestAccount(context.Background(), "upstream-502")
	if err != nil {
		t.Fatal(err)
	}
	if upstreamRes["ok"] != false || upstreamRes["error"] != "model discovery returned HTTP 502" {
		t.Fatalf("expected upstream 502 status error string, got %+v", upstreamRes)
	}
}
