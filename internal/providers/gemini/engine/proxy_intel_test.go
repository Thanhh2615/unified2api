package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"unified2api/internal/proxyintel"
)

func TestGeminiProxiesHydrateIntelAndMaskCredentials(t *testing.T) {
	rawProxy := "http://gemuser:gemsecret@14.224.147.195:46795"
	now := time.Now().UTC()
	score := 96
	store := proxyintel.NewStore(proxyintel.Options{})
	store.Set(rawProxy, proxyintel.Intel{
		ExitIP:      "113.177.106.96",
		ExitIPv4:    "113.177.106.96",
		IPVersion:   "ipv4",
		CountryCode: "VN",
		City:        "Ho Chi Minh City",
		ISP:         "VNPT Corp",
		ASN:         "AS45899",
		IPType:      "residential",
		CleanScore:  &score,
		CleanLevel:  "clean",
		LatencyMS:   120,
		SpeedTier:   "fast",
		CheckedAt:   &now,
	})

	prevStore := proxyIntelStore.Load()
	SetProxyIntelStore(store)
	defer SetProxyIntelStore(prevStore)

	proxyMu.Lock()
	prevCache := proxyCache
	proxyCache = []Proxy{
		{ID: 7, Name: "VN Residential", URL: rawProxy, Enabled: true, Weight: 1},
	}
	proxyMu.Unlock()
	defer func() {
		proxyMu.Lock()
		proxyCache = prevCache
		proxyMu.Unlock()
	}()

	req := httptest.NewRequest(http.MethodGet, "/admin/api/proxies", nil)
	rec := httptest.NewRecorder()
	handleAdminProxiesEmbedded(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /proxies status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "gemuser") || strings.Contains(body, "gemsecret") {
		t.Fatalf("response leaked proxy credentials: %s", body)
	}
	var payload struct {
		Items []Proxy `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Items) != 1 || payload.Items[0].Intel == nil {
		t.Fatalf("expected 1 proxy with hydrated intel, got %+v", payload.Items)
	}
	in := payload.Items[0].Intel
	if in.CountryCode != "VN" || in.IPVersion != "ipv4" || in.ISP != "VNPT Corp" || in.CleanScore == nil || *in.CleanScore != 96 {
		t.Fatalf("unexpected hydrated intel: %+v", in)
	}
}

func TestGeminiTrashedProxyExcludedFromSelection(t *testing.T) {
	pTrashed := Proxy{ID: 101, Name: "Trashed", URL: "http://127.0.0.1:9999", Enabled: true, Trashed: true, Weight: 1}
	pActive := Proxy{ID: 102, Name: "Active", URL: "http://127.0.0.1:9998", Enabled: true, Trashed: false, Weight: 1}
	now := time.Now().Unix()

	if proxyUsable(pTrashed, now, 0) {
		t.Fatal("trashed Gemini proxy must never be reported usable")
	}
	if !proxyUsable(pActive, now, 0) {
		t.Fatal("active enabled Gemini proxy should be usable")
	}

	proxyMu.Lock()
	prevCache := proxyCache
	proxyCache = []Proxy{pTrashed, pActive}
	proxyMu.Unlock()
	defer func() {
		proxyMu.Lock()
		proxyCache = prevCache
		proxyMu.Unlock()
	}()

	if picked, ok, _, _ := pickBoundProxy(pTrashed.ID); ok {
		slotRelease(picked.ID)
		t.Fatalf("pickBoundProxy must reject trashed proxy, got %+v", picked)
	}
	if got := proxyURLByID(pTrashed.ID); got != "" {
		t.Fatalf("proxyURLByID must hide trashed proxy URL, got %q", got)
	}
	if proxyExists(pTrashed.ID) {
		t.Fatal("proxyExists must reject trashed proxy ID for account binding")
	}
	if !proxyExists(pActive.ID) || !hasEnabledProxies() {
		t.Fatal("active proxy should exist and satisfy hasEnabledProxies")
	}

	eng := &Engine{}
	if gotCount := eng.ProxyCount(); gotCount != 1 {
		t.Fatalf("ProxyCount = %d, want 1 (excluding trashed)", gotCount)
	}
	if total, healthy := eng.ProxyStats(); total != 1 || healthy != 1 {
		t.Fatalf("ProxyStats = (%d,%d), want (1,1)", total, healthy)
	}

	// handleAdminTest must refuse trashed proxy_id.
	testReq := httptest.NewRequest(http.MethodGet, "/admin/api/test?proxy_id=101", nil)
	testRec := httptest.NewRecorder()
	handleAdminTest(testRec, testReq)
	if testRec.Code != http.StatusBadRequest {
		t.Fatalf("GET /test?proxy_id=trashed = %d, want 400: %s", testRec.Code, testRec.Body.String())
	}

	// toggle must refuse trashed proxy.
	toggleReq := httptest.NewRequest(http.MethodPost, "/admin/api/proxies/101/toggle", nil)
	toggleRec := httptest.NewRecorder()
	handleAdminProxyItem(toggleRec, toggleReq)
	if toggleRec.Code != http.StatusBadRequest {
		t.Fatalf("POST /proxies/trashed/toggle = %d, want 400: %s", toggleRec.Code, toggleRec.Body.String())
	}

	picked, ok, reason, bound := pickBoundProxy(pActive.ID)
	if !ok || !bound || picked.ID != pActive.ID {
		t.Fatalf("pickBoundProxy should return active proxy %d, got ok=%v bound=%v reason=%q picked=%+v", pActive.ID, ok, bound, reason, picked)
	}
	slotRelease(picked.ID)

	// When only trashed proxies remain, hasEnabledProxies must be false.
	proxyMu.Lock()
	proxyCache = []Proxy{pTrashed}
	proxyMu.Unlock()
	if hasEnabledProxies() {
		t.Fatal("hasEnabledProxies must be false when only trashed proxies exist")
	}
}

func TestGeminiProxiesScrubAtInPasswordNoStoreAndMaxBytes(t *testing.T) {
	rawProxy := "http://user:p@ssword123@127.0.0.1:8080"
	lastErr := "proxy connect failed via http://user:p@ssword123@127.0.0.1:8080: timeout"

	proxyMu.Lock()
	prevCache := proxyCache
	proxyCache = []Proxy{
		{ID: 55, Name: "AtPassProxy", URL: rawProxy, LastError: lastErr, Enabled: false, Weight: 1},
	}
	proxyMu.Unlock()
	defer func() {
		proxyMu.Lock()
		proxyCache = prevCache
		proxyMu.Unlock()
	}()

	// 1. GET /proxies scrubs @-in-password in BOTH url and last_error and sets Cache-Control: no-store.
	getReq := httptest.NewRequest(http.MethodGet, "/admin/api/proxies", nil)
	getRec := httptest.NewRecorder()
	handleAdminProxiesEmbedded(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /proxies status = %d: %s", getRec.Code, getRec.Body.String())
	}
	if cc := getRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /proxies Cache-Control = %q, want no-store", cc)
	}
	body := getRec.Body.String()
	for _, secret := range []string{"ssword123", "p@ssword123", "user:"} {
		if strings.Contains(body, secret) {
			t.Fatalf("GET /proxies leaked %q in body: %s", secret, body)
		}
	}
	var payload struct {
		Items []Proxy `json:"items"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &payload); err != nil || len(payload.Items) != 1 {
		t.Fatalf("decode GET /proxies: err=%v body=%s", err, body)
	}
	if payload.Items[0].URL != "http://***@127.0.0.1:8080" {
		t.Fatalf("scrubbed url = %q, want http://***@127.0.0.1:8080", payload.Items[0].URL)
	}
	if !strings.Contains(payload.Items[0].LastError, "http://***@127.0.0.1:8080") {
		t.Fatalf("scrubbed last_error = %q, want scrubbed proxy URL", payload.Items[0].LastError)
	}

	// 2. POST /proxies/probe sets Cache-Control: no-store and returns 413 on >64 KiB body.
	oversized := `{"ids":[` + strings.Repeat("1,", 40<<10) + `1]}`
	overReq := httptest.NewRequest(http.MethodPost, "/admin/api/proxies/probe", strings.NewReader(oversized))
	overRec := httptest.NewRecorder()
	handleAdminProxiesProbeEmbedded(overRec, overReq)
	if overRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST /proxies/probe = %d, want 413: %s", overRec.Code, overRec.Body.String())
	}
	if cc := overRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("POST /proxies/probe Cache-Control = %q, want no-store", cc)
	}

	// 3. Saturating geminiProxyProbeSem returns 429.
	geminiProxyProbeSem <- struct{}{}
	geminiProxyProbeSem <- struct{}{}
	defer func() {
		<-geminiProxyProbeSem
		<-geminiProxyProbeSem
	}()
	satReq := httptest.NewRequest(http.MethodPost, "/admin/api/proxies/probe", strings.NewReader(`{}`))
	satRec := httptest.NewRecorder()
	handleAdminProxiesProbeEmbedded(satRec, satReq)
	if satRec.Code != http.StatusTooManyRequests {
		t.Fatalf("saturated POST /proxies/probe = %d, want 429: %s", satRec.Code, satRec.Body.String())
	}
}
