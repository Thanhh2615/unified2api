package engine

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGeminiStdlibClientFailsClosedAndProxyValidation(t *testing.T) {
	setupGeminiAssignTestDB(t)

	var directHits atomic.Int32
	directTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer directTarget.Close()

	// Invalid proxy URLs MUST fail closed instead of leaving Transport.Proxy nil and hitting directTarget.
	badProxyURLs := []string{
		"http://bad%zz",
		"http://",
		"http://user:p@ss@bad%zz",
		"http://[::1",
		"ftp://127.0.0.1:21",
	}
	for _, raw := range badProxyURLs {
		client := getStdlibClient(raw)
		resp, err := client.Get(directTarget.URL)
		if resp != nil {
			resp.Body.Close()
		}
		if err == nil {
			t.Fatalf("getStdlibClient(%q) unexpectedly succeeded against direct target", raw)
		}
		if strings.Contains(err.Error(), "p@ss") {
			t.Fatalf("getStdlibClient(%q) leaked proxy credential in error: %v", raw, err)
		}
	}
	if got := directHits.Load(); got != 0 {
		t.Fatalf("direct target received %d request(s) for invalid proxy URLs, want 0", got)
	}

	// validateProxyURL and proxyUpdate must reject hostless/malformed proxy URLs.
	for _, invalid := range []string{"http://", "http://bad%zz", "http://:8080", "ftp://127.0.0.1:21"} {
		if err := validateProxyURL(invalid); err == nil {
			t.Fatalf("validateProxyURL(%q) = nil, want validation error", invalid)
		}
	}

	id, err := proxyCreate("good", "http://alice:pw@127.0.0.1:8080", 1)
	if err != nil {
		t.Fatalf("proxyCreate valid failed: %v", err)
	}
	if err := proxyUpdate(id, "", "http://", nil, nil); err == nil {
		t.Fatal("proxyUpdate accepted invalid hostless URL http://, want error")
	}
	if err := proxyUpdate(id, "", "http://***@127.0.0.1:8080", nil, nil); err == nil {
		t.Fatal("proxyUpdate accepted masked credential placeholder, want error")
	}

	// CONNECT 502 from a local proxy must fail cleanly and NOT blame/disable the cookie account.
	proxy502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("expected CONNECT, got %s", r.Method)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy502.Close()

	accID, err := accountInsert("proxy-502-acc", "SID=s1; SAPISID=sap1; __Secure-1PSID=psid1", "")
	if err != nil {
		t.Fatalf("accountInsert failed: %v", err)
	}
	px502ID, err := proxyCreate("px-502", proxy502.URL, 1)
	if err != nil {
		t.Fatalf("proxyCreate 502 failed: %v", err)
	}
	bindAccountProxy(accID, px502ID)
	acct := accountByID(accID)
	if acct == nil {
		t.Fatal("accountByID returned nil")
	}
	chk := checkAccountCookie(*acct)
	if chk.OK || !strings.Contains(chk.Detail, "Bad Gateway") {
		t.Fatalf("checkAccountCookie through 502 proxy = %+v, want failure mentioning Bad Gateway", chk)
	}
	after := accountByID(accID)
	if after == nil || after.FailCount != 0 || after.Status != "enabled" {
		t.Fatalf("account must not be penalized for proxy 502: %+v", after)
	}
}
