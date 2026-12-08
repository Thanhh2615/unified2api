package claude

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/security"
)

func TestNewProviderContractsAndLifecycle(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: tmp,
			Auth:    hub.AuthConfig{Username: "admin", Password: "super-long-admin-password"},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"claude": {
				Enabled: true,
				Mirror:  &hub.MirrorConfig{Enabled: true, Listen: "127.0.0.1:8789", LegacyAPIEnabled: false},
				Config:  json.RawMessage(`{"proxy":"http://user:pass-secret@127.0.0.1:7890","retry_count":2,"web_uc_host":"uc.localhost"}`),
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}

	p, err := NewProvider(store)
	if err != nil {
		t.Fatalf("NewProvider failed: %v", err)
	}
	t.Cleanup(func() {
		if err := p.Shutdown(context.Background()); err != nil {
			t.Errorf("Shutdown failed: %v", err)
		}
	})

	if p.ID() != "claude" || p.Name() == "" || !p.Enabled() || p.MaxBodyBytes() != 20<<20 {
		t.Fatalf("unexpected provider identity/limits: id=%q name=%q enabled=%v max=%d", p.ID(), p.Name(), p.Enabled(), p.MaxBodyBytes())
	}
	if p.MirrorListenAddr() != "127.0.0.1:8789" {
		t.Fatalf("MirrorListenAddr = %q, want 127.0.0.1:8789", p.MirrorListenAddr())
	}

	repoMeta := p.UpstreamRepo()
	if repoMeta.ProviderID != "claude" ||
		repoMeta.ProviderName != "Claude2API" ||
		repoMeta.Repo != "basketikun/claude2api" ||
		repoMeta.RepoURL != "https://github.com/basketikun/claude2api" ||
		repoMeta.Branch != "main" ||
		repoMeta.EmbeddedVersion != "v1.2.0" ||
		repoMeta.EmbeddedCommit != "34d9122f1265ed904cb9ee787612cf001b8ecc9b" ||
		repoMeta.RawVersionURL != "https://raw.githubusercontent.com/basketikun/claude2api/main/VERSION" {
		t.Fatalf("unexpected UpstreamRepo meta: %+v", repoMeta)
	}

	now := time.Now().UTC()
	if err := repository.UpsertAccount(&repository.Account{
		Email:            "alice@example.com",
		OrgUUID:          "org-1",
		Cookies:          map[string]string{"sessionKey": "sk-ant-secret-123"},
		Status:           "active",
		SubscriptionPlan: "claude_pro",
		Models: []repository.AccountModel{
			{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Thinking: true, ContextWindow: 200000},
		},
		ModelsUpdatedAt: &now,
	}); err != nil {
		t.Fatal(err)
	}

	if err := repository.UpsertAccount(&repository.Account{
		Email:            "bob-free@example.com",
		OrgUUID:          "org-2",
		Cookies:          map[string]string{"sessionKey": "sk-ant-secret-free"},
		Status:           "active",
		SubscriptionPlan: "claude_free",
		Models: []repository.AccountModel{
			{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", Thinking: false, ContextWindow: 200000},
		},
		ModelsUpdatedAt: &now,
	}); err != nil {
		t.Fatal(err)
	}

	models, err := p.Models(context.Background())
	if err != nil {
		t.Fatalf("Models failed: %v", err)
	}
	if len(models) != 3 || models[0].ID != "claude-sonnet-4-6" || models[1].ID != "claude-sonnet-4-6-thinking" || models[2].ID != "claude-haiku-4-5" {
		t.Fatalf("unexpected models: %+v", models)
	}
	if !p.HandlesModel(context.Background(), "claude-sonnet-4-6") || !p.HandlesModel(context.Background(), "claude-sonnet-4-6-thinking") || !p.HandlesModel(context.Background(), "claude-haiku-4-5") {
		t.Fatal("expected HandlesModel true for claude-sonnet-4-6, thinking variant, and haiku")
	}
	if p.HandlesModel(context.Background(), "gpt-4o") {
		t.Fatal("expected HandlesModel false for gpt-4o")
	}

	// Gateway API key scoped to claude_free hides alice's Sonnet models cleanly.
	freeCtx := hub.WithGatewayAPIKey(context.Background(), hub.APIKeyRecord{
		ID:     "key-free",
		Scopes: []string{"claude"},
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"claude": {Mode: "plans", Plans: []string{"claude_free"}},
		},
		Enabled: true,
	})
	freeModels, err := p.Models(freeCtx)
	if err != nil {
		t.Fatalf("Models(freeCtx) failed: %v", err)
	}
	if len(freeModels) != 1 || freeModels[0].ID != "claude-haiku-4-5" {
		t.Fatalf("unexpected free-scoped models: %+v", freeModels)
	}
	if p.HandlesModel(freeCtx, "claude-sonnet-4-6") || !p.HandlesModel(freeCtx, "claude-haiku-4-5") {
		t.Fatal("HandlesModel did not enforce hub key plan scope")
	}

	// Gateway API key scoped specifically to alice hides bob-free's Haiku model.
	aliceCtx := hub.WithGatewayAPIKey(context.Background(), hub.APIKeyRecord{
		ID:     "key-alice",
		Scopes: []string{"claude"},
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"claude": {Mode: "accounts", Accounts: []string{"alice@example.com"}},
		},
		Enabled: true,
	})
	aliceModels, err := p.Models(aliceCtx)
	if err != nil {
		t.Fatalf("Models(aliceCtx) failed: %v", err)
	}
	if len(aliceModels) != 2 || aliceModels[0].ID != "claude-sonnet-4-6" {
		t.Fatalf("unexpected alice-scoped models: %+v", aliceModels)
	}
	if !p.HandlesModel(aliceCtx, "claude-sonnet-4-6") || p.HandlesModel(aliceCtx, "claude-haiku-4-5") {
		t.Fatal("HandlesModel did not enforce hub key account scope")
	}

	status := p.Status(context.Background())
	if status.Status != "ok" || status.ModelsCount != 3 || !status.HasMirror {
		t.Fatalf("unexpected status: %+v", status)
	}

	upstreams := p.UpstreamSources(context.Background())
	if len(upstreams) != 1 || upstreams[0].ActiveCount != 2 || upstreams[0].TotalCount != 2 || upstreams[0].Status != "ok" {
		t.Fatalf("unexpected upstreams: %+v", upstreams)
	}

	secrets := p.Secrets()
	if !slices.Contains(secrets, "sk-ant-secret-123") || !slices.Contains(secrets, "pass-secret") {
		t.Fatalf("expected sessionKey and proxy password in Secrets(), got %v", secrets)
	}

	// Verify Gateway, Admin, and Mirror handlers respond cleanly.
	gwRec := httptest.NewRecorder()
	gwReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil).WithContext(freeCtx)
	p.GatewayHandler().ServeHTTP(gwRec, gwReq)
	if gwRec.Code != http.StatusOK || strings.Contains(gwRec.Body.String(), "claude-sonnet-4-6") || !strings.Contains(gwRec.Body.String(), "claude-haiku-4-5") {
		t.Fatalf("GatewayHandler /v1/models did not enforce scoped hub key = %d: %s", gwRec.Code, gwRec.Body.String())
	}

	adminRec := httptest.NewRecorder()
	p.AdminHandler(hub.AdminDeps{}).ServeHTTP(adminRec, httptest.NewRequest(http.MethodGet, "/accounts", nil))
	if adminRec.Code != http.StatusOK {
		t.Fatalf("AdminHandler /accounts = %d: %s", adminRec.Code, adminRec.Body.String())
	}

	mirrorH, err := p.MirrorHandler(hub.MirrorOptions{
		WebUIOrigins: func() []string { return []string{"http://127.0.0.1:8081"} },
	})
	if err != nil {
		t.Fatalf("MirrorHandler failed: %v", err)
	}
	mirrorRec := httptest.NewRecorder()
	mirrorH.ServeHTTP(mirrorRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if mirrorRec.Code != http.StatusFound {
		t.Fatalf("MirrorHandler / = %d", mirrorRec.Code)
	}
}
