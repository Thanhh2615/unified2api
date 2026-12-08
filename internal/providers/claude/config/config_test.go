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
