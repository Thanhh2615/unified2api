package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChatGPTProxyFailClosedAndPoolMarkers(t *testing.T) {
	var directHits atomic.Int32
	directTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer directTarget.Close()

	cfg := DefaultPersistedConfig()
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// 1. HTTPClient MUST fail closed on invalid proxy URLs and never dial directTarget.
	for _, badURL := range []string{"http://bad%zz", "http://", "ftp://127.0.0.1:21"} {
		resp, err := rt.proxy.HTTPClient(badURL).Get(directTarget.URL)
		if resp != nil {
			resp.Body.Close()
		}
		if err == nil {
			t.Fatalf("HTTPClient(%q) unexpectedly succeeded against direct target", badURL)
		}
	}
	if got := directHits.Load(); got != 0 {
		t.Fatalf("direct target received %d request(s), want 0", got)
	}

	// 2. NormalizeProxyURL and TLSClient MUST strip pool+ / #pool markers and normalize socks://.
	if got := NormalizeProxyURL("pool+socks5://u:p@127.0.0.1:1080#pool"); got != "socks5h://u:p@127.0.0.1:1080" {
		t.Fatalf("NormalizeProxyURL(pool+socks5#pool) = %q, want socks5h://u:p@127.0.0.1:1080", got)
	}
	if _, err := rt.proxy.TLSClient("pool+http://u:p@127.0.0.1:8080#pool"); err != nil {
		t.Fatalf("TLSClient rejected pool+http proxy URL: %v", err)
	}

	// 3. PATCH /accounts/{id} MUST reject invalid proxy URLs without mutating stored proxy.
	acct := Account{AccessToken: makeTestJWT("cgproxy@example.com", "plus", "u1", "acc-cg-1", time.Now().Add(24*time.Hour).Unix()), Proxy: "http://valid:pass@127.0.0.1:8080"}
	_ = ApplyTokenClaims(&acct)
	saved, _, err := rt.Repo().UpsertAccount(context.Background(), acct)
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}
	admin := rt.AdminHandler(AdminCallbacks{})
	patchRec := httptest.NewRecorder()
	admin.ServeHTTP(patchRec, httptest.NewRequest(http.MethodPatch, "/accounts/"+saved.ID, strings.NewReader(`{"proxy":"http://bad%zz"}`)))
	if patchRec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH invalid proxy status = %d, want 400: %s", patchRec.Code, patchRec.Body.String())
	}
	after, err := rt.Repo().GetAccount(context.Background(), saved.ID)
	if err != nil || after.Proxy != "http://valid:pass@127.0.0.1:8080" {
		t.Fatalf("invalid PATCH mutated account proxy: %+v err=%v", after, err)
	}

	// 4. Proxy CONNECT 502 via HTTPClient and TestProxy returns clean error without hitting upstream.
	var proxyHits atomic.Int32
	proxy502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy502.Close()

	client502 := rt.proxy.HTTPClient(proxy502.URL)
	if resp, err := client502.Get("https://127.0.0.1:1/oauth/token"); err == nil {
		resp.Body.Close()
		t.Fatal("expected HTTPClient through CONNECT-502 proxy to fail")
	} else if !strings.Contains(err.Error(), "Bad Gateway") {
		t.Fatalf("unexpected CONNECT-502 HTTPClient error: %v", err)
	}
	if proxyHits.Load() == 0 {
		t.Fatal("expected HTTPClient to send CONNECT to proxy502")
	}
}
