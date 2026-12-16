package hub

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"

	"unified2api/internal/security"
)

func createTestSQLiteDB(t *testing.T, path string, stmts []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for db %s: %v", path, err)
	}
	db, err := sql.Open("sqlite", sqliteFileURI(path, "busy_timeout(5000)&_pragma=journal_mode(WAL)"))
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	defer db.Close()
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec %q on %s: %v", stmt, path, err)
		}
	}
}

func TestDataBackupExportStageAndPreBootApply(t *testing.T) {
	ctx := context.Background()
	srcRoot := t.TempDir()
	srcDataDir := filepath.Join(srcRoot, "data")
	srcConfigPath := filepath.Join(srcDataDir, "config.json")
	if err := os.MkdirAll(srcDataDir, 0o755); err != nil {
		t.Fatalf("mkdir srcDataDir: %v", err)
	}

	rootCfg := RootConfig{
		Version: 1,
		Hub: HubConfig{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			DataDir:       ".",
			Auth: AuthConfig{
				Username:          "admin",
				Password:          "super-secret-pass-123",
				SessionTTLMinutes: 720,
			},
			APIKeys: []APIKeyRecord{
				{ID: "k1", Name: "primary", Key: "sk-hub-test-123", Scopes: []string{"*"}, Enabled: true},
			},
			Routing: RoutingConfig{
				DefaultProvider:      "claude",
				Priority:             []ProviderID{"claude", "gemini"},
				ExposePrefixedModels: true,
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"claude":     {Enabled: true, Config: json.RawMessage(`{"retry_count":2}`)},
			"openrouter": {Enabled: true, Config: json.RawMessage(`{"keys":[{"name":"or-1","key":"sk-or-secret"}]}`)},
		},
	}
	store, err := SaveInitialConfig(srcConfigPath, rootCfg, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	// Populate state files + noise/logs that must NOT be exported.
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(srcDataDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	mustWrite("bridge_tokens.json", `{"version":1,"tokens":[{"id":"t1","token_hash":"abc"}]}`)
	mustWrite("cmdcode/usage.json", `{"accounts":{"a1":{"remaining":99}}}`)
	mustWrite("freekit/openrouter_catalog.json", `{"models":["or/model-1"]}`)
	mustWrite("freekit/openrouter_state.json", `{"cooldowns":{}}`)
	mustWrite("opencode/config.json.rotation.json", `{"index":1}`)
	mustWrite("opencode/config.json.models.catalog.json", `{"models":["oc/1"]}`)
	// Noise & logs that MUST be excluded.
	mustWrite("config.json.bak", `stale backup`)
	mustWrite("test-instance.err.log", `noise log`)
	mustWrite("logs/pm2-out.log", `pm2 stdout`)
	mustWrite("updates/staged.exe", `binary`)
	mustWrite("freekit/scratch.tmp", `temp`)
	mustWrite("opencode/config.json.bak", `opencode bak`)

	createTestSQLiteDB(t, filepath.Join(srcDataDir, "claude", "app.db"), []string{
		`CREATE TABLE accounts (id INTEGER PRIMARY KEY, email TEXT);`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY, key TEXT);`,
		`CREATE TABLE usage_records (id INTEGER PRIMARY KEY, account TEXT);`,
		`CREATE TABLE api_logs (id INTEGER PRIMARY KEY, request TEXT, response TEXT);`,
		`INSERT INTO accounts (id, email) VALUES (1, 'claude@example.com');`,
		`INSERT INTO api_keys (id, key) VALUES (1, 'sk-claude-legacy');`,
		`INSERT INTO usage_records (id, account) VALUES (1, 'claude@example.com');`,
		`INSERT INTO api_logs (id, request, response) VALUES (1, 'huge prompt', 'huge reply');`,
	})
	createTestSQLiteDB(t, filepath.Join(srcDataDir, "gemini", "gemini.db"), []string{
		`CREATE TABLE accounts (id INTEGER PRIMARY KEY, label TEXT, cookie TEXT);`,
		`CREATE TABLE proxies (id INTEGER PRIMARY KEY, name TEXT, url TEXT);`,
		`CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT);`,
		`CREATE TABLE stats_hourly (bucket TEXT, requests INTEGER);`,
		`CREATE TABLE stats_daily (bucket TEXT, requests INTEGER);`,
		`CREATE TABLE requests (id INTEGER PRIMARY KEY, model TEXT, error TEXT);`,
		`INSERT INTO accounts (id, label, cookie) VALUES (1, 'gem-1', '1PSID=secret');`,
		`INSERT INTO kv (k, v) VALUES ('theme', 'warm');`,
		`INSERT INTO stats_daily (bucket, requests) VALUES ('2026-12-14', 7);`,
		`INSERT INTO requests (id, model, error) VALUES (1, 'gemini-2.5', 'log noise');`,
	})
	createTestSQLiteDB(t, filepath.Join(srcDataDir, "chatgpt", "chatgpt.db"), []string{
		`CREATE TABLE accounts (id TEXT PRIMARY KEY, email TEXT);`,
		`INSERT INTO accounts (id, email) VALUES ('cg1', 'gpt@example.com');`,
	})

	var zipBuf bytes.Buffer
	manifest, err := ExportDataBackupZip(ctx, store, "v1.2.3", &zipBuf)
	if err != nil {
		t.Fatalf("ExportDataBackupZip: %v", err)
	}
	if manifest.Format != DataBackupFormat || manifest.Version != DataBackupVersion {
		t.Fatalf("unexpected manifest header: %+v", manifest)
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("open exported zip: %v", err)
	}
	entryNames := make(map[string]*zip.File)
	for _, f := range zr.File {
		entryNames[f.Name] = f
	}
	for _, required := range []string{
		"manifest.json",
		"config.json",
		"bridge_tokens.json",
		"claude/app.db",
		"gemini/gemini.db",
		"chatgpt/chatgpt.db",
		"cmdcode/usage.json",
		"freekit/openrouter_catalog.json",
		"freekit/openrouter_state.json",
		"opencode/config.json.rotation.json",
		"opencode/config.json.models.catalog.json",
	} {
		if _, ok := entryNames[required]; !ok {
			t.Fatalf("missing required zip entry %q; got keys=%v", required, keysOfZip(entryNames))
		}
	}
	for _, forbidden := range []string{
		"config.json.bak",
		"test-instance.err.log",
		"logs/pm2-out.log",
		"updates/staged.exe",
		"freekit/scratch.tmp",
		"opencode/config.json.bak",
	} {
		if _, ok := entryNames[forbidden]; ok {
			t.Fatalf("forbidden log/temp entry leaked into zip: %q", forbidden)
		}
	}

	// Verify live source SQLite api_logs untouched while zip copy pruned logs cleanly.
	srcClaude, err := sql.Open("sqlite", sqliteFileURI(filepath.Join(srcDataDir, "claude", "app.db"), "query_only(ON)"))
	if err != nil {
		t.Fatalf("reopen src claude: %v", err)
	}
	var srcLogs int
	if err := srcClaude.QueryRow("SELECT COUNT(*) FROM api_logs").Scan(&srcLogs); err != nil || srcLogs != 1 {
		_ = srcClaude.Close()
		t.Fatalf("expected src api_logs untouched (1), got count=%d err=%v", srcLogs, err)
	}
	_ = srcClaude.Close()

	// Stage into an existing target installation using separate config.json & data/ layout, then ApplyPendingDataImport pre-boot.
	dstRoot := t.TempDir()
	dstConfigPath := filepath.Join(dstRoot, "config.json")
	dstDataDir := filepath.Join(dstRoot, "data")
	if err := os.MkdirAll(dstDataDir, 0o755); err != nil {
		t.Fatalf("mkdir dstDataDir: %v", err)
	}
	if _, err := SaveInitialConfig(dstConfigPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: "data",
			Auth:    AuthConfig{Username: "old", Password: "old-password-123", SessionTTLMinutes: 60},
		},
	}, security.NewRedactor()); err != nil {
		t.Fatalf("seed dst config: %v", err)
	}
	// Seed stale SQLite sidecars on target that must be cleared cleanly before boot.
	createTestSQLiteDB(t, filepath.Join(dstDataDir, "claude", "app.db"), []string{
		`CREATE TABLE accounts (id INTEGER PRIMARY KEY, email TEXT);`,
		`INSERT INTO accounts (id, email) VALUES (99, 'stale@example.com');`,
	})
	_ = os.WriteFile(filepath.Join(dstDataDir, "claude", "app.db-wal"), []byte("stale wal"), 0o600)
	_ = os.WriteFile(filepath.Join(dstDataDir, "claude", "app.db-shm"), []byte("stale shm"), 0o600)

	zipPath := filepath.Join(t.TempDir(), "backup.zip")
	if err := os.WriteFile(zipPath, zipBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write backup zip: %v", err)
	}

	stagedRes, err := StageDataImportZip(ctx, zipPath, dstConfigPath, dstDataDir)
	if err != nil {
		t.Fatalf("StageDataImportZip: %v", err)
	}
	if !stagedRes.Staged || stagedRes.FilesCount != len(manifest.Files) {
		t.Fatalf("unexpected staged result: %+v (want %d files)", stagedRes, len(manifest.Files))
	}

	applied, err := ApplyPendingDataImport(ctx, dstConfigPath, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("ApplyPendingDataImport: %v", err)
	}
	if !applied {
		t.Fatal("expected ApplyPendingDataImport to report applied=true")
	}

	// Second call must be a clean no-op.
	again, err := ApplyPendingDataImport(ctx, dstConfigPath, nil)
	if err != nil || again {
		t.Fatalf("expected second ApplyPendingDataImport to be false/nil, got applied=%v err=%v", again, err)
	}

	// Verify restored ConfigStore resolves old dstDataDir layout ("data"), not "." from source!
	restoredStore, err := NewConfigStore(dstConfigPath, security.NewRedactor())
	if err != nil {
		t.Fatalf("load restored config: %v", err)
	}
	if restoredStore.DataDir() != dstDataDir {
		t.Fatalf("restored DataDir = %q, want %q", restoredStore.DataDir(), dstDataDir)
	}
	if len(restoredStore.Snapshot().Hub.APIKeys) != 1 || restoredStore.Snapshot().Hub.APIKeys[0].Key != "sk-hub-test-123" {
		t.Fatalf("restored hub api keys mismatch: %+v", restoredStore.Snapshot().Hub.APIKeys)
	}

	// Verify stale sidecars removed and imported SQLite tables intact without logs.
	if _, err := os.Stat(filepath.Join(dstDataDir, "claude", "app.db-wal")); !os.IsNotExist(err) {
		t.Fatalf("expected stale app.db-wal removed, err=%v", err)
	}
	dstClaude, err := sql.Open("sqlite", sqliteFileURI(filepath.Join(dstDataDir, "claude", "app.db"), "query_only(ON)"))
	if err != nil {
		t.Fatalf("open restored claude db: %v", err)
	}
	defer dstClaude.Close()
	var email string
	var logCount, usageCount int
	if err := dstClaude.QueryRow("SELECT email FROM accounts WHERE id=1").Scan(&email); err != nil || email != "claude@example.com" {
		t.Fatalf("restored claude account = %q, err=%v", email, err)
	}
	if err := dstClaude.QueryRow("SELECT COUNT(*) FROM usage_records").Scan(&usageCount); err != nil || usageCount != 1 {
		t.Fatalf("restored usage_records = %d, err=%v", usageCount, err)
	}
	if err := dstClaude.QueryRow("SELECT COUNT(*) FROM api_logs").Scan(&logCount); err != nil || logCount != 0 {
		t.Fatalf("restored api_logs = %d, want 0 (logs excluded), err=%v", logCount, err)
	}

	dstGemini, err := sql.Open("sqlite", sqliteFileURI(filepath.Join(dstDataDir, "gemini", "gemini.db"), "query_only(ON)"))
	if err != nil {
		t.Fatalf("open restored gemini db: %v", err)
	}
	defer dstGemini.Close()
	var gReqCount, gDailyCount int
	var kvVal string
	if err := dstGemini.QueryRow("SELECT v FROM kv WHERE k='theme'").Scan(&kvVal); err != nil || kvVal != "warm" {
		t.Fatalf("restored gemini kv = %q, err=%v", kvVal, err)
	}
	if err := dstGemini.QueryRow("SELECT COUNT(*) FROM stats_daily").Scan(&gDailyCount); err != nil || gDailyCount != 1 {
		t.Fatalf("restored gemini stats_daily = %d, err=%v", gDailyCount, err)
	}
	if err := dstGemini.QueryRow("SELECT COUNT(*) FROM requests").Scan(&gReqCount); err != nil || gReqCount != 0 {
		t.Fatalf("restored gemini requests = %d, want 0 (logs excluded), err=%v", gReqCount, err)
	}

	if got, err := os.ReadFile(filepath.Join(dstDataDir, "cmdcode", "usage.json")); err != nil || !strings.Contains(string(got), "99") {
		t.Fatalf("restored cmdcode/usage.json mismatch: got=%q err=%v", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(dstDataDir, ".pending-import")); !os.IsNotExist(err) {
		t.Fatalf("expected .pending-import cleaned up, err=%v", err)
	}
}

func keysOfZip(m map[string]*zip.File) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestDataBackupRejectsTamperedOrUnsafeArchives(t *testing.T) {
	ctx := context.Background()
	writeCustomZip := func(entries map[string][]byte) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "custom.zip")
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, body := range entries {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatalf("create %s: %v", name, err)
			}
			if _, err := w.Write(body); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("close zip: %v", err)
		}
		if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		return p
	}

	validCfg := []byte(`{"version":1,"hub":{"data_dir":".","auth":{"username":"admin","password_hash":"$argon2id$v=19$m=65536,t=3,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA"}}}`)
	manifestWith := func(path string, body []byte) []byte {
		m := DataBackupManifest{
			Format:  DataBackupFormat,
			Version: DataBackupVersion,
			Files:   []DataBackupFileEntry{{Path: path, Size: int64(len(body)), SHA256: sha256HexBytes(body)}},
		}
		b, _ := json.Marshal(m)
		return b
	}

	targetCfg := filepath.Join(t.TempDir(), "data", "config.json")

	// 1. Zip-slip / disallowed relative path.
	evilPath := "../evil.txt"
	evilBody := []byte("pwn")
	zipTraversal := writeCustomZip(map[string][]byte{
		"manifest.json": manifestWith(evilPath, evilBody),
		evilPath:        evilBody,
	})
	if _, err := StageDataImportZip(ctx, zipTraversal, targetCfg, ""); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}

	// 2. Checksum mismatch.
	badManifest := manifestWith("config.json", []byte("different"))
	zipBadSHA := writeCustomZip(map[string][]byte{
		"manifest.json": badManifest,
		"config.json":   validCfg,
	})
	if _, err := StageDataImportZip(ctx, zipBadSHA, targetCfg, ""); err == nil {
		t.Fatal("expected checksum mismatch to be rejected")
	}

	// 3. Corrupt SQLite DB inside archive.
	corruptDB := []byte("not a sqlite file")
	mCorrupt, _ := json.Marshal(DataBackupManifest{
		Format:  DataBackupFormat,
		Version: DataBackupVersion,
		Files: []DataBackupFileEntry{
			{Path: "config.json", Size: int64(len(validCfg)), SHA256: sha256HexBytes(validCfg)},
			{Path: "claude/app.db", Size: int64(len(corruptDB)), SHA256: sha256HexBytes(corruptDB)},
		},
	})
	zipCorruptDB := writeCustomZip(map[string][]byte{
		"manifest.json": mCorrupt,
		"config.json":   validCfg,
		"claude/app.db": corruptDB,
	})
	if _, err := StageDataImportZip(ctx, zipCorruptDB, targetCfg, ""); err == nil {
		t.Fatal("expected corrupt sqlite db to fail integrity check")
	}
}

func TestAdminDataExportImportEndpoints(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cfgPath := filepath.Join(dataDir, "config.json")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: ".",
			Auth: AuthConfig{
				Username:          "admin",
				Password:          "hub-admin-pass-123",
				SessionTTLMinutes: 60,
			},
			APIKeys: []APIKeyRecord{
				{ID: "k1", Name: "main", Key: "sk-live-abc", Scopes: []string{"*"}, Enabled: true},
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	restarted := false
	authMgr := NewAuthManager(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv, err := NewAdminServer(AdminServerOptions{
		Store:     store,
		Registry:  NewRegistry(),
		Auth:      authMgr,
		Keys:      NewKeyStore(store),
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnRestart: func() { restarted = true },
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}

	sessionCookie, csrf := loginAdminForDataTest(t, srv.Handler(), "admin", "hub-admin-pass-123")

	// Wrong password on export must fail with 401.
	badExportReq := httptestNewJSONRequest("/api/hub/data/export", `{"password":"wrong-password"}`, sessionCookie, csrf)
	badExportRec := doHTTPRequest(srv.Handler(), badExportReq)
	if badExportRec.Code != 401 {
		t.Fatalf("wrong export password status = %d, body = %s", badExportRec.Code, badExportRec.Body.String())
	}

	// Correct password exports ZIP attachment.
	okExportReq := httptestNewJSONRequest("/api/hub/data/export", `{"password":"hub-admin-pass-123"}`, sessionCookie, csrf)
	okExportRec := doHTTPRequest(srv.Handler(), okExportReq)
	if okExportRec.Code != 200 {
		t.Fatalf("valid export status = %d, body = %s", okExportRec.Code, okExportRec.Body.String())
	}
	if ct := okExportRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/zip") {
		t.Fatalf("expected application/zip content type, got %q", ct)
	}
	if cd := okExportRec.Header().Get("Content-Disposition"); !strings.Contains(cd, "unified2api-backup-") {
		t.Fatalf("unexpected Content-Disposition %q", cd)
	}
	zipBytes := okExportRec.Body.Bytes()

	// Wrong password on import must fail with 401 and leave no staged ready marker.
	badImportReq := newMultipartBackupRequest(t, "/api/hub/data/import", "wrong-password", zipBytes, sessionCookie, csrf)
	badImportRec := doHTTPRequest(srv.Handler(), badImportReq)
	if badImportRec.Code != 401 {
		t.Fatalf("wrong import password status = %d, body = %s", badImportRec.Code, badImportRec.Body.String())
	}

	// Valid multipart import stages payload and schedules supervised restart.
	okImportReq := newMultipartBackupRequest(t, "/api/hub/data/import", "hub-admin-pass-123", zipBytes, sessionCookie, csrf)
	okImportRec := doHTTPRequest(srv.Handler(), okImportReq)
	if okImportRec.Code != 200 {
		t.Fatalf("valid import status = %d, body = %s", okImportRec.Code, okImportRec.Body.String())
	}
	var stageResp DataImportStageResult
	if err := json.Unmarshal(okImportRec.Body.Bytes(), &stageResp); err != nil {
		t.Fatalf("decode import response: %v", err)
	}
	if !stageResp.Staged || !stageResp.Restarting || stageResp.FilesCount == 0 {
		t.Fatalf("unexpected import response: %+v", stageResp)
	}
	if _, err := os.Stat(filepath.Join(dataDir, pendingImportDirName, readyManifestName)); err != nil {
		t.Fatalf("expected pending ready.json on disk: %v", err)
	}
	_ = restarted
}

func loginAdminForDataTest(t *testing.T, handler http.Handler, username, password string) (*http.Cookie, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:41002"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || payload.CSRFToken == "" {
		t.Fatalf("missing session cookie or csrf token")
	}
	return cookies[0], payload.CSRFToken
}

func httptestNewJSONRequest(path, body string, cookie *http.Cookie, csrf string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:41002"
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	return req
}

func newMultipartBackupRequest(t *testing.T, path, password string, zipBytes []byte, cookie *http.Cookie, csrf string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("password", password); err != nil {
		t.Fatalf("write password field: %v", err)
	}
	fw, err := mw.CreateFormFile("file", "unified2api-backup.zip")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(zipBytes); err != nil {
		t.Fatalf("write form file bytes: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.RemoteAddr = "127.0.0.1:41002"
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	return req
}

func doHTTPRequest(handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
