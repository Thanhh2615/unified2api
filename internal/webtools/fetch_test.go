package webtools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// TestFetcherTransportIgnoresProxyEnvironment pins H6/A-1: the SSRF-guarded
// fetcher must dial directly, because an HTTP proxy resolves the host itself
// and would bypass the DialContext public-address guard.
func TestFetcherTransportIgnoresProxyEnvironment(t *testing.T) {
	var proxyHits atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		_, _ = w.Write([]byte("<html><body>proxied</body></html>"))
	}))
	defer proxy.Close()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}

	fetcher := &Fetcher{}
	if transport := fetcher.transport(); transport.Proxy != nil {
		t.Fatal("Fetcher.transport must not honour HTTP_PROXY: a proxy would bypass the DialContext SSRF guard")
	}
	if _, err := fetcher.Fetch(context.Background(), "http://127.0.0.1:9/"); err == nil {
		t.Fatal("expected the private-target guard to refuse the fetch")
	}
	if hits := proxyHits.Load(); hits != 0 {
		t.Fatalf("proxy received %d request(s), want 0: the guarded fetcher must never route through a proxy", hits)
	}
}

func TestFetchRejectsNonHTTPSchemes(t *testing.T) {
	fetcher := &Fetcher{}
	for _, target := range []string{"file:///etc/passwd", "ftp://example.com/x", "gopher://example.com/x", ""} {
		if _, err := fetcher.Fetch(context.Background(), target); err == nil {
			t.Fatalf("Fetch(%q) succeeded, want rejection", target)
		}
	}
}

func TestFetchRejectsPrivateTargetsBeforeDial(t *testing.T) {
	fetcher := &Fetcher{}
	for _, target := range []string{
		"http://127.0.0.1:1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/",
		"http://10.0.0.5/",
		"http://192.168.1.1/",
		"http://100.64.0.1/",
		"http://0.0.0.0/",
		"http://240.0.0.1/",
		"http://255.255.255.255/",
		"http://[64:ff9b::169.254.169.254]/",
		"http://[64:ff9b:1::127.0.0.1]/",
		"http://[::ffff:0:127.0.0.1]/",
		"http://[2001:db8::1]/",
		"http://192.0.2.1/",
	} {
		_, err := fetcher.Fetch(context.Background(), target)
		if err == nil {
			t.Fatalf("Fetch(%q) succeeded, want SSRF rejection", target)
		}
		if !strings.Contains(err.Error(), "private") && !strings.Contains(err.Error(), "reserved") {
			t.Fatalf("Fetch(%q) error = %v, want a private/reserved rejection", target, err)
		}
	}
}

func TestIsBlockedIPRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.0.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "192.0.0.1", "192.0.2.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "240.0.0.1", "254.1.2.3", "255.255.255.255",
		"::1", "::ffff:0:127.0.0.1", "64:ff9b::169.254.169.254", "64:ff9b:1::127.0.0.1",
		"100::1", "2001::1", "2001:2::1", "2001:10::1", "2001:20::1", "2001:db8::1", "2002:7f00:1::", "fc00::1", "fe80::1",
	}
	for _, raw := range blocked {
		if !isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("isBlockedIP(%q) = false, want true", raw)
		}
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "2001:4860:4860::8888", "2606:4700:4700::1111", "93.184.216.34"}
	for _, raw := range allowed {
		if isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("isBlockedIP(%q) = true, want false", raw)
		}
	}
}

func TestFetchBlocksRedirectToPrivateAddress(t *testing.T) {
	var target string
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}))
	defer redirector.Close()

	// Only the redirector itself is allowlisted; the redirect target is not.
	allowedHost := strings.TrimPrefix(redirector.URL, "http://")
	fetcher := &Fetcher{allowHost: func(hostPort string) bool { return hostPort == allowedHost }}

	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><body>secret</body></html>"))
	}))
	defer private.Close()
	target = private.URL

	_, err := fetcher.Fetch(context.Background(), redirector.URL)
	if err == nil {
		t.Fatal("redirect to a private address was followed")
	}
}

func TestFetchExtractsHTMLText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Example &amp; Co</title>
			<style>.x{color:red}</style><script>var secret = 1;</script></head>
			<body><h1>Heading</h1><p>First   paragraph.</p><p>Second<br>line</p></body></html>`))
	}))
	defer srv.Close()

	fetcher := &Fetcher{AllowPrivate: true}
	page, err := fetcher.Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if page.Title != "Example & Co" {
		t.Fatalf("title = %q", page.Title)
	}
	for _, want := range []string{"Heading", "First paragraph.", "Second", "line"} {
		if !strings.Contains(page.Text, want) {
			t.Fatalf("text %q missing %q", page.Text, want)
		}
	}
	for _, banned := range []string{"<p>", "color:red", "var secret", "<h1>"} {
		if strings.Contains(page.Text, banned) {
			t.Fatalf("text still contains %q: %q", banned, page.Text)
		}
	}
	if page.Bytes == 0 {
		t.Fatal("Bytes = 0, want the original size")
	}
}

func TestFetchCapsBodyBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("a", 4096)))
	}))
	defer srv.Close()

	fetcher := &Fetcher{AllowPrivate: true, MaxBytes: 512}
	page, err := fetcher.Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if page.Bytes != 512 || len(page.Text) != 512 {
		t.Fatalf("bytes/text = %d/%d, want 512/512", page.Bytes, len(page.Text))
	}
}

func TestFetchSurfacesUpstreamStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()

	fetcher := &Fetcher{AllowPrivate: true}
	_, err := fetcher.Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("error = %v, want a 404 status", err)
	}
}

func TestFetchCheckURLRunsOnInitialAndRedirect(t *testing.T) {
	var blockedHits atomic.Int32
	blockedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blockedHits.Add(1)
		_, _ = w.Write([]byte("blocked secret"))
	}))
	defer blockedSrv.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, blockedSrv.URL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()

	fetcher := &Fetcher{
		AllowPrivate: true,
		CheckURL: func(u *url.URL) error {
			if u.Host == strings.TrimPrefix(blockedSrv.URL, "http://") {
				return fmt.Errorf("policy denied %s", u.Host)
			}
			return nil
		},
	}
	if _, err := fetcher.Fetch(context.Background(), blockedSrv.URL); err == nil || !strings.Contains(err.Error(), "policy denied") {
		t.Fatalf("initial CheckURL err = %v, want policy denied", err)
	}
	if _, err := fetcher.Fetch(context.Background(), redirector.URL); err == nil || !strings.Contains(err.Error(), "policy denied") {
		t.Fatalf("redirect CheckURL err = %v, want policy denied", err)
	}
	if got := blockedHits.Load(); got != 0 {
		t.Fatalf("blocked target received %d hits, want 0", got)
	}

	// Per-call FetchWithCheck must also reject redirects without mutating Fetcher.CheckURL.
	sharedFetcher := &Fetcher{AllowPrivate: true}
	_, err := sharedFetcher.FetchWithCheck(context.Background(), redirector.URL, func(u *url.URL) error {
		if u.Host == strings.TrimPrefix(blockedSrv.URL, "http://") {
			return fmt.Errorf("per-call denied %s", u.Host)
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "per-call denied") {
		t.Fatalf("FetchWithCheck redirect err = %v, want per-call denied", err)
	}
	if got := blockedHits.Load(); got != 0 {
		t.Fatalf("blocked target received %d hits after FetchWithCheck, want 0", got)
	}
}
