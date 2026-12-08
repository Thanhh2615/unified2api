package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"unified2api/internal/security"
)

func TestImporterLiveSQLiteWALBackupIntegrityAndZeroSourceMutation(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "claude-legacy")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	srcDBPath := filepath.Join(srcDir, "app.db")

	// Open a live WAL-mode SQLite database with active uncheckpointed WAL frames.
	writerDB, err := sql.Open("sqlite", srcDBPath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		t.Fatalf("open writer db: %v", err)
	}
	defer writerDB.Close()

	if _, err := writerDB.Exec(`CREATE TABLE accounts (id INTEGER PRIMARY KEY, email TEXT NOT NULL);`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writerDB.Exec(`INSERT INTO accounts (email) VALUES ('alice@example.com'), ('bob@example.com');`); err != nil {
		t.Fatalf("insert rows: %v", err)
	}
	// Disable autocheckpoint so frames stay in -wal while writerDB remains open.
	if _, err := writerDB.Exec(`PRAGMA wal_autocheckpoint = 0;`); err != nil {
		t.Fatalf("disable autocheckpoint: %v", err)
	}
	if _, err := writerDB.Exec(`INSERT INTO accounts (email) VALUES ('wal-frame@example.com');`); err != nil {
		t.Fatalf("insert wal row: %v", err)
	}

	// WAL and main database bytes must stay unchanged. The SHM index holds
	// transient reader coordination state and is not durable source data.
	sourceHashes := sqliteSourceHashes(t, srcDBPath)

	targetDir := filepath.Join(tmp, "unified")
	targetConfig := filepath.Join(targetDir, "config.json")
	targetDB := filepath.Join(targetDir, "claude", "app.db")

	imp := NewImporter(map[ProviderID]ProviderImporterFunc{
		"claude": func(ctx context.Context, in ProviderImportInput) (ProviderImportOutcome, error) {
			dst := filepath.Join(in.TargetDataDir, "claude", "app.db")
			if err := BackupSQLiteDatabase(ctx, filepath.Join(in.SourceDir, "app.db"), dst, in.Force); err != nil {
				return ProviderImportOutcome{}, err
			}
			return ProviderImportOutcome{
				Enabled:     true,
				Config:      json.RawMessage(`{"db_path":"claude/app.db"}`),
				CopiedFiles: []string{dst},
			}, nil
		},
	}, nil)

	res, err := imp.Import(context.Background(), ImportOptions{
		TargetConfigPath: targetConfig,
		TargetDataDir:    targetDir,
		Sources: []ImportRequest{
			{ProviderID: "claude", SourceDir: srcDir},
		},
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if res.ConfigPath != targetConfig {
		t.Fatalf("config_path=%q, want %q", res.ConfigPath, targetConfig)
	}

	if sqliteSourceHashes(t, srcDBPath) != sourceHashes {
		t.Fatal("source SQLite database or WAL was mutated during backup")
	}

	// Verify backed-up DB passes PRAGMA integrity_check == 'ok' and includes WAL row.
	checkDB, err := sql.Open("sqlite", targetDB)
	if err != nil {
		t.Fatalf("open backup db: %v", err)
	}
	defer checkDB.Close()

	var integrity string
	if err := checkDB.QueryRow(`PRAGMA integrity_check;`).Scan(&integrity); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check=%q, want ok", integrity)
	}

	var count int
	if err := checkDB.QueryRow(`SELECT COUNT(*) FROM accounts WHERE email = 'wal-frame@example.com';`).Scan(&count); err != nil {
		t.Fatalf("query wal row: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected uncheckpointed WAL row in backup, got count=%d", count)
	}
}

func sqliteSourceHashes(t *testing.T, dbPath string) [2][32]byte {
	t.Helper()
	var hashes [2][32]byte
	for i, path := range []string{dbPath, dbPath + "-wal"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read SQLite source file: %v", err)
		}
		hashes[i] = sha256.Sum256(data)
	}
	return hashes
}

func TestImporterOverwriteGuardAndKeyDeduplication(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	targetConfig := filepath.Join(root, "config.json")
	const original = `{"not":"a root config"}`
	if err := os.WriteFile(targetConfig, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	hash, err := security.HashPassword("fixture-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	imp := NewImporter(map[ProviderID]ProviderImporterFunc{
		"opencode": func(_ context.Context, _ ProviderImportInput) (ProviderImportOutcome, error) {
			calls++
			return ProviderImportOutcome{
				Enabled: true,
				Auth:    &AuthConfig{Username: "legacy", Password: "fixture-legacy-password"},
				APIKeys: []APIKeyRecord{{ID: "legacy-id", Key: "legacy-shared-fixture", Enabled: true}},
			}, nil
		},
		"claude": func(_ context.Context, _ ProviderImportInput) (ProviderImportOutcome, error) {
			calls++
			return ProviderImportOutcome{
				Enabled: true,
				Auth:    &AuthConfig{Username: "adopted", PasswordHash: hash},
				APIKeys: []APIKeyRecord{
					{ID: "legacy-id", Key: "legacy-shared-fixture", Enabled: true},
					{ID: "legacy-id", Key: "legacy-other-fixture", Enabled: true},
				},
			}, nil
		},
	}, nil)
	opts := ImportOptions{
		TargetConfigPath: targetConfig,
		TargetDataDir:    filepath.Join(root, "data"),
		Sources:          []ImportRequest{{ProviderID: "opencode", SourceDir: source}, {ProviderID: "claude", SourceDir: source}},
	}
	if _, err := imp.Import(context.Background(), opts); !errors.Is(err, os.ErrExist) || calls != 0 {
		t.Fatalf("overwrite guard should fail before callbacks: err=%v, calls=%d", err, calls)
	}
	if data, err := os.ReadFile(targetConfig); err != nil || string(data) != original {
		t.Fatalf("original config was changed: %v", err)
	}
	opts.Force = true
	res, err := imp.Import(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Config.Hub.Auth.Username != "adopted" || res.Config.Hub.Auth.PasswordHash != hash {
		t.Fatal("did not adopt first Argon2id credential")
	}
	keys := res.Config.Hub.APIKeys
	if len(keys) != 2 || keys[0].ID == keys[1].ID {
		t.Fatal("merged keys must be deduplicated with unique IDs")
	}
	for _, key := range keys {
		if !key.Enabled || len(key.Scopes) != 1 || key.Scopes[0] != "*" {
			t.Fatal("legacy imported key should retain wildcard access")
		}
	}
}

func TestImportSQLiteRejectsProtectedDestinations(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "legacy #1.db")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE sample (id INTEGER PRIMARY KEY);`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dst := filepath.Join(dir, "unified.db")
	if err := os.WriteFile(dst, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := BackupSQLiteDatabase(ctx, src, dst, false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing database protection, got %v", err)
	}
	if err := os.WriteFile(dst+"-wal", []byte("protected WAL fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := BackupSQLiteDatabase(ctx, src, dst, true); err == nil {
		t.Fatal("force must not replace a database with an active or unrecovered journal")
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "original" {
		t.Fatalf("protected database was changed: %v", err)
	}
	alias := filepath.Join(dir, "same-source.db")
	if err := os.Link(src, alias); err != nil {
		t.Fatal(err)
	}
	if err := BackupSQLiteDatabase(ctx, src, alias, true); err == nil {
		t.Fatal("must reject a destination aliasing the source file")
	}
	if err := BackupSQLiteDatabase(ctx, src, filepath.Join(dir, "new #2.db"), false); err != nil {
		t.Fatalf("could not back up a valid path with URI metacharacters: %v", err)
	}
}
