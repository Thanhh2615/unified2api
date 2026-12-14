package repository

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"unified2api/internal/providers/claude/config"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var db *gorm.DB

// CloseDB closes the active SQLite connection if initialized.
func CloseDB() error {
	InvalidateAccountCache()
	if db == nil {
		return nil
	}
	connection, err := db.DB()
	if err != nil {
		db = nil
		return err
	}
	err = connection.Close()
	db = nil
	return err
}

// InitDB opens the SQLite database at dbPath (or config.DBPath() when omitted),
// creating its parent directory and enabling WAL mode with busy_timeout.
func InitDB(dbPath ...string) error {
	target := config.DBPath()
	if len(dbPath) > 0 {
		target = strings.TrimSpace(dbPath[0])
		if target == "" {
			return errors.New("database path is required")
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create database directory: %w", err)
	}
	if err := CloseDB(); err != nil {
		return fmt.Errorf("close previous database: %w", err)
	}

	dsn := SQLiteURI(target, "busy_timeout(5000)&_pragma=journal_mode(WAL)")
	conn, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	// Serialize SQLite writes through a single connection for stability under WAL.
	if sqlDB, err := conn.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	if err := conn.AutoMigrate(&Account{}, &APIKey{}, &APILog{}, &UsageRecord{}); err != nil {
		if sqlDB, sqlErr := conn.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
		return fmt.Errorf("migrate database schema: %w", err)
	}
	db = conn
	InvalidateAccountCache()
	return nil
}

// SQLiteURI builds a percent-encoded file: URI safe for paths containing #, ?, or %.
func SQLiteURI(dbPath, pragma string) string {
	abs, err := filepath.Abs(dbPath)
	if err == nil {
		dbPath = abs
	}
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

// nowUTC 返回 UTC 时间戳。
func nowUTC() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}
