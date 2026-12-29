package codebuddy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/providers/codebuddy/app"
	"unified2api/internal/security"
	"unified2api/internal/webtools"
)

func newTestConfigStore(t *testing.T) *hub.ConfigStore {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	root := hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			GatewayListen: "127.0.0.1:0",
			WebUIListen:   "127.0.0.1:0",
			DataDir:       filepath.Join(t.TempDir(), "data"),
			Auth: hub.AuthConfig{
				Username:          "admin",
				Password:          "test-admin-password-1234",
				SessionTTLMinutes: 60,
			},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			providerID: {Enabled: true},
		},
	}
	store, err := hub.SaveInitialConfig(cfgPath, root, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	return store
}

func TestCodeBuddyProviderAdapterContracts(t *testing.T) {
	store := newTestConfigStore(t)
	prov, err := NewProvider(store, func() {})
	if err != nil {
		t.Fatalf("NewProvider failed: %v", err)
	}
	defer func() { _ = prov.Shutdown(context.Background()) }()

	if prov.ID() != hub.ProviderID("codebuddy") {
		t.Fatalf("unexpected ID: %q", prov.ID())
	}
	if prov.Name() != "CodeBuddy" {
		t.Fatalf("unexpected Name: %q", prov.Name())
	}
	repo := prov.UpstreamRepo()
	if repo.RepoURL == "" || repo.Repo == "" {
		t.Fatalf("unexpected UpstreamRepo: %+v", repo)
	}
	if repo.EmbeddedVersion != "v1.4.3" {
		t.Fatalf("unexpected EmbeddedVersion: got %q want %q", repo.EmbeddedVersion, "v1.4.3")
	}
	if repo.EmbeddedCommit != "ef64ce874bfbf9df7746c41d7a87a6cf2d709c18" {
		t.Fatalf("unexpected EmbeddedCommit: got %q want %q", repo.EmbeddedCommit, "ef64ce874bfbf9df7746c41d7a87a6cf2d709c18")
	}
	models, err := prov.Models(context.Background())
	if err != nil || len(models) == 0 {
		t.Fatalf("expected non-empty fallback model catalog, got len=%d err=%v", len(models), err)
	}

	adminH := prov.AdminHandler(hub.AdminDeps{
		VerifyPassword: func(string) bool { return true },
		RefreshSecrets: func() {},
	})

	// Admin import via POST /accounts/import
	body := `{"content":"ck_adapter_test_key_987654321","region":"intl"}`
	req := httptest.NewRequest(http.MethodPost, "/accounts/import", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	adminH.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin import failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Secrets must include the imported API key
	secrets := prov.Secrets()
	foundSecret := false
	for _, s := range secrets {
		if s == "ck_adapter_test_key_987654321" {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatalf("expected imported ck_ secret in Secrets(), got %v", secrets)
	}

	// Admin overview must return masked account & summary counts
	ovReq := httptest.NewRequest(http.MethodGet, "/overview", nil)
	ovRec := httptest.NewRecorder()
	adminH.ServeHTTP(ovRec, ovReq)
	if ovRec.Code != http.StatusOK {
		t.Fatalf("admin overview failed: status=%d body=%s", ovRec.Code, ovRec.Body.String())
	}
	if strings.Contains(ovRec.Body.String(), "ck_adapter_test_key_987654321") {
		t.Fatalf("overview leaked raw secret!")
	}

	// Gateway /v1/models must return OpenAI list object
	mReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	mRec := httptest.NewRecorder()
	prov.GatewayHandler().ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusOK {
		t.Fatalf("gateway /v1/models failed: status=%d body=%s", mRec.Code, mRec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(mRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid models json: %v", err)
	}
	if payload["object"] != "list" {
		t.Fatalf("expected list object, got %#v", payload["object"])
	}
}

func TestCodeBuddyWebFetchEnforcesDomainPolicyAcrossRedirects(t *testing.T) {
	store := newTestConfigStore(t)
	prov, err := NewProvider(store, func() {})
	if err != nil {
		t.Fatalf("NewProvider failed: %v", err)
	}
	defer func() { _ = prov.Shutdown(context.Background()) }()

	var blockedHits atomic.Int32
	blockedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blockedHits.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("secret from blocked domain"))
	}))
	defer blockedSrv.Close()

	blockedURL := strings.Replace(blockedSrv.URL, "127.0.0.1", "localhost", 1)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, blockedURL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()

	prov.SetWebTools(nil, &webtools.Fetcher{AllowPrivate: true})
	cb := prov.rt.WebTools()

	// Blocked domain reached via redirect from allowed 127.0.0.1 must be rejected.
	args, _ := json.Marshal(map[string]any{"url": redirector.URL})
	recBlocked := app.ExecuteServerTool(
		context.Background(),
		app.InjectedFetchToolName,
		"call_blocked",
		string(args),
		app.ServerToolConfig{BlockedDomains: []string{"localhost"}},
		0,
		cb,
	)
	if recBlocked.Error == "" || recBlocked.Text != "" {
		t.Fatalf("blocked redirect succeeded unexpectedly: %+v", recBlocked)
	}
	if !strings.Contains(recBlocked.Error, "domain policy") {
		t.Fatalf("expected domain policy rejection, got: %q", recBlocked.Error)
	}

	// Allowlist excluding redirect target host must also reject the redirect.
	recAllow := app.ExecuteServerTool(
		context.Background(),
		app.InjectedFetchToolName,
		"call_allow",
		string(args),
		app.ServerToolConfig{AllowedDomains: []string{"127.0.0.1"}},
		0,
		cb,
	)
	if recAllow.Error == "" || recAllow.Text != "" {
		t.Fatalf("non-allowlisted redirect succeeded unexpectedly: %+v", recAllow)
	}
	if !strings.Contains(recAllow.Error, "domain policy") {
		t.Fatalf("expected domain policy rejection, got: %q", recAllow.Error)
	}
	if got := blockedHits.Load(); got != 0 {
		t.Fatalf("blocked target received %d hits, want 0", got)
	}
}
