package proxyintel

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestInspectDualStackAndCleanliness(t *testing.T) {
	t.Parallel()

	v4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"113.177.106.96"}`))
	}))
	defer v4Srv.Close()

	v6Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"2403:6a40:0:30::1"}`))
	}))
	defer v6Srv.Close()

	ipQuerySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ip":"113.177.106.96",
			"isp":{"asn":"AS45899","org":"VNPT Corp","isp":"VNPT Corp"},
			"location":{"country":"Vietnam","country_code":"VN","city":"Ho Chi Minh City","state":"Ho Chi Minh City","timezone":"Asia/Ho_Chi_Minh"},
			"risk":{"is_mobile":false,"is_vpn":false,"is_tor":false,"is_proxy":false,"is_datacenter":false,"risk_score":0}
		}`))
	}))
	defer ipQuerySrv.Close()

	store := NewStore(Options{
		ProbeIPv4URL:   v4Srv.URL,
		ProbeIPv6URL:   v6Srv.URL,
		IPQueryBaseURL: ipQuerySrv.URL,
		ClientFactory: func(_ string) (*http.Client, func(), error) {
			return v4Srv.Client(), func() {}, nil
		},
		EnrichClient: ipQuerySrv.Client(),
	})

	intel := store.Inspect(context.Background(), "http://user:pass@14.224.147.195:46795")
	if intel.Error != "" {
		t.Fatalf("expected no error, got %q", intel.Error)
	}
	if intel.IPVersion != "dual" {
		t.Fatalf("expected ip_version=dual, got %q", intel.IPVersion)
	}
	if intel.ExitIP != "113.177.106.96" || intel.ExitIPv4 != "113.177.106.96" || intel.ExitIPv6 != "2403:6a40:0:30::1" {
		t.Fatalf("unexpected exit IPs: %+v", intel)
	}
	if intel.CountryCode != "VN" || intel.City != "Ho Chi Minh City" || intel.ISP != "VNPT Corp" || intel.ASN != "AS45899" {
		t.Fatalf("unexpected geo/isp fields: %+v", intel)
	}
	if intel.IPType != "residential" || intel.CleanScore == nil || *intel.CleanScore != 100 || intel.CleanLevel != "clean" {
		t.Fatalf("unexpected cleanliness fields: %+v", intel)
	}
	if intel.SpeedTier != "fast" {
		t.Fatalf("expected fast speed tier for local test server, got %q", intel.SpeedTier)
	}
	if intel.Source != "ipquery.io" {
		t.Fatalf("expected source ipquery.io, got %q", intel.Source)
	}
}

func TestInspectIPv6OnlyAndDatacenterCleanliness(t *testing.T) {
	t.Parallel()

	v4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
	}))
	defer v4Srv.Close()

	v6Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"2403:6a40:0:30:f36e:2056:b8d2:ed02"}`))
	}))
	defer v6Srv.Close()

	ipQuerySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "2403:6a40:0:30:f36e:2056:b8d2:ed02") {
			t.Errorf("unexpected ipquery path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ip":"2403:6a40:0:30:f36e:2056:b8d2:ed02",
			"isp":{"asn":"AS135967","org":"Bach Kim Network","isp":"Bach Kim Network"},
			"location":{"country":"Vietnam","country_code":"VN","city":"Hanoi","state":"Hanoi","timezone":"Asia/Bangkok"},
			"risk":{"is_mobile":false,"is_vpn":false,"is_tor":false,"is_proxy":false,"is_datacenter":true,"risk_score":0}
		}`))
	}))
	defer ipQuerySrv.Close()

	store := NewStore(Options{
		ProbeIPv4URL:   v4Srv.URL,
		ProbeIPv6URL:   v6Srv.URL,
		IPQueryBaseURL: ipQuerySrv.URL,
		ClientFactory: func(_ string) (*http.Client, func(), error) {
			return v6Srv.Client(), func() {}, nil
		},
		EnrichClient: ipQuerySrv.Client(),
	})

	intel := store.Inspect(context.Background(), "http://u:p@103.162.30.198:49295")
	if intel.Error != "" {
		t.Fatalf("IPv6-only reachable proxy should succeed, got error %q", intel.Error)
	}
	if intel.IPVersion != "ipv6" {
		t.Fatalf("expected ip_version=ipv6, got %q", intel.IPVersion)
	}
	if intel.ExitIP != "2403:6a40:0:30:f36e:2056:b8d2:ed02" || intel.ExitIPv4 != "" || intel.ExitIPv6 != "2403:6a40:0:30:f36e:2056:b8d2:ed02" {
		t.Fatalf("unexpected exit IPs: %+v", intel)
	}
	if intel.IPType != "datacenter" || intel.CleanScore == nil || *intel.CleanScore != 78 || intel.CleanLevel != "moderate" {
		t.Fatalf("unexpected datacenter cleanliness: %+v", intel)
	}
	if len(intel.RiskFlags) != 1 || intel.RiskFlags[0] != "datacenter" {
		t.Fatalf("expected risk_flags=[datacenter], got %v", intel.RiskFlags)
	}
}

func TestInspectFallbackIPWhoIsDoesNotFabricateCleanScore(t *testing.T) {
	t.Parallel()

	v4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ip":"78.46.139.42"}`))
	}))
	defer v4Srv.Close()

	v6Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no v6", http.StatusBadGateway)
	}))
	defer v6Srv.Close()

	ipQuerySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusServiceUnavailable)
	}))
	defer ipQuerySrv.Close()

	ipWhoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ip":"78.46.139.42",
			"success":true,
			"type":"IPv4",
			"country":"Germany",
			"country_code":"DE",
			"region":"Saxony",
			"city":"Falkenstein",
			"connection":{"asn":24940,"org":"Hetzner Online GmbH","isp":"Hetzner Online GmbH"},
			"timezone":{"id":"Europe/Berlin"}
		}`))
	}))
	defer ipWhoSrv.Close()

	store := NewStore(Options{
		ProbeIPv4URL:   v4Srv.URL,
		ProbeIPv6URL:   v6Srv.URL,
		IPQueryBaseURL: ipQuerySrv.URL,
		IPWhoBaseURL:   ipWhoSrv.URL,
		ClientFactory: func(_ string) (*http.Client, func(), error) {
			return v4Srv.Client(), func() {}, nil
		},
		EnrichClient: ipWhoSrv.Client(),
	})

	intel := store.Inspect(context.Background(), "http://u:p@78.46.139.42:22650")
	if intel.Error != "" {
		t.Fatalf("expected no error, got %q", intel.Error)
	}
	if intel.CountryCode != "DE" || intel.City != "Falkenstein" || intel.ASN != "AS24940" || intel.ISP != "Hetzner Online GmbH" {
		t.Fatalf("unexpected ipwho fallback fields: %+v", intel)
	}
	if intel.Source != "ipwho.is" {
		t.Fatalf("expected source ipwho.is, got %q", intel.Source)
	}
	if intel.CleanScore != nil || intel.CleanLevel != "" {
		t.Fatalf("must not fabricate cleanliness when risk metadata is absent: score=%v level=%q", intel.CleanScore, intel.CleanLevel)
	}
}

func TestInspectFallbackCloudflareTrace(t *testing.T) {
	t.Parallel()

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusForbidden)
	}))
	defer failSrv.Close()

	traceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fl=976f86\nip=1.2.3.4\nloc=SG\nwarp=off\n"))
	}))
	defer traceSrv.Close()

	store := NewStore(Options{
		ProbeIPv4URL:   failSrv.URL,
		ProbeIPv6URL:   failSrv.URL,
		ProbeTraceURL:  traceSrv.URL,
		IPQueryBaseURL: failSrv.URL,
		IPWhoBaseURL:   failSrv.URL,
		ClientFactory:  func(_ string) (*http.Client, func(), error) { return traceSrv.Client(), func() {}, nil },
		EnrichClient:   failSrv.Client(),
	})

	intel := store.Inspect(context.Background(), "http://1.2.3.4:8080")
	if intel.Error != "" {
		t.Fatalf("expected trace fallback to succeed, got %q", intel.Error)
	}
	if intel.ExitIP != "1.2.3.4" || intel.IPVersion != "ipv4" || intel.CountryCode != "SG" || intel.Source != "cloudflare" {
		t.Fatalf("unexpected cloudflare trace fallback intel: %+v", intel)
	}
}

func TestProxyConnectRejectionDiagnosticsAndRedaction(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = http.ReadRequest(bufio.NewReader(c))
				_, _ = fmt.Fprintf(c, "HTTP/1.1 502 Bad Gateway\r\nX-Proxy-Error-Message: TARGET_DNS_FAIL\r\nContent-Length: 11\r\nConnection: close\r\n\r\nBad Gateway")
			}(conn)
		}
	}()

	rawProxy := fmt.Sprintf("http://supersecretuser:supersecretpass@%s", ln.Addr().String())
	store := NewStore(Options{
		ProbeIPv4URL:  "https://127.0.0.1:1/v4",
		ProbeIPv6URL:  "https://127.0.0.1:1/v6",
		ProbeTraceURL: "https://127.0.0.1:1/trace",
		ProbeTimeout:  2 * time.Second,
	})

	intel := store.Inspect(context.Background(), rawProxy)
	if intel.Error == "" {
		t.Fatal("expected proxy connect rejection error")
	}
	if !strings.Contains(intel.Error, "502 Bad Gateway") || !strings.Contains(intel.Error, "TARGET_DNS_FAIL") {
		t.Fatalf("expected detailed proxy connect error, got %q", intel.Error)
	}
	if strings.Contains(intel.Error, "supersecretuser") || strings.Contains(intel.Error, "supersecretpass") {
		t.Fatalf("error leaked credentials: %q", intel.Error)
	}
}

func TestStorePersistenceHashesKeysWithoutLeakingCredentials(t *testing.T) {
	t.Parallel()

	cachePath := filepath.Join(t.TempDir(), "proxy-intel-cache.json")
	store := NewStore(Options{CachePath: cachePath})
	score := 92
	now := time.Now().UTC().Truncate(time.Second)
	rawProxy := "http://myuser:topsecret99@14.224.147.195:46795"
	store.Set(rawProxy, Intel{
		ExitIP:      "113.177.106.96",
		ExitIPv4:    "113.177.106.96",
		IPVersion:   "ipv4",
		CountryCode: "VN",
		City:        "Ho Chi Minh City",
		ISP:         "VNPT Corp",
		IPType:      "residential",
		CleanScore:  &score,
		CleanLevel:  "clean",
		LatencyMS:   145,
		SpeedTier:   "fast",
		CheckedAt:   &now,
	})

	diskBytes, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("read cache file: %v", err)
	}
	diskText := string(diskBytes)
	if strings.Contains(diskText, "myuser") || strings.Contains(diskText, "topsecret99") || strings.Contains(diskText, "14.224.147.195") {
		t.Fatalf("cache file leaked raw proxy URL or credentials: %s", diskText)
	}

	reloaded := NewStore(Options{CachePath: cachePath})
	got, ok := reloaded.Lookup("pool+http://myuser:topsecret99@14.224.147.195:46795")
	if !ok {
		t.Fatal("expected reloaded store to match canonical proxy variant")
	}
	if got.CountryCode != "VN" || got.ExitIP != "113.177.106.96" || got.CleanScore == nil || *got.CleanScore != 92 {
		t.Fatalf("unexpected reloaded intel: %+v", got)
	}
}

func TestComputeCleanlinessRiskyTorProxy(t *testing.T) {
	t.Parallel()

	score, level, ipType, flags := computeCleanliness(riskSignals{
		Evaluated:    true,
		IsTor:        true,
		IsProxy:      true,
		IsDatacenter: true,
		RiskScore:    85,
	})
	if score == nil || *score != 0 {
		t.Fatalf("expected clean_score=0 for tor+proxy+datacenter, got %v", score)
	}
	if level != "risky" || ipType != "tor" {
		t.Fatalf("expected risky/tor, got level=%q type=%q", level, ipType)
	}
	if len(flags) != 3 {
		t.Fatalf("expected 3 risk flags, got %v", flags)
	}

	score2, level2, ipType2, _ := computeCleanliness(riskSignals{
		Evaluated: true,
		IsVPN:     true,
		RiskScore: 85,
	})
	if score2 == nil || *score2 != 15 || level2 != "risky" || ipType2 != "vpn" {
		t.Fatalf("expected risk_score dominance (15/risky/vpn), got score=%v level=%q type=%q", score2, level2, ipType2)
	}
}

func TestInspectCanceledContextDoesNotClobberCachedIntel(t *testing.T) {
	t.Parallel()

	rawProxy := "http://u:p@127.0.0.1:41234"
	store := NewStore(Options{})
	store.Set(rawProxy, Intel{
		ExitIP:      "14.224.147.195",
		IPVersion:   "ipv4",
		CountryCode: "VN",
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = store.InspectWithClient(ctx, rawProxy, &http.Client{})

	cached, ok := store.Lookup(rawProxy)
	if !ok || cached.ExitIP != "14.224.147.195" || cached.Error != "" {
		t.Fatalf("canceled inspect clobbered cached intel: ok=%v cached=%+v", ok, cached)
	}
}

func TestBuildClientBlocksMetadataAndLinkLocalIPs(t *testing.T) {
	t.Parallel()

	scrubbedCalled := false
	store := NewStore(Options{
		ProbeIPv4URL:  "https://127.0.0.1:1/v4",
		ProbeIPv6URL:  "https://127.0.0.1:1/v6",
		ProbeTraceURL: "https://127.0.0.1:1/trace",
		ProbeTimeout:  2 * time.Second,
		Scrub: func(s string) string {
			scrubbedCalled = true
			return strings.ReplaceAll(s, "SECRET_TOKEN_XYZ", "***")
		},
	})

	blockedTargets := []string{
		"http://169.254.169.254:80",
		"http://[fe80::1]:8080",
		"http://0.0.0.0:8080",
		"socks5://169.254.169.254:1080",
	}
	for _, rawProxy := range blockedTargets {
		intel := store.Inspect(context.Background(), rawProxy)
		if intel.Error == "" {
			t.Fatalf("expected %s to be blocked, got empty error", rawProxy)
		}
		if !strings.Contains(strings.ToLower(intel.Error), "blocked") {
			t.Fatalf("expected blocked IP dial error for %s, got %q", rawProxy, intel.Error)
		}
	}

	// Verify Options.Scrub runs in cleanBoundedText/Set.
	store.Set("http://127.0.0.1:8081", Intel{Error: "upstream failed with SECRET_TOKEN_XYZ"})
	got, ok := store.Lookup("http://127.0.0.1:8081")
	if !ok || !scrubbedCalled || strings.Contains(got.Error, "SECRET_TOKEN_XYZ") {
		t.Fatalf("Options.Scrub did not scrub stored error: ok=%v called=%v err=%q", ok, scrubbedCalled, got.Error)
	}
}

func TestEnrichExitIPSkipsNonPublicIPs(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	mockEnrich := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "should not be called for non-public IP", http.StatusInternalServerError)
	}))
	defer mockEnrich.Close()

	store := NewStore(Options{
		IPQueryBaseURL: mockEnrich.URL,
		IPWhoBaseURL:   mockEnrich.URL,
		EnrichClient:   mockEnrich.Client(),
	})

	for _, nonPublic := range []string{
		"192.168.1.10",
		"127.0.0.1",
		"10.0.0.5",
		"172.16.0.1",
		"169.254.169.254",
		"::1",
		"fe80::1",
		"0.0.0.0",
	} {
		in := store.EnrichExitIP(context.Background(), nonPublic)
		if in.CountryCode != "" || in.ISP != "" || in.Source != "" {
			t.Fatalf("expected empty Intel for non-public IP %s, got %+v", nonPublic, in)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("EnrichExitIP made %d external enrichment requests for non-public IPs, want 0", hits.Load())
	}
}
