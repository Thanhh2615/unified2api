package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNormalizeEmbeddedUsesSidecarDirectoryWithoutLocalCredentials(t *testing.T) {
	dir := t.TempDir()
	prefix := filepath.Join(dir, "runtime")
	if err := os.WriteFile(filepath.Join(dir, "proxies.txt"), []byte("http://proxy.example.test:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prefix, []byte(`{"server_keys":["sk-test-local-key"],"anonymous":true,"webui":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(prefix)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ServerKeys = nil
	cfg.ProxyFile = "proxies.txt"
	if _, err := Normalize(prefix, Clone(cfg)); err == nil {
		t.Fatal("standalone accepted missing server keys")
	}
	cfg.WebUI.Enabled = true
	cfg.WebUI.Listen = "127.0.0.1:8081"
	cfg.WebUI.Username = "admin"
	cfg.WebUI.SessionTTLMinutes = 720
	normalized, err := NormalizeEmbedded(prefix, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(normalized.RuntimeProxies(), []string{"http://proxy.example.test:8080"}) {
		t.Fatal("relative proxy file did not resolve against sidecar directory")
	}
	cfg.ServerKeys = []string{"sk-test-legacy-disabled"}
	cfg.ServerKeyMetadata = map[string]ServerKeyMetadata{Fingerprint(cfg.ServerKeys[0]): {Disabled: true}}
	if _, err := NormalizeEmbedded(prefix, cfg); err != nil {
		t.Fatalf("disabled legacy key must not prevent embedded startup: %v", err)
	}
}

func TestLoadStreamIdleTimeoutSeconds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	content := `{
		"listen": "127.0.0.1:8080",
		"server_keys": ["sk-test-local-key"],
		"anonymous": true,
		"performance": {
			"stream_idle_timeout_seconds": 90
		},
		"webui": {
			"enabled": false
		}
	}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Performance.StreamIdleTimeoutSeconds != 90 {
		t.Fatalf("StreamIdleTimeoutSeconds = %d, want 90", cfg.Performance.StreamIdleTimeoutSeconds)
	}

	badPath := filepath.Join(dir, "bad.json")
	badContent := `{
		"listen": "127.0.0.1:8080",
		"server_keys": ["sk-test-local-key"],
		"anonymous": true,
		"performance": {
			"stream_idle_timeout_seconds": -1
		},
		"webui": {
			"enabled": false
		}
	}`
	if err := os.WriteFile(badPath, []byte(badContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(badPath); err == nil {
		t.Fatal("expected error for negative stream_idle_timeout_seconds, got nil")
	}
}
