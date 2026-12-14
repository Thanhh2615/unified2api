package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestDisabledProviderDefersSQLiteCreation(t *testing.T) {
	dataDir := t.TempDir()
	cfgPath := filepath.Join(dataDir, "config.json")
	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dataDir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"chatgpt": {Enabled: false, Config: json.RawMessage(`{}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig failed: %v", err)
	}

	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider failed: %v", err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()

	if p.Enabled() {
		t.Fatalf("expected chatgpt provider disabled by default")
	}
	st := p.Status(context.Background())
	if st.Status != "disabled" || st.ModelsCount == 0 {
		t.Fatalf("unexpected disabled status: %+v", st)
	}
	if _, err := p.Models(context.Background()); err != nil {
		t.Fatalf("Models failed: %v", err)
	}
	_ = p.Secrets()
	_ = p.UpstreamSources(context.Background())

	dbPath := filepath.Join(dataDir, "chatgpt", "chatgpt.db")
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected disabled provider not to create %s, stat err=%v", dbPath, err)
	}
}
