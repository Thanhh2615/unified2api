package hub

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/security"
)

func seedConfig(t *testing.T, cfg RootConfig) *ConfigStore {
	t.Helper()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestConfigStoreJSONCAndSnapshotIsolation(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	raw := "\ufeff{/* block */\"hub\":{\"data_dir\":\"data\",\"routing\":{\"rules\":[{\"match\":\"gpt-*\",\"providers\":[\" example \"]}]}},\n" +
		"\"providers\":{\"example\":{\"enabled\":true,\"mirror\":{\"listen\":\"local\"},\"config\":{\"proxy\":\"http://user:secret@example.test/*path*/\"}}}} // end"
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	redactor := security.NewRedactor()
	store, err := NewConfigStore(file, redactor)
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Snapshot()
	if store.DataDir() != filepath.Join(dir, "data") || cfg.Version != 1 ||
		cfg.Hub.GatewayListen != "127.0.0.1:8080" || cfg.Hub.WebUIListen != "127.0.0.1:8081" ||
		cfg.Hub.Auth.Username != "admin" || cfg.Hub.Auth.SessionTTLMinutes != 720 ||
		cfg.Hub.Routing.Rules[0].Providers[0] != "example" {
		t.Fatal("defaults or normalization differ from contract")
	}
	entry := cfg.Providers["example"]
	if !strings.Contains(string(entry.Config), "/*path*/") || redactor.Scrub("http://user:secret@example.test/*path*/") != "***" {
		t.Fatal("proxy URL was not preserved and registered for redaction")
	}
	entry.Config[0] = '!'
	entry.Mirror.Listen = "changed"
	cfg.Hub.Routing.Rules[0].Providers[0] = "changed"
	entry, _ = store.ProviderEntry("example")
	if !json.Valid(entry.Config) || entry.Mirror.Listen != "local" || store.Snapshot().Hub.Routing.Rules[0].Providers[0] != "example" {
		t.Fatal("snapshot exposed mutable state")
	}
}

func TestConfigStoreRejectsInvalidDocuments(t *testing.T) {
	for _, raw := range []string{
		`null`, `{} {}`, `{} /*`, `{"version":1,"VERSION":2}`,
		"\u00a0{}", "{\"providers\":{\"p\":{\"config\":\"\xff\"}}}",
		`{"hub":{"unknown":1}}`, `{"providers":{"p":{"unknown":true}}}`,
		`{"providers":{"p":{"config":{"field":1,"FIELD":2}}}}`,
		`{"hub":{"auth":{"session_ttl_minutes":4}}}`,
		`{"hub":{"routing":{"rules":[{"match":"[","providers":["p"]}]}}}`,
		`{"hub":{"routing":{"rules":[{"match":"*","providers":["   "]}]}}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewConfigStore(file, nil); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}

func TestConfigStoreRedactsConfiguredProxyURLsAcrossUpdates(t *testing.T) {
	redactor := security.NewRedactor()
	file := filepath.Join(t.TempDir(), "config.json")
	store, err := SaveInitialConfig(file, RootConfig{Providers: map[ProviderID]ProviderEntry{
		"example": {Config: json.RawMessage(`{"proxies":["socks5://proxy.example.test:8080"]}`)},
	}}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	store.RefreshRedactor("extra-fixture")
	scopes := []string{"example"}
	if _, err := store.UpdateHub(func(cfg *HubConfig) error {
		cfg.APIKeys = []APIKeyRecord{{Key: "fixture-api-key", Scopes: scopes}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	scopes[0] = "*"
	if got := store.Snapshot().Hub.APIKeys[0].Scopes[0]; got != "example" {
		t.Fatal("callback-owned scope changed published configuration")
	}
	if redactor.Scrub("socks5://proxy.example.test:8080 extra-fixture fixture-api-key") != "*** *** ***" {
		t.Fatal("redactor did not retain all configured secrets")
	}
}

func TestConfigStoreRejectsFoldedProviderIDCollisionBeforeSave(t *testing.T) {
	store := seedConfig(t, RootConfig{Providers: map[ProviderID]ProviderEntry{"example": {}}})
	if err := store.SetProviderEnabled("EXAMPLE", true); err == nil {
		t.Fatal("accepted a provider ID that collides during JSON reload")
	}
	if _, err := store.Reload(); err != nil {
		t.Fatal(err)
	}
}

func TestConfigStorePasswordMigrationAndUpdateRollback(t *testing.T) {
	const password = "fixture-admin-password"
	file := filepath.Join(t.TempDir(), "config.json")
	if _, err := NewConfigStore(file, nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing configuration: %v", err)
	}
	raw := []byte(`{"hub":{"auth":{"password":"` + password + `"}}}`)
	for _, target := range []string{file, file + ".bak"} {
		if err := os.WriteFile(target, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := NewConfigStore(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg := store.Snapshot().Hub.Auth; cfg.Password != "" || !security.VerifyPassword(cfg.PasswordHash, password) {
		t.Fatal("password migration did not store a usable hash")
	}
	if data, err := os.ReadFile(file); err != nil || strings.Contains(string(data), password) {
		t.Fatal("plaintext password remains on disk")
	}
	if _, err := os.Stat(file + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plaintext backup remains")
	}
	if err := store.SetProviderEnabled("example", true); err != nil {
		t.Fatal(err)
	}
	input := json.RawMessage(`{"value":42}`)
	if err := store.SaveProviderConfig("example", input); err != nil {
		t.Fatal(err)
	}
	input[0] = '!'
	if err := store.SaveProviderMirror("example", MirrorConfig{Listen: "local"}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.Reload()
	if err != nil {
		t.Fatal(err)
	}
	entry := reloaded.Providers["example"]
	if !entry.Enabled || entry.Mirror == nil || entry.Mirror.Listen != "local" || !json.Valid(entry.Config) {
		t.Fatal("provider changes were lost")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(file, "block"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdateHub(func(cfg *HubConfig) error { cfg.Auth.Username = "uncommitted"; return nil })
	if err == nil || store.Snapshot().Hub.Auth.Username != "admin" {
		t.Fatal("failed write published new state")
	}
}
