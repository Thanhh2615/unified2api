package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"unified2api/internal/security"
)

type stubPoolBackend struct {
	mu                  sync.Mutex
	proxies             []PoolProxyView
	resilience          SharedResilienceConfig
	cooldowns           []PoolCooldownView
	updateCalls         int
	probeCalls          int
	assignCalls         int
	applyCalls          int
	clearCalls          int
	syncCalls           int
	updateProxiesErr    error
	probeProxiesErr     error
	updateResilienceErr error
	lastAssign          ProxyAssignRequest
	lastClearReq        struct {
		providerID string
		keyID      string
		quotaGroup string
		model      string
	}
	secrets []string
}

func (s *stubPoolBackend) ProxySnapshots() []PoolProxyView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PoolProxyView, len(s.proxies))
	copy(out, s.proxies)
	return out
}

func (s *stubPoolBackend) UpdateProxies(proxies []SharedProxyConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updateCalls++
	if s.updateProxiesErr != nil {
		return s.updateProxiesErr
	}
	out := make([]PoolProxyView, 0, len(proxies))
	var sec []string
	for _, p := range proxies {
		red := security.RedactURL(p.URL)
		out = append(out, PoolProxyView{
			ID:        p.ID,
			Name:      p.Name,
			URL:       red,
			MaskedURL: red,
			Kind:      "static",
			Type:      "static",
			Enabled:   p.Enabled,
			Paused:    p.Paused,
		})
		sec = append(sec, p.URL)
	}
	s.proxies = out
	s.secrets = sec
	return nil
}

func (s *stubPoolBackend) ProbeProxies(_ context.Context, _ []string) ([]PoolProxyView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probeCalls++
	if s.probeProxiesErr != nil {
		return nil, s.probeProxiesErr
	}
	for i := range s.proxies {
		s.proxies[i].LatencyMS = 18
		s.proxies[i].ExitIP = "203.0.113.99"
	}
	out := make([]PoolProxyView, len(s.proxies))
	copy(out, s.proxies)
	return out, nil
}

func (s *stubPoolBackend) AssignProxies(_ context.Context, req ProxyAssignRequest) (ProxyAssignResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.assignCalls++
	s.lastAssign = req

	candidates := make([]ProxyAssignCandidate, 0, len(s.proxies))
	for _, p := range s.proxies {
		candidates = append(candidates, ProxyAssignCandidate{
			ID:          p.ID,
			Name:        p.Name,
			Enabled:     p.Enabled,
			Paused:      p.Paused,
			CurrentLoad: p.AssignedCount,
		})
	}
	targets := make([]ProxyAssignTarget, 0, len(req.Targets))
	for _, t := range req.Targets {
		targets = append(targets, ProxyAssignTarget{
			ProviderID:  t.ProviderID,
			AccountID:   t.AccountID,
			AccountName: t.AccountID,
		})
	}
	onlyUnassigned := true
	if req.OnlyUnassigned != nil {
		onlyUnassigned = *req.OnlyUnassigned
	}
	skipUnhealthy := true
	if req.SkipUnhealthy != nil {
		skipUnhealthy = *req.SkipUnhealthy
	}
	plan, err := PlanProxyAssignments(targets, candidates, ProxyAssignOptions{
		Mode:           req.Mode,
		TargetProxyID:  req.TargetProxyID,
		OnlyUnassigned: onlyUnassigned,
		SkipUnhealthy:  skipUnhealthy,
	})
	if err != nil {
		return ProxyAssignResponse{}, err
	}
	if !req.DryRun {
		s.applyCalls++
		for i := range s.proxies {
			if load, ok := plan.ProxyLoadsAfter[s.proxies[i].ID]; ok {
				s.proxies[i].AssignedCount = load
			}
		}
	}
	// Intentionally include an unredacted URL in stub to verify AdminServer redacts output.
	proxiesOut := make([]PoolProxyView, len(s.proxies))
	copy(proxiesOut, s.proxies)
	if len(proxiesOut) > 0 {
		proxiesOut[0].URL = "socks5://u1:SuperPoolSecret99@10.0.0.5:1080"
	}
	appliedCount := 0
	if !req.DryRun {
		appliedCount = plan.PlannedCount
	}
	return ProxyAssignResponse{
		DryRun:            req.DryRun,
		Applied:           !req.DryRun,
		Mode:              plan.Mode,
		Items:             plan.Items,
		PlannedCount:      plan.PlannedCount,
		AppliedCount:      appliedCount,
		SkippedCount:      plan.SkippedCount,
		DeduplicatedCount: plan.DeduplicatedCount,
		ProxyLoadsAfter:   plan.ProxyLoadsAfter,
		Proxies:           proxiesOut,
	}, nil
}

func (s *stubPoolBackend) Cooldowns() []PoolCooldownView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PoolCooldownView, len(s.cooldowns))
	copy(out, s.cooldowns)
	return out
}

func (s *stubPoolBackend) ClearCooldowns(providerID, keyID, quotaGroup, model string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearCalls++
	s.lastClearReq = struct {
		providerID string
		keyID      string
		quotaGroup string
		model      string
	}{providerID, keyID, quotaGroup, model}
	n := len(s.cooldowns)
	s.cooldowns = nil
	return n
}

func (s *stubPoolBackend) Resilience() SharedResilienceConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resilience
}

func (s *stubPoolBackend) UpdateResilience(cfg SharedResilienceConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updateResilienceErr != nil {
		return s.updateResilienceErr
	}
	s.resilience = cfg
	return nil
}

func (s *stubPoolBackend) SyncFromConfig(cfg *SharedPoolConfig) error {
	s.mu.Lock()
	s.syncCalls++
	s.mu.Unlock()
	if cfg == nil {
		return s.UpdateProxies(nil)
	}
	if err := s.UpdateProxies(cfg.Proxies); err != nil {
		return err
	}
	if cfg.Resilience != nil {
		return s.UpdateResilience(*cfg.Resilience)
	}
	return nil
}

func (s *stubPoolBackend) Secrets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.secrets))
	copy(out, s.secrets)
	return out
}

func TestHubPoolAdmin(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	pool := &stubPoolBackend{
		resilience: SharedResilienceConfig{
			BaseCooldownSec:      15,
			MaxBackoffSteps:      5,
			RetryAfterMaxSec:     300,
			AuthFailureThreshold: 2,
			CBFailureThreshold:   5,
			CBResetSec:           60,
			RecoveryProbeSec:     60,
		},
		cooldowns: []PoolCooldownView{
			{ProviderID: "gemini", KeyID: "k1", QuotaGroup: "proj-1", Scope: "key", Reason: "429", RemainingSec: 30},
		},
	}

	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Unauthenticated request rejected.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hub/pool/proxies", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/hub/pool/proxies = %d, want 401", rec.Code)
	}

	// Login.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:42001"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0]
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sess)

	authedReq := func(method, target, body string, withCSRF bool) *http.Request {
		req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:42002"
		req.AddCookie(cookie)
		if withCSRF {
			req.Header.Set("X-CSRF-Token", sess.CSRFToken)
		}
		return req
	}

	// Missing CSRF on PUT proxies -> 403.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPut, "/api/hub/pool/proxies", `{"proxies":[]}`, false))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT proxies without CSRF = %d, want 403", rec.Code)
	}

	// PUT /api/hub/pool/proxies persists into ConfigStore, masks URL in response, and refreshes Redactor.
	putBody := `{"proxies":[{"id":"px-1","name":"Proxy One","url":"socks5://u1:SuperPoolSecret99@10.0.0.5:1080","enabled":true}]}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPut, "/api/hub/pool/proxies", putBody, true))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT proxies = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SuperPoolSecret99") {
		t.Fatalf("PUT /proxies response leaked password: %s", rec.Body.String())
	}
	if scrubbed := redactor.Scrub("dial SuperPoolSecret99 failed"); strings.Contains(scrubbed, "SuperPoolSecret99") {
		t.Fatalf("Redactor did not scrub updated proxy secret: %q", scrubbed)
	}
	if snap := store.Snapshot(); snap.Hub.SharedPool == nil || len(snap.Hub.SharedPool.Proxies) != 1 || snap.Hub.SharedPool.Proxies[0].ID != "px-1" {
		t.Fatalf("ConfigStore SharedPool not persisted: %+v", snap.Hub.SharedPool)
	}

	// GET /api/hub/pool/proxies returns masked URLs only.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/hub/pool/proxies", "", false))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "SuperPoolSecret99") || !strings.Contains(rec.Body.String(), "***@10.0.0.5:1080") {
		t.Fatalf("GET /proxies masking failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Toggling enabled using masked URL preserves raw password in ConfigStore!
	var getProxiesPayload struct {
		Proxies []PoolProxyView `json:"proxies"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &getProxiesPayload)
	togglePayload, _ := json.Marshal(map[string]any{
		"proxies": []map[string]any{{
			"id":      getProxiesPayload.Proxies[0].ID,
			"name":    getProxiesPayload.Proxies[0].Name,
			"url":     getProxiesPayload.Proxies[0].URL,
			"enabled": false,
		}},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPut, "/api/hub/pool/proxies", string(togglePayload), true))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT proxies toggle = %d: %s", rec.Code, rec.Body.String())
	}
	if storedURL := store.Snapshot().Hub.SharedPool.Proxies[0].URL; !strings.Contains(storedURL, "SuperPoolSecret99") {
		t.Fatalf("expected stored raw proxy password preserved when masked URL submitted, got %q", storedURL)
	}

	// POST /api/hub/pool/proxies/probe
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/pool/proxies/probe", `{}`, true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"203.0.113.99"`) {
		t.Fatalf("POST /proxies/probe = %d: %s", rec.Code, rec.Body.String())
	}

	// GET /api/hub/pool/cooldowns & POST /api/hub/pool/cooldowns/clear
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/hub/pool/cooldowns", "", false))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"gemini"`) {
		t.Fatalf("GET /cooldowns = %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/pool/cooldowns/clear", `{"provider_id":"gemini","quota_group":"proj-1"}`, true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cleared":1`) {
		t.Fatalf("POST /cooldowns/clear = %d: %s", rec.Code, rec.Body.String())
	}

	// GET/PUT /api/hub/pool/resilience
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPut, "/api/hub/pool/resilience", `{"base_cooldown_sec":42,"cb_failure_threshold":4}`, true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"base_cooldown_sec":42`) {
		t.Fatalf("PUT /resilience = %d: %s", rec.Code, rec.Body.String())
	}
	if store.Snapshot().Hub.SharedPool.Resilience == nil || store.Snapshot().Hub.SharedPool.Resilience.BaseCooldownSec != 42 {
		t.Fatalf("resilience not persisted to ConfigStore: %+v", store.Snapshot().Hub.SharedPool.Resilience)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/hub/pool/resilience", "", false))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"base_cooldown_sec":42`) {
		t.Fatalf("GET /resilience = %d: %s", rec.Code, rec.Body.String())
	}

	// POST /api/hub/config/reload resyncs PoolAdminBackend.
	beforeSync := pool.syncCalls
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/config/reload", `{}`, true))
	if rec.Code != http.StatusOK || pool.syncCalls <= beforeSync {
		t.Fatalf("config reload did not resync PoolAdminBackend: code=%d syncCalls=%d->%d", rec.Code, beforeSync, pool.syncCalls)
	}
}

func TestPutPoolProxiesRejectsInvalidSchemeBeforePersist(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{{ID: "px-keep", Name: "Keep", URL: "http://10.0.0.9:8080", Enabled: true}},
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}

	pool := &stubPoolBackend{}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:42101"
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookie := loginRec.Result().Cookies()[0]
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &sess)

	putReq := httptest.NewRequest(http.MethodPut, "/api/hub/pool/proxies", strings.NewReader(`{"proxies":[{"id":"px-bad","url":"ftp://10.0.0.5:21"}]}`))
	putReq.RemoteAddr = "127.0.0.1:42102"
	putReq.AddCookie(cookie)
	putReq.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, putReq)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unsupported proxy scheme = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"invalid_proxy"`) {
		t.Fatalf("PUT unsupported proxy scheme error code = %s, want invalid_proxy", rec.Body.String())
	}
	if pool.updateCalls != 0 {
		t.Fatalf("invalid proxy scheme reached PoolAdminBackend.UpdateProxies %d times, want 0", pool.updateCalls)
	}
	snap := store.Snapshot()
	if snap.Hub.SharedPool == nil || len(snap.Hub.SharedPool.Proxies) != 1 || snap.Hub.SharedPool.Proxies[0].ID != "px-keep" {
		t.Fatalf("rejected proxy scheme must not persist: %+v", snap.Hub.SharedPool)
	}
}

func TestPoolProxiesRedactsLastErrorCredentials(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}

	// Transport errors embedding proxy userinfo, including a password with a
	// literal "@" that must not leave a visible tail behind.
	leakURL := "http://alice:pa@ss@127.0.0.1:9999"
	pool := &stubPoolBackend{proxies: []PoolProxyView{{
		ID:                  "px-leak",
		Name:                "Leak",
		URL:                 "http://***@127.0.0.1:9999",
		MaskedURL:           "http://***@127.0.0.1:9999",
		Kind:                "rotating",
		Type:                "rotating",
		Enabled:             true,
		ConsecutiveFailures: 2,
		LastError:           `proxyconnect tcp: Get "` + leakURL + `/probe": dial 127.0.0.1:9999 refused; rotate socks5://bob:supersecret@10.0.0.9:1080 next`,
	}}}

	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:42201"
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookie := loginRec.Result().Cookies()[0]

	getReq := httptest.NewRequest(http.MethodGet, "/api/hub/pool/proxies", nil)
	getReq.RemoteAddr = "127.0.0.1:42202"
	getReq.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, getReq)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/hub/pool/proxies = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, leaked := range []string{"alice", "pa@ss", "supersecret", "bob"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("GET /api/hub/pool/proxies leaked proxy credential %q: %s", leaked, body)
		}
	}
	if !strings.Contains(body, "***@127.0.0.1:9999") || !strings.Contains(body, "***@10.0.0.9:1080") {
		t.Fatalf("expected both userinfos redacted in last_error, got %s", body)
	}

	var payload struct {
		Proxies []PoolProxyView `json:"proxies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode proxies payload: %v", err)
	}
	if len(payload.Proxies) != 1 || payload.Proxies[0].LastError == "" {
		t.Fatalf("expected one proxy with sanitized last_error, got %+v", payload.Proxies)
	}
	for _, leaked := range []string{"pa@ss", "supersecret", "alice:"} {
		if strings.Contains(payload.Proxies[0].LastError, leaked) {
			t.Fatalf("last_error still holds credentials (%q): %q", leaked, payload.Proxies[0].LastError)
		}
	}
}

// TestPutPoolResilienceRejectsOutOfRangeThresholds pins the upper bounds: a
// huge seconds/steps value would overflow the derived time.Duration, so the
// admin handler must reject it before persisting.
func TestPutPoolResilienceRejectsOutOfRangeThresholds(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	pool := &stubPoolBackend{resilience: SharedResilienceConfig{BaseCooldownSec: 15, MaxBackoffSteps: 5, RetryAfterMaxSec: 300, AuthFailureThreshold: 2, CBFailureThreshold: 5, CBResetSec: 60, RecoveryProbeSec: 60}}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:43001"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0]
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sess)
	putResilience := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/hub/pool/resilience", bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:43002"
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		return out
	}

	before := pool.Resilience()
	for _, field := range []string{
		`"max_backoff_steps":999999999`,
		`"base_cooldown_sec":999999999`,
		`"retry_after_max_sec":999999999`,
		`"cb_reset_sec":999999999`,
		`"recovery_probe_sec":999999999`,
		`"auth_failure_threshold":999999999`,
		`"cb_failure_threshold":999999999`,
	} {
		rec := putResilience(`{` + field + `}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT /resilience %s = %d: %s, want 400", field, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid_resilience") {
			t.Fatalf("PUT /resilience %s body = %s, want invalid_resilience", field, rec.Body.String())
		}
	}
	if after := pool.Resilience(); after != before {
		t.Fatalf("out-of-range update mutated the pool config: before=%+v after=%+v", before, after)
	}

	rec = putResilience(`{"max_backoff_steps":30,"base_cooldown_sec":86400,"retry_after_max_sec":86400,"cb_reset_sec":86400,"recovery_probe_sec":3600,"auth_failure_threshold":100,"cb_failure_threshold":100}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("boundary PUT /resilience = %d: %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestHubPoolAssignProxies(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}

	pool := &stubPoolBackend{
		proxies: []PoolProxyView{
			{
				ID:                 "px-1",
				Name:               "Proxy 1",
				URL:                "socks5://u1:SuperPoolSecret99@10.0.0.5:1080",
				MaskedURL:          "socks5://***@10.0.0.5:1080",
				Kind:               "static",
				Enabled:            true,
				AssignedCount:      1,
				AssignedByProvider: map[string]int{"gemini": 1},
			},
			{
				ID:        "px-2",
				Name:      "Proxy 2",
				URL:       "http://10.0.0.6:8080",
				MaskedURL: "http://10.0.0.6:8080",
				Kind:      "static",
				Enabled:   true,
			},
		},
	}

	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:44001"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0]
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sess)

	postAssign := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/assign", bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:44002"
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		return out
	}

	// IncludesAssignedCounts on GET /api/hub/pool/proxies.
	getReq := httptest.NewRequest(http.MethodGet, "/api/hub/pool/proxies", nil)
	getReq.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, getReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /proxies = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Proxies []PoolProxyView `json:"proxies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Proxies) != 2 || listResp.Proxies[0].AssignedCount != 1 || listResp.Proxies[0].AssignedByProvider["gemini"] != 1 {
		t.Fatalf("GET /proxies missing assigned counts: %+v", listResp.Proxies)
	}

	// RejectsUnknownModeOrEmptyTargets.
	rec = postAssign(`{"mode":"invalid","targets":[{"provider_id":"gemini","account_id":"1"}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode = %d, want 400", rec.Code)
	}
	rec = postAssign(`{"mode":"balanced","targets":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty targets = %d, want 400", rec.Code)
	}

	// DryRunDoesNotMutate.
	rec = postAssign(`{"mode":"balanced","dry_run":true,"targets":[{"provider_id":"gemini","account_id":"1"},{"provider_id":"claude","account_id":"a@example.com"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("dry_run assign = %d: %s", rec.Code, rec.Body.String())
	}
	if pool.applyCalls != 0 {
		t.Fatalf("dry_run mutated pool: applyCalls=%d, want 0", pool.applyCalls)
	}
	if strings.Contains(rec.Body.String(), "SuperPoolSecret99") {
		t.Fatalf("dry_run response leaked proxy password: %s", rec.Body.String())
	}

	// AppliesAndReturnsRedactedProxies.
	rec = postAssign(`{"mode":"balanced","targets":[{"provider_id":"gemini","account_id":"1"},{"provider_id":"claude","account_id":"a@example.com"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("apply assign = %d: %s", rec.Code, rec.Body.String())
	}
	if pool.applyCalls != 1 {
		t.Fatalf("applyCalls=%d, want 1", pool.applyCalls)
	}
	if strings.Contains(rec.Body.String(), "SuperPoolSecret99") {
		t.Fatalf("apply response leaked proxy password: %s", rec.Body.String())
	}
	var assignResp ProxyAssignResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &assignResp); err != nil {
		t.Fatal(err)
	}
	if !assignResp.Applied || assignResp.AppliedCount != 2 {
		t.Fatalf("unexpected assign response: %+v", assignResp)
	}
}

func loginPoolTestAdmin(t *testing.T, h http.Handler) (*http.Cookie, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	req.RemoteAddr = "127.0.0.1:45001"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sess)
	return rec.Result().Cookies()[0], sess.CSRFToken
}

func TestPoolResilienceBooleanFlagsRoundTripAndDefaults(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	pool := &stubPoolBackend{}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	// GET defaults nil bools to true.
	getReq := httptest.NewRequest(http.MethodGet, "/api/hub/pool/resilience", nil)
	getReq.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, getReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /resilience = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		AutoPauseProxy       *bool `json:"auto_pause_proxy"`
		SingleFlightRecovery *bool `json:"single_flight_recovery"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.AutoPauseProxy == nil || !*got.AutoPauseProxy || got.SingleFlightRecovery == nil || !*got.SingleFlightRecovery {
		t.Fatalf("expected default true booleans, got %s", rec.Body.String())
	}

	// PUT false persists both to ConfigStore and live pool, and GET returns false.
	putReq := httptest.NewRequest(http.MethodPut, "/api/hub/pool/resilience", strings.NewReader(`{"auto_pause_proxy":false,"single_flight_recovery":false}`))
	putReq.AddCookie(cookie)
	putReq.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, putReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /resilience = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.AutoPauseProxy == nil || *got.AutoPauseProxy || got.SingleFlightRecovery == nil || *got.SingleFlightRecovery {
		t.Fatalf("expected PUT false preserved in response, got %s", rec.Body.String())
	}
	stored := store.Snapshot().Hub.SharedPool.Resilience
	if stored == nil || stored.AutoPauseProxy == nil || *stored.AutoPauseProxy || stored.SingleFlightRecovery == nil || *stored.SingleFlightRecovery {
		t.Fatalf("expected false booleans persisted in ConfigStore, got %+v", stored)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, getReq)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.AutoPauseProxy == nil || *got.AutoPauseProxy || got.SingleFlightRecovery == nil || *got.SingleFlightRecovery {
		t.Fatalf("expected GET after PUT to return false booleans, got %s", rec.Body.String())
	}
}

func TestPoolProbeAndUpdateErrorsSanitizedAndNormalized(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	probedAt := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	pool := &stubPoolBackend{
		proxies: []PoolProxyView{{
			ID:           "px-1",
			Name:         "P1",
			URL:          "http://user:ProbePass99@10.0.0.1:8080",
			Kind:         "static",
			Enabled:      true,
			LastProbedAt: &probedAt,
			LastError:    "dial http://user:ProbePass99@10.0.0.1:8080 failed",
		}},
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	// Probe success normalizes Type, LastCheckedAt, and sanitizes LastError.
	probeReq := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/probe", strings.NewReader(`{}`))
	probeReq.AddCookie(cookie)
	probeReq.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, probeReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("probe = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ProbePass99") {
		t.Fatalf("probe response leaked credentials: %s", rec.Body.String())
	}
	var probeResp struct {
		Proxies []PoolProxyView `json:"proxies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &probeResp); err != nil {
		t.Fatal(err)
	}
	if len(probeResp.Proxies) != 1 || probeResp.Proxies[0].Type != "static" || probeResp.Proxies[0].LastCheckedAt == "" {
		t.Fatalf("probe response missing normalized Type/LastCheckedAt: %+v", probeResp.Proxies)
	}

	// Probe error sanitizes credentials.
	pool.probeProxiesErr = errors.New("probe failed via http://bob:SecretProbeErr@10.0.0.2:8080")
	probeReq = httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/probe", strings.NewReader(`{}`))
	probeReq.AddCookie(cookie)
	probeReq.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, probeReq)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "SecretProbeErr") {
		t.Fatalf("probe error = %d body=%s, must be 502 without credentials", rec.Code, rec.Body.String())
	}
}

func TestPutPoolProxiesAndResilienceRollbackOnPoolFailure(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{{ID: "px-orig", Name: "Orig", URL: "http://orig:OrigSecret@10.0.0.1:8080", Enabled: true}},
				Resilience: &SharedResilienceConfig{
					BaseCooldownSec: 20, MaxBackoffSteps: 4, RetryAfterMaxSec: 120,
					AuthFailureThreshold: 2, CBFailureThreshold: 5, CBResetSec: 60, RecoveryProbeSec: 60,
				},
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	pool := &stubPoolBackend{
		updateProxiesErr:    errors.New("transport rejected http://bad:LeakBadPass@10.0.0.9:8080"),
		updateResilienceErr: errors.New("pool closed"),
		secrets:             []string{"pool-only-secret-xyz"},
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	// PUT proxies fails in live pool -> ConfigStore MUST roll back to px-orig and error MUST be sanitized.
	req := httptest.NewRequest(http.MethodPut, "/api/hub/pool/proxies", strings.NewReader(`{"proxies":[{"id":"px-new","url":"http://bad:LeakBadPass@10.0.0.9:8080"}]}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT proxies on pool error = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "LeakBadPass") {
		t.Fatalf("PUT proxies error leaked credential: %s", rec.Body.String())
	}
	snap := store.Snapshot()
	if snap.Hub.SharedPool == nil || len(snap.Hub.SharedPool.Proxies) != 1 || snap.Hub.SharedPool.Proxies[0].ID != "px-orig" {
		t.Fatalf("ConfigStore proxies did not roll back after pool error: %+v", snap.Hub.SharedPool)
	}

	// PUT resilience fails in live pool -> ConfigStore MUST roll back to BaseCooldownSec=20.
	req = httptest.NewRequest(http.MethodPut, "/api/hub/pool/resilience", strings.NewReader(`{"base_cooldown_sec":99}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT resilience on pool error = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if got := store.Snapshot().Hub.SharedPool.Resilience.BaseCooldownSec; got != 20 {
		t.Fatalf("ConfigStore resilience did not roll back: BaseCooldownSec=%d, want 20", got)
	}

	// A4: Mutating keys / settings / tunnel must NOT clobber s.pool.Secrets() from redactor.
	srv.refreshAllSecrets()
	if scrubbed := redactor.Scrub("leaked pool-only-secret-xyz"); strings.Contains(scrubbed, "pool-only-secret-xyz") {
		t.Fatalf("pool secret not registered initially: %q", scrubbed)
	}
	createKeyReq := httptest.NewRequest(http.MethodPost, "/api/hub/api-keys", strings.NewReader(`{"name":"test-key","scopes":["*"]}`))
	createKeyReq.AddCookie(cookie)
	createKeyReq.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, createKeyReq)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/hub/keys = %d: %s", rec.Code, rec.Body.String())
	}
	if scrubbed := redactor.Scrub("leaked pool-only-secret-xyz"); strings.Contains(scrubbed, "pool-only-secret-xyz") {
		t.Fatalf("handleCreateKey clobbered s.pool.Secrets() from redactor: %q", scrubbed)
	}

	putSettingsReq := httptest.NewRequest(http.MethodPut, "/api/hub/settings", strings.NewReader(`{"public_gateway_url":"https://gw.example.com"}`))
	putSettingsReq.AddCookie(cookie)
	putSettingsReq.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, putSettingsReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/hub/settings = %d: %s", rec.Code, rec.Body.String())
	}
	if scrubbed := redactor.Scrub("leaked pool-only-secret-xyz"); strings.Contains(scrubbed, "pool-only-secret-xyz") {
		t.Fatalf("handlePutSettings clobbered s.pool.Secrets() from redactor: %q", scrubbed)
	}
}

func setPoolTestOpenCodeReload(srv *AdminServer) {
	srv.providerAdmins["opencode"] = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

func TestHubPoolProxySyncWithOpenCode(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{
					{ID: "px-existing", Name: "Existing", URL: "socks5://u:SecretOne@10.0.0.1:1080", Enabled: true},
				},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {
				Enabled: true,
				Config:  json.RawMessage(`{"listen":"127.0.0.1:8080","proxies":["http://u2:SecretTwo@10.0.0.2:8080","direct","socks5://10.0.0.3:1080"]}`),
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	pool := &stubPoolBackend{}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	// Sync FROM opencode -> shared pool.
	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/from-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync from opencode = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SecretTwo") {
		t.Fatalf("sync from opencode leaked secret: %s", rec.Body.String())
	}
	var syncFromResp struct {
		Imported int             `json:"imported"`
		Skipped  int             `json:"skipped"`
		Proxies  []PoolProxyView `json:"proxies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncFromResp); err != nil {
		t.Fatal(err)
	}
	if syncFromResp.Imported != 2 || syncFromResp.Skipped != 1 || len(syncFromResp.Proxies) != 3 {
		t.Fatalf("unexpected sync from opencode response: %+v", syncFromResp)
	}

	// Syncing again must count already-present URLs as skipped.
	req = httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/from-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("second sync from opencode = %d: %s", rec.Code, rec.Body.String())
	}
	var syncAgainResp struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncAgainResp); err != nil {
		t.Fatal(err)
	}
	if syncAgainResp.Imported != 0 || syncAgainResp.Skipped != 3 {
		t.Fatalf("second sync from opencode = %+v, want imported 0 and skipped 3", syncAgainResp)
	}

	// Sync TO opencode -> shared pool (only enabled proxies).
	setPoolTestOpenCodeReload(srv)
	req = httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync to opencode = %d: %s", rec.Code, rec.Body.String())
	}
	var syncToResp struct {
		Synced int `json:"synced"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncToResp); err != nil {
		t.Fatal(err)
	}
	if syncToResp.Synced != 3 {
		t.Fatalf("sync to opencode synced = %d, want 3", syncToResp.Synced)
	}
	entry, ok := store.ProviderEntry("opencode")
	if !ok {
		t.Fatal("opencode provider entry missing")
	}
	var rawCfg struct {
		Listen  string   `json:"listen"`
		Proxies []string `json:"proxies"`
	}
	if err := json.Unmarshal(entry.Config, &rawCfg); err != nil {
		t.Fatal(err)
	}
	if rawCfg.Listen != "127.0.0.1:8080" {
		t.Fatalf("sync to opencode lost unrelated field listen=%q", rawCfg.Listen)
	}
	if len(rawCfg.Proxies) != 3 || !strings.Contains(rawCfg.Proxies[0], "SecretOne") {
		t.Fatalf("unexpected opencode proxies after sync: %+v", rawCfg.Proxies)
	}
}

func TestRevealPoolProxiesRequiresPasswordAndReturnsRawURLs(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{{ID: "px-orig", Name: "Orig", URL: "http://orig:OrigSecret@10.0.0.1:8080", Enabled: true}},
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     &stubPoolBackend{},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/reveal", strings.NewReader(`{"password":"wrong","ids":["px-orig"]}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "OrigSecret") {
		t.Fatalf("reveal with wrong password = %d body=%s, want 403 without secret", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/reveal", strings.NewReader(`{"password":"correct-horse-battery","ids":["px-orig"]}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reveal with password = %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("reveal Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	var resp struct {
		Proxies []struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"proxies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Proxies) != 1 || resp.Proxies[0].ID != "px-orig" || resp.Proxies[0].URL != "http://orig:OrigSecret@10.0.0.1:8080" {
		t.Fatalf("unexpected reveal response: %+v", resp.Proxies)
	}
}

func TestHubPoolProxySyncFromOpenCodeRollbackOnPoolFailure(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{
					{ID: "px-existing", Name: "Existing", URL: "socks5://u:SecretOne@10.0.0.1:1080", Enabled: true},
				},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {
				Enabled: true,
				Config:  json.RawMessage(`{"listen":"127.0.0.1:8080","proxies":["http://u2:SecretTwo@10.0.0.2:8080"]}`),
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	pool := &stubPoolBackend{updateProxiesErr: errors.New("pool rejected http://u2:SecretTwo@10.0.0.2:8080")}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/from-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("sync from opencode on pool error = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SecretTwo") {
		t.Fatalf("sync error leaked credential: %s", rec.Body.String())
	}
	snap := store.Snapshot()
	if snap.Hub.SharedPool == nil || len(snap.Hub.SharedPool.Proxies) != 1 || snap.Hub.SharedPool.Proxies[0].ID != "px-existing" {
		t.Fatalf("ConfigStore proxies did not roll back after pool error: %+v", snap.Hub.SharedPool)
	}
	if scrubbed := redactor.Scrub("leaked SecretTwo"); strings.Contains(scrubbed, "SecretTwo") {
		t.Fatalf("redactor still contains rejected proxy secret after rollback: %q", scrubbed)
	}
}

func TestHubPoolProxySyncWithOpenCodeAcceptsJSONCConfig(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {
				Enabled: true,
				// JSONC comments both line and block style.
				Config: json.RawMessage("{/* comment */\n  \"listen\": \"127.0.0.1:8080\",\n  // proxy list\n  \"proxies\": [\"http://u2:SecretTwo@10.0.0.2:8080\"]\n}"),
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	pool := &stubPoolBackend{}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/from-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync from opencode with JSONC = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	setPoolTestOpenCodeReload(srv)
	req = httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync to opencode with JSONC = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	entry, ok := store.ProviderEntry("opencode")
	if !ok {
		t.Fatal("opencode provider entry missing")
	}
	var rawCfg struct {
		Listen  string   `json:"listen"`
		Proxies []string `json:"proxies"`
	}
	if err := json.Unmarshal(entry.Config, &rawCfg); err != nil {
		t.Fatal(err)
	}
	if rawCfg.Listen != "127.0.0.1:8080" || len(rawCfg.Proxies) != 1 {
		t.Fatalf("unexpected opencode config after JSONC sync: %+v", rawCfg)
	}
}

func TestHubPoolProxySyncToOpenCodeSkipsPausedDisabledAndDuplicateURLs(t *testing.T) {
	redactor := security.NewRedactor()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{
					{ID: "px-enabled", URL: "http://u:SecretOn@10.0.0.1:8080", Enabled: true},
					{ID: "px-dup", URL: "http://u:SecretOn@10.0.0.1:8080", Enabled: true},
					{ID: "px-paused", URL: "http://u:SecretPaused@10.0.0.2:8080", Enabled: true, Paused: true},
					{ID: "px-disabled", URL: "http://u:SecretOff@10.0.0.3:8080", Enabled: false},
				},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{"listen":"127.0.0.1:8080"}`)},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     &stubPoolBackend{},
	})
	if err != nil {
		t.Fatal(err)
	}
	setPoolTestOpenCodeReload(srv)
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync to opencode = %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Synced  int `json:"synced"`
		Skipped int `json:"skipped"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Synced != 1 || resp.Skipped != 3 {
		t.Fatalf("sync to opencode = %+v, want 1 synced and 3 skipped", resp)
	}
	if err := store.SaveProviderConfig("opencode", json.RawMessage(`null`)); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync into null config = %d: %s", rec.Code, rec.Body.String())
	}
	entry, _ := store.ProviderEntry("opencode")
	var got struct {
		Proxies []string `json:"proxies"`
	}
	if err := json.Unmarshal(entry.Config, &got); err != nil || len(got.Proxies) != 1 {
		t.Fatalf("expected one persisted proxy in initialized config; decode error: %v", err)
	}
	if len(got.Proxies) != 1 || got.Proxies[0] != "http://u:SecretOn@10.0.0.1:8080" {
		t.Fatalf("expected deduplicated persisted proxy URL, got %+v", got.Proxies)
	}
}

func TestHubPoolProxySyncToOpenCodeReportsReloadRejection(t *testing.T) {
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool:    &SharedPoolConfig{Proxies: []SharedProxyConfig{{ID: "px-one", URL: "http://127.0.0.1:8080", Enabled: true}}},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{"proxies":[]}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewAdminServer(AdminServerOptions{Store: store, Registry: NewRegistry(), Auth: NewAuthManager(store, nil), Keys: NewKeyStore(store), Pool: &stubPoolBackend{}})
	if err != nil {
		t.Fatal(err)
	}
	srv.providerAdmins["opencode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/providers/opencode/config/reload" {
			t.Errorf("unexpected reload request: %s %s", r.Method, r.URL.Path)
		}
		http.Error(w, "reload rejected", http.StatusBadRequest)
	})
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)
	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "configuration was saved") {
		t.Fatalf("sync must report saved configuration and failed reload: status=%d body=%s", rec.Code, rec.Body.String())
	}
	entry, _ := store.ProviderEntry("opencode")
	if !strings.Contains(string(entry.Config), "http://127.0.0.1:8080") {
		t.Fatal("expected partial-success response to accurately describe saved configuration")
	}
}

func TestHubPoolProxySyncToOpenCodeReportsMissingReloadHandler(t *testing.T) {
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{Auth: AuthConfig{Username: "admin", Password: "correct-horse-battery"}},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{"proxies":[]}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewAdminServer(AdminServerOptions{Store: store, Registry: NewRegistry(), Auth: NewAuthManager(store, nil), Keys: NewKeyStore(store)})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)
	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "configuration was saved") {
		t.Fatalf("missing reload handler must report partial success: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHubConfigReloadSurfacesSanitizedPoolSyncWarning(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth: AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{{ID: "px-1", Name: "Proxy 1", URL: "http://u:reload-secret-pw@10.0.0.1:8080", Enabled: true}},
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	pool := &stubPoolBackend{updateProxiesErr: errors.New("sync failed for http://u:reload-secret-pw@10.0.0.1:8080")}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)
	req := httptest.NewRequest(http.MethodPost, "/api/hub/config/reload", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	warn, _ := body["pool_sync_warning"].(string)
	if warn == "" {
		t.Fatalf("expected non-empty pool_sync_warning, got body=%s", rec.Body.String())
	}
	if strings.Contains(warn, "reload-secret-pw") {
		t.Fatalf("pool_sync_warning leaked proxy password: %q", warn)
	}
}

func TestHubPoolProxySyncFromOpenCodeDeduplicatesSocks5AndSocks5h(t *testing.T) {
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth: AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{{ID: "px-1", Name: "Socks 1", URL: "socks5://127.0.0.1:1080", Enabled: true}},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {
				Enabled: true,
				Config:  json.RawMessage(`{"proxies":["socks5h://127.0.0.1:1080","pool+socks5://127.0.0.1:1080#pool","http://127.0.0.1:1081"]}`),
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     &stubPoolBackend{},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)
	req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/from-opencode", strings.NewReader(`{}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync/from-opencode status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Imported != 1 || body.Skipped != 2 {
		t.Fatalf("got imported=%d skipped=%d, want imported=1 skipped=2 (%s)", body.Imported, body.Skipped, rec.Body.String())
	}
}

func TestHubPoolProxyTrashPersistsAndSkipsSyncToOpenCode(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth: AuthConfig{Username: "admin", Password: "correct-horse-battery"},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {
				Enabled: true,
				Config:  json.RawMessage(`{"proxies":[]}`),
			},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	reloaded := false
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     &stubPoolBackend{},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.providerAdmins["opencode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/providers/opencode/config/reload" {
			reloaded = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"restart_required":false}`))
			return
		}
		http.NotFound(w, r)
	})
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	putBody := `{"proxies":[` +
		`{"id":"px-active","name":"Active","url":"http://u1:ActiveSecret1@10.0.0.1:8080","enabled":true},` +
		`{"id":"px-trash","name":"Trashed","url":"http://u2:TrashedSecret2@10.0.0.2:8080","enabled":true,"trashed":true}` +
		`]}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/hub/pool/proxies", strings.NewReader(putBody))
	putReq.AddCookie(cookie)
	putReq.Header.Set("X-CSRF-Token", csrf)
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/hub/pool/proxies = %d: %s", putRec.Code, putRec.Body.String())
	}
	if strings.Contains(putRec.Body.String(), "TrashedSecret2") {
		t.Fatalf("PUT leaked trashed proxy credentials: %s", putRec.Body.String())
	}
	if scrubbed := redactor.Scrub("leak TrashedSecret2"); strings.Contains(scrubbed, "TrashedSecret2") {
		t.Fatalf("redactor failed to keep trashed proxy secret scrubbed: %q", scrubbed)
	}
	snap := store.Snapshot()
	if snap.Hub.SharedPool == nil || len(snap.Hub.SharedPool.Proxies) != 2 {
		t.Fatalf("expected 2 persisted proxies, got %+v", snap.Hub.SharedPool)
	}
	trashedCfg := snap.Hub.SharedPool.Proxies[1]
	if !trashedCfg.Trashed || trashedCfg.Enabled || trashedCfg.TrashedAt == "" {
		t.Fatalf("trashed proxy must be stored disabled with TrashedAt set: %+v", trashedCfg)
	}

	syncReq := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", strings.NewReader(`{}`))
	syncReq.AddCookie(cookie)
	syncReq.Header.Set("X-CSRF-Token", csrf)
	syncRec := httptest.NewRecorder()
	h.ServeHTTP(syncRec, syncReq)
	if syncRec.Code != http.StatusOK {
		t.Fatalf("sync/to-opencode = %d: %s", syncRec.Code, syncRec.Body.String())
	}
	if !reloaded {
		t.Fatal("expected opencode reload callback to run")
	}
	entry, _ := store.ProviderEntry("opencode")
	rawOC := string(entry.Config)
	if !strings.Contains(rawOC, "10.0.0.1:8080") {
		t.Fatalf("active proxy missing from opencode config: %s", rawOC)
	}
	if strings.Contains(rawOC, "10.0.0.2:8080") {
		t.Fatalf("trashed proxy must NOT be synced to opencode: %s", rawOC)
	}
}
