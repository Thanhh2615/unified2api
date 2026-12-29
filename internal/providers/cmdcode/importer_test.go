package cmdcode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/providers/cmdcode/app"
)

func TestImportCmdCodeReadOnlySourceAndUsageMigration(t *testing.T) {
	srcDir := t.TempDir()
	dstDataDir := t.TempDir()

	yamlContent := `api_keys:
  - name: local-dev
    key: ccgw-dev-key-1111
  - name: disabled-key
    key: ccgw-off-key-2222
    enabled: false
admin_password: legacy-admin-password
commandcode:
  api_key: cc_legacy_single_key_9999
  base_url: https://custom.commandcode.test
  zdr: passthrough
exclude_models:
  - gpt-
disable_session_identity: true
new_models_default: expose
`
	cfgPath := filepath.Join(srcDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	usageContent := `{"total_requests":7,"prompt_tokens":100,"completion_tokens":50}`
	usagePath := filepath.Join(srcDir, "usage.json")
	if err := os.WriteFile(usagePath, []byte(usageContent), 0o600); err != nil {
		t.Fatalf("write usage.json: %v", err)
	}

	outcome, err := ImportCmdCode(context.Background(), hub.ProviderImportInput{
		ProviderID:    "cmdcode",
		SourceDir:     srcDir,
		TargetDataDir: dstDataDir,
		Force:         false,
	})
	if err != nil {
		t.Fatalf("ImportCmdCode: %v", err)
	}

	// Verify source files remain untouched.
	afterCfg, _ := os.ReadFile(cfgPath)
	if string(afterCfg) != yamlContent {
		t.Fatal("source config.yaml was mutated during import")
	}
	afterUsage, _ := os.ReadFile(usagePath)
	if string(afterUsage) != usageContent {
		t.Fatal("source usage.json was mutated during import")
	}

	if !outcome.Enabled {
		t.Fatal("expected imported cmdcode provider to be enabled")
	}
	if outcome.Auth == nil || outcome.Auth.Password != "legacy-admin-password" {
		t.Fatalf("expected legacy admin password adopted: %+v", outcome.Auth)
	}
	if len(outcome.APIKeys) != 2 || outcome.APIKeys[0].Key != "ccgw-dev-key-1111" || len(outcome.APIKeys[0].Scopes) != 1 || outcome.APIKeys[0].Scopes[0] != "cmdcode" {
		t.Fatalf("unexpected imported APIKeys: %+v", outcome.APIKeys)
	}
	if outcome.APIKeys[1].Enabled {
		t.Fatal("expected disabled client key to stay disabled")
	}

	var persisted app.PersistedConfig
	if err := json.Unmarshal(outcome.Config, &persisted); err != nil {
		t.Fatalf("decode persisted config: %v", err)
	}
	if persisted.BaseURL != "https://custom.commandcode.test" || persisted.ZDR != app.ZDRPassthrough || !persisted.DisableSessionIdentity {
		t.Fatalf("unexpected persisted settings: %+v", persisted)
	}
	if len(persisted.Accounts) != 1 || persisted.Accounts[0].APIKey != "cc_legacy_single_key_9999" {
		t.Fatalf("legacy single api_key not migrated into accounts: %+v", persisted.Accounts)
	}

	dstUsagePath := filepath.Join(dstDataDir, "cmdcode", "usage.json")
	copiedUsage, err := os.ReadFile(dstUsagePath)
	if err != nil || string(copiedUsage) != usageContent {
		t.Fatalf("usage.json not copied atomically: err=%v body=%q", err, string(copiedUsage))
	}

	// Force: false refuses to overwrite existing target usage.json with os.ErrExist.
	_, err = ImportCmdCode(context.Background(), hub.ProviderImportInput{
		ProviderID:    "cmdcode",
		SourceDir:     srcDir,
		TargetDataDir: dstDataDir,
		Force:         false,
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("second import without Force: err=%v, want os.ErrExist", err)
	}

	// Force: true overwrites cleanly.
	if _, err := ImportCmdCode(context.Background(), hub.ProviderImportInput{
		ProviderID:    "cmdcode",
		SourceDir:     srcDir,
		TargetDataDir: dstDataDir,
		Force:         true,
	}); err != nil {
		t.Fatalf("import with Force=true failed: %v", err)
	}
}

func TestImportCmdCodePreservesMoatCredits(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	yamlContent := `commandcode:
  base_url: https://custom.commandcode.test
  moat_credits: "on"
  accounts:
    - name: main
      api_key: cc_import_moat_key
`
	if err := os.WriteFile(filepath.Join(srcDir, "config.yaml"), []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	outcome, err := ImportCmdCode(context.Background(), hub.ProviderImportInput{
		ProviderID:    "cmdcode",
		SourceDir:     srcDir,
		TargetDataDir: dstDir,
	})
	if err != nil {
		t.Fatalf("ImportCmdCode: %v", err)
	}
	var persisted app.PersistedConfig
	if err := json.Unmarshal(outcome.Config, &persisted); err != nil {
		t.Fatalf("decode persisted config: %v", err)
	}
	if persisted.MoatCredits != app.MoatCreditsOn {
		t.Fatalf("persisted.MoatCredits = %q, want %q", persisted.MoatCredits, app.MoatCreditsOn)
	}
}
