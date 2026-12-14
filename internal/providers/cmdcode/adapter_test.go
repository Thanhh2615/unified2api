package cmdcode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestProviderContractsAndLazyStartup(t *testing.T) {
	var outboundHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outboundHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/provider/v1/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"anthropic/claude-sonnet-4-6","name":"Claude Sonnet 4.6","context_length":200000,"category":"premium"}]}`))
		case "/v1/whoami":
			_, _ = w.Write([]byte(`{"org":{"id":"org_1","name":"Team"}}`))
		case "/v1/billing/credits":
			_, _ = w.Write([]byte(`{"credits":{"monthlyCredits":20}}`))
		case "/v1/billing/subscriptions":
			_, _ = w.Write([]byte(`{"data":{"planId":"individual-pro"}}`))
		case "/v1/usage/summary":
			_, _ = w.Write([]byte(`{"totalCredits":10}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfgJSON := fmt.Sprintf(`{"base_url":%q,"accounts":[{"name":"main","api_key":"cc_lazy_key_1234","enabled":true}],"exclude_models":[]}`, upstream.URL)
	redactor := security.NewRedactor()
	store, err := hub.SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), hub.RootConfig{
		Hub: hub.HubConfig{Auth: hub.AuthConfig{Username: "admin", Password: "correct-horse-battery"}},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"cmdcode": {Enabled: false, Config: json.RawMessage(cfgJSON)},
		},
	}, redactor)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	prov, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	defer func() { _ = prov.Shutdown(context.Background()) }()

	// Verify disabled boot performs zero outbound requests.
	time.Sleep(50 * time.Millisecond)
	if hits := outboundHits.Load(); hits != 0 {
		t.Fatalf("disabled boot made %d outbound requests, want 0", hits)
	}
	st := prov.Status(context.Background())
	if st.Status != "disabled" || st.Enabled {
		t.Fatalf("disabled status = %+v", st)
	}

	// Verify UpstreamRepo metadata.
	meta := prov.UpstreamRepo()
	if meta.Repo != "peach0x33a/cmdcode2api" || meta.Branch != "master" ||
		meta.EmbeddedVersion != "v0.4.1" || meta.EmbeddedCommit != "da1ed1d0e3afcf6b41ddd9e1bc0d1f245d304d02" {
		t.Fatalf("unexpected UpstreamRepo meta: %+v", meta)
	}

	// Enable live without restart -> background catalog & quota refresh must trigger.
	if err := store.SetProviderEnabled("cmdcode", true); err != nil {
		t.Fatalf("SetProviderEnabled: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		st = prov.Status(context.Background())
		if st.Status == "ok" && st.ModelsCount > 0 && outboundHits.Load() > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("live enable did not activate runtime in time: status=%+v hits=%d", st, outboundHits.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestProviderGatewayEndToEndWithHubRouter(t *testing.T) {
	var mu sync.Mutex
	var lastModel string
	var lastKey string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authKey := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/provider/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[
				{"id":"anthropic/claude-sonnet-4-6","name":"Claude Sonnet 4.6","category":"premium"},
				{"id":"deepseek/deepseek-v4.1-flash","name":"DeepSeek V4.1","category":"opensource"}
			]}`))
		case "/v1/whoami":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"org":{"id":"org_1"}}`))
		case "/v1/billing/credits":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"credits":{"monthlyCredits":20}}`))
		case "/v1/billing/subscriptions":
			w.Header().Set("Content-Type", "application/json")
			if authKey == "cc_e2e_pro_key_1111" {
				_, _ = w.Write([]byte(`{"data":{"planId":"individual-pro"}}`))
			} else {
				_, _ = w.Write([]byte(`{"data":{"planId":"individual-go"}}`))
			}
		case "/v1/usage/summary":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"totalCredits":5}`))
		case "/v1/generate":
			var req struct {
				Params struct {
					Model string `json:"model"`
				} `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			lastModel = req.Params.Model
			lastKey = authKey
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"text-delta\",\"delta\":\"hello\"}\n\n"))
			_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\",\"totalUsage\":{\"inputTokens\":10,\"outputTokens\":4}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		case "/v1/web-search":
			mu.Lock()
			lastKey = authKey
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"title":"ok"}]}`))
		case "/v1/web-fetch":
			mu.Lock()
			lastKey = authKey
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":"fetched"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	keyPro := "cc_e2e_pro_key_1111"
	keyGo := "cc_e2e_go_key_2222"
	cfgJSON := fmt.Sprintf(`{"base_url":%q,"accounts":[{"name":"pro-acct","api_key":%q,"enabled":true},{"name":"go-acct","api_key":%q,"enabled":true}],"exclude_models":[]}`, upstream.URL, keyPro, keyGo)

	store, err := hub.SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), hub.RootConfig{
		Hub: hub.HubConfig{
			Auth: hub.AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			Routing: hub.RoutingConfig{
				Priority:             []hub.ProviderID{"cmdcode"},
				ExposePrefixedModels: true,
			},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"cmdcode": {Enabled: true, Config: json.RawMessage(cfgJSON)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	prov, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	defer func() { _ = prov.Shutdown(context.Background()) }()

	// Wait for initial catalog + quota sync.
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := prov.Status(context.Background())
		if st.Summary != nil {
			if synced, _ := st.Summary["quotas_synced"].(int); synced == 2 && st.ModelsCount > 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for initial catalog/quota sync: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}

	reg := hub.NewRegistry()
	if err := reg.Register(prov); err != nil {
		t.Fatalf("register: %v", err)
	}
	keys := hub.NewKeyStore(store)
	fullKey, err := keys.Create("full", "sk-full", []string{"cmdcode"})
	if err != nil {
		t.Fatalf("create full key: %v", err)
	}
	proPlanKey, err := keys.Create("pro-only", "sk-pro-only", []string{"cmdcode"}, map[hub.ProviderID]hub.ProviderKeyScope{
		"cmdcode": {Mode: "plans", Plans: []string{"individual-pro"}},
	})
	if err != nil {
		t.Fatalf("create pro plan key: %v", err)
	}
	otherScopeKey, err := keys.Create("other-only", "sk-other-only", []string{"opencode"})
	if err != nil {
		t.Fatalf("create other key: %v", err)
	}

	gw := hub.NewGatewayRouter(store, reg, keys, nil)
	doGW := func(token, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /v1/models returns prefixed cmdcode/... entries and respects proPlanKey scope.
	rec := doGW(proPlanKey.Key, http.MethodGet, "/v1/models", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "cmdcode/anthropic/claude-sonnet-4-6") {
		t.Fatalf("GET /v1/models (proPlanKey) = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Inline prefix cmdcode/anthropic/claude-sonnet-4-6 strips cmdcode/ ONLY once!
	rec = doGW(proPlanKey.Key, http.MethodPost, "/v1/chat/completions", `{"model":"cmdcode/anthropic/claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("prefixed chat = %d %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	gotModel, gotKey := lastModel, lastKey
	mu.Unlock()
	if gotModel != "anthropic/claude-sonnet-4-6" {
		t.Fatalf("upstream model = %q, want anthropic/claude-sonnet-4-6 (single strip)", gotModel)
	}
	if gotKey != keyPro {
		t.Fatalf("pro plan scope used key %q, want %q", gotKey, keyPro)
	}

	// 3. /v1/responses and /v1/messages work end-to-end through Hub router.
	rec = doGW(fullKey.Key, http.MethodPost, "/v1/responses", `{"model":"deepseek/deepseek-v4.1-flash","input":"hi"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"object":"response"`) {
		t.Fatalf("/v1/responses = %d %s", rec.Code, rec.Body.String())
	}
	rec = doGW(fullKey.Key, http.MethodPost, "/v1/messages", `{"model":"deepseek/deepseek-v4.1-flash","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"type":"message"`) {
		t.Fatalf("/v1/messages = %d %s", rec.Code, rec.Body.String())
	}

	// 4. Web tools work on both ExtraGatewayRoutes (/v1/web-*) and explicit /cmdcode/v1/web-*, and 403 for out-of-scope keys.
	rec = doGW(fullKey.Key, http.MethodPost, "/v1/web-search", `{"query":"golang"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"results"`) {
		t.Fatalf("/v1/web-search = %d %s", rec.Code, rec.Body.String())
	}
	rec = doGW(fullKey.Key, http.MethodPost, "/cmdcode/v1/web-fetch", `{"url":"https://go.dev"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"fetched"`) {
		t.Fatalf("/cmdcode/v1/web-fetch = %d %s", rec.Code, rec.Body.String())
	}
	rec = doGW(otherScopeKey.Key, http.MethodPost, "/v1/web-search", `{"query":"golang"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("out-of-scope /v1/web-search = %d, want 403", rec.Code)
	}
}

func TestProviderAdminEndpointsAndPasswordReveal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/provider/v1/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"deepseek/deepseek-v4.1-flash","name":"DeepSeek","context_length":128000,"maxOutputTokens":8192,"inputModalities":["text","image"],"reasoningEfforts":["low","high"],"category":"opensource"}]}`))
		case "/v1/whoami":
			_, _ = w.Write([]byte(`{"org":{"id":"org_adm","name":"AdminOrg"}}`))
		case "/v1/billing/credits":
			_, _ = w.Write([]byte(`{"credits":{"monthlyCredits":15,"purchasedCredits":2,"freeCredits":1},"windowLimits":{"fiveHour":{"used":2,"cap":10},"weekly":{"used":5,"cap":20}}}`))
		case "/v1/billing/subscriptions":
			_, _ = w.Write([]byte(`{"data":{"planId":"individual-pro"}}`))
		case "/v1/usage/summary":
			_, _ = w.Write([]byte(`{"totalCredits":5}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	redactor := security.NewRedactor()
	store, err := hub.SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), hub.RootConfig{
		Hub: hub.HubConfig{
			Auth:          hub.AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"cmdcode": {Enabled: true, Config: json.RawMessage(fmt.Sprintf(`{"base_url":%q,"exclude_models":[]}`, upstream.URL))},
		},
	}, redactor)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	reg := hub.NewRegistry()
	prov, err := NewProvider(store, func() { store.RefreshRedactor(reg.AllSecrets()...) })
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	defer func() { _ = prov.Shutdown(context.Background()) }()
	if err := reg.Register(prov); err != nil {
		t.Fatalf("register: %v", err)
	}
	store.RefreshRedactor(reg.AllSecrets()...)

	srv, err := hub.NewAdminServer(hub.AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     hub.NewAuthManager(store, nil),
		Keys:     hub.NewKeyStore(store),
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	h := srv.Handler()

	// Login to Hub Admin.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:42001"
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookie := loginRec.Result().Cookies()[0]
	var loginData struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginData)

	doAdmin := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/providers/cmdcode"+path, bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:42002"
		req.AddCookie(cookie)
		if method != http.MethodGet {
			req.Header.Set("X-CSRF-Token", loginData.CSRFToken)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Add account -> 201, redactor immediately scrubs raw secret.
	secretKey := "cc_secret_admin_test_987654"
	rec := doAdmin(http.MethodPost, "/accounts", fmt.Sprintf(`{"name":"Primary","api_key":%q,"pause_below_credits":3.5,"zdr":"on"}`, secretKey))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /accounts = %d %s", rec.Code, rec.Body.String())
	}
	var added struct {
		ID                string  `json:"id"`
		Name              string  `json:"name"`
		ZDR               string  `json:"zdr"`
		PauseBelowCredits float64 `json:"pause_below_credits"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &added)
	if added.ID == "" || added.Name != "Primary" || added.ZDR != "on" || added.PauseBelowCredits != 3.5 {
		t.Fatalf("unexpected added account: %+v", added)
	}
	if strings.Contains(redactor.Scrub("leak="+secretKey), secretKey) {
		t.Fatal("newly added account key was not registered in global redactor")
	}

	// Duplicate key -> 409.
	rec = doAdmin(http.MethodPost, "/accounts", fmt.Sprintf(`{"name":"Dup","api_key":%q}`, secretKey))
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate POST /accounts = %d, want 409", rec.Code)
	}

	// 2. Test account -> counts models via list.Items() (?view=client format).
	rec = doAdmin(http.MethodPost, "/accounts/"+added.ID+"/test", `{}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) || !strings.Contains(rec.Body.String(), `"models":1`) {
		t.Fatalf("POST /accounts/{id}/test = %d %s", rec.Code, rec.Body.String())
	}

	// 3. Quota refresh single & all.
	rec = doAdmin(http.MethodPost, "/accounts/"+added.ID+"/quota/refresh", `{}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"org_name":"AdminOrg"`) || !strings.Contains(rec.Body.String(), `"five_hour_pct":20`) {
		t.Fatalf("POST /accounts/{id}/quota/refresh = %d %s", rec.Code, rec.Body.String())
	}
	rec = doAdmin(http.MethodPost, "/quotas/refresh", `{}`)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"started":true`) {
		t.Fatalf("POST /quotas/refresh = %d %s", rec.Code, rec.Body.String())
	}

	// 4. Reveal key: wrong password -> 403, right password -> 200 + Cache-Control: no-store.
	rec = doAdmin(http.MethodPost, "/accounts/"+added.ID+"/reveal", `{"password":"wrong"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong password reveal = %d, want 403", rec.Code)
	}
	rec = doAdmin(http.MethodPost, "/accounts/"+added.ID+"/reveal", `{"password":"correct-horse-battery"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), secretKey) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("valid password reveal = %d cc=%q body=%s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}

	// 5. Models refresh, GET, PUT.
	rec = doAdmin(http.MethodPost, "/models/refresh", `{}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"refreshed":true`) || !strings.Contains(rec.Body.String(), `"deepseek/deepseek-v4.1-flash"`) {
		t.Fatalf("POST /models/refresh = %d %s", rec.Code, rec.Body.String())
	}
	rec = doAdmin(http.MethodPut, "/models", `{"exposed":[]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("PUT /models = %d %s", rec.Code, rec.Body.String())
	}

	// 6. Settings GET/PUT live update + persistence.
	rec = doAdmin(http.MethodPut, "/settings", `{"zdr":"passthrough","disable_session_identity":true,"debug":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"zdr":"passthrough"`) {
		t.Fatalf("PUT /settings = %d %s", rec.Code, rec.Body.String())
	}
	rec = doAdmin(http.MethodGet, "/overview", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":"v0.4.1"`) || !strings.Contains(rec.Body.String(), `"zdr":"passthrough"`) {
		t.Fatalf("GET /overview = %d %s", rec.Code, rec.Body.String())
	}

	// 7. OAuth start -> manual complete -> status -> redactor updated.
	rec = doAdmin(http.MethodPost, "/oauth/start", `{"callback_url":"https://hub.example/oauth/callback"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/start = %d %s", rec.Code, rec.Body.String())
	}
	var startResp struct {
		AuthURL string `json:"auth_url"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &startResp)
	parsedAuth, err := url.Parse(startResp.AuthURL)
	if err != nil {
		t.Fatalf("parse auth_url: %v", err)
	}
	state := parsedAuth.Query().Get("state")
	oauthKey := "cc_oauth_secret_key_555555"
	cbURL := fmt.Sprintf("https://hub.example/oauth/callback?apiKey=%s&state=%s&userName=OAuthUser", url.QueryEscape(oauthKey), url.QueryEscape(state))
	rec = doAdmin(http.MethodPost, "/oauth/complete", fmt.Sprintf(`{"callback_url":%q}`, cbURL))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"account_name":"OAuthUser"`) {
		t.Fatalf("POST /oauth/complete = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(redactor.Scrub("token="+oauthKey), oauthKey) {
		t.Fatal("OAuth account key was not registered in global redactor")
	}

	// 8. Logs endpoint returns entries + last_seq.
	rec = doAdmin(http.MethodGet, "/logs?after=0", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"entries"`) || !strings.Contains(rec.Body.String(), `"last_seq"`) {
		t.Fatalf("GET /logs = %d %s", rec.Code, rec.Body.String())
	}

	// 9. Patch & Delete account.
	rec = doAdmin(http.MethodPatch, "/accounts/"+added.ID, `{"name":"Renamed","enabled":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Renamed"`) {
		t.Fatalf("PATCH /accounts/{id} = %d %s", rec.Code, rec.Body.String())
	}
	rec = doAdmin(http.MethodDelete, "/accounts/"+added.ID, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE /accounts/{id} = %d %s", rec.Code, rec.Body.String())
	}
}
