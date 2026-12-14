package config

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestEmbeddedUpdatePersistsOrRollsBack(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "custom.db")
	var saved Settings
	fail := false
	LoadEmbedded(dir, database, Settings{RetryCount: 1}, func(next Settings) error {
		if fail {
			return errors.New("write failed")
		}
		saved = next
		return nil
	})
	t.Cleanup(func() {
		currentMu.Lock()
		defer currentMu.Unlock()
		current = Settings{}
		baseDir, configPath = "", ""
		embedded, dataPath, database, saveSettings = false, "", "", nil
	})
	if DataDir() != dir || DBPath() != database || Get().RetryCount != 1 {
		t.Fatal("embedded settings or paths were ignored")
	}
	if got := Update(map[string]any{"retry_count": 2}); got.RetryCount != 2 || saved.RetryCount != 2 {
		t.Fatal("successful update did not publish and persist settings")
	}
	fail = true
	if got := Update(map[string]any{"retry_count": 3}); got.RetryCount != 2 || Get().RetryCount != 2 {
		t.Fatal("failed persistence changed active settings")
	}
}

func TestUpdateClampsRetryCountAndStatusCheckInterval(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "clamp.db")
	LoadEmbedded(dir, database, Settings{RetryCount: 1, StatusCheckIntervalSeconds: 21600}, func(Settings) error {
		return nil
	})
	t.Cleanup(func() {
		currentMu.Lock()
		defer currentMu.Unlock()
		current = Settings{}
		baseDir, configPath = "", ""
		embedded, dataPath, database, saveSettings = false, "", "", nil
	})

	if got := Update(map[string]any{"retry_count": -5}); got.RetryCount != 0 {
		t.Fatalf("negative retry_count = %d, want 0", got.RetryCount)
	}
	if got := Update(map[string]any{"retry_count": 99}); got.RetryCount != 8 {
		t.Fatalf("high retry_count = %d, want 8", got.RetryCount)
	}
	if got := Update(map[string]any{"status_check_interval_seconds": 60}); got.StatusCheckIntervalSeconds != 21600 {
		t.Fatalf("low status_check_interval_seconds = %d, want 21600", got.StatusCheckIntervalSeconds)
	}
	if got := Update(map[string]any{"status_check_interval_seconds": 43200}); got.StatusCheckIntervalSeconds != 43200 {
		t.Fatalf("valid status_check_interval_seconds = %d, want 43200", got.StatusCheckIntervalSeconds)
	}
}

func TestUpdateClampsMaxChatHistoryLengthAndRejectsInvalidInts(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "clamp-history.db")
	LoadEmbedded(dir, database, Settings{
		RetryCount:                 3,
		StatusCheckIntervalSeconds: 21600,
		MaxChatHistoryLength:       12000,
	}, func(Settings) error { return nil })
	t.Cleanup(func() {
		currentMu.Lock()
		defer currentMu.Unlock()
		current = Settings{}
		baseDir, configPath = "", ""
		embedded, dataPath, database, saveSettings = false, "", "", nil
	})

	// Non-numeric strings must not silently reset settings to 0 / min.
	got := Update(map[string]any{
		"retry_count":                   "abc",
		"status_check_interval_seconds": "invalid",
		"max_chat_history_length":       "not-a-number",
	})
	if got.RetryCount != 3 || got.StatusCheckIntervalSeconds != 21600 || got.MaxChatHistoryLength != 12000 {
		t.Fatalf("invalid strings mutated settings: %+v", got)
	}

	// Below-minimum max_chat_history_length must clamp up to 1000.
	if got := Update(map[string]any{"max_chat_history_length": 0}); got.MaxChatHistoryLength != 1000 {
		t.Fatalf("zero max_chat_history_length = %d, want 1000", got.MaxChatHistoryLength)
	}
	if got := Update(map[string]any{"max_chat_history_length": -50}); got.MaxChatHistoryLength != 1000 {
		t.Fatalf("negative max_chat_history_length = %d, want 1000", got.MaxChatHistoryLength)
	}
	if got := Update(map[string]any{"max_chat_history_length": 15000}); got.MaxChatHistoryLength != 15000 {
		t.Fatalf("valid max_chat_history_length = %d, want 15000", got.MaxChatHistoryLength)
	}
	// JSON-decoded float64 large int must work cleanly and clamp at upper bound.
	if got := Update(map[string]any{"max_chat_history_length": float64(50000000)}); got.MaxChatHistoryLength != 1000000 {
		t.Fatalf("huge max_chat_history_length = %d, want 1000000", got.MaxChatHistoryLength)
	}
}
