package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"unified2api/internal/security"
)

// ImportRequest specifies a legacy provider directory to migrate into unified2api.
type ImportRequest struct {
	ProviderID ProviderID
	SourceDir  string
}

// ImportOptions controls how legacy provider installations are merged into one unified config/data root.
type ImportOptions struct {
	TargetConfigPath string
	TargetDataDir    string
	GatewayListen    string
	WebUIListen      string
	WebUIEnabled     *bool
	Force            bool
	Sources          []ImportRequest
}

// ProviderImportInput passes validated source/target paths and overwrite policy to a provider importer.
type ProviderImportInput struct {
	ProviderID    ProviderID
	SourceDir     string
	TargetDataDir string
	Force         bool
}

// ProviderImportOutcome is the provider-agnostic migration output returned by a ProviderImporterFunc.
type ProviderImportOutcome struct {
	Enabled     bool
	Mirror      *MirrorConfig
	Config      json.RawMessage
	Auth        *AuthConfig
	APIKeys     []APIKeyRecord
	CopiedFiles []string
	Warnings    []string
}

// ProviderImporterFunc migrates one legacy provider installation without mutating SourceDir.
type ProviderImporterFunc func(ctx context.Context, in ProviderImportInput) (ProviderImportOutcome, error)

// ImportResult summarizes a completed unified import.
type ImportResult struct {
	ConfigPath  string
	DataDir     string
	Config      RootConfig
	Store       *ConfigStore
	CopiedFiles []string
	Warnings    []string
}

// Importer orchestrates provider-agnostic migrations into a single unified2api RootConfig.
type Importer struct {
	importers map[ProviderID]ProviderImporterFunc
	redactor  *security.Redactor
}

// NewImporter constructs an Importer with injected per-provider migration callbacks.
func NewImporter(importers map[ProviderID]ProviderImporterFunc, redactor *security.Redactor) *Importer {
	cloned := make(map[ProviderID]ProviderImporterFunc, len(importers))
	for id, fn := range importers {
		if fn != nil {
			cloned[id] = fn
		}
	}
	return &Importer{importers: cloned, redactor: redactor}
}

// Import migrates all requested legacy provider directories without mutating any source directory.
func (imp *Importer) Import(ctx context.Context, opts ImportOptions) (ImportResult, error) {
	if strings.TrimSpace(opts.TargetConfigPath) == "" {
		return ImportResult{}, errors.New("target config path is required")
	}
	if len(opts.Sources) == 0 {
		return ImportResult{}, errors.New("at least one import source is required")
	}

	targetConfigAbs, err := filepath.Abs(opts.TargetConfigPath)
	if err != nil {
		return ImportResult{}, fmt.Errorf("resolve target config path: %w", err)
	}
	configDir := filepath.Dir(targetConfigAbs)

	targetDataAbs := configDir
	if strings.TrimSpace(opts.TargetDataDir) != "" {
		targetDataAbs, err = filepath.Abs(opts.TargetDataDir)
		if err != nil {
			return ImportResult{}, fmt.Errorf("resolve target data dir: %w", err)
		}
	}

	if err := guardOverwrite(targetConfigAbs, opts.Force, "target config"); err != nil {
		return ImportResult{}, err
	}

	validatedSources, err := imp.validateSources(opts.Sources)
	if err != nil {
		return ImportResult{}, err
	}

	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return ImportResult{}, fmt.Errorf("create target config directory: %w", err)
	}
	if err := os.MkdirAll(targetDataAbs, 0o755); err != nil {
		return ImportResult{}, fmt.Errorf("create target data directory: %w", err)
	}

	type importedEntry struct {
		id      ProviderID
		outcome ProviderImportOutcome
	}
	entries := make([]importedEntry, 0, len(validatedSources))
	var copiedFiles []string
	var warnings []string

	for _, src := range validatedSources {
		fn := imp.importers[src.ProviderID]
		outcome, err := fn(ctx, ProviderImportInput{
			ProviderID:    src.ProviderID,
			SourceDir:     src.SourceDir,
			TargetDataDir: targetDataAbs,
			Force:         opts.Force,
		})
		if err != nil {
			return ImportResult{}, fmt.Errorf("import provider %s: %w", src.ProviderID, err)
		}
		entries = append(entries, importedEntry{id: src.ProviderID, outcome: outcome})
		copiedFiles = append(copiedFiles, outcome.CopiedFiles...)
		warnings = append(warnings, outcome.Warnings...)
	}

	hubDataDir := "."
	if rel, relErr := filepath.Rel(configDir, targetDataAbs); relErr == nil && rel != "" {
		hubDataDir = filepath.ToSlash(rel)
	} else {
		hubDataDir = targetDataAbs
	}

	gatewayListen := strings.TrimSpace(opts.GatewayListen)
	if gatewayListen == "" {
		gatewayListen = "127.0.0.1:8080"
	}
	webUIListen := strings.TrimSpace(opts.WebUIListen)
	if webUIListen == "" {
		webUIListen = "127.0.0.1:8081"
	}

	providersMap := make(map[ProviderID]ProviderEntry, len(entries))
	priority := make([]ProviderID, 0, len(entries))
	allIDs := make([]ProviderID, 0, len(entries))
	outcomes := make([]ProviderImportOutcome, 0, len(entries))

	for _, item := range entries {
		outcomes = append(outcomes, item.outcome)
		cfgJSON := slices.Clone(item.outcome.Config)
		if len(cfgJSON) == 0 {
			cfgJSON = json.RawMessage(`{}`)
		}
		var mirror *MirrorConfig
		if item.outcome.Mirror != nil {
			m := *item.outcome.Mirror
			mirror = &m
		}
		providersMap[item.id] = ProviderEntry{
			Enabled: item.outcome.Enabled,
			Mirror:  mirror,
			Config:  cfgJSON,
		}
		allIDs = append(allIDs, item.id)
		if item.outcome.Enabled {
			priority = append(priority, item.id)
		}
	}
	if len(priority) == 0 {
		priority = allIDs
	}

	adoptedAuth := adoptAuthConfig(outcomes)
	webUIEnabled := adoptedAuth.PasswordHash != "" || adoptedAuth.Password != ""
	if opts.WebUIEnabled != nil {
		webUIEnabled = *opts.WebUIEnabled
	}

	root := RootConfig{
		Version: 1,
		Hub: HubConfig{
			GatewayListen: gatewayListen,
			WebUIListen:   webUIListen,
			WebUIEnabled:  webUIEnabled,
			DataDir:       hubDataDir,
			Routing: RoutingConfig{
				DefaultProvider:      priority[0],
				Priority:             priority,
				ExposePrefixedModels: true,
			},
			Auth:    adoptedAuth,
			APIKeys: mergeImportedAPIKeys(outcomes),
		},
		Providers: providersMap,
	}

	store := &ConfigStore{path: targetConfigAbs, redactor: imp.redactor}
	if err := store.publish(cloneRoot(root), true); err != nil {
		return ImportResult{}, fmt.Errorf("persist imported configuration: %w", err)
	}

	return ImportResult{
		ConfigPath:  targetConfigAbs,
		DataDir:     targetDataAbs,
		Config:      store.Snapshot(),
		Store:       store,
		CopiedFiles: copiedFiles,
		Warnings:    warnings,
	}, nil
}

func (imp *Importer) validateSources(sources []ImportRequest) ([]ImportRequest, error) {
	seen := make(map[ProviderID]struct{}, len(sources))
	out := make([]ImportRequest, 0, len(sources))
	for _, src := range sources {
		if !validProviderID(src.ProviderID) {
			return nil, fmt.Errorf("invalid provider ID %q", src.ProviderID)
		}
		if _, dup := seen[src.ProviderID]; dup {
			return nil, fmt.Errorf("duplicate import provider %q", src.ProviderID)
		}
		seen[src.ProviderID] = struct{}{}
		if imp == nil || imp.importers[src.ProviderID] == nil {
			return nil, fmt.Errorf("no importer registered for provider %q", src.ProviderID)
		}
		absDir, err := filepath.Abs(strings.TrimSpace(src.SourceDir))
		if err != nil {
			return nil, fmt.Errorf("resolve source directory for %s: %w", src.ProviderID, err)
		}
		info, err := os.Stat(absDir)
		if err != nil {
			return nil, fmt.Errorf("stat source directory %q for %s: %w", absDir, src.ProviderID, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("source path %q for %s is not a directory", absDir, src.ProviderID)
		}
		out = append(out, ImportRequest{ProviderID: src.ProviderID, SourceDir: absDir})
	}
	return out, nil
}

func adoptAuthConfig(outcomes []ProviderImportOutcome) AuthConfig {
	var fallback *AuthConfig
	for _, out := range outcomes {
		if out.Auth == nil {
			continue
		}
		if strings.HasPrefix(out.Auth.PasswordHash, "$argon2id$") {
			return normalizeAdoptedAuth(*out.Auth)
		}
		if fallback == nil && (out.Auth.PasswordHash != "" || out.Auth.Password != "") {
			copyAuth := *out.Auth
			fallback = &copyAuth
		}
	}
	if fallback != nil {
		return normalizeAdoptedAuth(*fallback)
	}
	return AuthConfig{
		Username:          "admin",
		SessionTTLMinutes: 720,
	}
}

func normalizeAdoptedAuth(auth AuthConfig) AuthConfig {
	if strings.TrimSpace(auth.Username) == "" {
		auth.Username = "admin"
	}
	if auth.SessionTTLMinutes == 0 {
		auth.SessionTTLMinutes = 720
	}
	return auth
}

func mergeImportedAPIKeys(outcomes []ProviderImportOutcome) []APIKeyRecord {
	var merged []APIKeyRecord
	indexByKey := make(map[string]int)
	usedIDs := make(map[string]struct{})
	now := time.Now().UTC().Format(time.RFC3339Nano)

	for _, out := range outcomes {
		for _, rec := range out.APIKeys {
			key := strings.TrimSpace(rec.Key)
			if key == "" {
				continue
			}
			scopes := defaultImportedScopes(rec.Scopes)
			providerScopes := cloneProviderKeyScopes(rec.ProviderScopes)
			if idx, exists := indexByKey[key]; exists {
				existing := &merged[idx]
				existing.Scopes = mergeKeyScopes(existing.Scopes, scopes)
				existing.ProviderScopes = mergeProviderKeyScopes(existing.ProviderScopes, providerScopes)
				existing.Enabled = existing.Enabled || rec.Enabled
				if existing.Name == "" && strings.TrimSpace(rec.Name) != "" {
					existing.Name = strings.TrimSpace(rec.Name)
				}
				continue
			}
			id := strings.TrimSpace(rec.ID)
			for {
				if id != "" {
					if _, dup := usedIDs[id]; !dup {
						break
					}
				}
				id = randomHex(16)
			}
			usedIDs[id] = struct{}{}
			createdAt := strings.TrimSpace(rec.CreatedAt)
			if createdAt == "" {
				createdAt = now
			}
			indexByKey[key] = len(merged)
			merged = append(merged, APIKeyRecord{
				ID:             id,
				Name:           strings.TrimSpace(rec.Name),
				Key:            key,
				Scopes:         scopes,
				ProviderScopes: providerScopes,
				Enabled:        rec.Enabled,
				CreatedAt:      createdAt,
			})
		}
	}
	return merged
}

func defaultImportedScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return []string{"*"}
	}
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if s == "*" {
			return []string{"*"}
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}

func mergeKeyScopes(existing, incoming []string) []string {
	if slices.Contains(existing, "*") || slices.Contains(incoming, "*") {
		return []string{"*"}
	}
	out := slices.Clone(existing)
	for _, s := range incoming {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}

func mergeProviderKeyScopes(existing, incoming map[ProviderID]ProviderKeyScope) map[ProviderID]ProviderKeyScope {
	if len(existing) == 0 {
		return cloneProviderKeyScopes(incoming)
	}
	if len(incoming) == 0 {
		return cloneProviderKeyScopes(existing)
	}
	out := cloneProviderKeyScopes(existing)
	for pid, inScope := range incoming {
		cur, exists := out[pid]
		if !exists {
			out[pid] = ProviderKeyScope{
				Mode:     inScope.Mode,
				Accounts: slices.Clone(inScope.Accounts),
				Plans:    slices.Clone(inScope.Plans),
			}
			continue
		}
		if cur.Mode == "accounts" && inScope.Mode == "accounts" {
			cur.Accounts = mergeKeyScopes(cur.Accounts, inScope.Accounts)
			out[pid] = cur
		} else if cur.Mode == "plans" && inScope.Mode == "plans" {
			cur.Plans = mergeKeyScopes(cur.Plans, inScope.Plans)
			out[pid] = cur
		} else {
			delete(out, pid)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func guardOverwrite(targetPath string, force bool, label string) error {
	_, err := os.Lstat(targetPath)
	if err == nil {
		if !force {
			return fmt.Errorf("%s %q already exists (use -import-force to overwrite): %w", label, targetPath, os.ErrExist)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check %s %q: %w", label, targetPath, err)
	}
	return nil
}

func guardSQLiteJournals(dstAbs string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecar := dstAbs + suffix
		_, err := os.Lstat(sidecar)
		if err == nil {
			return fmt.Errorf("target database %q has active or unrecovered journal %q", dstAbs, sidecar)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("check target database journal %q: %w", sidecar, err)
		}
	}
	return nil
}

func sqliteFileURI(dbPath, pragma string) string {
	slashPath := filepath.ToSlash(dbPath)
	encoded := strings.NewReplacer(
		"%", "%25",
		"#", "%23",
		"?", "%3F",
	).Replace(slashPath)

	var uri string
	switch {
	case strings.HasPrefix(encoded, "//"):
		uri = "file:" + encoded
	case strings.HasPrefix(encoded, "/"):
		uri = "file://" + encoded
	default:
		uri = "file:///" + encoded
	}
	if pragma != "" {
		uri += "?_pragma=" + pragma
	}
	return uri
}

// BackupSQLiteDatabase performs an online SQLite backup using VACUUM INTO
// (including committed uncheckpointed WAL frames), verifies PRAGMA integrity_check == 'ok',
// and refuses to overwrite an existing dstPath unless force is true.
func BackupSQLiteDatabase(ctx context.Context, srcPath, dstPath string, force bool) error {
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(dstPath) == "" {
		return errors.New("source and destination SQLite paths are required")
	}
	srcAbs, err := filepath.Abs(srcPath)
	if err != nil {
		return fmt.Errorf("resolve source SQLite path: %w", err)
	}
	dstAbs, err := filepath.Abs(dstPath)
	if err != nil {
		return fmt.Errorf("resolve destination SQLite path: %w", err)
	}
	if srcAbs == dstAbs {
		return errors.New("source and destination SQLite paths must differ")
	}

	srcInfo, err := os.Stat(srcAbs)
	if err != nil {
		return fmt.Errorf("stat source SQLite database: %w", err)
	}
	if srcInfo.IsDir() {
		return fmt.Errorf("source SQLite path %q is a directory", srcAbs)
	}

	if dstInfo, err := os.Stat(dstAbs); err == nil {
		if os.SameFile(srcInfo, dstInfo) {
			return errors.New("source and destination SQLite paths refer to the same file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat target database %q: %w", dstAbs, err)
	}

	if err := guardOverwrite(dstAbs, force, "target database"); err != nil {
		return err
	}
	if err := guardSQLiteJournals(dstAbs); err != nil {
		return err
	}

	dstDir := filepath.Dir(dstAbs)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}

	stagedPath := filepath.Join(dstDir, ".sqlite-vacuum-"+randomHex(8)+".db")
	defer os.Remove(stagedPath)

	srcDB, err := sql.Open("sqlite", sqliteFileURI(srcAbs, "busy_timeout(5000)"))
	if err != nil {
		return fmt.Errorf("open source SQLite database: %w", err)
	}
	defer srcDB.Close()

	vacuumSQL := fmt.Sprintf("VACUUM INTO '%s'", strings.ReplaceAll(stagedPath, "'", "''"))
	if _, err := srcDB.ExecContext(ctx, vacuumSQL); err != nil {
		return fmt.Errorf("vacuum SQLite database: %w", err)
	}
	_ = srcDB.Close()

	if err := verifySQLiteIntegrity(ctx, stagedPath); err != nil {
		return err
	}

	if err := guardOverwrite(dstAbs, force, "target database"); err != nil {
		return err
	}
	if err := guardSQLiteJournals(dstAbs); err != nil {
		return err
	}
	if err := os.Rename(stagedPath, dstAbs); err != nil {
		return fmt.Errorf("install backed-up SQLite database: %w", err)
	}
	return nil
}

func verifySQLiteIntegrity(ctx context.Context, dbPath string) error {
	db, err := sql.Open("sqlite", sqliteFileURI(dbPath, "query_only(ON)"))
	if err != nil {
		return fmt.Errorf("open staged SQLite backup: %w", err)
	}
	defer db.Close()

	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check;").Scan(&result); err != nil {
		return fmt.Errorf("verify SQLite integrity: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(result), "ok") {
		return fmt.Errorf("SQLite integrity check failed: %s", result)
	}
	return nil
}
