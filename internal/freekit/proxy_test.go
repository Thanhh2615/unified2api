package freekit

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyManagerModesAndOverrides(t *testing.T) {
	// Start two local HTTP CONNECT/forward proxy servers that record requests.
	var p1Hits, p2Hits atomic.Int32
	proxy1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p1Hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy1.Close()

	proxy2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p2Hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy2.Close()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "p1", Name: "Proxy 1", URL: proxy1.URL, Enabled: true},
		{ID: "p2", Name: "Proxy 2", URL: proxy2.URL, Enabled: true},
		{ID: "p3-off", Name: "Disabled", URL: proxy2.URL, Enabled: false},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatalf("NewProxyManager failed: %v", err)
	}
	defer pm.Close()

	// 1. Direct mode bypasses proxies completely.
	directClient, directID, err := pm.ClientFor(ProxyModeDirect, "", "sess-1")
	if err != nil || directID != "" || directClient == nil {
		t.Fatalf("direct ClientFor = (%v, %q, %v)", directClient, directID, err)
	}
	resp, err := directClient.Get(target.URL)
	if err != nil {
		t.Fatalf("direct request failed: %v", err)
	}
	resp.Body.Close()
	if p1Hits.Load() != 0 || p2Hits.Load() != 0 {
		t.Fatalf("direct mode unexpectedly used proxy: p1=%d p2=%d", p1Hits.Load(), p2Hits.Load())
	}

	// 2. Sticky mode pins to one proxy until ReportFailure re-pins.
	_, id1, err := pm.ClientFor(ProxyModeSticky, "", "sess-sticky")
	if err != nil || id1 == "" {
		t.Fatalf("sticky ClientFor #1 failed: %q, %v", id1, err)
	}
	_, id2, err := pm.ClientFor(ProxyModeSticky, "", "sess-sticky")
	if err != nil || id2 != id1 {
		t.Fatalf("sticky ClientFor #2 = %q, want pinned %q", id2, id1)
	}
	pm.ReportFailure(id1, "sess-sticky", "dial reset")
	_, id3, err := pm.ClientFor(ProxyModeSticky, "", "sess-sticky")
	if err != nil || id3 == "" || id3 == id1 {
		t.Fatalf("sticky after ReportFailure = %q, want re-pinned away from %q (err=%v)", id3, id1, err)
	}

	// 3. Rotate mode alternates across healthy proxies.
	seenRotate := map[string]int{}
	for i := 0; i < 4; i++ {
		_, rid, err := pm.ClientFor(ProxyModeRotate, "", "")
		if err != nil {
			t.Fatalf("rotate ClientFor failed: %v", err)
		}
		seenRotate[rid]++
	}
	if seenRotate["p1"] == 0 || seenRotate["p2"] == 0 {
		t.Fatalf("rotate mode did not round-robin healthy proxies: %v", seenRotate)
	}

	// 4. Per-key proxy_id override is fail-closed.
	_, overrideID, err := pm.ClientFor(ProxyModeDirect, "p1", "")
	if err != nil || overrideID != "p1" {
		t.Fatalf("per-key override failed: %q, %v", overrideID, err)
	}
	if _, _, err := pm.ClientFor(ProxyModeDirect, "p3-off", ""); err == nil {
		t.Fatal("expected disabled per-key proxy_id override to fail closed")
	}
	if _, _, err := pm.ClientFor(ProxyModeDirect, "missing-proxy", ""); err == nil {
		t.Fatal("expected unknown per-key proxy_id override to fail closed")
	}
}

func TestProxyManagerTransportEvictionAndStaticVsRotating(t *testing.T) {
	var evicted atomic.Int32
	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "static-1", Name: "Static", URL: "http://127.0.0.1:8888", Enabled: true},
		{ID: "rot-1", Name: "Rotating", URL: "pool+http://user:pass@127.0.0.1:9999", Enabled: true},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatalf("NewProxyManager failed: %v", err)
	}
	pm.SetOnTransportEvict(func(string) {
		evicted.Add(1)
	})

	snaps := pm.Snapshots()
	if len(snaps) != 2 {
		t.Fatalf("Snapshots len = %d, want 2", len(snaps))
	}
	if snaps[0].Kind != ProxyKindStatic || snaps[1].Kind != ProxyKindRotating {
		t.Fatalf("kinds = (%q, %q), want (static, rotating)", snaps[0].Kind, snaps[1].Kind)
	}
	if snaps[1].URL == "pool+http://user:pass@127.0.0.1:9999" {
		t.Fatalf("snapshot URL was not masked: %q", snaps[1].URL)
	}

	// Verify static keeps keep-alives enabled, rotating disables keep-alives.
	cStatic, _, err := pm.ClientFor(ProxyModeDirect, "static-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := cStatic.Transport.(*http.Transport); !ok || tr.DisableKeepAlives {
		t.Fatalf("expected static transport keep-alive enabled")
	}
	cRot, _, err := pm.ClientFor(ProxyModeDirect, "rot-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := cRot.Transport.(*http.Transport); !ok || !tr.DisableKeepAlives {
		t.Fatalf("expected rotating transport DisableKeepAlives=true")
	}

	// Updating profiles removes static-1 -> must evict & call CloseIdleConnections.
	if err := pm.UpdateProfiles([]ProxyProfile{
		{ID: "rot-1", Name: "Rotating", URL: "pool+http://user:pass@127.0.0.1:9999", Enabled: true},
	}); err != nil {
		t.Fatalf("UpdateProfiles failed: %v", err)
	}
	if evicted.Load() != 1 {
		t.Fatalf("expected 1 evicted transport on UpdateProfiles, got %d", evicted.Load())
	}

	// Close must evict remaining transports.
	pm.Close()
	if evicted.Load() < 2 {
		t.Fatalf("expected remaining transports evicted on Close, total=%d", evicted.Load())
	}
}

func TestProxyManagerSOCKS5TransportConfig(t *testing.T) {
	// Local TCP listener acting as stub SOCKS5 listener just to confirm SOCKS5 dial path is invoked.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var dialed atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dialed.Add(1)
			_ = c.Close()
		}
	}()

	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "s5", Name: "SOCKS5", URL: "socks5://u1:p1@" + ln.Addr().String(), Enabled: true},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatalf("NewProxyManager SOCKS5 failed: %v", err)
	}
	defer pm.Close()

	c, id, err := pm.ClientFor(ProxyModeDirect, "s5", "")
	if err != nil || id != "s5" {
		t.Fatalf("ClientFor SOCKS5 failed: %q, %v", id, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:1/test", nil)
	_, _ = c.Do(req)
	if dialed.Load() == 0 {
		t.Fatal("expected SOCKS5 proxy address to be dialed")
	}
}

func TestProxyManagerAutoPauseAndSingleFlightRecovery(t *testing.T) {
	var failProbe atomic.Bool
	failProbe.Store(true)
	var probeHits atomic.Int32

	// Stub HTTP forward proxy that either returns 502 or proxies to target.
	stubProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		if failProbe.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"ip": "203.0.113.42"})
	}))
	defer stubProxy.Close()

	now := time.Unix(1700000000, 0)
	res := DefaultResilienceConfig()
	res.RecoveryProbeSec = 10

	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "px1", Name: "Proxy 1", URL: stubProxy.URL, Enabled: true},
	}, res)
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()

	pm.SetNowFunc(func() time.Time { return now })
	pm.SetProbeURLs([]string{"http://probe.invalid/ip"})

	// 1st probe failure -> not paused yet.
	snaps := pm.ProbeAll(context.Background(), 2)
	if len(snaps) != 1 || snaps[0].Paused || snaps[0].ConsecutiveFailures != 1 {
		t.Fatalf("after 1st failure = %+v, want paused=false failures=1", snaps)
	}

	// 2nd probe failure -> auto-paused.
	snaps = pm.ProbeAll(context.Background(), 2)
	if !snaps[0].Paused || snaps[0].ConsecutiveFailures != 2 {
		t.Fatalf("after 2nd failure = %+v, want paused=true failures=2", snaps)
	}

	// While recovery window has not elapsed, fail-closed override rejects.
	if _, _, err := pm.ClientFor(ProxyModeDirect, "px1", ""); err == nil {
		t.Fatal("expected paused proxy to fail before RecoveryProbeSec")
	}

	// Advance clock past RecoveryProbeSec and restore upstream proxy health.
	now = now.Add(11 * time.Second)
	failProbe.Store(false)
	probeHits.Store(0)

	// Concurrent callers trigger single-flight recovery probe (1 probe hit, all succeed & auto-rejoin).
	const callers = 5
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			_, id, err := pm.ClientFor(ProxyModeDirect, "px1", "")
			if err == nil && id != "px1" {
				err = context.DeadlineExceeded
			}
			errs <- err
		}()
	}
	for i := 0; i < callers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent recovery caller failed: %v", err)
		}
	}
	if got := probeHits.Load(); got != 1 {
		t.Fatalf("single-flight recovery probe hits = %d, want 1", got)
	}
	snaps = pm.Snapshots()
	if snaps[0].Paused || snaps[0].ExitIP != "203.0.113.42" {
		t.Fatalf("expected auto-rejoin and ExitIP recorded, got %+v", snaps[0])
	}

	// Canceled ctx exits ProbeAll immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		_ = pm.ProbeAll(cctx, 2)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ProbeAll did not exit immediately on canceled context")
	}
}

func TestProxySnapshotsRedactLastErrorCredentials(t *testing.T) {
	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "rot-1", Name: "Rotating", URL: "pool+http://alice:supersecret@127.0.0.1:9999", Enabled: true},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatalf("NewProxyManager failed: %v", err)
	}
	defer pm.Close()

	// A transport error that embeds proxy credentials must never surface verbatim.
	// The first password contains a literal "@" (SEC-R9 shape): the scrub splits at
	// the LAST "@" so no tail survives.
	pm.ReportFailure("rot-1", "sess-leak", `proxyconnect tcp: Get "http://alice:pa@ss@127.0.0.1:9999/probe": dial 127.0.0.1:9999 refused; rotate socks5://bob:supersecret@10.0.0.9:1080 next`)

	snaps := pm.Snapshots()
	if len(snaps) != 1 {
		t.Fatalf("Snapshots len = %d, want 1", len(snaps))
	}
	lastErr := snaps[0].LastError
	for _, leaked := range []string{"alice", "pa@ss", "bob", "supersecret"} {
		if strings.Contains(lastErr, leaked) {
			t.Fatalf("Snapshots leaked %q: %q", leaked, lastErr)
		}
	}
	if !strings.Contains(lastErr, "***@127.0.0.1:9999") || !strings.Contains(lastErr, "***@10.0.0.9:1080") {
		t.Fatalf("expected both userinfos replaced with ***, got %q", lastErr)
	}
	if again := SanitizeProxyErrorText(lastErr, nil); again != lastErr {
		t.Fatalf("SanitizeProxyErrorText not idempotent: %q -> %q", lastErr, again)
	}

	// ReportSuccess clears the recorded error entirely.
	pm.ReportSuccess("rot-1")
	if got := pm.Snapshots()[0].LastError; got != "" {
		t.Fatalf("ReportSuccess left LastError = %q, want empty", got)
	}
}

func TestScrubURLCredentials(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://alice:supersecret@127.0.0.1:9999", "http://***@127.0.0.1:9999"},
		{"socks5://u:p@proxy.example.test:1080", "socks5://***@proxy.example.test:1080"},
		{"pool+https://u:p@proxy.example.test:443#pool", "pool+https://***@proxy.example.test:443#pool"},
		{"dial failed for https://token@api.example.test/v1", "dial failed for https://***@api.example.test/v1"},
		// A password with a literal "@" must be split at the LAST "@", leaving no tail.
		{"http://alice:pa@ss@host:9999", "http://***@host:9999"},
		{"https://a@b@c.example.test/p", "https://***@c.example.test/p"},
		{"pool+http://alice:pa@ss@127.0.0.1:9999#pool", "pool+http://***@127.0.0.1:9999#pool"},
		{"dial tcp 127.0.0.1:9999: connect: connection refused", "dial tcp 127.0.0.1:9999: connect: connection refused"},
		{"no url here", "no url here"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ScrubURLCredentials(tc.in); got != tc.want {
			t.Fatalf("ScrubURLCredentials(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestProxyPinMapsStayBounded pins the memory bound: X-Session-Id comes from
// the caller, so rotating it on every request must not grow the sticky and
// last-failed pin maps without limit.
func TestProxyPinMapsStayBounded(t *testing.T) {
	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "p1", Name: "Proxy 1", URL: "http://127.0.0.1:9", Enabled: true},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatalf("NewProxyManager failed: %v", err)
	}
	defer pm.Close()

	for i := 0; i < 5000; i++ {
		if _, _, err := pm.ClientFor(ProxyModeSticky, "", fmt.Sprintf("sticky-%d", i)); err != nil {
			t.Fatalf("ClientFor sticky-%d failed: %v", i, err)
		}
	}
	for i := 0; i < 5000; i++ {
		pm.ReportFailure("p1", fmt.Sprintf("failed-%d", i), "dial reset")
	}

	pm.mu.Lock()
	sticky := len(pm.stickyPins)
	failed := len(pm.lastFailedPin)
	pm.mu.Unlock()
	if sticky > 4096 {
		t.Fatalf("stickyPins = %d entries, want at most 4096", sticky)
	}
	if failed > 4096 {
		t.Fatalf("lastFailedPin = %d entries, want at most 4096", failed)
	}
}

func TestProxyManagerResilienceToggles(t *testing.T) {
	// Default nil pointers must evaluate to true.
	var empty ResilienceConfig
	if !empty.AutoPauseEnabled() || !empty.SingleFlightEnabled() {
		t.Fatalf("expected nil toggles to default true: autoPause=%v singleFlight=%v", empty.AutoPauseEnabled(), empty.SingleFlightEnabled())
	}

	var probeHits atomic.Int32
	stubProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer stubProxy.Close()

	falseVal := false
	now := time.Unix(1700000000, 0)
	res := DefaultResilienceConfig()
	res.RecoveryProbeSec = 5
	res.AutoPauseProxy = &falseVal
	res.SingleFlightRecovery = &falseVal

	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "px1", Name: "Proxy 1", URL: stubProxy.URL, Enabled: true},
	}, res)
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()
	pm.SetNowFunc(func() time.Time { return now })
	pm.SetProbeURLs([]string{"http://probe.invalid/ip"})

	// With AutoPauseProxy=false, repeated ReportFailure and ProbeAll failures must NOT pause the proxy.
	pm.ReportFailure("px1", "", "err1")
	pm.ReportFailure("px1", "", "err2")
	pm.ReportFailure("px1", "", "err3")
	snaps := pm.ProbeAll(context.Background(), 1)
	if len(snaps) != 1 || snaps[0].Paused || snaps[0].ConsecutiveFailures < 4 {
		t.Fatalf("expected paused=false with AutoPauseProxy=false, got %+v", snaps)
	}
	if _, id, err := pm.ClientFor(ProxyModeRotate, "", ""); err != nil || id != "px1" {
		t.Fatalf("expected unpaused px1 to remain selectable in rotate mode, got id=%q err=%v", id, err)
	}

	// Manually pause px1; with SingleFlightRecovery=false, ClientFor must NOT probe even after RecoveryProbeSec.
	if err := pm.UpdateProfiles([]ProxyProfile{
		{ID: "px1", Name: "Proxy 1", URL: stubProxy.URL, Enabled: true, Paused: true},
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Second)
	probeHits.Store(0)
	if _, _, err := pm.ClientFor(ProxyModeDirect, "px1", ""); err == nil {
		t.Fatal("expected paused px1 to fail when SingleFlightRecovery=false")
	}
	if _, _, err := pm.ClientFor(ProxyModeRotate, "", ""); err == nil {
		t.Fatal("expected rotate to return no healthy proxy when SingleFlightRecovery=false")
	}
	if got := probeHits.Load(); got != 0 {
		t.Fatalf("expected 0 recovery probe hits when SingleFlightRecovery=false, got %d", got)
	}
}

func TestProxyManagerHealthyNodeCacheConsistency(t *testing.T) {
	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "p1", Name: "P1", URL: "http://127.0.0.1:8101", Enabled: true},
		{ID: "p2", Name: "P2", URL: "http://127.0.0.1:8102", Enabled: true},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()

	// Pause p1 via 2 failures -> rotate must pick only p2.
	pm.ReportFailure("p1", "", "err1")
	pm.ReportFailure("p1", "", "err2")
	for i := 0; i < 4; i++ {
		if _, id, err := pm.ClientFor(ProxyModeRotate, "", ""); err != nil || id != "p2" {
			t.Fatalf("rotate while p1 paused got id=%q err=%v, want p2", id, err)
		}
	}

	// Disable p2 via UpdateProfiles -> no healthy node left.
	if err := pm.UpdateProfiles([]ProxyProfile{
		{ID: "p1", Name: "P1", URL: "http://127.0.0.1:8101", Enabled: true},
		{ID: "p2", Name: "P2", URL: "http://127.0.0.1:8102", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	// Note: p1 kept paused state from prev, so neither is healthy until ReportSuccess.
	pm.ReportSuccess("p1")
	if _, id, err := pm.ClientFor(ProxyModeRotate, "", ""); err != nil || id != "p1" {
		t.Fatalf("rotate after ReportSuccess(p1) got id=%q err=%v, want p1", id, err)
	}
}
