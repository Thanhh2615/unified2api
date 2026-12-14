package hub

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"unified2api/internal/search"
)

func TestSearchServiceManagerSkipsDisabledProviders(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: dir,
			Auth:    AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Search: SearchConfig{
				Enabled:    true,
				Order:      []string{"gemini"},
				TimeoutSec: 5,
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"gemini": {Enabled: false, Config: json.RawMessage(`{}`)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	disabledProv := &mockSearchProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "gemini", name: "Gemini", enabled: false, maxBodyBytes: 4096},
		results:             []search.Result{{Title: "Should Not Run", URL: "https://example.com"}},
	}
	reg := NewRegistry()
	if err := reg.Register(disabledProv); err != nil {
		t.Fatalf("Register: %v", err)
	}

	svc := NewSearchService(store, reg)
	if mgr := svc.Manager(); mgr != nil {
		t.Fatalf("expected nil Manager when only search provider is disabled, got %#v", mgr)
	}

	// Enabling the provider must register it again.
	disabledProv.enabled = true
	mgr := svc.Manager()
	if mgr == nil {
		t.Fatal("expected non-nil Manager when search provider is enabled")
	}
	results, err := mgr.Search(context.Background(), search.Request{Query: "go"})
	if err != nil || len(results) != 1 {
		t.Fatalf("Search() = (%v, %v), want 1 result", results, err)
	}
}
