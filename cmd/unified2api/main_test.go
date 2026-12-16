package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestFreeProvidersSkipUpstreamRepo(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	redactor := security.NewRedactor()

	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"opencode":   {Enabled: false, Config: json.RawMessage(`{}`)},
			"claude":     {Enabled: false, Config: json.RawMessage(`{}`)},
			"cmdcode":    {Enabled: false, Config: json.RawMessage(`{}`)},
			"gemini":     {Enabled: false, Config: json.RawMessage(`{}`)},
			"codebuddy":  {Enabled: false, Config: json.RawMessage(`{}`)},
			"chatgpt":    {Enabled: false, Config: json.RawMessage(`{}`)},
			"openrouter": {Enabled: false, Config: json.RawMessage(`{}`)},
			"cloudflare": {Enabled: false, Config: json.RawMessage(`{}`)},
			"nvidia-nim": {Enabled: false, Config: json.RawMessage(`{}`)},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}

	sharedHub, err := buildSharedHubFromConfig(store.Snapshot().Hub.SharedPool)
	if err != nil {
		t.Fatal(err)
	}
	defer sharedHub.Close()

	reg, _, err := registerAllProviders(store, sharedHub, nil, nil)
	if err != nil {
		t.Fatalf("registerAllProviders: %v", err)
	}
	defer reg.ShutdownAll(context.Background())

	all := reg.All()
	if len(all) != 9 {
		t.Fatalf("registered provider count = %d, want 9", len(all))
	}
	if _, removed := reg.Get("groq"); removed {
		t.Fatal("removed provider \"groq\" must not be registered")
	}

	freeIDs := []hub.ProviderID{"openrouter", "cloudflare", "nvidia-nim"}
	for _, id := range freeIDs {
		p, ok := reg.Get(id)
		if !ok {
			t.Fatalf("missing registered provider %q", id)
		}
		if _, isSource := p.(hub.UpstreamSourceProvider); !isSource {
			t.Fatalf("provider %q MUST implement hub.UpstreamSourceProvider", id)
		}
		if _, isRepo := p.(hub.UpstreamRepoProvider); isRepo {
			t.Fatalf("provider %q MUST NOT implement hub.UpstreamRepoProvider", id)
		}
	}

	repos := reg.UpstreamRepos()
	if len(repos) != 6 {
		t.Fatalf("UpstreamRepos len = %d, want 6 (opencode, claude, cmdcode, gemini, codebuddy, chatgpt): %+v", len(repos), repos)
	}
	gotIDs := make([]hub.ProviderID, 0, len(repos))
	for _, r := range repos {
		gotIDs = append(gotIDs, r.ProviderID)
	}
	for _, want := range []hub.ProviderID{"opencode", "claude", "cmdcode", "gemini", "codebuddy", "chatgpt"} {
		if !slices.Contains(gotIDs, want) {
			t.Fatalf("UpstreamRepos missing %q, got %v", want, gotIDs)
		}
	}
}

func TestMainCorruptFreeProviderConfigBootsDisabled(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
		"version": 1,
		"hub": {
			"data_dir": ".",
			"auth": {"username": "admin", "password": "secret-password-123", "session_ttl_minutes": 60}
		},
		"providers": {
			"opencode": {"enabled": false, "config": {}},
			"claude": {"enabled": false, "config": {}},
			"cmdcode": {"enabled": false, "config": {}},
			"gemini": {"enabled": false, "config": {}},
			"codebuddy": {"enabled": false, "config": {}},
			"chatgpt": {"enabled": false, "config": {}},
			"openrouter": {"enabled": true, "config": {"bogus_unknown_field": 123}},
			"cloudflare": {"enabled": false, "config": {}},
			"nvidia-nim": {"enabled": false, "config": {}}
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	redactor := security.NewRedactor()
	store, err := hub.NewConfigStore(cfgPath, redactor)
	if err != nil {
		t.Fatalf("NewConfigStore failed: %v", err)
	}
	sharedHub, err := buildSharedHubFromConfig(store.Snapshot().Hub.SharedPool)
	if err != nil {
		t.Fatal(err)
	}
	defer sharedHub.Close()

	reg, poolBackend, err := registerAllProviders(store, sharedHub, nil, nil)
	if err != nil {
		t.Fatalf("corrupt free provider config must NOT abort registerAllProviders: %v", err)
	}
	defer reg.ShutdownAll(context.Background())

	orProv, ok := reg.Get("openrouter")
	if !ok || orProv.Enabled() {
		t.Fatalf("expected openrouter to boot disabled on corrupt config (ok=%v enabled=%v)", ok, orProv.Enabled())
	}

	// Verify /healthz reports "ok" and AdminServer accepts Pool backend.
	router := hub.NewGatewayRouter(store, reg, hub.NewKeyStore(store), nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !containsStr(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("expected /healthz ok, got %d %s", rec.Code, rec.Body.String())
	}

	if _, err := hub.NewAdminServer(hub.AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     hub.NewAuthManager(store, nil),
		Keys:     hub.NewKeyStore(store),
		Pool:     poolBackend,
	}); err != nil {
		t.Fatalf("NewAdminServer with Pool backend failed: %v", err)
	}
}

func TestResolveEffectiveUpdatesInputs(t *testing.T) {
	t.Run("flag wins over env and config", func(t *testing.T) {
		t.Setenv("UNIFIED2API_CHANNEL", "dev")
		t.Setenv("UNIFIED2API_RELEASE_REPO", "env/repo")
		ch, repo, err := resolveEffectiveUpdatesInputs("production", "flag/repo", &hub.UpdatesConfig{
			Channel:     "auto",
			ReleaseRepo: "cfg/repo",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ch != "production" || repo != "flag/repo" {
			t.Fatalf("got (%q, %q), want (production, flag/repo)", ch, repo)
		}
	})

	t.Run("env wins over config when flag empty", func(t *testing.T) {
		t.Setenv("UNIFIED2API_CHANNEL", "production")
		t.Setenv("UNIFIED2API_RELEASE_REPO", "Thanhh2615/unified2api")
		ch, repo, err := resolveEffectiveUpdatesInputs("", "", &hub.UpdatesConfig{
			Channel:     "dev",
			ReleaseRepo: "cfg/repo",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ch != "production" || repo != hub.DefaultReleaseRepo {
			t.Fatalf("got (%q, %q), want (production, %s)", ch, repo, hub.DefaultReleaseRepo)
		}
	})

	t.Run("falls back to config repo and default repo", func(t *testing.T) {
		t.Setenv("UNIFIED2API_CHANNEL", "")
		t.Setenv("UNIFIED2API_RELEASE_REPO", "")
		ch, repo, err := resolveEffectiveUpdatesInputs("", "", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ch != "" || repo != hub.DefaultReleaseRepo {
			t.Fatalf("got (%q, %q), want ('', %s)", ch, repo, hub.DefaultReleaseRepo)
		}
	})
}

func TestIsSupervisedProcess(t *testing.T) {
	makeEnv := func(pairs map[string]string) func(string) string {
		return func(k string) string { return pairs[k] }
	}

	if isSupervisedProcess(makeEnv(map[string]string{})) {
		t.Fatal("expected standalone process with empty env to be unsupervised")
	}
	for _, key := range []string{"pm_id", "PM2_HOME", "PM2_USAGE", "INVOCATION_ID"} {
		if !isSupervisedProcess(makeEnv(map[string]string{key: "1"})) {
			t.Fatalf("expected env %s to mark process as supervised", key)
		}
	}
	if !isSupervisedProcess(makeEnv(map[string]string{"UNIFIED2API_SUPERVISED": "1"})) {
		t.Fatal("expected UNIFIED2API_SUPERVISED=1 to force supervised mode")
	}
	if !isSupervisedProcess(makeEnv(map[string]string{"UNIFIED2API_SUPERVISED": "true"})) {
		t.Fatal("expected UNIFIED2API_SUPERVISED=true to force supervised mode")
	}
	if isSupervisedProcess(makeEnv(map[string]string{"PM2_HOME": "/home/u/.pm2", "UNIFIED2API_SUPERVISED": "0"})) {
		t.Fatal("expected UNIFIED2API_SUPERVISED=0 to override PM2_HOME")
	}
}

func containsStr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && func() bool {
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	}())
}

func TestPoolAdminAssignsChatGPTProxy(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	redactor := security.NewRedactor()

	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			SharedPool: &hub.SharedPoolConfig{
				Proxies: []hub.SharedProxyConfig{
					{ID: "px-cg-1", Name: "Proxy-1", URL: "socks5://127.0.0.1:1080", Enabled: true},
				},
			},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"chatgpt": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}

	sharedHub, err := buildSharedHubFromConfig(store.Snapshot().Hub.SharedPool)
	if err != nil {
		t.Fatal(err)
	}
	defer sharedHub.Close()

	reg, poolBackend, err := registerAllProviders(store, sharedHub, nil, nil)
	if err != nil {
		t.Fatalf("registerAllProviders: %v", err)
	}
	defer reg.ShutdownAll(context.Background())

	cgProv, ok := reg.Get("chatgpt")
	if !ok {
		t.Fatal("missing chatgpt provider")
	}

	adminRec := httptest.NewRecorder()
	// Minimal well-formed 3-segment base64url JWT for ChatGPT access_token validation.
	testJWT := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJlbWFpbCI6InBvb2wtdGVzdEBleGFtcGxlLmNvbSIsImV4cCI6MTk5OTk5OTk5OX0.sig"
	createReq := httptest.NewRequest(http.MethodPost, "/accounts", strings.NewReader(`{"email":"pool-test@example.com","access_token":"`+testJWT+`"}`))
	createReq.Header.Set("Content-Type", "application/json")
	cgProv.AdminHandler(hub.AdminDeps{RefreshSecrets: func() {}}).ServeHTTP(adminRec, createReq)
	if adminRec.Code != http.StatusCreated && adminRec.Code != http.StatusOK {
		t.Fatalf("create chatgpt account status=%d body=%s", adminRec.Code, adminRec.Body.String())
	}

	var created struct {
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
		ID string `json:"id"`
	}
	if err := json.Unmarshal(adminRec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	acctID := created.Account.ID
	if acctID == "" {
		acctID = created.ID
	}
	if acctID == "" {
		t.Fatalf("empty created account id: %s", adminRec.Body.String())
	}

	assignResp, err := poolBackend.AssignProxies(context.Background(), hub.ProxyAssignRequest{
		Mode:          hub.ProxyAssignModeSingle,
		TargetProxyID: "px-cg-1",
		Targets:       []hub.ProxyAssignTargetRef{{ProviderID: "chatgpt", AccountID: acctID}},
	})
	if err != nil {
		t.Fatalf("AssignProxies(single): %v", err)
	}
	if assignResp.AppliedCount != 1 {
		t.Fatalf("AppliedCount = %d, want 1", assignResp.AppliedCount)
	}
	if len(assignResp.Proxies) != 1 || assignResp.Proxies[0].AssignedByProvider["chatgpt"] != 1 {
		t.Fatalf("expected chatgpt count=1 on px-cg-1, got %+v", assignResp.Proxies)
	}

	unassignResp, err := poolBackend.AssignProxies(context.Background(), hub.ProxyAssignRequest{
		Mode:    hub.ProxyAssignModeUnassign,
		Targets: []hub.ProxyAssignTargetRef{{ProviderID: "chatgpt", AccountID: acctID}},
	})
	if err != nil {
		t.Fatalf("AssignProxies(unassign): %v", err)
	}
	if unassignResp.AppliedCount != 1 {
		t.Fatalf("unassign AppliedCount = %d, want 1", unassignResp.AppliedCount)
	}
	if len(unassignResp.Proxies) != 1 || unassignResp.Proxies[0].AssignedByProvider["chatgpt"] != 0 {
		t.Fatalf("expected chatgpt count=0 after unassign, got %+v", unassignResp.Proxies)
	}
}

func TestPoolAdminAssignsCodeBuddyProxy(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	redactor := security.NewRedactor()

	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			SharedPool: &hub.SharedPoolConfig{
				Proxies: []hub.SharedProxyConfig{
					{ID: "px-cb-1", Name: "Proxy-CB-1", URL: "http://u:pw@127.0.0.1:8899", Enabled: true},
				},
			},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"codebuddy": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}

	sharedHub, err := buildSharedHubFromConfig(store.Snapshot().Hub.SharedPool)
	if err != nil {
		t.Fatal(err)
	}
	defer sharedHub.Close()

	reg, poolBackend, err := registerAllProviders(store, sharedHub, nil, nil)
	if err != nil {
		t.Fatalf("registerAllProviders: %v", err)
	}
	defer reg.ShutdownAll(context.Background())

	cbProv, ok := reg.Get("codebuddy")
	if !ok {
		t.Fatal("missing codebuddy provider")
	}

	rec := httptest.NewRecorder()
	createReq := httptest.NewRequest(http.MethodPost, "/accounts", strings.NewReader(`{"name":"cb-pool-1","region":"intl","api_key":"ck_pool_test_key_12345"}`))
	createReq.Header.Set("Content-Type", "application/json")
	cbProv.AdminHandler(hub.AdminDeps{RefreshSecrets: func() {}}).ServeHTTP(rec, createReq)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create codebuddy account status=%d body=%s", rec.Code, rec.Body.String())
	}

	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created codebuddy account failed: err=%v body=%s", err, rec.Body.String())
	}

	assignResp, err := poolBackend.AssignProxies(context.Background(), hub.ProxyAssignRequest{
		Mode:          hub.ProxyAssignModeSingle,
		TargetProxyID: "px-cb-1",
		Targets:       []hub.ProxyAssignTargetRef{{ProviderID: "codebuddy", AccountID: created.ID}},
	})
	if err != nil {
		t.Fatalf("AssignProxies(single): %v", err)
	}
	if assignResp.AppliedCount != 1 {
		t.Fatalf("AppliedCount = %d, want 1", assignResp.AppliedCount)
	}
	if len(assignResp.Proxies) != 1 || assignResp.Proxies[0].AssignedByProvider["codebuddy"] != 1 {
		t.Fatalf("expected codebuddy count=1 on px-cb-1, got %+v", assignResp.Proxies)
	}

	unassignResp, err := poolBackend.AssignProxies(context.Background(), hub.ProxyAssignRequest{
		Mode:    hub.ProxyAssignModeUnassign,
		Targets: []hub.ProxyAssignTargetRef{{ProviderID: "codebuddy", AccountID: created.ID}},
	})
	if err != nil {
		t.Fatalf("AssignProxies(unassign): %v", err)
	}
	if unassignResp.AppliedCount != 1 || unassignResp.Proxies[0].AssignedByProvider["codebuddy"] != 0 {
		t.Fatalf("expected codebuddy count=0 after unassign, got %+v", unassignResp.Proxies)
	}
}

func TestConvertSharedResilienceAndPoolAdapterPreserveBoolFlags(t *testing.T) {
	defaulted := convertSharedResilience(nil)
	if !defaulted.AutoPauseEnabled() || !defaulted.SingleFlightEnabled() {
		t.Fatalf("expected nil config flags to default true, got autoPause=%v singleFlight=%v",
			defaulted.AutoPauseEnabled(), defaulted.SingleFlightEnabled())
	}

	autoPauseFalse := false
	singleFlightFalse := false
	converted := convertSharedResilience(&hub.SharedResilienceConfig{
		BaseCooldownSec:      15,
		AutoPauseProxy:       &autoPauseFalse,
		SingleFlightRecovery: &singleFlightFalse,
	})
	autoPauseFalse = true
	singleFlightFalse = true
	if converted.AutoPauseEnabled() || converted.SingleFlightEnabled() {
		t.Fatalf("expected explicit false flags to survive convertSharedResilience without caller aliasing, got autoPause=%v singleFlight=%v",
			converted.AutoPauseEnabled(), converted.SingleFlightEnabled())
	}

	initAutoPause := false
	initSingleFlight := true
	sharedHub, err := buildSharedHubFromConfig(&hub.SharedPoolConfig{
		Resilience: &hub.SharedResilienceConfig{
			BaseCooldownSec:      20,
			AutoPauseProxy:       &initAutoPause,
			SingleFlightRecovery: &initSingleFlight,
		},
	})
	if err != nil {
		t.Fatalf("buildSharedHubFromConfig: %v", err)
	}
	defer sharedHub.Close()

	adapter := &poolAdminAdapter{sh: sharedHub}
	got := adapter.Resilience()
	if got.AutoPauseProxy == nil || *got.AutoPauseProxy {
		t.Fatalf("expected initial AutoPauseProxy=false, got %v", got.AutoPauseProxy)
	}
	if got.SingleFlightRecovery == nil || !*got.SingleFlightRecovery {
		t.Fatalf("expected initial SingleFlightRecovery=true, got %v", got.SingleFlightRecovery)
	}

	nextAutoPause := true
	nextSingleFlight := false
	if err := adapter.UpdateResilience(hub.SharedResilienceConfig{
		BaseCooldownSec:      30,
		AutoPauseProxy:       &nextAutoPause,
		SingleFlightRecovery: &nextSingleFlight,
	}); err != nil {
		t.Fatalf("UpdateResilience: %v", err)
	}
	updated := adapter.Resilience()
	if updated.AutoPauseProxy == nil || !*updated.AutoPauseProxy {
		t.Fatalf("expected updated AutoPauseProxy=true, got %v", updated.AutoPauseProxy)
	}
	if updated.SingleFlightRecovery == nil || *updated.SingleFlightRecovery {
		t.Fatalf("expected updated SingleFlightRecovery=false, got %v", updated.SingleFlightRecovery)
	}

	// Ensure reading Resilience() does not alias internal state.
	*updated.SingleFlightRecovery = true
	reRead := adapter.Resilience()
	if reRead.SingleFlightRecovery == nil || *reRead.SingleFlightRecovery {
		t.Fatalf("expected internal SingleFlightRecovery to remain false after mutating returned pointer")
	}

	var _ freekit.ResilienceConfig = converted
}

func TestMainImportBackupFlagRestoresBeforeBoot(t *testing.T) {
	srcDir := t.TempDir()
	srcData := filepath.Join(srcDir, "data")
	if err := os.MkdirAll(srcData, 0o755); err != nil {
		t.Fatal(err)
	}
	srcCfgPath := filepath.Join(srcData, "config.json")
	srcStore, err := hub.SaveInitialConfig(srcCfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: ".",
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			APIKeys: []hub.APIKeyRecord{{ID: "k-cli", Name: "cli", Key: "sk-cli-restore", Scopes: []string{"*"}, Enabled: true}},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcData, "bridge_tokens.json"), []byte(`{"version":1,"tokens":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var zipBuf bytes.Buffer
	if _, err := hub.ExportDataBackupZip(context.Background(), srcStore, "v1.2.3", &zipBuf); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "u2a-backup.zip")
	if err := os.WriteFile(zipPath, zipBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	dstData := filepath.Join(t.TempDir(), "data")
	dstCfg := filepath.Join(dstData, "config.json")
	if err := run([]string{"-config", dstCfg, "-import-backup", zipPath, "-import-only"}); err != nil {
		t.Fatalf("run -import-backup failed: %v", err)
	}
	loaded, err := hub.NewConfigStore(dstCfg, security.NewRedactor())
	if err != nil {
		t.Fatalf("load restored config: %v", err)
	}
	if len(loaded.Snapshot().Hub.APIKeys) != 1 || loaded.Snapshot().Hub.APIKeys[0].Key != "sk-cli-restore" {
		t.Fatalf("unexpected restored api keys: %+v", loaded.Snapshot().Hub.APIKeys)
	}
	if _, err := os.Stat(filepath.Join(dstData, "bridge_tokens.json")); err != nil {
		t.Fatalf("expected bridge_tokens.json restored: %v", err)
	}
}

func TestCLIUpdateDoesNotMutateStartupState(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	missingPath := filepath.Join(dir, "absent", "config.json")
	dataPath := filepath.Join(dir, "unused-data")
	config := []byte(`{
		// A normal JSONC config with a password still pending migration.
		"hub": {"data_dir":"unused-data","auth":{"password":"legacy-test-password"},"updates":{"channel":"dev","release_repo":"test-owner/test-repo"}}
	}`)
	if err := os.WriteFile(cfgPath, config, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UNIFIED2API_CHANNEL", "")
	t.Setenv("UNIFIED2API_RELEASE_REPO", "")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"conflicting flags", []string{"-config", missingPath, "-check-update", "-update"}, "cannot be combined"},
		{"missing config", []string{"-config", missingPath, "-check-update", "-release-channel", "dev"}, "production channel"},
		{"config dev channel", []string{"-config", cfgPath, "-check-update"}, "production channel"},
		{"dev apply", []string{"-config", cfgPath, "-update"}, "production channel"},
		{"incompatible import", []string{"-config", cfgPath, "-check-update", "-import-backup", "not-read.zip"}, "cannot be combined"},
		{"invalid config path", []string{"-config", dir, "-check-update", "-release-channel", "dev"}, "load config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := run(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("run error = %v, want %q", err, tc.want)
			}
		})
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil || !bytes.Equal(got, config) {
		t.Errorf("update CLI modified the existing configuration (read error: %v)", err)
	}
	for _, path := range []string{dataPath, filepath.Dir(missingPath)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("update CLI must not create %s: %v", path, err)
		}
	}
}

func TestRunCLIUpdateCheckAndApply(t *testing.T) {
	const latestTag = "v1.1.0"
	assetBytes := []byte("new-binary-payload-v1.1.0")
	sum := sha256.Sum256(assetBytes)
	sha := hex.EncodeToString(sum[:])

	var serverURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     latestTag,
				"name":         "Release " + latestTag,
				"html_url":     "https://github.com/Thanhh2615/unified2api/releases/tag/" + latestTag,
				"published_at": "2026-12-15T10:00:00Z",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": serverURL + "/download/unified2api-windows-amd64.exe",
						"size":                 len(assetBytes),
						"digest":               "sha256:" + sha,
					},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/unified2api-windows-amd64.exe"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(assetBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	serverURL = srv.URL

	// 1. Check update reports newer version available.
	checkOut := t.TempDir()
	checkSnap, err := runCLIUpdateCheck(context.Background(), cliUpdateConfig{
		CurrentVersion: "v1.0.0",
		Repo:           hub.DefaultReleaseRepo,
		APIBaseURL:     srv.URL,
	})
	if err != nil {
		t.Fatalf("runCLIUpdateCheck: %v", err)
	}
	if !checkSnap.AnyUpdate || len(checkSnap.Items) != 1 || checkSnap.Items[0].LatestVersion != latestTag {
		t.Fatalf("unexpected check snapshot: %+v", checkSnap)
	}

	// 2. Apply update stages/swaps binary using temp paths and test hooks.
	exeDir := t.TempDir()
	fakeExe := filepath.Join(exeDir, "unified2api.exe")
	if err := os.WriteFile(fakeExe, []byte("old-binary-v1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := runCLIUpdateApply(context.Background(), cliUpdateConfig{
		CurrentVersion:          "v1.0.0",
		Repo:                    hub.DefaultReleaseRepo,
		APIBaseURL:              srv.URL,
		DataDir:                 checkOut,
		ExecutablePath:          fakeExe,
		GOOS:                    "windows",
		GOARCH:                  "amd64",
		AllowInsecureURLForTest: true,
	}, latestTag)
	if err != nil {
		t.Fatalf("runCLIUpdateApply: %v", err)
	}
	if !res.Applied || res.Version != latestTag {
		t.Fatalf("unexpected apply result: %+v", res)
	}
	gotBytes, err := os.ReadFile(fakeExe)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBytes) != string(assetBytes) {
		t.Fatalf("replaced binary mismatch: got %q want %q", gotBytes, assetBytes)
	}

	// 3. Apply rejects unsupported OS with manual guidance instead of failing.
	manualRes, err := runCLIUpdateApply(context.Background(), cliUpdateConfig{
		CurrentVersion:          "v1.0.0",
		Repo:                    hub.DefaultReleaseRepo,
		APIBaseURL:              srv.URL,
		DataDir:                 t.TempDir(),
		ExecutablePath:          fakeExe,
		GOOS:                    "linux",
		GOARCH:                  "amd64",
		AllowInsecureURLForTest: true,
	}, latestTag)
	if err != nil {
		t.Fatalf("runCLIUpdateApply linux: %v", err)
	}
	if !manualRes.Manual || manualRes.Applied {
		t.Fatalf("expected manual result on linux, got %+v", manualRes)
	}
}
