package claude

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	_ "github.com/glebarez/go-sqlite"

	"unified2api/internal/hub"
)

func TestImportClaudeOnlineBackupAndAPIKeysAndSourceReadOnly(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "legacy-claude")
	srcData := filepath.Join(srcDir, "data")
	if err := os.MkdirAll(srcData, 0o755); err != nil {
		t.Fatal(err)
	}

	yamlContent := "proxy: http://127.0.0.1:7890\nweb_host: 127.0.0.1\nweb_port: 8787\nweb_uc_host: uc.localhost\nstatus_check_seconds: 21600\nretry_count: 3\ndelete_chat: true\nmax_history_length: 16000\nremove_invalid_account: true\ndetailed_api_log: true\n"
	cfgPath := filepath.Join(srcDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	srcDBPath := filepath.Join(srcData, "app.db")
	liveDB, err := sql.Open("sqlite", srcDBPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = liveDB.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE accounts (id INTEGER PRIMARY KEY, email TEXT UNIQUE NOT NULL);
		INSERT INTO accounts(email) VALUES ('alice@example.com');
		CREATE TABLE api_keys (id INTEGER PRIMARY KEY, key TEXT UNIQUE NOT NULL, name TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL DEFAULT '');
		INSERT INTO api_keys(key, name, enabled, created_at) VALUES ('sk-legacy-1', 'legacy-one', 1, '2026-12-01T00:00:00Z');
		INSERT INTO api_keys(key, name, enabled, created_at) VALUES ('sk-legacy-disabled', 'legacy-off', 0, '2026-12-01T00:00:00Z');
	`)
	if err != nil {
		liveDB.Close()
		t.Fatal(err)
	}
	defer liveDB.Close()

	// Uncheckpointed WAL frame: write while connection remains open.
	if _, err := liveDB.Exec(`INSERT INTO accounts(email) VALUES ('wal-only@example.com')`); err != nil {
		t.Fatal(err)
	}

	cfgBefore, _ := os.ReadFile(cfgPath)
	targetData := filepath.Join(tmp, "unified-data")

	outcome, err := ImportClaude(context.Background(), hub.ProviderImportInput{
		ProviderID:    "claude",
		SourceDir:     srcDir,
		TargetDataDir: targetData,
		Force:         false,
	})
	if err != nil {
		t.Fatalf("ImportClaude failed: %v", err)
	}

	if !outcome.Enabled || outcome.Mirror == nil || !outcome.Mirror.Enabled || outcome.Mirror.Listen != "127.0.0.1:8787" || outcome.Mirror.LegacyAPIEnabled {
		t.Fatalf("unexpected mirror outcome: %+v", outcome.Mirror)
	}
	var parsedCfg map[string]any
	if err := json.Unmarshal(outcome.Config, &parsedCfg); err != nil {
		t.Fatal(err)
	}
	if parsedCfg["proxy"] != "http://127.0.0.1:7890" || parsedCfg["web_uc_host"] != "uc.localhost" {
		t.Fatalf("unexpected imported config: %+v", parsedCfg)
	}
	if len(outcome.APIKeys) != 2 || outcome.APIKeys[0].Key != "sk-legacy-1" || !slices.Equal(outcome.APIKeys[0].Scopes, []string{"*"}) {
		t.Fatalf("unexpected imported API keys: %+v", outcome.APIKeys)
	}

	dstDBPath := filepath.Join(targetData, "claude", "app.db")
	if !slices.Contains(outcome.CopiedFiles, dstDBPath) {
		t.Fatalf("expected %q in CopiedFiles, got %v", dstDBPath, outcome.CopiedFiles)
	}

	dstDB, err := sql.Open("sqlite", dstDBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dstDB.Close()

	var integrity string
	if err := dstDB.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("target DB integrity_check = %q, err = %v", integrity, err)
	}
	var acctCount int
	if err := dstDB.QueryRow(`SELECT COUNT(*) FROM accounts`).Scan(&acctCount); err != nil || acctCount != 2 {
		t.Fatalf("expected 2 accounts (including WAL row), got %d, err=%v", acctCount, err)
	}

	// Source config untouched.
	cfgAfter, _ := os.ReadFile(cfgPath)
	if string(cfgAfter) != string(cfgBefore) {
		t.Fatal("source config.yaml was modified")
	}

	// Release the read handle first: Windows refuses to replace an open file.
	if err := dstDB.Close(); err != nil {
		t.Fatalf("close target DB before re-import: %v", err)
	}

	// Re-import without force must fail cleanly because target DB exists.
	_, err = ImportClaude(context.Background(), hub.ProviderImportInput{
		ProviderID:    "claude",
		SourceDir:     srcDir,
		TargetDataDir: targetData,
		Force:         false,
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on non-forced re-import, got %v", err)
	}

	// Re-import with force succeeds.
	if _, err := ImportClaude(context.Background(), hub.ProviderImportInput{
		ProviderID:    "claude",
		SourceDir:     srcDir,
		TargetDataDir: targetData,
		Force:         true,
	}); err != nil {
		t.Fatalf("forced re-import failed: %v", err)
	}
}

func TestImportClaudeV12APIKeyScopes(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "legacy-claude-v12")
	srcData := filepath.Join(srcDir, "data")
	if err := os.MkdirAll(srcData, 0o755); err != nil {
		t.Fatal(err)
	}

	srcDBPath := filepath.Join(srcData, "app.db")
	liveDB, err := sql.Open("sqlite", srcDBPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = liveDB.Exec(`
		CREATE TABLE api_keys (
			id INTEGER PRIMARY KEY,
			key TEXT UNIQUE NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			scope_type TEXT NOT NULL DEFAULT 'all',
			scope_accounts TEXT,
			scope_plans TEXT,
			created_at TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO api_keys(key, name, enabled, scope_type, scope_accounts, scope_plans, created_at)
			VALUES ('sk-v12-all', 'all-key', 1, 'all', '[]', '[]', '2026-12-08T00:00:00Z');
		INSERT INTO api_keys(key, name, enabled, scope_type, scope_accounts, scope_plans, created_at)
			VALUES ('sk-v12-accts', 'acct-key', 1, 'accounts', '["a@example.com","b@example.com"]', '[]', '2026-12-08T00:00:00Z');
		INSERT INTO api_keys(key, name, enabled, scope_type, scope_accounts, scope_plans, created_at)
			VALUES ('sk-v12-plans', 'plan-key', 1, 'plans', '[]', '["claude_pro","claude_max_5x"]', '2026-12-08T00:00:00Z');
	`)
	liveDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	targetData := filepath.Join(tmp, "unified-data-v12")
	outcome, err := ImportClaude(context.Background(), hub.ProviderImportInput{
		ProviderID:    "claude",
		SourceDir:     srcDir,
		TargetDataDir: targetData,
	})
	if err != nil {
		t.Fatalf("ImportClaude v1.2 failed: %v", err)
	}
	if len(outcome.APIKeys) != 3 {
		t.Fatalf("expected 3 imported keys, got %d", len(outcome.APIKeys))
	}
	if len(outcome.APIKeys[0].ProviderScopes) != 0 {
		t.Fatalf("expected wildcard key to have no provider sub-scope, got %+v", outcome.APIKeys[0].ProviderScopes)
	}
	acctScope := outcome.APIKeys[1].ProviderScopes["claude"]
	if acctScope.Mode != "accounts" || !slices.Equal(acctScope.Accounts, []string{"a@example.com", "b@example.com"}) {
		t.Fatalf("unexpected imported accounts scope: %+v", acctScope)
	}
	planScope := outcome.APIKeys[2].ProviderScopes["claude"]
	if planScope.Mode != "plans" || !slices.Equal(planScope.Plans, []string{"claude_pro", "claude_max_5x"}) {
		t.Fatalf("unexpected imported plans scope: %+v", planScope)
	}
}
