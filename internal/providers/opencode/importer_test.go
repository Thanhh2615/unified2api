package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/hub"
)

func TestImportOpenCodeJSONCSidecarsAndOverwriteGuard(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	configJSONC := `{
  // OpenCode legacy JSONC config
  "listen": "127.0.0.1:8080",
  "server_keys": ["sk-legacy-1", "sk-legacy-disabled"],
  "server_key_metadata": {
    "6c449ec8a400a67e": {"name": "Legacy Main", "disabled": false}
  },
  "anonymous": true,
  "proxies": ["http://127.0.0.1:8888", "socks5://127.0.0.1:1080"],
  "webui": {
    "enabled": true,
    "username": "opencode-admin",
    "password_hash": "$argon2id$v=19$m=65536,t=3,p=2$c2FsdA$aGFzaA",
    "session_ttl_minutes": 720
  }
}`
	srcConfig := filepath.Join(srcDir, "config.json")
	if err := os.WriteFile(srcConfig, []byte(configJSONC), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecars := map[string]string{
		"config.json.rotation.json":                      `{"sota":{"order":["a"]}}`,
		"config.json.609206f1a809dc9f.availability.json": `{"models":{}}`,
		"config.json.models.catalog.json":                `{"updated_at":"2026-01-01T00:00:00Z"}`,
		"config.json.models.dev.json":                    `{"models":{}}`,
	}
	for name, content := range sidecars {
		if err := os.WriteFile(filepath.Join(srcDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var importerFn hub.ProviderImporterFunc = ImportOpenCode
	out, err := importerFn(context.Background(), hub.ProviderImportInput{
		ProviderID:    "opencode",
		SourceDir:     srcDir,
		TargetDataDir: dstDir,
		Force:         false,
	})
	if err != nil {
		t.Fatalf("ImportOpenCode failed: %v", err)
	}
	if !out.Enabled {
		t.Fatal("expected imported provider enabled")
	}
	if out.Auth == nil || out.Auth.Username != "opencode-admin" || !strings.HasPrefix(out.Auth.PasswordHash, "$argon2id$") {
		t.Fatalf("unexpected imported Auth: %+v", out.Auth)
	}
	if len(out.APIKeys) != 2 || len(out.APIKeys[0].Scopes) != 1 || out.APIKeys[0].Scopes[0] != "*" {
		t.Fatalf("unexpected imported APIKeys: %+v", out.APIKeys)
	}
	if len(out.CopiedFiles) != 4 {
		t.Fatalf("expected 4 sidecars copied, got %d (%v)", len(out.CopiedFiles), out.CopiedFiles)
	}
	for name, want := range sidecars {
		got, err := os.ReadFile(filepath.Join(dstDir, "opencode", name))
		if err != nil || string(got) != want {
			t.Fatalf("sidecar %s mismatch: got=%q err=%v", name, string(got), err)
		}
	}

	var storedCfg map[string]any
	if err := json.Unmarshal(out.Config, &storedCfg); err != nil {
		t.Fatal(err)
	}
	if proxies, ok := storedCfg["proxies"].([]any); !ok || len(proxies) != 2 {
		t.Fatalf("expected 2 proxies preserved in config, got %v", storedCfg["proxies"])
	}

	// Ensure source config was not mutated.
	afterSrc, err := os.ReadFile(srcConfig)
	if err != nil || string(afterSrc) != configJSONC {
		t.Fatal("source config.json was mutated during import")
	}

	// Overwrite guard must block second import with Force=false.
	if _, err := importerFn(context.Background(), hub.ProviderImportInput{
		ProviderID:    "opencode",
		SourceDir:     srcDir,
		TargetDataDir: dstDir,
		Force:         false,
	}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist with Force=false, got %v", err)
	}
}
