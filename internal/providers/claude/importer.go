package claude

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "github.com/glebarez/go-sqlite"
	"gopkg.in/yaml.v3"

	"unified2api/internal/hub"
	claudeconfig "unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/router"
)

// ImportClaude migrates a legacy claude2api installation into unified2api
// without mutating SourceDir, using Hub's online SQLite VACUUM INTO backup.
func ImportClaude(ctx context.Context, in hub.ProviderImportInput) (hub.ProviderImportOutcome, error) {
	if strings.TrimSpace(in.SourceDir) == "" {
		return hub.ProviderImportOutcome{}, errors.New("claude source directory is required")
	}
	if strings.TrimSpace(in.TargetDataDir) == "" {
		return hub.ProviderImportOutcome{}, errors.New("target data directory is required")
	}

	srcDir, err := filepath.Abs(in.SourceDir)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("resolve source directory: %w", err)
	}
	targetDataDir, err := filepath.Abs(in.TargetDataDir)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("resolve target data directory: %w", err)
	}

	settings := claudeconfig.Settings{
		WebHost:                    "127.0.0.1",
		WebPort:                    8789,
		WebUCHost:                  defaultUCHost,
		StatusCheckIntervalSeconds: 21600,
		ChatDelete:                 true,
		MaxChatHistoryLength:       12000,
	}

	var warnings []string
	hasConfig := false
	cfgPath := filepath.Join(srcDir, "config.yaml")
	if data, readErr := os.ReadFile(cfgPath); readErr == nil {
		hasConfig = true
		if err := yaml.Unmarshal(data, &settings); err != nil {
			return hub.ProviderImportOutcome{}, fmt.Errorf("parse %q: %w", cfgPath, err)
		}
	} else if errors.Is(readErr, os.ErrNotExist) {
		warnings = append(warnings, "config.yaml not found in claude source directory; using defaults")
	} else {
		return hub.ProviderImportOutcome{}, fmt.Errorf("read %q: %w", cfgPath, readErr)
	}

	settings.Proxy = strings.TrimSpace(settings.Proxy)
	settings.WebHost = strings.TrimSpace(settings.WebHost)
	if settings.WebHost == "" {
		settings.WebHost = "127.0.0.1"
	}
	settings.WebUCHost = strings.TrimSpace(settings.WebUCHost)
	if settings.WebUCHost == "" {
		settings.WebUCHost = defaultUCHost
	}
	if settings.StatusCheckIntervalSeconds < 21600 {
		settings.StatusCheckIntervalSeconds = 21600
	}
	if settings.MaxChatHistoryLength <= 0 {
		settings.MaxChatHistoryLength = 12000
	}
	if settings.RetryCount < 0 {
		settings.RetryCount = 0
	} else if settings.RetryCount > 8 {
		settings.RetryCount = 8
	}
	if strings.TrimSpace(settings.AdminPassword) != "" {
		warnings = append(warnings, "legacy claude admin_password was not imported; Hub authentication manages dashboard access")
		settings.AdminPassword = ""
	}

	mirrorListen := defaultMirrorListen
	if settings.WebPort > 0 {
		mirrorListen = net.JoinHostPort(settings.WebHost, strconv.Itoa(settings.WebPort))
	} else {
		settings.WebPort = 8789
	}

	srcDB := locateClaudeDB(srcDir)
	if srcDB == "" && !hasConfig {
		return hub.ProviderImportOutcome{}, fmt.Errorf("no config.yaml or app.db found in %q", srcDir)
	}

	var copiedFiles []string
	var apiKeys []hub.APIKeyRecord
	if srcDB != "" {
		dstDB := filepath.Join(targetDataDir, "claude", "app.db")
		if err := hub.BackupSQLiteDatabase(ctx, srcDB, dstDB, in.Force); err != nil {
			return hub.ProviderImportOutcome{}, fmt.Errorf("backup claude database: %w", err)
		}
		copiedFiles = append(copiedFiles, dstDB)

		keys, err := readImportedAPIKeys(ctx, dstDB)
		if err != nil {
			return hub.ProviderImportOutcome{}, fmt.Errorf("read imported claude api_keys: %w", err)
		}
		apiKeys = keys
	} else {
		warnings = append(warnings, "app.db not found in claude source directory; no accounts or API keys imported")
	}

	rawConfig, err := router.MarshalPersistedSettings(settings)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("encode imported claude config: %w", err)
	}

	return hub.ProviderImportOutcome{
		Enabled: true,
		Mirror: &hub.MirrorConfig{
			Enabled:          true,
			Listen:           mirrorListen,
			LegacyAPIEnabled: false,
		},
		Config:      rawConfig,
		APIKeys:     apiKeys,
		CopiedFiles: copiedFiles,
		Warnings:    warnings,
	}, nil
}

func locateClaudeDB(srcDir string) string {
	for _, candidate := range []string{
		filepath.Join(srcDir, "data", "app.db"),
		filepath.Join(srcDir, "app.db"),
	} {
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func readImportedAPIKeys(ctx context.Context, dstDBPath string) ([]hub.APIKeyRecord, error) {
	db, err := sql.Open("sqlite", repository.SQLiteURI(dstDBPath, "busy_timeout(5000)"))
	if err != nil {
		return nil, err
	}
	defer db.Close()

	var tableName string
	err = db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='api_keys'`).Scan(&tableName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	hasScopeCols, err := hasAPIKeyScopeColumns(ctx, db)
	if err != nil {
		return nil, err
	}

	query := `SELECT id, key, name, enabled, created_at FROM api_keys ORDER BY id ASC`
	if hasScopeCols {
		query = `SELECT id, key, name, enabled, created_at, COALESCE(scope_type, 'all'), COALESCE(scope_accounts, ''), COALESCE(scope_plans, '') FROM api_keys ORDER BY id ASC`
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var keys []hub.APIKeyRecord
	for rows.Next() {
		var (
			id              int64
			keyVal          string
			name            string
			enabled         bool
			createdAt       string
			scopeType       string
			scopeAccountsJS string
			scopePlansJS    string
		)
		if hasScopeCols {
			err = rows.Scan(&id, &keyVal, &name, &enabled, &createdAt, &scopeType, &scopeAccountsJS, &scopePlansJS)
		} else {
			err = rows.Scan(&id, &keyVal, &name, &enabled, &createdAt)
		}
		if err != nil {
			return nil, err
		}
		keyVal = strings.TrimSpace(keyVal)
		if keyVal == "" {
			continue
		}
		providerScopes, err := decodeImportedClaudeKeyScope(scopeType, scopeAccountsJS, scopePlansJS)
		if err != nil {
			return nil, fmt.Errorf("decode scope for imported claude key %q: %w", strings.TrimSpace(name), err)
		}
		keys = append(keys, hub.APIKeyRecord{
			ID:             "claude-" + strconv.FormatInt(id, 10),
			Name:           strings.TrimSpace(name),
			Key:            keyVal,
			Scopes:         []string{"*"},
			ProviderScopes: providerScopes,
			Enabled:        enabled,
			CreatedAt:      strings.TrimSpace(createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return keys, nil
}

func hasAPIKeyScopeColumns(ctx context.Context, db *sql.DB) (bool, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(api_keys)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	cols := make(map[string]bool)
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return false, err
		}
		cols[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return cols["scope_type"] && cols["scope_accounts"] && cols["scope_plans"], nil
}

func decodeImportedClaudeKeyScope(scopeType, accountsJSON, plansJSON string) (map[hub.ProviderID]hub.ProviderKeyScope, error) {
	var rawAccounts []string
	if trimmed := strings.TrimSpace(accountsJSON); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &rawAccounts); err != nil {
			return nil, err
		}
	}
	var rawPlans []string
	if trimmed := strings.TrimSpace(plansJSON); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &rawPlans); err != nil {
			return nil, err
		}
	}
	st, accounts, plans, err := repository.NormalizeAPIKeyScope(scopeType, rawAccounts, rawPlans)
	if err != nil {
		return nil, err
	}
	if st == repository.ScopeAll {
		return nil, nil
	}
	return map[hub.ProviderID]hub.ProviderKeyScope{
		providerID: {
			Mode:     st,
			Accounts: accounts,
			Plans:    plans,
		},
	}, nil
}
