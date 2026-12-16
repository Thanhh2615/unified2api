package engine

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	// Driver "sqlite" is already registered in this binary by github.com/glebarez/go-sqlite
	// (the GORM dialector used by the other providers). Importing modernc.org/sqlite here
	// would call sql.Register("sqlite", ...) a second time and panic at start-up.
	_ "github.com/glebarez/go-sqlite"
)

// DB lifecycle.
//
// Upstream keeps the handle behind a sync.Once and calls os.Exit(1) on any
// failure, which is fine for a standalone binary but wrong for an embedded
// engine: a failed open must be reported to the caller and a restart inside the
// same process (tests, or a provider restart after a config change) must be able
// to re-open the file. So the handle lives behind dbMu, openDB/closeDB are
// explicit, and StartEmbedded surfaces openDB's error.

var (
	dbMu    sync.RWMutex
	db      *sql.DB
	dbw     *dbx
	dbReady bool
)

const schema = `
CREATE TABLE IF NOT EXISTS proxies (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT NOT NULL,
    url          TEXT NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 1,
    weight       INTEGER NOT NULL DEFAULT 1,
    fail_count   INTEGER NOT NULL DEFAULT 0,
    last_used    INTEGER,
    last_error   TEXT,
    created_at   INTEGER NOT NULL,
    trashed      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS requests (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    ts              INTEGER NOT NULL,
    model           TEXT NOT NULL,
    upstream_model  TEXT,
    proxy_id        INTEGER,
    proxy_name      TEXT,
    account_id      INTEGER,
    account_label   TEXT,
    status          INTEGER NOT NULL,
    error           TEXT,
    ttfb_ms         INTEGER,
    total_ms        INTEGER NOT NULL,
    prompt_chars    INTEGER NOT NULL,
    response_chars  INTEGER NOT NULL,
    prompt_tokens   INTEGER NOT NULL,
    output_tokens   INTEGER NOT NULL,
    endpoint        TEXT,
    stream          INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_requests_ts ON requests(ts);
CREATE INDEX IF NOT EXISTS idx_requests_proxy ON requests(proxy_id);
CREATE INDEX IF NOT EXISTS idx_requests_model ON requests(model);

-- Hourly aggregate (kept forever, raw rows are trimmed by retention_days)
CREATE TABLE IF NOT EXISTS stats_hourly (
    bucket          INTEGER NOT NULL,    -- unix ts of hour start
    model           TEXT NOT NULL,
    proxy_id        INTEGER NOT NULL,    -- 0 = no proxy
    requests        INTEGER NOT NULL DEFAULT 0,
    successes       INTEGER NOT NULL DEFAULT 0,
    failures        INTEGER NOT NULL DEFAULT 0,
    total_ms        INTEGER NOT NULL DEFAULT 0,
    p50_ms          INTEGER NOT NULL DEFAULT 0,
    p95_ms          INTEGER NOT NULL DEFAULT 0,
    prompt_tokens   INTEGER NOT NULL DEFAULT 0,
    output_tokens   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (bucket, model, proxy_id)
);
CREATE INDEX IF NOT EXISTS idx_hourly_bucket ON stats_hourly(bucket);

-- Daily aggregate (kept forever)
CREATE TABLE IF NOT EXISTS stats_daily (
    bucket          INTEGER NOT NULL,
    model           TEXT NOT NULL,
    proxy_id        INTEGER NOT NULL,
    requests        INTEGER NOT NULL DEFAULT 0,
    successes       INTEGER NOT NULL DEFAULT 0,
    failures        INTEGER NOT NULL DEFAULT 0,
    total_ms        INTEGER NOT NULL DEFAULT 0,
    p50_ms          INTEGER NOT NULL DEFAULT 0,
    p95_ms          INTEGER NOT NULL DEFAULT 0,
    prompt_tokens   INTEGER NOT NULL DEFAULT 0,
    output_tokens   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (bucket, model, proxy_id)
);
CREATE INDEX IF NOT EXISTS idx_daily_bucket ON stats_daily(bucket);

CREATE TABLE IF NOT EXISTS sessions (
    token        TEXT PRIMARY KEY,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS kv (
    k TEXT PRIMARY KEY,
    v TEXT
);

-- Cookie pool: one row per Google signed-in account (a whole gemini.google.com
-- cookie string). Requests pick the enabled row with the oldest last_used_at,
-- which rotates naturally and spreads the per-IP limit.
CREATE TABLE IF NOT EXISTS accounts (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    label         TEXT NOT NULL DEFAULT '',
    cookie        TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'enabled',
    note          TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    last_used_at  INTEGER NOT NULL DEFAULT 0,
    last_ok_at    INTEGER NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    fail_count    INTEGER NOT NULL DEFAULT 0,
    proxy_id      INTEGER NOT NULL DEFAULT 0,
    authuser      INTEGER NOT NULL DEFAULT 0,
    cooldown_until  INTEGER NOT NULL DEFAULT 0,
    cooldown_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_accounts_pick ON accounts(status, last_used_at);
`

// openDB opens (or re-opens) the SQLite file described by cfg.DBPath and applies
// the schema. It returns an error instead of terminating the process so the
// embedded engine can fail its own startup.
func openDB() error {
	dbMu.Lock()
	defer dbMu.Unlock()
	return openDBLocked()
}

func openDBLocked() error {
	if dbReady && dbw != nil {
		return nil
	}
	path := strings.TrimSpace(cfg.DBPath)
	if path == "" {
		path = "./data/gemini/gemini.db"
	}
	sqliteDir := filepath.Dir(path)
	if err := os.MkdirAll(sqliteDir, 0o755); err != nil {
		return fmt.Errorf("[db] create directory %s: %w%s", sqliteDir, err, dbPermHint(sqliteDir))
	}
	connStr := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", path)
	conn, err := sql.Open("sqlite", connStr)
	if err != nil {
		return fmt.Errorf("[db] open %s: %w", path, err)
	}
	conn.SetMaxOpenConns(8)
	conn.SetMaxIdleConns(4)
	conn.SetConnMaxLifetime(0)
	for _, stmt := range schemaStatements(curDialect) {
		if _, err := conn.Exec(stmt); err != nil {
			// Tolerate repeat CREATE INDEX on an existing database.
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "CREATE INDEX") {
				continue
			}
			_ = conn.Close()
			return fmt.Errorf("[db] schema init failed: %w\n  statement: %s\n%s", err, stmt, dbPermHint(sqliteDir))
		}
	}
	// Column migrations for databases created by older builds. Each statement is
	// expected to fail once the column already exists, hence the ignored error.
	_, _ = conn.Exec(`ALTER TABLE requests ADD COLUMN upstream_model TEXT`)
	_, _ = conn.Exec(`ALTER TABLE requests ADD COLUMN account_id INTEGER`)
	_, _ = conn.Exec(`ALTER TABLE requests ADD COLUMN account_label TEXT`)
	_, _ = conn.Exec(`ALTER TABLE accounts ADD COLUMN proxy_id INTEGER NOT NULL DEFAULT 0`)
	_, _ = conn.Exec(`ALTER TABLE requests DROP COLUMN prompt_preview`)
	_, _ = conn.Exec(`ALTER TABLE requests DROP COLUMN response_preview`)
	_, _ = conn.Exec(`ALTER TABLE accounts ADD COLUMN authuser INTEGER NOT NULL DEFAULT 0`)
	_, _ = conn.Exec(`ALTER TABLE accounts ADD COLUMN cooldown_until INTEGER NOT NULL DEFAULT 0`)
	_, _ = conn.Exec(`ALTER TABLE accounts ADD COLUMN cooldown_reason TEXT NOT NULL DEFAULT ''`)
	_, _ = conn.Exec(`ALTER TABLE proxies ADD COLUMN trashed INTEGER NOT NULL DEFAULT 0`)

	db = conn
	dbw = &dbx{conn}
	dbReady = true
	logf("[db] opened path=%s", path)
	return nil
}

// closeDB drains the pool and clears the handle so a later openDB can run again.
func closeDB() error {
	dbMu.Lock()
	defer dbMu.Unlock()
	return closeDBLocked()
}

func closeDBLocked() error {
	if db == nil {
		dbReady = false
		dbw = nil
		return nil
	}
	err := db.Close()
	db = nil
	dbw = nil
	dbReady = false
	return err
}

// getDB returns the open handle, opening it on first use.
//
// Every ported business function calls this without an error return, so a failed
// lazy open is a programming error (StartEmbedded always opens first) and panics
// with the underlying cause instead of the upstream os.Exit(1): a panic can be
// recovered by net/http per request, os.Exit would kill the whole unified2api
// process and every other provider with it.
func getDB() *dbx {
	dbMu.RLock()
	ready, handle := dbReady, dbw
	dbMu.RUnlock()
	if ready && handle != nil {
		return handle
	}
	if err := openDB(); err != nil {
		panic("gemini engine: database is not open: " + err.Error())
	}
	dbMu.RLock()
	defer dbMu.RUnlock()
	return dbw
}

// Request rows ───────────────────────────────────────────────────────────────

type RequestRow struct {
	ID            int64  `json:"id"`
	TS            int64  `json:"ts"`
	Model         string `json:"model"`
	UpstreamModel string `json:"upstream_model"`
	ProxyID       *int64 `json:"proxy_id"`
	ProxyName     string `json:"proxy_name"`
	AccountID     *int64 `json:"account_id"`
	AccountLabel  string `json:"account_label"`
	Status        int    `json:"status"`
	Error         string `json:"error"`
	TTFBMs        *int64 `json:"ttfb_ms"`
	TotalMs       int64  `json:"total_ms"`
	PromptChars   int    `json:"prompt_chars"`
	ResponseChars int    `json:"response_chars"`
	PromptTokens  int    `json:"prompt_tokens"`
	OutputTokens  int    `json:"output_tokens"`
	Endpoint      string `json:"endpoint"`
	Stream        int    `json:"stream"`
}

func insertRequest(r *RequestRow) {
	_, err := getDB().Exec(`INSERT INTO requests
        (ts, model, upstream_model, proxy_id, proxy_name, account_id, account_label,
         status, error, ttfb_ms, total_ms,
         prompt_chars, response_chars, prompt_tokens, output_tokens,
         endpoint, stream)
        VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.TS, r.Model, r.UpstreamModel, r.ProxyID, r.ProxyName, r.AccountID, r.AccountLabel,
		r.Status, r.Error, r.TTFBMs, r.TotalMs,
		r.PromptChars, r.ResponseChars, r.PromptTokens, r.OutputTokens,
		r.Endpoint, r.Stream)
	if err != nil {
		logf("[db] insert request failed: %v", err)
	}
}

// Sessions ───────────────────────────────────────────────────────────────────

func createSession(token string, ttl time.Duration) {
	now := time.Now().Unix()
	_, err := getDB().Exec(upsert("sessions", []string{"token", "created_at", "expires_at"}, []string{"token"}),
		token, now, now+int64(ttl.Seconds()))
	if err != nil {
		logf("[db] session insert failed: %v", err)
	}
}

func validSession(token string) bool {
	if token == "" {
		return false
	}
	var exp int64
	err := getDB().QueryRow(`SELECT expires_at FROM sessions WHERE token=?`, token).Scan(&exp)
	if err != nil {
		return false
	}
	return time.Now().Unix() < exp
}

// KV helpers ─────────────────────────────────────────────────────────────────

func kvGet(k string) string {
	var v string
	if err := getDB().QueryRow(`SELECT v FROM kv WHERE k=?`, k).Scan(&v); err != nil {
		return ""
	}
	return v
}

func kvSet(k, v string) error {
	_, err := getDB().Exec(upsert("kv", []string{"k", "v"}, []string{"k"}), k, v)
	return err
}

// dbPermHint explains the common cause when SQLite cannot write to its directory.
func dbPermHint(dir string) string {
	uid := os.Getuid() // -1 on Windows, where this class of failure does not apply
	return fmt.Sprintf(""+
		"      current process uid=%d cannot write to directory %s.\n"+
		"      With Docker the usual cause is a bind mount owned by root while the\n"+
		"      image runs as nonroot(65532). Two fixes:\n"+
		"        1) use a named volume instead (recommended): volumes: gw2a-data:/data\n"+
		"        2) keep the bind mount and fix ownership: sudo chown -R 65532:65532 ./data\n",
		uid, dir)
}
