package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestMain points the database at a temporary directory before any test runs.
//
// hasCookie() consults the cookie pool, which queries the DB; without taking over
// cfg.DBPath, getDB() would open the real ./data/gemini/gemini.db and the test
// suite would read and write production data.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gemini-engine-test-")
	if err != nil {
		panic(err)
	}
	cfg = defaultConfig()
	cfg.AdminToken = ""
	cfg.DBPath = filepath.Join(dir, "test.db")
	// markDowngraded queries usage asynchronously; tests must not hit Google.
	quotaResetFn = func(int64) (time.Time, bool) { return time.Time{}, false }
	code := m.Run()
	_ = closeDB()
	_ = os.RemoveAll(dir)
	// os.Exit is required here by the testing package; this is the test harness,
	// not engine logic (nothing under engine/ calls os.Exit).
	os.Exit(code)
}

// withPoolCookie inserts one test account into the cookie pool and removes it
// again when the test finishes.
func withPoolCookie(t *testing.T) {
	t.Helper()
	id, err := accountAdd("test", "SAPISID=dummy; SID=x", "")
	if err != nil {
		t.Fatalf("insert test cookie: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })
}
