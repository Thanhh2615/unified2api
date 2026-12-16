package hub

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"unified2api/internal/fsutil"
)

const (
	// DataBackupFormat identifies unified2api portable data backup archives.
	DataBackupFormat = "unified2api-data-backup"
	// DataBackupVersion is the manifest schema version supported by this build.
	DataBackupVersion = 1

	// MaxDataImportZipBytes caps uploaded backup ZIP size.
	MaxDataImportZipBytes int64 = 64 << 20
	// MaxDataImportEntryBytes caps any single uncompressed entry inside a backup ZIP.
	MaxDataImportEntryBytes int64 = 64 << 20
	// MaxDataImportTotalBytes caps total uncompressed bytes across all entries in a backup ZIP.
	MaxDataImportTotalBytes int64 = 128 << 20
	maxManifestJSONBytes    int64 = 1 << 20

	pendingImportDirName = ".pending-import"
	readyManifestName    = "ready.json"
)

// DataBackupFileEntry records one whitelisted file inside a backup archive.
type DataBackupFileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// DataBackupManifest describes the contents and integrity digests of a backup archive.
type DataBackupManifest struct {
	Format     string                `json:"format"`
	Version    int                   `json:"version"`
	ExportedAt string                `json:"exported_at"`
	AppVersion string                `json:"app_version"`
	Excludes   []string              `json:"excludes,omitempty"`
	Files      []DataBackupFileEntry `json:"files"`
}

// DataImportStageResult describes the outcome of staging a validated data import.
type DataImportStageResult struct {
	Staged          bool     `json:"staged"`
	FilesCount      int      `json:"files_count"`
	IncludedPaths   []string `json:"included_paths"`
	Restarting      bool     `json:"restarting,omitempty"`
	Manual          bool     `json:"manual,omitempty"`
	BootID          string   `json:"boot_id,omitempty"`
	RequiresRelogin bool     `json:"requires_relogin,omitempty"`
}

type pendingImportReady struct {
	Version          int                   `json:"version"`
	TargetConfigPath string                `json:"target_config_path"`
	TargetDataDir    string                `json:"target_data_dir"`
	StagingDir       string                `json:"staging_dir"`
	CreatedAt        string                `json:"created_at"`
	Files            []DataBackupFileEntry `json:"files"`
}

var fixedBackupPaths = []string{
	"bridge_tokens.json",
	"claude/app.db",
	"gemini/gemini.db",
	"chatgpt/chatgpt.db",
	"cmdcode/usage.json",
	"compression/rtk/filters.toml",
	"compression/rtk/filters.json",
}

func sqliteLogPruneTables(archiveRel string) []string {
	switch archiveRel {
	case "claude/app.db":
		return []string{"api_logs"}
	case "gemini/gemini.db":
		return []string{"requests"}
	default:
		return nil
	}
}

func isAllowedBackupArchivePath(rel string) bool {
	if rel == "" || strings.ContainsAny(rel, "\\:\x00") || strings.HasPrefix(rel, "/") {
		return false
	}
	cleaned := path.Clean(rel)
	if cleaned != rel || cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return false
	}
	if cleaned == "config.json" || slices.Contains(fixedBackupPaths, cleaned) {
		return true
	}
	if dir, base, ok := strings.Cut(cleaned, "/"); ok && !strings.Contains(base, "/") {
		lower := strings.ToLower(base)
		if strings.Contains(lower, ".tmp") || strings.HasSuffix(lower, ".log") || strings.Contains(lower, ".bak") {
			return false
		}
		switch dir {
		case "freekit":
			return strings.HasSuffix(lower, ".json") && len(base) > len(".json")
		case "opencode":
			return strings.HasPrefix(lower, "config.json.") && strings.HasSuffix(lower, ".json")
		}
	}
	return false
}

// ExportDataBackupZip writes all unified2api persistent state (excluding logs and backups)
// as a checksummed ZIP archive into dst without mutating live files or open SQLite DBs.
func ExportDataBackupZip(ctx context.Context, store *ConfigStore, appVersion string, dst io.Writer) (DataBackupManifest, error) {
	if store == nil {
		return DataBackupManifest{}, errors.New("config store is required")
	}
	if dst == nil {
		return DataBackupManifest{}, errors.New("destination writer is required")
	}

	snap := store.Snapshot()
	if err := normalizeRoot(&snap); err != nil {
		return DataBackupManifest{}, fmt.Errorf("normalize config snapshot: %w", err)
	}
	cfgBytes, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return DataBackupManifest{}, fmt.Errorf("marshal config snapshot: %w", err)
	}
	cfgBytes = append(cfgBytes, '\n')

	dataDir := store.DataDir()
	tmpDir, err := os.MkdirTemp("", "unified2api-export-*")
	if err != nil {
		return DataBackupManifest{}, fmt.Errorf("create export scratch dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	zw := zip.NewWriter(dst)
	now := time.Now().UTC()
	var entries []DataBackupFileEntry

	writeEntry := func(rel string, src io.Reader) error {
		hdr := &zip.FileHeader{
			Name:     rel,
			Method:   zip.Deflate,
			Modified: now,
		}
		hdr.SetMode(0o600)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return fmt.Errorf("create zip entry %s: %w", rel, err)
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, h), src)
		if err != nil {
			return fmt.Errorf("write zip entry %s: %w", rel, err)
		}
		entries = append(entries, DataBackupFileEntry{
			Path:   rel,
			Size:   n,
			SHA256: hex.EncodeToString(h.Sum(nil)),
		})
		return nil
	}

	if err := writeEntry("config.json", bytes.NewReader(cfgBytes)); err != nil {
		_ = zw.Close()
		return DataBackupManifest{}, err
	}

	candidates, err := collectDataBackupPaths(dataDir)
	if err != nil {
		_ = zw.Close()
		return DataBackupManifest{}, err
	}

	for _, rel := range candidates {
		if rel == "config.json" {
			continue
		}
		srcPath := filepath.Join(dataDir, filepath.FromSlash(rel))
		if strings.HasSuffix(rel, ".db") {
			stagedSQLite, err := stageCleanSQLiteForExport(ctx, srcPath, sqliteLogPruneTables(rel), tmpDir, len(entries))
			if err != nil {
				_ = zw.Close()
				return DataBackupManifest{}, fmt.Errorf("export sqlite %s: %w", rel, err)
			}
			f, err := os.Open(stagedSQLite)
			if err != nil {
				_ = zw.Close()
				return DataBackupManifest{}, err
			}
			wErr := writeEntry(rel, f)
			_ = f.Close()
			if wErr != nil {
				_ = zw.Close()
				return DataBackupManifest{}, wErr
			}
			continue
		}

		f, err := os.Open(srcPath)
		if err != nil {
			_ = zw.Close()
			return DataBackupManifest{}, fmt.Errorf("open %s: %w", rel, err)
		}
		wErr := writeEntry(rel, f)
		_ = f.Close()
		if wErr != nil {
			_ = zw.Close()
			return DataBackupManifest{}, wErr
		}
	}

	manifest := DataBackupManifest{
		Format:     DataBackupFormat,
		Version:    DataBackupVersion,
		ExportedAt: now.Format(time.RFC3339),
		AppVersion: strings.TrimSpace(appVersion),
		Excludes:   []string{"logs", "claude.api_logs", "gemini.requests", "compression.telemetry"},
		Files:      entries,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = zw.Close()
		return DataBackupManifest{}, fmt.Errorf("marshal export manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')

	mHdr := &zip.FileHeader{Name: "manifest.json", Method: zip.Deflate, Modified: now}
	mHdr.SetMode(0o600)
	mw, err := zw.CreateHeader(mHdr)
	if err != nil {
		_ = zw.Close()
		return DataBackupManifest{}, fmt.Errorf("create manifest entry: %w", err)
	}
	if _, err := mw.Write(manifestBytes); err != nil {
		_ = zw.Close()
		return DataBackupManifest{}, fmt.Errorf("write manifest entry: %w", err)
	}
	if err := zw.Close(); err != nil {
		return DataBackupManifest{}, fmt.Errorf("finalize zip: %w", err)
	}
	return manifest, nil
}

func collectDataBackupPaths(dataDir string) ([]string, error) {
	var out []string
	for _, rel := range fixedBackupPaths {
		if info, err := os.Lstat(filepath.Join(dataDir, filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
			out = append(out, rel)
		}
	}
	for _, sub := range []string{"freekit", "opencode"} {
		dirPath := filepath.Join(dataDir, sub)
		items, err := os.ReadDir(dirPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s directory: %w", sub, err)
		}
		names := make([]string, 0, len(items))
		for _, item := range items {
			if item.IsDir() || item.Type()&os.ModeSymlink != 0 {
				continue
			}
			rel := sub + "/" + item.Name()
			if isAllowedBackupArchivePath(rel) {
				names = append(names, rel)
			}
		}
		slices.Sort(names)
		out = append(out, names...)
	}
	return out, nil
}

func stageCleanSQLiteForExport(ctx context.Context, srcDBPath string, pruneTables []string, tmpDir string, idx int) (string, error) {
	dstDBPath := filepath.Join(tmpDir, fmt.Sprintf("db-%d.db", idx))
	if err := BackupSQLiteDatabase(ctx, srcDBPath, dstDBPath, true); err != nil {
		return "", err
	}
	if len(pruneTables) == 0 {
		return dstDBPath, nil
	}

	db, err := sql.Open("sqlite", sqliteFileURI(dstDBPath, "busy_timeout(5000)"))
	if err != nil {
		return "", fmt.Errorf("open temp sqlite for pruning: %w", err)
	}
	existing := make(map[string]struct{})
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table';")
	if err == nil {
		for rows.Next() {
			var name string
			if scanErr := rows.Scan(&name); scanErr == nil {
				existing[name] = struct{}{}
			}
		}
		_ = rows.Close()
	}

	pruned := false
	for _, tbl := range pruneTables {
		if _, ok := existing[tbl]; !ok {
			continue
		}
		quoted := `"` + strings.ReplaceAll(tbl, `"`, `""`) + `"`
		if _, err := db.ExecContext(ctx, "DELETE FROM "+quoted+";"); err != nil {
			_ = db.Close()
			return "", fmt.Errorf("prune table %s: %w", tbl, err)
		}
		pruned = true
	}
	if pruned {
		if _, err := db.ExecContext(ctx, "VACUUM;"); err != nil {
			_ = db.Close()
			return "", fmt.Errorf("vacuum pruned sqlite: %w", err)
		}
	}
	if err := db.Close(); err != nil {
		return "", err
	}
	removeSQLiteSidecars(dstDBPath)
	if err := verifySQLiteIntegrity(ctx, dstDBPath); err != nil {
		return "", err
	}
	return dstDBPath, nil
}

func removeSQLiteSidecars(dbPath string) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(dbPath + suffix)
	}
}

// StageDataImportZip validates a backup ZIP and atomically stages its payload for pre-boot activation.
func StageDataImportZip(ctx context.Context, zipPath, targetConfigPath, targetDataDir string) (DataImportStageResult, error) {
	if strings.TrimSpace(zipPath) == "" || strings.TrimSpace(targetConfigPath) == "" {
		return DataImportStageResult{}, errors.New("backup zip and target config path are required")
	}
	zipInfo, err := os.Stat(zipPath)
	if err != nil {
		return DataImportStageResult{}, fmt.Errorf("stat backup archive: %w", err)
	}
	if zipInfo.Size() <= 0 {
		return DataImportStageResult{}, errors.New("backup archive is empty")
	}
	if zipInfo.Size() > MaxDataImportZipBytes {
		return DataImportStageResult{}, fmt.Errorf("backup archive exceeds %d byte limit", MaxDataImportZipBytes)
	}

	absConfig, err := filepath.Abs(strings.TrimSpace(targetConfigPath))
	if err != nil {
		return DataImportStageResult{}, fmt.Errorf("resolve target config path: %w", err)
	}
	absDataDir := filepath.Dir(absConfig)
	if strings.TrimSpace(targetDataDir) != "" {
		absDataDir, err = filepath.Abs(strings.TrimSpace(targetDataDir))
		if err != nil {
			return DataImportStageResult{}, fmt.Errorf("resolve target data dir: %w", err)
		}
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return DataImportStageResult{}, fmt.Errorf("open backup zip: %w", err)
	}
	defer zr.Close()

	zipFiles := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return DataImportStageResult{}, fmt.Errorf("symlinks are forbidden in backup archive: %s", f.Name)
		}
		if _, dup := zipFiles[f.Name]; dup {
			return DataImportStageResult{}, fmt.Errorf("duplicate archive entry: %s", f.Name)
		}
		zipFiles[f.Name] = f
	}

	mf, hasManifest := zipFiles["manifest.json"]
	if !hasManifest {
		return DataImportStageResult{}, errors.New("backup archive missing manifest.json")
	}
	manifestBytes, err := readBoundedZipFile(mf, maxManifestJSONBytes)
	if err != nil {
		return DataImportStageResult{}, fmt.Errorf("read manifest.json: %w", err)
	}
	var manifest DataBackupManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return DataImportStageResult{}, fmt.Errorf("parse manifest.json: %w", err)
	}
	if manifest.Format != DataBackupFormat || manifest.Version != DataBackupVersion {
		return DataImportStageResult{}, fmt.Errorf("unsupported backup format %q v%d", manifest.Format, manifest.Version)
	}
	if len(manifest.Files) == 0 {
		return DataImportStageResult{}, errors.New("backup manifest contains no files")
	}

	expected := make(map[string]DataBackupFileEntry, len(manifest.Files))
	for _, entry := range manifest.Files {
		if !isAllowedBackupArchivePath(entry.Path) {
			return DataImportStageResult{}, fmt.Errorf("disallowed backup path %q", entry.Path)
		}
		if _, dup := expected[entry.Path]; dup {
			return DataImportStageResult{}, fmt.Errorf("duplicate manifest entry %q", entry.Path)
		}
		if _, ok := zipFiles[entry.Path]; !ok {
			return DataImportStageResult{}, fmt.Errorf("manifest references missing archive file %q", entry.Path)
		}
		if entry.Size < 0 || entry.Size > MaxDataImportEntryBytes {
			return DataImportStageResult{}, fmt.Errorf("invalid entry size for %q", entry.Path)
		}
		expected[entry.Path] = entry
	}
	for name := range zipFiles {
		if name == "manifest.json" {
			continue
		}
		if _, ok := expected[name]; !ok {
			return DataImportStageResult{}, fmt.Errorf("archive contains unlisted entry %q", name)
		}
	}
	if _, hasConfig := expected["config.json"]; !hasConfig {
		return DataImportStageResult{}, errors.New("backup archive missing config.json")
	}

	pendingRoot := filepath.Join(absDataDir, pendingImportDirName)
	if err := os.MkdirAll(pendingRoot, 0o755); err != nil {
		return DataImportStageResult{}, fmt.Errorf("create pending import dir: %w", err)
	}
	stagingDir, err := os.MkdirTemp(pendingRoot, "staging-*")
	if err != nil {
		return DataImportStageResult{}, fmt.Errorf("create staging dir: %w", err)
	}
	keepStaging := false
	defer func() {
		if !keepStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	var totalBytes int64
	stagedEntries := make([]DataBackupFileEntry, 0, len(manifest.Files))
	includedPaths := make([]string, 0, len(manifest.Files))

	for _, entry := range manifest.Files {
		zf := zipFiles[entry.Path]
		raw, err := readBoundedZipFile(zf, MaxDataImportEntryBytes)
		if err != nil {
			return DataImportStageResult{}, fmt.Errorf("extract %s: %w", entry.Path, err)
		}
		totalBytes += int64(len(raw))
		if totalBytes > MaxDataImportTotalBytes {
			return DataImportStageResult{}, fmt.Errorf("extracted backup exceeds %d byte total limit", MaxDataImportTotalBytes)
		}
		sum := sha256.Sum256(raw)
		actualSHA := hex.EncodeToString(sum[:])
		if !strings.EqualFold(actualSHA, entry.SHA256) || int64(len(raw)) != entry.Size {
			return DataImportStageResult{}, fmt.Errorf("checksum or size mismatch for %s", entry.Path)
		}

		finalEntry := DataBackupFileEntry{
			Path:   entry.Path,
			Size:   int64(len(raw)),
			SHA256: actualSHA,
		}
		if entry.Path == "config.json" {
			raw, finalEntry, err = validateAndNormalizeImportedConfig(raw, absConfig, absDataDir)
			if err != nil {
				return DataImportStageResult{}, err
			}
		}

		stagedPath := filepath.Join(stagingDir, filepath.FromSlash(entry.Path))
		if err := os.MkdirAll(filepath.Dir(stagedPath), 0o755); err != nil {
			return DataImportStageResult{}, fmt.Errorf("create staged dir for %s: %w", entry.Path, err)
		}
		if err := os.WriteFile(stagedPath, raw, 0o600); err != nil {
			return DataImportStageResult{}, fmt.Errorf("write staged %s: %w", entry.Path, err)
		}
		if strings.HasSuffix(entry.Path, ".db") {
			if err := verifySQLiteIntegrity(ctx, stagedPath); err != nil {
				return DataImportStageResult{}, fmt.Errorf("sqlite integrity check %s: %w", entry.Path, err)
			}
		}

		stagedEntries = append(stagedEntries, finalEntry)
		includedPaths = append(includedPaths, entry.Path)
	}

	cleanupOldStagingDirs(pendingRoot, filepath.Base(stagingDir))

	ready := pendingImportReady{
		Version:          DataBackupVersion,
		TargetConfigPath: absConfig,
		TargetDataDir:    absDataDir,
		StagingDir:       filepath.Base(stagingDir),
		CreatedAt:        time.Now().UTC().Format(time.RFC3339),
		Files:            stagedEntries,
	}
	readyBytes, err := json.MarshalIndent(ready, "", "  ")
	if err != nil {
		return DataImportStageResult{}, fmt.Errorf("marshal ready marker: %w", err)
	}
	readyPath := filepath.Join(pendingRoot, readyManifestName)
	if err := fsutil.WriteFileAtomic(readyPath, append(readyBytes, '\n'), false); err != nil {
		return DataImportStageResult{}, fmt.Errorf("write ready marker: %w", err)
	}
	keepStaging = true

	return DataImportStageResult{
		Staged:        true,
		FilesCount:    len(stagedEntries),
		IncludedPaths: includedPaths,
	}, nil
}

func validateAndNormalizeImportedConfig(raw []byte, absConfigPath, absDataDir string) ([]byte, DataBackupFileEntry, error) {
	stripped, err := stripJSONC(raw)
	if err != nil {
		return nil, DataBackupFileEntry{}, fmt.Errorf("parse imported config.json: %w", err)
	}
	var root RootConfig
	if err := decodeStrictObject(stripped, &root); err != nil {
		return nil, DataBackupFileEntry{}, fmt.Errorf("validate imported config.json: %w", err)
	}
	root.Hub.DataDir = computeHubDataDir(filepath.Dir(absConfigPath), absDataDir)
	if err := normalizeRoot(&root); err != nil {
		return nil, DataBackupFileEntry{}, fmt.Errorf("normalize imported config.json: %w", err)
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, DataBackupFileEntry{}, fmt.Errorf("encode normalized imported config: %w", err)
	}
	out = append(out, '\n')
	sum := sha256.Sum256(out)
	return out, DataBackupFileEntry{
		Path:   "config.json",
		Size:   int64(len(out)),
		SHA256: hex.EncodeToString(sum[:]),
	}, nil
}

func computeHubDataDir(configDir, dataDir string) string {
	cleanCfg := filepath.Clean(configDir)
	cleanData := filepath.Clean(dataDir)
	if rel, err := filepath.Rel(cleanCfg, cleanData); err == nil && strings.TrimSpace(rel) != "" && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return cleanData
}

func readBoundedZipFile(zf *zip.File, maxBytes int64) ([]byte, error) {
	rc, err := zf.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("entry %q exceeds %d byte limit", zf.Name, maxBytes)
	}
	return raw, nil
}

func cleanupOldStagingDirs(pendingRoot, keepBase string) {
	items, err := os.ReadDir(pendingRoot)
	if err != nil {
		return
	}
	for _, item := range items {
		if item.IsDir() && item.Name() != keepBase && strings.HasPrefix(item.Name(), "staging-") {
			_ = os.RemoveAll(filepath.Join(pendingRoot, item.Name()))
		}
	}
}

// ApplyPendingDataImport atomically installs a staged data import before ConfigStore or
// SQLite providers open any files, clearing stale WAL/SHM sidecars and rolling back on error.
func ApplyPendingDataImport(ctx context.Context, configPath string, logger *slog.Logger) (bool, error) {
	absConfig, err := filepath.Abs(strings.TrimSpace(configPath))
	if err != nil {
		return false, fmt.Errorf("resolve config path: %w", err)
	}
	pendingRoot, ready, ok, err := findPendingReadyManifest(absConfig)
	if err != nil || !ok {
		return false, err
	}

	stagingDir := filepath.Join(pendingRoot, filepath.Base(ready.StagingDir))
	if ready.StagingDir == "" || !strings.HasPrefix(filepath.Base(ready.StagingDir), "staging-") {
		return false, errors.New("pending import has invalid staging directory")
	}
	targetConfig := absConfig
	targetDataDir := strings.TrimSpace(ready.TargetDataDir)
	if targetDataDir == "" {
		targetDataDir = filepath.Dir(absConfig)
	}
	targetDataDir, err = filepath.Abs(targetDataDir)
	if err != nil {
		return false, fmt.Errorf("resolve target data dir: %w", err)
	}

	// Verify all staged digests and SQLite integrity before mutating live files.
	stagedData := make(map[string][]byte, len(ready.Files))
	for _, entry := range ready.Files {
		if !isAllowedBackupArchivePath(entry.Path) {
			return false, fmt.Errorf("pending import contains disallowed path %q", entry.Path)
		}
		stagedPath := filepath.Join(stagingDir, filepath.FromSlash(entry.Path))
		raw, err := os.ReadFile(stagedPath)
		if err != nil {
			return false, fmt.Errorf("read staged %s: %w", entry.Path, err)
		}
		sum := sha256.Sum256(raw)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), entry.SHA256) || int64(len(raw)) != entry.Size {
			return false, fmt.Errorf("pending import integrity mismatch for %s", entry.Path)
		}
		if strings.HasSuffix(entry.Path, ".db") {
			if err := verifySQLiteIntegrity(ctx, stagedPath); err != nil {
				return false, fmt.Errorf("pending sqlite verification %s: %w", entry.Path, err)
			}
		}
		stagedData[entry.Path] = raw
	}

	type restorePair struct {
		dst        string
		existed    bool
		backupPath string
	}
	backupDir, err := os.MkdirTemp(pendingRoot, "rollback-*")
	if err != nil {
		return false, fmt.Errorf("create rollback dir: %w", err)
	}

	appliedPairs := make([]restorePair, 0, len(ready.Files))
	rollback := func(cause error) error {
		for i := len(appliedPairs) - 1; i >= 0; i-- {
			p := appliedPairs[i]
			if p.existed {
				if prev, rErr := os.ReadFile(p.backupPath); rErr == nil {
					_ = os.WriteFile(p.dst, prev, 0o600)
				}
			} else {
				_ = os.Remove(p.dst)
			}
		}
		return cause
	}

	for idx, entry := range ready.Files {
		dstPath := filepath.Join(targetDataDir, filepath.FromSlash(entry.Path))
		if entry.Path == "config.json" {
			dstPath = targetConfig
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return false, rollback(fmt.Errorf("create target dir for %s: %w", entry.Path, err))
		}
		var pair restorePair
		pair.dst = dstPath
		if prevBytes, readErr := os.ReadFile(dstPath); readErr == nil {
			pair.existed = true
			pair.backupPath = filepath.Join(backupDir, fmt.Sprintf("prev-%d.bak", idx))
			if err := os.WriteFile(pair.backupPath, prevBytes, 0o600); err != nil {
				return false, rollback(fmt.Errorf("snapshot previous %s: %w", entry.Path, err))
			}
		}
		if strings.HasSuffix(entry.Path, ".db") {
			removeSQLiteSidecars(dstPath)
		}
		if err := fsutil.WriteFileAtomic(dstPath, stagedData[entry.Path], false); err != nil {
			return false, rollback(fmt.Errorf("install imported %s: %w", entry.Path, err))
		}
		appliedPairs = append(appliedPairs, pair)
	}

	_ = os.RemoveAll(pendingRoot)
	if logger != nil {
		logger.Info("applied pending unified2api data import before startup", "files", len(ready.Files), "config", targetConfig)
	}
	return true, nil
}

// ApplyDataBackupZipNow validates and immediately installs a backup ZIP onto disk before boot.
func ApplyDataBackupZipNow(ctx context.Context, zipPath, configPath, dataDir string, force bool, logger *slog.Logger) (DataImportStageResult, error) {
	absConfig, err := filepath.Abs(strings.TrimSpace(configPath))
	if err != nil {
		return DataImportStageResult{}, fmt.Errorf("resolve target config path: %w", err)
	}
	if err := guardOverwrite(absConfig, force, "target config"); err != nil {
		return DataImportStageResult{}, err
	}
	if strings.TrimSpace(dataDir) == "" {
		dataDir = resolveDataDirHint(absConfig)
	}
	staged, err := StageDataImportZip(ctx, zipPath, absConfig, dataDir)
	if err != nil {
		return DataImportStageResult{}, err
	}
	applied, err := ApplyPendingDataImport(ctx, absConfig, logger)
	if err != nil {
		return DataImportStageResult{}, err
	}
	if !applied {
		return DataImportStageResult{}, errors.New("staged data import did not apply")
	}
	return staged, nil
}

func resolveDataDirHint(absConfig string) string {
	cfgDir := filepath.Dir(absConfig)
	raw, err := os.ReadFile(absConfig)
	if err != nil {
		return cfgDir
	}
	stripped, err := stripJSONC(raw)
	if err != nil {
		return cfgDir
	}
	var root RootConfig
	if err := json.Unmarshal(stripped, &root); err != nil {
		return cfgDir
	}
	d := strings.TrimSpace(root.Hub.DataDir)
	if d == "" || d == "." {
		return cfgDir
	}
	if filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	return filepath.Join(cfgDir, d)
}

func findPendingReadyManifest(absConfig string) (string, pendingImportReady, bool, error) {
	candidates := []string{
		filepath.Join(resolveDataDirHint(absConfig), pendingImportDirName),
		filepath.Join(filepath.Dir(absConfig), pendingImportDirName),
	}
	seen := make(map[string]struct{}, 2)
	for _, pendingRoot := range candidates {
		cleaned := filepath.Clean(pendingRoot)
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		readyPath := filepath.Join(cleaned, readyManifestName)
		raw, err := os.ReadFile(readyPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", pendingImportReady{}, false, fmt.Errorf("read pending import marker %q: %w", readyPath, err)
		}
		var ready pendingImportReady
		if err := json.Unmarshal(raw, &ready); err != nil {
			return "", pendingImportReady{}, false, fmt.Errorf("parse pending import marker %q: %w", readyPath, err)
		}
		return cleaned, ready, true, nil
	}
	return "", pendingImportReady{}, false, nil
}
