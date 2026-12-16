package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"unified2api/internal/compression"
	"unified2api/internal/security"
)

type compressionAdminHarness struct {
	dir     string
	store   *ConfigStore
	keys    *KeyStore
	compSvc *compression.Service
	srv     *AdminServer
	handler http.Handler
	cookie  *http.Cookie
	csrf    string
}

func newCompressionAdminHarness(t *testing.T, withService bool, initialComp *compression.Config) *compressionAdminHarness {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:       dir,
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery", SessionTTLMinutes: 120},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			Compression:   compression.CloneConfig(initialComp),
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	reg := NewRegistry()
	if err := reg.Register(&mockGatewayProvider{
		id:      "opencode",
		name:    "OpenCode",
		enabled: true,
		models:  []ProviderModel{{ID: "gpt-5", Provider: "opencode"}},
		handles: map[string]bool{"gpt-5": true},
	}); err != nil {
		t.Fatalf("register mock provider: %v", err)
	}

	var compSvc *compression.Service
	if withService {
		compSvc, err = compression.NewService(store.DataDir(), store.CompressionConfig, nil)
		if err != nil {
			t.Fatalf("compression.NewService: %v", err)
		}
		t.Cleanup(func() {
			_ = compSvc.Close()
		})
	}

	keys := NewKeyStore(store)
	srv, err := NewAdminServer(AdminServerOptions{
		Store:       store,
		Registry:    reg,
		Auth:        NewAuthManager(store, nil),
		Keys:        keys,
		Compression: compSvc,
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}

	h := srv.Handler()
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:44001"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("admin login returned no session cookie")
	}
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode login session: %v", err)
	}
	if sess.CSRFToken == "" {
		t.Fatal("admin login returned empty CSRF token")
	}

	return &compressionAdminHarness{
		dir:     dir,
		store:   store,
		keys:    keys,
		compSvc: compSvc,
		srv:     srv,
		handler: h,
		cookie:  cookies[0],
		csrf:    sess.CSRFToken,
	}
}

func (h *compressionAdminHarness) do(method, target, body string, authed, withCSRF bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	req.RemoteAddr = "127.0.0.1:44002"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if authed {
		req.AddCookie(h.cookie)
	}
	if withCSRF {
		req.Header.Set("X-CSRF-Token", h.csrf)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func TestAdminCompression_AuthAndCSRFEnforced(t *testing.T) {
	h := newCompressionAdminHarness(t, true, nil)

	getRoutes := []string{
		"/api/hub/compression/settings",
		"/api/hub/compression/combos",
		"/api/hub/compression/caveman/rules",
		"/api/hub/compression/rtk/filters",
		"/api/hub/compression/rtk/discover",
		"/api/hub/compression/rtk/learn?command=git+status",
		"/api/hub/compression/rtk/raw-output/0123456789abcdef01234567",
		"/api/hub/compression/analytics",
		"/api/hub/compression/logs",
	}
	for _, route := range getRoutes {
		rec := h.do(http.MethodGet, route, "", false, false)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth GET %s = %d, want 401 (body=%s)", route, rec.Code, rec.Body.String())
		}
	}

	writeRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPut, "/api/hub/compression/settings", `{"enabled":true}`},
		{http.MethodPost, "/api/hub/compression/combos", `{"name":"x","pipeline":[{"engine":"lite"}]}`},
		{http.MethodPut, "/api/hub/compression/combos/safe-lossless", `{"name":"x","pipeline":[{"engine":"lite"}]}`},
		{http.MethodDelete, "/api/hub/compression/combos/safe-lossless", ""},
		{http.MethodPost, "/api/hub/compression/combos/safe-lossless/activate", `{}`},
		{http.MethodPost, "/api/hub/compression/rtk/test", `{"text":"hello"}`},
		{http.MethodPost, "/api/hub/compression/rtk/import", `{"action":"validate","content":"schema_version = 1"}`},
		{http.MethodPost, "/api/hub/compression/preview", `{"text":"hello"}`},
		{http.MethodPost, "/api/hub/compression/compare", `{"text":"hello"}`},
		{http.MethodDelete, "/api/hub/compression/logs", ""},
	}
	for _, tc := range writeRoutes {
		// Unauthenticated -> 401
		rec := h.do(tc.method, tc.path, tc.body, false, false)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
		// Authenticated without CSRF -> 403
		rec = h.do(tc.method, tc.path, tc.body, true, false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("no-CSRF %s %s = %d, want 403 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Nil compression service must return 503 cleanly on every route (never panic).
	nilH := newCompressionAdminHarness(t, false, nil)
	for _, route := range getRoutes {
		rec := nilH.do(http.MethodGet, route, "", true, false)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil-service GET %s = %d, want 503 (body=%s)", route, rec.Code, rec.Body.String())
		}
	}
	for _, tc := range writeRoutes {
		rec := nilH.do(tc.method, tc.path, tc.body, true, true)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil-service %s %s = %d, want 503 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Body-size caps return 413 Request Entity Too Large.
	smallOversized := `{"exclusions":["` + strings.Repeat("a", (256<<10)+64) + `"]}`
	rec := h.do(http.MethodPut, "/api/hub/compression/settings", smallOversized, true, true)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized PUT /settings = %d, want 413", rec.Code)
	}
	rec = h.do(http.MethodPost, "/api/hub/compression/combos", smallOversized, true, true)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST /combos = %d, want 413", rec.Code)
	}
	largeOversized := `{"text":"` + strings.Repeat("x", (1<<20)+64) + `"}`
	for _, p := range []string{
		"/api/hub/compression/preview",
		"/api/hub/compression/compare",
		"/api/hub/compression/rtk/test",
		"/api/hub/compression/rtk/import",
	} {
		rec = h.do(http.MethodPost, p, largeOversized, true, true)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized POST %s = %d, want 413", p, rec.Code)
		}
	}
}

func TestAdminCompression_SettingsRoundTripAllGuardrails(t *testing.T) {
	h := newCompressionAdminHarness(t, true, nil)

	// 1. GET default settings returns effective config, engines, effective_pipeline, output_styles (non-null slices).
	rec := h.do(http.MethodGet, "/api/hub/compression/settings", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d: %s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /settings Cache-Control = %q, want no-store", cc)
	}
	var got struct {
		Config            compression.Config            `json:"config"`
		Engines           []compression.EngineMeta      `json:"engines"`
		EffectivePipeline []compression.PipelineStep    `json:"effective_pipeline"`
		OutputStyles      []compression.OutputStyleMeta `json:"output_styles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal GET /settings: %v", err)
	}
	if got.Config.Enabled {
		t.Fatalf("expected default Enabled=false")
	}
	if got.Config.ActiveComboID != "safe-lossless" {
		t.Fatalf("default ActiveComboID = %q, want safe-lossless", got.Config.ActiveComboID)
	}
	if !got.Config.Guardrails.RiskGate.Enabled || !got.Config.Guardrails.FidelityGate.Enabled || !got.Config.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("expected default-true guardrails, got %+v", got.Config.Guardrails)
	}
	if len(got.Engines) != 8 {
		t.Fatalf("len(engines) = %d, want 8", len(got.Engines))
	}
	if len(got.EffectivePipeline) == 0 {
		t.Fatalf("expected non-empty effective_pipeline")
	}
	if len(got.OutputStyles) == 0 {
		t.Fatalf("expected non-empty output_styles")
	}

	// 2. Unknown fields rejected with 400.
	rec = h.do(http.MethodPut, "/api/hub/compression/settings", `{"enabled":true,"unknown_setting":123}`, true, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field PUT /settings = %d, want 400", rec.Code)
	}

	// 3. Unknown active_combo_id rejected with 400.
	rec = h.do(http.MethodPut, "/api/hub/compression/settings", `{"enabled":true,"active_combo_id":"missing-combo"}`, true, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown active_combo_id PUT /settings = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	// 4. Partial PUT preserves default-true guardrails.
	rec = h.do(http.MethodPut, "/api/hub/compression/settings", `{"enabled":true}`, true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("partial PUT /settings = %d: %s", rec.Code, rec.Body.String())
	}
	var partialResp struct {
		Config compression.Config `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &partialResp); err != nil {
		t.Fatalf("unmarshal partial PUT: %v", err)
	}
	if !partialResp.Config.Enabled || !partialResp.Config.Guardrails.RiskGate.Enabled || !partialResp.Config.Guardrails.FidelityGate.Enabled || !partialResp.Config.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("partial PUT failed to preserve default-true guardrails: %+v", partialResp.Config)
	}

	// 5. Full round-trip modifying EVERY guardrail, budget, output style, caveman, RTK, and active_combo_id.
	full := compression.DefaultConfig()
	full.Enabled = true
	full.DefaultMode = compression.ModeStacked
	full.ActiveComboID = "coding-agent"
	full.AutoTriggerTokens = 4096
	full.AutoTriggerMode = compression.ModeStandard
	full.CacheMinutes = 15
	full.PreserveSystemPromptMode = compression.PreserveSystemWhenNoCache
	full.AllowRequestHeaderOverride = false
	full.Exclusions = []string{"OpenCode/legacy-*"}
	full.Guardrails.RiskGate.Enabled = false
	full.Guardrails.FidelityGate.Enabled = false
	full.Guardrails.FidelityGate.MinPreservedRatio = 0.88
	full.Guardrails.FidelityGate.MinJSONKeyRatio = 0.82
	full.Guardrails.LiveZone.Enabled = true
	full.Guardrails.CircuitBreaker.Enabled = false
	full.Guardrails.CircuitBreaker.FailureThreshold = 5
	full.Guardrails.CircuitBreaker.CooldownSec = 60
	full.ContextBudget = compression.ContextBudgetConfig{
		Mode:           "floor",
		Policy:         "percentage",
		OutputReserve:  2048,
		SafetyMargin:   512,
		Percentage:     0.65,
		AbsoluteBudget: 0,
	}
	full.OutputStyles = compression.OutputStylesConfig{
		Enabled:     true,
		AutoClarity: false,
		Styles: []compression.OutputStyleSelection{
			{ID: "terse-prose", Level: compression.OutputStyleLevelUltra},
		},
	}
	payload, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full config: %v", err)
	}

	rec = h.do(http.MethodPut, "/api/hub/compression/settings", string(payload), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("full PUT /settings = %d: %s", rec.Code, rec.Body.String())
	}

	// Read back via GET and verify every single guardrail and synced store default combo.
	rec = h.do(http.MethodGet, "/api/hub/compression/settings", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings after full PUT = %d: %s", rec.Code, rec.Body.String())
	}
	var roundTripped struct {
		Config compression.Config `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &roundTripped); err != nil {
		t.Fatalf("unmarshal round-trip GET: %v", err)
	}
	rt := roundTripped.Config
	if !rt.Enabled || rt.ActiveComboID != "coding-agent" || rt.AutoTriggerTokens != 4096 || rt.CacheMinutes != 15 {
		t.Fatalf("core fields mismatch after round-trip: %+v", rt)
	}
	if rt.AllowRequestHeaderOverride {
		t.Fatalf("expected AllowRequestHeaderOverride=false")
	}
	if rt.Guardrails.RiskGate.Enabled || rt.Guardrails.FidelityGate.Enabled || !rt.Guardrails.LiveZone.Enabled || rt.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("guardrail booleans mismatch after round-trip: %+v", rt.Guardrails)
	}
	if rt.Guardrails.FidelityGate.MinPreservedRatio != 0.88 || rt.Guardrails.FidelityGate.MinJSONKeyRatio != 0.82 {
		t.Fatalf("fidelity thresholds mismatch: %+v", rt.Guardrails.FidelityGate)
	}
	if rt.Guardrails.CircuitBreaker.FailureThreshold != 5 || rt.Guardrails.CircuitBreaker.CooldownSec != 60 {
		t.Fatalf("circuit breaker thresholds mismatch: %+v", rt.Guardrails.CircuitBreaker)
	}
	if rt.ContextBudget.Mode != "floor" || rt.ContextBudget.Policy != "percentage" || rt.ContextBudget.Percentage != 0.65 {
		t.Fatalf("context budget mismatch: %+v", rt.ContextBudget)
	}
	if !rt.OutputStyles.Enabled || rt.OutputStyles.AutoClarity || len(rt.OutputStyles.Styles) != 1 || rt.OutputStyles.Styles[0].ID != "terse-prose" {
		t.Fatalf("output styles mismatch: %+v", rt.OutputStyles)
	}
	if len(rt.Exclusions) != 1 || rt.Exclusions[0] != "opencode/legacy-*" {
		t.Fatalf("exclusions not normalized: %v", rt.Exclusions)
	}

	// Verify store default combo synced to coding-agent.
	combo, found, err := h.compSvc.GetCombo("coding-agent")
	if err != nil || !found || !combo.IsDefault {
		t.Fatalf("expected coding-agent to be synced as default combo in store, got found=%v isDefault=%v err=%v", found, combo.IsDefault, err)
	}

	// Also verify Caveman rules endpoint (all languages + filtered language).
	rec = h.do(http.MethodGet, "/api/hub/compression/caveman/rules", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /caveman/rules = %d: %s", rec.Code, rec.Body.String())
	}
	var cavemanView compression.CavemanRulesView
	if err := json.Unmarshal(rec.Body.Bytes(), &cavemanView); err != nil {
		t.Fatalf("unmarshal caveman rules: %v", err)
	}
	if len(cavemanView.RulesByLang["en"]) == 0 || len(cavemanView.RulesByLang["vi"]) == 0 {
		t.Fatalf("expected en and vi caveman rules, got keys=%d", len(cavemanView.RulesByLang))
	}
	if len(cavemanView.LanguagePacks) < 2 || len(cavemanView.OutputStyles) == 0 {
		t.Fatalf("expected language_packs and output_styles populated: packs=%d styles=%d", len(cavemanView.LanguagePacks), len(cavemanView.OutputStyles))
	}
}

func TestAdminCompression_CombosCRUDAndProtectDefault(t *testing.T) {
	// Start with Hub.Compression == nil to verify activate preserves default-true guardrails!
	h := newCompressionAdminHarness(t, true, nil)

	// 1. GET /combos lists 3 built-ins and active_combo_id = safe-lossless.
	rec := h.do(http.MethodGet, "/api/hub/compression/combos", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /combos = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Combos        []compression.Combo `json:"combos"`
		ActiveComboID string              `json:"active_combo_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal GET /combos: %v", err)
	}
	if len(listResp.Combos) != 3 {
		t.Fatalf("len(combos) = %d, want 3 built-ins", len(listResp.Combos))
	}
	if listResp.ActiveComboID != "safe-lossless" {
		t.Fatalf("active_combo_id = %q, want safe-lossless", listResp.ActiveComboID)
	}

	// 2. POST /combos creates custom combo -> 201 Created.
	createBody := `{
		"id": "custom-dev",
		"name": "Custom Dev",
		"description": "Custom dev pipeline",
		"pipeline": [
			{"engine": "session-dedup"},
			{"engine": "rtk", "intensity": "standard"}
		],
		"language_packs": ["en", "vi"]
	}`
	rec = h.do(http.MethodPost, "/api/hub/compression/combos", createBody, true, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /combos = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var createdResp struct {
		Combo compression.Combo `json:"combo"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdResp); err != nil {
		t.Fatalf("unmarshal POST /combos: %v", err)
	}
	if createdResp.Combo.ID != "custom-dev" || createdResp.Combo.IsBuiltin || createdResp.Combo.IsDefault {
		t.Fatalf("unexpected created combo: %+v", createdResp.Combo)
	}

	// 3. Duplicate ID -> 409 Conflict.
	rec = h.do(http.MethodPost, "/api/hub/compression/combos", createBody, true, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate POST /combos = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}

	// 4. Invalid combo payload (empty pipeline / unknown engine / unknown JSON field) -> 400.
	for _, bad := range []string{
		`{"name":"Empty","pipeline":[]}`,
		`{"name":"BadEng","pipeline":[{"engine":"nonexistent"}]}`,
		`{"name":"UnknownField","pipeline":[{"engine":"lite"}],"extra":1}`,
	} {
		rec = h.do(http.MethodPost, "/api/hub/compression/combos", bad, true, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST /combos (%s) = %d, want 400", bad, rec.Code)
		}
	}

	// 5. PUT /combos/{id} rejects mismatched body id (400), updates combo (200), missing ID (404).
	mismatchedBody := `{
		"id": "other-combo-id",
		"name": "Mismatched ID",
		"pipeline": [{"engine": "lite"}]
	}`
	rec = h.do(http.MethodPut, "/api/hub/compression/combos/custom-dev", mismatchedBody, true, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT /combos/custom-dev with mismatched body id = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	updateBody := `{
		"id": "custom-dev",
		"name": "Custom Dev Updated",
		"description": "Updated description",
		"pipeline": [{"engine": "lite"}, {"engine": "headroom"}],
		"language_packs": ["en"]
	}`
	rec = h.do(http.MethodPut, "/api/hub/compression/combos/custom-dev", updateBody, true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /combos/custom-dev = %d: %s", rec.Code, rec.Body.String())
	}
	var updatedResp struct {
		Combo compression.Combo `json:"combo"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updatedResp); err != nil {
		t.Fatalf("unmarshal PUT /combos: %v", err)
	}
	if updatedResp.Combo.Name != "Custom Dev Updated" || len(updatedResp.Combo.Pipeline) != 2 {
		t.Fatalf("unexpected updated combo: %+v", updatedResp.Combo)
	}
	missingUpdateBody := `{
		"name": "Missing Update",
		"pipeline": [{"engine": "lite"}]
	}`
	rec = h.do(http.MethodPut, "/api/hub/compression/combos/does-not-exist", missingUpdateBody, true, true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("PUT missing combo = %d, want 404", rec.Code)
	}

	// 6. POST /combos/{id}/activate -> 404 on unknown, 200 on valid; preserves default-true guardrails when Hub.Compression was nil!
	rec = h.do(http.MethodPost, "/api/hub/compression/combos/does-not-exist/activate", `{}`, true, true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("activate missing combo = %d, want 404", rec.Code)
	}
	rec = h.do(http.MethodPost, "/api/hub/compression/combos/custom-dev/activate", `{}`, true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate custom-dev = %d: %s", rec.Code, rec.Body.String())
	}
	persisted := h.store.CompressionConfig()
	if persisted == nil || persisted.ActiveComboID != "custom-dev" {
		t.Fatalf("expected HubConfig.Compression.ActiveComboID=custom-dev, got %+v", persisted)
	}
	if !persisted.Guardrails.RiskGate.Enabled || !persisted.Guardrails.FidelityGate.Enabled || !persisted.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("activating combo from nil Hub.Compression zeroed default-true guardrails: %+v", persisted.Guardrails)
	}

	// 7. DELETE built-in combo OR currently active default custom combo MUST fail with 400!
	for _, protectedID := range []string{"safe-lossless", "coding-agent", "custom-dev"} {
		rec = h.do(http.MethodDelete, "/api/hub/compression/combos/"+protectedID, "", true, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("DELETE protected combo %q = %d, want 400 (body=%s)", protectedID, rec.Code, rec.Body.String())
		}
	}

	// 8. Re-activate safe-lossless, then DELETE custom-dev succeeds with 200 {deleted: true}.
	rec = h.do(http.MethodPost, "/api/hub/compression/combos/safe-lossless/activate", "", true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-activate safe-lossless = %d: %s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodDelete, "/api/hub/compression/combos/custom-dev", "", true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE custom-dev after deactivation = %d: %s", rec.Code, rec.Body.String())
	}
	var delResp struct {
		Deleted bool `json:"deleted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &delResp); err != nil || !delResp.Deleted {
		t.Fatalf("expected {deleted:true}, got %s", rec.Body.String())
	}

	// Deleting already deleted combo -> 404.
	rec = h.do(http.MethodDelete, "/api/hub/compression/combos/custom-dev", "", true, true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing combo = %d, want 404", rec.Code)
	}
}

func TestAdminCompression_RtkEndpointsAndRawOutputSecurity(t *testing.T) {
	h := newCompressionAdminHarness(t, true, nil)

	// 1. GET /rtk/filters returns built-in filters and non-null diagnostics slice.
	rec := h.do(http.MethodGet, "/api/hub/compression/rtk/filters", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rtk/filters = %d: %s", rec.Code, rec.Body.String())
	}
	var rawFilters map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &rawFilters); err != nil {
		t.Fatalf("unmarshal raw /rtk/filters: %v", err)
	}
	if string(rawFilters["diagnostics"]) == "null" {
		t.Fatalf("diagnostics must serialize as [] not null: %s", rec.Body.String())
	}
	var filtersResp struct {
		Filters     []compression.RtkFilterSummary `json:"filters"`
		Diagnostics []string                       `json:"diagnostics"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &filtersResp); err != nil {
		t.Fatalf("unmarshal /rtk/filters: %v", err)
	}
	if len(filtersResp.Filters) == 0 {
		t.Fatal("expected built-in RTK filters to be non-empty")
	}

	// 2. POST /rtk/test runs dry-run filter test and validates bad payloads.
	sampleGitStatus := "On branch main\nYour branch is up to date with 'origin/main'.\n\nChanges not staged for commit:\n  (use \"git add <file>...\" to update what will be committed)\n  (use \"git restore <file>...\" to discard changes in working directory)\n\tmodified:   internal/hub/admin.go\n\tmodified:   internal/hub/admin_compression.go\n\nno changes added to commit (use \"git add\" and/or \"git commit -a\")\n"
	testPayload, _ := json.Marshal(map[string]any{
		"text":    sampleGitStatus,
		"command": "git status",
	})
	rec = h.do(http.MethodPost, "/api/hub/compression/rtk/test", string(testPayload), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /rtk/test = %d: %s", rec.Code, rec.Body.String())
	}
	var rtkTestResp compression.RtkTestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rtkTestResp); err != nil {
		t.Fatalf("unmarshal /rtk/test: %v", err)
	}
	if rtkTestResp.OriginalTokens <= 0 || rtkTestResp.Detection.Type == "" {
		t.Fatalf("unexpected /rtk/test response: %+v", rtkTestResp)
	}
	// Invalid RTK test payloads -> 400.
	for _, bad := range []string{
		`{"text":""}`,
		`{"text":"ok","config":{"intensity":"bogus"}}`,
		`{"text":"ok","unknown":true}`,
	} {
		rec = h.do(http.MethodPost, "/api/hub/compression/rtk/test", bad, true, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST /rtk/test (%s) = %d, want 400", bad, rec.Code)
		}
	}

	// 3. POST /rtk/import validate & install lifecycle.
	validToml := `schema_version = 1

[filters.custom-mytool]
description = "Strip noisy debug lines from mytool"
match_command = "^mytool\\b"
strip_lines_matching = ["^DEBUG:"]

[[tests.custom-mytool]]
name = "drops debug lines"
input = "DEBUG: starting worker pool initialization\nResult: ok\n"
expected = "Result: ok"
`
	failingTestToml := `schema_version = 1

[filters.custom-badtest]
description = "Failing test"
match_command = "^badtool\\b"
strip_lines_matching = ["^NOISE:"]

[[tests.custom-badtest]]
name = "fails mismatch"
input = "keep line\n"
expected = "different line"
`
	// Reject invalid action and empty content -> 400.
	for _, bad := range []string{
		`{"action":"delete","content":"x"}`,
		`{"action":"validate","content":""}`,
		`{"action":"validate","content":"schema_version = 999"}`,
	} {
		rec = h.do(http.MethodPost, "/api/hub/compression/rtk/import", bad, true, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST /rtk/import (%s) = %d, want 400", bad, rec.Code)
		}
	}
	// Validate valid TOML -> 200.
	valBody, _ := json.Marshal(map[string]any{"action": "validate", "content": validToml})
	rec = h.do(http.MethodPost, "/api/hub/compression/rtk/import", string(valBody), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("validate /rtk/import = %d: %s", rec.Code, rec.Body.String())
	}
	var valResp struct {
		Action     string                           `json:"action"`
		Validation compression.TomlValidationResult `json:"validation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &valResp); err != nil || valResp.Action != "validate" || !valResp.Validation.Passed {
		t.Fatalf("unexpected validate response: %s", rec.Body.String())
	}
	// Install failing inline test -> 400.
	failInstallBody, _ := json.Marshal(map[string]any{"action": "install", "content": failingTestToml})
	rec = h.do(http.MethodPost, "/api/hub/compression/rtk/import", string(failInstallBody), true, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("install failing test = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	// Install valid TOML -> 200, triggers reload, and never leaks OS absolute path!
	instBody, _ := json.Marshal(map[string]any{"action": "install", "content": validToml})
	rec = h.do(http.MethodPost, "/api/hub/compression/rtk/import", string(instBody), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("install /rtk/import = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), h.dir) {
		t.Fatalf("install response leaked server temp dir path %q: %s", h.dir, rec.Body.String())
	}
	// Confirm custom-mytool now appears in GET /rtk/filters.
	rec = h.do(http.MethodGet, "/api/hub/compression/rtk/filters", "", true, false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"custom-mytool"`) {
		t.Fatalf("expected installed custom-mytool in /rtk/filters after reload, got %d %s", rec.Code, rec.Body.String())
	}
	// Duplicate install with overwrite=false -> 409 Conflict; overwrite=true -> 200 with backup_created=true.
	rec = h.do(http.MethodPost, "/api/hub/compression/rtk/import", string(instBody), true, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("install without overwrite = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}
	overwriteBody, _ := json.Marshal(map[string]any{"action": "install", "content": validToml, "overwrite": true})
	rec = h.do(http.MethodPost, "/api/hub/compression/rtk/import", string(overwriteBody), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("install with overwrite=true = %d: %s", rec.Code, rec.Body.String())
	}
	var owResp struct {
		Installed     bool `json:"installed"`
		BackupCreated bool `json:"backup_created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &owResp); err != nil || !owResp.Installed || !owResp.BackupCreated {
		t.Fatalf("expected installed=true backup_created=true, got %s", rec.Body.String())
	}

	// 4. Persist raw outputs to test /rtk/discover, /rtk/learn, and /rtk/raw-output/{id}.
	rawStore := compression.NewRawOutputStore(h.dir)
	var persistedID string
	for i := 0; i < 3; i++ {
		ptr, err := rawStore.Persist(
			"npm notice fetching package cache\nnpm http fetch GET 200 registry\napi_key=sk-secretvalue1234567890abcdef\nadded 10 packages in 1s\n",
			compression.RawOutputPersistOptions{
				Retention: compression.RtkRawRetentionAlways,
				Command:   "npm install",
			},
		)
		if err != nil || ptr == nil {
			t.Fatalf("rawStore.Persist #%d failed: ptr=%+v err=%v", i, ptr, err)
		}
		persistedID = ptr.ID
		time.Sleep(2 * time.Millisecond)
	}

	// Discover returns sample_count >= 3 and candidates array.
	rec = h.do(http.MethodGet, "/api/hub/compression/rtk/discover?limit=500", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rtk/discover = %d: %s", rec.Code, rec.Body.String())
	}
	var discResp compression.RtkDiscoverResult
	if err := json.Unmarshal(rec.Body.Bytes(), &discResp); err != nil {
		t.Fatalf("unmarshal /rtk/discover: %v", err)
	}
	if discResp.SampleCount < 3 || len(discResp.Candidates) == 0 {
		t.Fatalf("unexpected /rtk/discover result: %+v", discResp)
	}
	// Invalid discover limit -> 400.
	rec = h.do(http.MethodGet, "/api/hub/compression/rtk/discover?limit=-5", "", true, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid discover limit = %d, want 400", rec.Code)
	}

	// Learn requires non-empty command -> 400 when missing, 200 with synthesized filter when present.
	rec = h.do(http.MethodGet, "/api/hub/compression/rtk/learn", "", true, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /rtk/learn without command = %d, want 400", rec.Code)
	}
	rec = h.do(http.MethodGet, "/api/hub/compression/rtk/learn?command=npm+install&limit=500", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rtk/learn = %d: %s", rec.Code, rec.Body.String())
	}
	var learnResp compression.RtkLearnResult
	if err := json.Unmarshal(rec.Body.Bytes(), &learnResp); err != nil {
		t.Fatalf("unmarshal /rtk/learn: %v", err)
	}
	if learnResp.SampleCount < 3 || learnResp.Filter.ID == "" {
		t.Fatalf("unexpected /rtk/learn result: %+v", learnResp)
	}

	// Raw output security checks: invalid IDs and traversal attempts -> 400.
	for _, badID := range []string{
		"short",
		"ABCDEF0123456789ABCDEF01",  // uppercase rejected
		"zzzzzzzzzzzzzzzzzzzzzzzz",  // non-hex rejected
		"0123456789abcdef012345678", // 25 chars rejected
		"..%2f..%2fetc%2fpasswd",
		"..%5c..%5cconfig.json",
	} {
		rec = h.do(http.MethodGet, "/api/hub/compression/rtk/raw-output/"+badID, "", true, false)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET /rtk/raw-output/%s = %d, want 400 (body=%s)", badID, rec.Code, rec.Body.String())
		}
	}
	// Missing valid 24-hex ID -> 404.
	rec = h.do(http.MethodGet, "/api/hub/compression/rtk/raw-output/000000000000000000000000", "", true, false)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing raw-output = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
	// Valid existing ID -> 200 text/plain; charset=utf-8, Cache-Control: no-store, X-Content-Type-Options: nosniff, redacted body.
	rec = h.do(http.MethodGet, "/api/hub/compression/rtk/raw-output/"+persistedID, "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET valid raw-output %s = %d: %s", persistedID, rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("raw-output Content-Type = %q, want text/plain; charset=utf-8", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("raw-output Cache-Control = %q, want no-store", cc)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("raw-output X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	if strings.Contains(rec.Body.String(), "sk-secretvalue1234567890abcdef") {
		t.Fatalf("raw-output leaked unredacted secret: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "npm notice fetching package cache") {
		t.Fatalf("raw-output body missing expected content: %s", rec.Body.String())
	}

	// Ensure filters.toml was written inside dataDir/compression/rtk/filters.toml.
	if _, err := os.Stat(filepath.Join(h.dir, "compression", "rtk", "filters.toml")); err != nil {
		t.Fatalf("expected filters.toml on disk: %v", err)
	}
}

func TestAdminCompression_PreviewCompareAndAnalytics(t *testing.T) {
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	h := newCompressionAdminHarness(t, true, &compCfg)

	chatBody := buildCompressibleChatPayload(t, "gpt-5")

	// 1. POST /preview dry-run returns token waterfall, diff, preserved_blocks, and writes zero telemetry.
	previewReqBody, _ := json.Marshal(map[string]any{
		"protocol": "openai_chat",
		"body":     json.RawMessage(chatBody),
		"combo_id": "safe-lossless",
	})
	rec := h.do(http.MethodPost, "/api/hub/compression/preview", string(previewReqBody), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /preview = %d: %s", rec.Code, rec.Body.String())
	}
	var prevResp compression.PreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &prevResp); err != nil {
		t.Fatalf("unmarshal /preview: %v", err)
	}
	if prevResp.OriginalTokens <= 0 || prevResp.TokensSaved <= 0 || len(prevResp.EngineBreakdown) == 0 {
		t.Fatalf("unexpected /preview response: orig=%d saved=%d breakdown=%d", prevResp.OriginalTokens, prevResp.TokensSaved, len(prevResp.EngineBreakdown))
	}

	// Preview validation errors -> 400 (including invalid mode, missing combo_id, invalid pipeline engine/intensity).
	for _, bad := range []string{
		`{}`,
		`{"text":"hi","protocol":"invalid_proto"}`,
		`{"text":"hi","unknown_field":1}`,
		`{"text":"hi","mode":"bogus"}`,
		`{"text":"hi","combo_id":"missing-combo"}`,
		`{"text":"hi","pipeline":[{"engine":"nonexistent"}]}`,
		`{"text":"hi","pipeline":[{"engine":"caveman","intensity":"extreme"}]}`,
		`{"text":"hi","pipeline":[{"engine":"rtk","intensity":"extreme"}]}`,
	} {
		rec = h.do(http.MethodPost, "/api/hub/compression/preview", bad, true, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST /preview (%s) = %d, want 400 (body=%s)", bad, rec.Code, rec.Body.String())
		}
	}

	// Dry-run Preview and Compare MUST NEVER persist RTK raw output files even with raw_output_retention="always".
	rtkToolPayload, _ := json.Marshal(map[string]any{
		"model": "gpt-5",
		"messages": []map[string]any{
			{"role": "user", "content": "Run git status"},
			{
				"role":         "tool",
				"tool_call_id": "call_git_1",
				"name":         "bash",
				"content":      "On branch main\nYour branch is up to date with 'origin/main'.\n\nChanges not staged for commit:\n  (use \"git add <file>...\" to update what will be committed)\n  (use \"git restore <file>...\" to discard changes in working directory)\n\tmodified:   a.go\n\tmodified:   b.go\n\tmodified:   c.go\n\nno changes added to commit (use \"git add\" and/or \"git commit -a\")\n",
			},
		},
	})
	alwaysRetentionCfg := compression.DefaultConfig()
	alwaysRetentionCfg.Enabled = true
	alwaysRetentionCfg.RTK.Enabled = true
	alwaysRetentionCfg.RTK.RawOutputRetention = compression.RtkRawRetentionAlways

	dryRunPreviewBody, _ := json.Marshal(map[string]any{
		"protocol": "openai_chat",
		"body":     json.RawMessage(rtkToolPayload),
		"pipeline": []compression.PipelineStep{{Engine: compression.EngineRTK, Intensity: "standard"}},
		"config":   alwaysRetentionCfg,
	})
	rec = h.do(http.MethodPost, "/api/hub/compression/preview", string(dryRunPreviewBody), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run RTK POST /preview = %d: %s", rec.Code, rec.Body.String())
	}

	dryRunCompareBody, _ := json.Marshal(map[string]any{
		"protocol": "openai_chat",
		"body":     json.RawMessage(rtkToolPayload),
		"engines":  []string{"rtk"},
		"config":   alwaysRetentionCfg,
	})
	rec = h.do(http.MethodPost, "/api/hub/compression/compare", string(dryRunCompareBody), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run RTK POST /compare = %d: %s", rec.Code, rec.Body.String())
	}

	rawOutDir := filepath.Join(h.dir, "compression", "rtk", "raw-output")
	if entries, err := os.ReadDir(rawOutDir); err == nil && len(entries) > 0 {
		t.Fatalf("dry-run preview/compare unexpectedly wrote %d entries into %s", len(entries), rawOutDir)
	}

	// 2. POST /compare benchmarks multiple engines and combos and rejects >64 combo_ids or engines.
	tooManyIDs := make([]string, 65)
	for i := range tooManyIDs {
		tooManyIDs[i] = "safe-lossless"
	}
	tooManyCombosBody, _ := json.Marshal(map[string]any{
		"text":      "hello world",
		"combo_ids": tooManyIDs,
	})
	rec = h.do(http.MethodPost, "/api/hub/compression/compare", string(tooManyCombosBody), true, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /compare with 65 combo_ids = %d, want 400", rec.Code)
	}
	tooManyEngines := make([]string, 65)
	for i := range tooManyEngines {
		tooManyEngines[i] = "lite"
	}
	tooManyEnginesBody, _ := json.Marshal(map[string]any{
		"text":    "hello world",
		"engines": tooManyEngines,
	})
	rec = h.do(http.MethodPost, "/api/hub/compression/compare", string(tooManyEnginesBody), true, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /compare with 65 engines = %d, want 400", rec.Code)
	}
	compareReqBody, _ := json.Marshal(map[string]any{
		"protocol":  "openai_chat",
		"body":      json.RawMessage(chatBody),
		"engines":   []string{"lite", "headroom"},
		"combo_ids": []string{"safe-lossless", "coding-agent"},
	})
	rec = h.do(http.MethodPost, "/api/hub/compression/compare", string(compareReqBody), true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /compare = %d: %s", rec.Code, rec.Body.String())
	}
	var cmpResp compression.CompareResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cmpResp); err != nil {
		t.Fatalf("unmarshal /compare: %v", err)
	}
	if cmpResp.OriginalTokens <= 0 || len(cmpResp.Rows) != 4 {
		t.Fatalf("unexpected /compare response: orig=%d rows=%d", cmpResp.OriginalTokens, len(cmpResp.Rows))
	}

	// Confirm dry-run preview/compare wrote ZERO telemetry rows and empty logs marshal as [] not null.
	rec = h.do(http.MethodGet, "/api/hub/compression/logs", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /logs = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"logs":null`) {
		t.Fatalf("empty /logs must marshal as [] not null: %s", rec.Body.String())
	}
	var emptyLogs struct {
		Logs []compression.EventLogRow `json:"logs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyLogs); err != nil || len(emptyLogs.Logs) != 0 {
		t.Fatalf("expected 0 logs after dry-run preview/compare, got %d (%v)", len(emptyLogs.Logs), err)
	}

	// 3. Record one real compression event via CompressRequest and wait briefly for async worker persistence.
	outcome := h.compSvc.CompressRequest(context.Background(), compression.RequestInput{
		Protocol:   compression.ProtocolOpenAIChat,
		Body:       chatBody,
		ProviderID: "opencode",
		Model:      "gpt-5",
	})
	if !outcome.Compressed {
		t.Fatalf("expected CompressRequest to compress test payload, skip=%q", outcome.SkipReason)
	}

	deadline := time.Now().Add(2 * time.Second)
	var gotLogs []compression.EventLogRow
	for time.Now().Before(deadline) {
		rec = h.do(http.MethodGet, "/api/hub/compression/logs?limit=10", "", true, false)
		if rec.Code == http.StatusOK {
			var parsed struct {
				Logs []compression.EventLogRow `json:"logs"`
			}
			if json.Unmarshal(rec.Body.Bytes(), &parsed) == nil && len(parsed.Logs) >= 1 {
				gotLogs = parsed.Logs
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(gotLogs) < 1 {
		t.Fatal("timed out waiting for async compression telemetry event to appear in GET /logs")
	}

	// 4. GET /analytics accepts default, 24h, 7d, 30d, all; rejects unknown since -> 400.
	for _, q := range []string{"", "?since=24h", "?since=7d", "?since=30d", "?since=all"} {
		rec = h.do(http.MethodGet, "/api/hub/compression/analytics"+q, "", true, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /analytics%s = %d: %s", q, rec.Code, rec.Body.String())
		}
		var snap compression.AnalyticsSnapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("unmarshal /analytics%s: %v", q, err)
		}
		if snap.TotalAttempts < 1 || snap.TokensSaved <= 0 {
			t.Fatalf("unexpected analytics snapshot for %q: %+v", q, snap)
		}
		if q == "" && snap.Since != "24h" {
			t.Fatalf("default analytics since = %q, want 24h", snap.Since)
		}
	}
	rec = h.do(http.MethodGet, "/api/hub/compression/analytics?since=99y", "", true, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid since /analytics = %d, want 400", rec.Code)
	}
	rec = h.do(http.MethodGet, "/api/hub/compression/logs?limit=0", "", true, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit=0 /logs = %d, want 400", rec.Code)
	}

	// 5. DELETE /logs clears telemetry and GET /logs returns [].
	rec = h.do(http.MethodDelete, "/api/hub/compression/logs", "", true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /logs = %d: %s", rec.Code, rec.Body.String())
	}
	var clearResp struct {
		Cleared bool `json:"cleared"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clearResp); err != nil || !clearResp.Cleared {
		t.Fatalf("expected {cleared:true}, got %s", rec.Body.String())
	}
	rec = h.do(http.MethodGet, "/api/hub/compression/logs", "", true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /logs after delete = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"logs":null`) {
		t.Fatalf("cleared /logs must marshal as [] not null: %s", rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyLogs); err != nil || len(emptyLogs.Logs) != 0 {
		t.Fatalf("expected 0 logs after DELETE /logs, got %d", len(emptyLogs.Logs))
	}
}

func TestAdminKeys_CompressionOverrideCreateAndPatch(t *testing.T) {
	h := newCompressionAdminHarness(t, true, nil)

	// 1. POST /api/hub/api-keys with compression override persists and returns it in APIKeyView.
	createPayload := `{
		"name": "comp-override-key",
		"scopes": ["*"],
		"compression": {
			"mode": "combo",
			"combo_id": "coding-agent",
			"enabled": true
		}
	}`
	rec := h.do(http.MethodPost, "/api/hub/api-keys", createPayload, true, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/hub/api-keys with compression = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	var created struct {
		Key    APIKeyView `json:"key"`
		RawKey string     `json:"raw_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create key response: %v", err)
	}
	if created.Key.ID == "" || created.Key.Compression == nil {
		t.Fatalf("expected created key with Compression override, got %+v", created.Key)
	}
	if created.Key.Compression.Mode != "combo" || created.Key.Compression.ComboID != "coding-agent" || created.Key.Compression.Enabled == nil || !*created.Key.Compression.Enabled {
		t.Fatalf("unexpected created key Compression override: %+v", created.Key.Compression)
	}

	// 2. POST /api/hub/api-keys rejects invalid compression override and unknown combo_id -> 400.
	for _, bad := range []string{
		`{"name":"bad-mode","scopes":["*"],"compression":{"mode":"invalid"}}`,
		`{"name":"missing-combo","scopes":["*"],"compression":{"mode":"combo"}}`,
		`{"name":"unknown-combo","scopes":["*"],"compression":{"mode":"combo","combo_id":"nonexistent-combo"}}`,
	} {
		rec = h.do(http.MethodPost, "/api/hub/api-keys", bad, true, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST /api/hub/api-keys (%s) = %d, want 400", bad, rec.Code)
		}
	}

	// 3. PATCH /api/hub/api-keys/{id} updates compression override -> 200.
	rec = h.do(http.MethodPatch, "/api/hub/api-keys/"+created.Key.ID, `{"compression":{"mode":"safe"}}`, true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH key compression = %d: %s", rec.Code, rec.Body.String())
	}
	var patched APIKeyView
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("unmarshal patched key: %v", err)
	}
	if patched.Compression == nil || patched.Compression.Mode != "safe" {
		t.Fatalf("expected patched key Compression mode=safe, got %+v", patched.Compression)
	}

	// 4. PATCH rejects contradictory clear_compression + compression, invalid override, and unknown combo_id -> 400.
	for _, bad := range []string{
		`{"clear_compression":true,"compression":{"mode":"off"}}`,
		`{"compression":{"mode":"combo"}}`,
		`{"compression":{"mode":"combo","combo_id":"nonexistent-combo"}}`,
		`{"compression":{"mode":"bogus"}}`,
	} {
		rec = h.do(http.MethodPatch, "/api/hub/api-keys/"+created.Key.ID, bad, true, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid PATCH /api/hub/api-keys (%s) = %d, want 400 (body=%s)", bad, rec.Code, rec.Body.String())
		}
	}

	// 5. PATCH with clear_compression=true clears Compression override cleanly.
	rec = h.do(http.MethodPatch, "/api/hub/api-keys/"+created.Key.ID, `{"clear_compression":true}`, true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH clear_compression = %d: %s", rec.Code, rec.Body.String())
	}
	var cleared APIKeyView
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("unmarshal cleared key: %v", err)
	}
	if cleared.Compression != nil {
		t.Fatalf("expected Compression to be nil after clear_compression=true, got %+v", cleared.Compression)
	}
}

func TestAdminCompression_DeleteComboAssignedToAPIKeyRejected(t *testing.T) {
	h := newCompressionAdminHarness(t, true, nil)

	// 1. Create a custom combo.
	createCombo := `{"id":"pinned-custom","name":"Pinned Custom","pipeline":[{"engine":"lite"}]}`
	rec := h.do(http.MethodPost, "/api/hub/compression/combos", createCombo, true, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create custom combo = %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Pin an API key to that custom combo.
	createKey := `{"name":"pinned-key","scopes":["*"],"compression":{"mode":"combo","combo_id":"pinned-custom"}}`
	rec = h.do(http.MethodPost, "/api/hub/api-keys", createKey, true, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create pinned API key = %d: %s", rec.Code, rec.Body.String())
	}
	var keyResp struct {
		Key APIKeyView `json:"key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keyResp); err != nil {
		t.Fatalf("decode key resp: %v", err)
	}

	// 3. Attempting to delete the pinned combo MUST fail with 400.
	rec = h.do(http.MethodDelete, "/api/hub/compression/combos/pinned-custom", "", true, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE pinned combo = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "cannot delete combo currently assigned to one or more API keys") {
		t.Fatalf("unexpected error message for deleting pinned combo: %s", rec.Body.String())
	}

	// 4. Clearing the API key's compression override unblocks combo deletion.
	rec = h.do(http.MethodPatch, "/api/hub/api-keys/"+keyResp.Key.ID, `{"clear_compression":true}`, true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear key compression = %d: %s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodDelete, "/api/hub/compression/combos/pinned-custom", "", true, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE unpinned combo = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
}
