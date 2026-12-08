package repository

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitDBExplicitPathCreatesParentAndEnablesWAL(t *testing.T) {
	t.Cleanup(func() {
		_ = CloseDB()
	})

	dbPath := filepath.Join(t.TempDir(), "nested", "dir", "claude.db")
	if err := InitDB(dbPath); err != nil {
		t.Fatalf("InitDB(%q) failed: %v", dbPath, err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected DB file at %q: %v", dbPath, err)
	}

	var journalMode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error; err != nil {
		t.Fatalf("query journal_mode failed: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var busyTimeout int
	if err := db.Raw("PRAGMA busy_timeout").Scan(&busyTimeout).Error; err != nil {
		t.Fatalf("query busy_timeout failed: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busyTimeout)
	}

	if err := CloseDB(); err != nil {
		t.Fatalf("CloseDB() failed: %v", err)
	}
	// Closing twice must be idempotent without panic.
	if err := CloseDB(); err != nil {
		t.Fatalf("second CloseDB() failed: %v", err)
	}
}
