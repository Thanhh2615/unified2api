package freekit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"unified2api/internal/proxyintel"
)

func TestProxyManagerProbeIDsAndIntelHydration(t *testing.T) {
	t.Parallel()

	var v4Hits, v6Hits atomic.Int32
	v4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v4Hits.Add(1)
		http.Error(w, "v6 only", http.StatusBadGateway)
	}))
	defer v4Srv.Close()

	v6Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v6Hits.Add(1)
		_, _ = w.Write([]byte(`{"ip":"2403:6a40:0:30::2"}`))
	}))
	defer v6Srv.Close()

	ipQuerySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"ip":"2403:6a40:0:30::2",
			"isp":{"asn":"AS135967","org":"Bach Kim Network","isp":"Bach Kim Network"},
			"location":{"country":"Vietnam","country_code":"VN","city":"Hanoi","state":"Hanoi","timezone":"Asia/Bangkok"},
			"risk":{"is_mobile":false,"is_vpn":false,"is_tor":false,"is_proxy":false,"is_datacenter":true,"risk_score":0}
		}`))
	}))
	defer ipQuerySrv.Close()

	intelStore := proxyintel.NewStore(proxyintel.Options{
		ProbeIPv4URL:   v4Srv.URL,
		ProbeIPv6URL:   v6Srv.URL,
		IPQueryBaseURL: ipQuerySrv.URL,
		EnrichClient:   ipQuerySrv.Client(),
	})

	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "px-1", Name: "proxy-1", URL: v6Srv.URL, Enabled: true},
		{ID: "px-2", Name: "proxy-2", URL: "http://127.0.0.1:1", Enabled: true},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()

	// Replace node client with direct test server client so InspectWithClient hits mock endpoints cleanly.
	pm.mu.Lock()
	pm.byID["px-1"].client = v6Srv.Client()
	pm.mu.Unlock()
	pm.SetIntelStore(intelStore)

	// Probe ONLY px-1: px-2 must NOT be probed, and full snapshot list (len=2) must be returned.
	snaps := pm.ProbeIDs(context.Background(), []string{"px-1"}, 4)
	if len(snaps) != 2 {
		t.Fatalf("expected full snapshot list len=2, got %d", len(snaps))
	}
	if v6Hits.Load() != 1 {
		t.Fatalf("expected exactly 1 v6 probe call for px-1, got %d", v6Hits.Load())
	}

	var s1, s2 ProxySnapshot
	for _, s := range snaps {
		if s.ID == "px-1" {
			s1 = s
		} else if s.ID == "px-2" {
			s2 = s
		}
	}
	if s1.LastError != "" || s1.Paused {
		t.Fatalf("IPv6-only reachable proxy should be healthy, got err=%q paused=%v", s1.LastError, s1.Paused)
	}
	if s1.IPVersion != "ipv6" || s1.CountryCode != "VN" || s1.City != "Hanoi" || s1.ASN != "AS135967" || s1.IPType != "datacenter" {
		t.Fatalf("unexpected intel on s1: %+v", s1)
	}
	if s1.CleanScore == nil || *s1.CleanScore != 78 || s1.CleanLevel != "moderate" {
		t.Fatalf("unexpected cleanliness on s1: score=%v level=%q", s1.CleanScore, s1.CleanLevel)
	}
	if s2.LastProbedAt != nil || s2.LastError != "" {
		t.Fatalf("unrequested px-2 must remain untouched: %+v", s2)
	}

	// Verify fresh ProxyManager hydrates cached intel from shared intelStore on Snapshots().
	pm2, err := NewProxyManager([]ProxyProfile{
		{ID: "px-1", Name: "proxy-1", URL: v6Srv.URL, Enabled: true},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer pm2.Close()
	pm2.SetIntelStore(intelStore)
	hydrated := pm2.Snapshots()
	if len(hydrated) != 1 || hydrated[0].CountryCode != "VN" || hydrated[0].IPVersion != "ipv6" || hydrated[0].ExitIP != "2403:6a40:0:30::2" {
		t.Fatalf("expected hydrated cached intel on new ProxyManager, got %+v", hydrated)
	}
}

func TestProxyManagerTrashedProxyIsCompletelyInactive(t *testing.T) {
	t.Parallel()

	var probeHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		_, _ = w.Write([]byte(`{"ip":"1.2.3.4"}`))
	}))
	defer srv.Close()

	pm, err := NewProxyManager([]ProxyProfile{
		{ID: "px-trash", Name: "Trashed Proxy", URL: srv.URL, Enabled: true, Trashed: true, TrashedAt: "2026-12-16T04:00:00Z"},
	}, DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()
	pm.SetProbeURLs([]string{srv.URL})

	// 1. Trashed proxy must fail closed on override, sticky, rotate, and raw resolve.
	if _, _, err := pm.ClientFor(ProxyModeDirect, "px-trash", ""); err == nil {
		t.Fatal("expected override ClientFor on trashed proxy to fail closed")
	}
	if _, _, err := pm.ClientFor(ProxyModeRotate, "", ""); err != ErrNoHealthyProxy {
		t.Fatalf("expected ErrNoHealthyProxy in rotate mode with only trashed proxy, got %v", err)
	}
	if _, err := pm.ResolveRawProxyURL("px-trash"); err == nil {
		t.Fatal("expected ResolveRawProxyURL on trashed proxy to fail closed")
	}

	// 2. Probing all or explicit trashed ID must NOT send any probe traffic.
	_ = pm.ProbeAll(context.Background(), 4)
	_ = pm.ProbeIDs(context.Background(), []string{"px-trash"}, 4)
	if probeHits.Load() != 0 {
		t.Fatalf("trashed proxy must never be probed, got %d hits", probeHits.Load())
	}

	// 3. Even if the proxy was previously paused before trashing, restoring trashed -> false clears paused state.
	pm.mu.Lock()
	pm.byID["px-trash"].paused = true
	pm.byID["px-trash"].consecutiveFailures = 5
	pm.mu.Unlock()
	if err := pm.UpdateProfiles([]ProxyProfile{
		{ID: "px-trash", Name: "Restored Proxy", URL: srv.URL, Enabled: true, Paused: false, Trashed: false},
	}); err != nil {
		t.Fatal(err)
	}
	if _, id, err := pm.ClientFor(ProxyModeRotate, "", ""); err != nil || id != "px-trash" {
		t.Fatalf("expected restored proxy to be active and unpaused, got id=%q err=%v", id, err)
	}
}
