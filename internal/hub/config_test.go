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

func TestConfigPublicGatewayURLValidation(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{raw: "", want: ""},
		{raw: "https://api.example.com/", want: "https://api.example.com"},
		{raw: " http://192.168.1.50:8080 ", want: "http://192.168.1.50:8080"},
	} {
		t.Run("accept "+tc.raw, func(t *testing.T) {
			store := seedConfig(t, RootConfig{Hub: HubConfig{PublicGatewayURL: tc.raw}})
			if got := store.Snapshot().Hub.PublicGatewayURL; got != tc.want {
				t.Fatalf("PublicGatewayURL = %q, want %q", got, tc.want)
			}
		})
	}
	for _, raw := range []string{
		"ftp://api.example.com",
		"https://user:pass@api.example.com",
		"https://api.example.com/v1",
		"https://api.example.com?a=1",
		"not-a-url",
	} {
		t.Run("reject "+raw, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "config.json")
			if _, err := SaveInitialConfig(file, RootConfig{Hub: HubConfig{PublicGatewayURL: raw}}, nil); err == nil {
				t.Fatalf("expected public_gateway_url %q to be rejected", raw)
			}
		})
	}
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

func TestRefreshRedactorSharedPool(t *testing.T) {
	redactor := security.NewRedactor()
	file := filepath.Join(t.TempDir(), "config.json")
	raw := `{
		"hub": {
			"shared_pool": {
				"proxies": [
					{
						"id": "px-1",
						"name": "Residential One",
						"url": "pool+socks5://pooluser:UltraSecretPass99@10.20.30.40:1080#pool",
						"enabled": true
					},
					{
						"id": "px-2",
						"name": "HTTP Proxy",
						"url": "http://httpuser:OtherSecret42@proxy.example.net:8080",
						"enabled": true
					}
				],
				"resilience": {
					"base_cooldown_sec": 20,
					"max_backoff_steps": 4,
					"retry_after_max_sec": 180,
					"auth_failure_threshold": 2,
					"cb_failure_threshold": 5,
					"cb_reset_sec": 60,
					"recovery_probe_sec": 30
				}
			}
		}
	}`
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewConfigStore(file, redactor)
	if err != nil {
		t.Fatalf("NewConfigStore with shared_pool failed: %v", err)
	}
	snap := store.Snapshot()
	if snap.Hub.SharedPool == nil || len(snap.Hub.SharedPool.Proxies) != 2 || snap.Hub.SharedPool.Resilience == nil {
		t.Fatalf("SharedPool did not persist/reload cleanly: %+v", snap.Hub.SharedPool)
	}
	if snap.Hub.SharedPool.Resilience.BaseCooldownSec != 20 {
		t.Fatalf("Resilience.BaseCooldownSec = %d, want 20", snap.Hub.SharedPool.Resilience.BaseCooldownSec)
	}

	// Mutation on snapshot must not leak into store.
	snap.Hub.SharedPool.Proxies[0].Name = "Mutated"
	if store.Snapshot().Hub.SharedPool.Proxies[0].Name != "Residential One" {
		t.Fatal("SharedPool snapshot was not isolated")
	}

	// Verify passwords, userinfo, and full proxy URLs are scrubbed.
	for _, secret := range []string{
		"UltraSecretPass99",
		"pooluser:UltraSecretPass99",
		"pool+socks5://pooluser:UltraSecretPass99@10.20.30.40:1080#pool",
		"socks5://pooluser:UltraSecretPass99@10.20.30.40:1080",
		"OtherSecret42",
		"http://httpuser:OtherSecret42@proxy.example.net:8080",
	} {
		scrubbed := redactor.Scrub("failed dialing " + secret + " on port")
		if strings.Contains(scrubbed, "UltraSecretPass99") || strings.Contains(scrubbed, "OtherSecret42") {
			t.Fatalf("redactor leaked secret for %q -> %q", secret, scrubbed)
		}
	}

	// Strict decode rejects unknown fields under shared_pool.
	badFile := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badFile, []byte(`{"hub":{"shared_pool":{"unknown_field":true}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewConfigStore(badFile, nil); err == nil {
		t.Fatal("expected unknown field inside hub.shared_pool to be rejected")
	}
}

func TestConfigUpdatesValidationAndIsolation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	raw := `{
		"hub": {
			"updates": {
				"channel": "PRODUCTION",
				"release_repo": " /Thanhh2615/unified2api/ "
			}
		}
	}`
	if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewConfigStore(file, nil)
	if err != nil {
		t.Fatalf("NewConfigStore with updates failed: %v", err)
	}
	snap := store.Snapshot()
	if snap.Hub.Updates == nil {
		t.Fatal("expected Hub.Updates to be populated")
	}
	if snap.Hub.Updates.Channel != "production" {
		t.Fatalf("Updates.Channel = %q, want production", snap.Hub.Updates.Channel)
	}
	if snap.Hub.Updates.ReleaseRepo != DefaultReleaseRepo {
		t.Fatalf("Updates.ReleaseRepo = %q, want %q", snap.Hub.Updates.ReleaseRepo, DefaultReleaseRepo)
	}

	// Snapshot mutation must not leak into store.
	snap.Hub.Updates.Channel = "dev"
	snap.Hub.Updates.ReleaseRepo = "other/repo"
	again := store.Snapshot()
	if again.Hub.Updates.Channel != "production" || again.Hub.Updates.ReleaseRepo != DefaultReleaseRepo {
		t.Fatalf("Updates snapshot was not isolated: %+v", again.Hub.Updates)
	}

	// Auto channel normalizes cleanly.
	storeAuto := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Updates: &UpdatesConfig{Channel: "auto"},
		},
	})
	if got := storeAuto.Snapshot().Hub.Updates; got == nil || got.Channel != "auto" || got.ReleaseRepo != "" {
		t.Fatalf("unexpected auto UpdatesConfig: %+v", got)
	}

	// Invalid channel or repo rejected.
	for _, invalid := range []string{
		`{"hub":{"updates":{"channel":"beta"}}}`,
		`{"hub":{"updates":{"release_repo":"https://evil.example/a/b"}}}`,
		`{"hub":{"updates":{"release_repo":"owner/repo/extra"}}}`,
		`{"hub":{"updates":{"unknown":true}}}`,
	} {
		t.Run(invalid, func(t *testing.T) {
			bad := filepath.Join(t.TempDir(), "bad.json")
			if err := os.WriteFile(bad, []byte(invalid), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewConfigStore(bad, nil); err == nil {
				t.Fatalf("expected %s to be rejected", invalid)
			}
		})
	}

	// Verify repo config.example.json loads cleanly with the updates block.
	examplePath := filepath.Join("..", "..", "config.example.json")
	if _, statErr := os.Stat(examplePath); statErr == nil {
		// Copy to temp dir so password hashing during NewConfigStore never touches the tracked example file.
		rawExample, err := os.ReadFile(examplePath)
		if err != nil {
			t.Fatalf("read config.example.json: %v", err)
		}
		tmpExample := filepath.Join(t.TempDir(), "config.example.json")
		if err := os.WriteFile(tmpExample, rawExample, 0o600); err != nil {
			t.Fatal(err)
		}
		exStore, err := NewConfigStore(tmpExample, nil)
		if err != nil {
			t.Fatalf("config.example.json failed NewConfigStore validation: %v", err)
		}
		exSnap := exStore.Snapshot()
		if exSnap.Hub.Updates == nil || exSnap.Hub.Updates.Channel != "auto" || exSnap.Hub.Updates.ReleaseRepo != DefaultReleaseRepo {
			t.Fatalf("config.example.json updates = %+v, want auto + %s", exSnap.Hub.Updates, DefaultReleaseRepo)
		}
	}
}

func TestConfigStoreResilienceUpperBoundsAndSearchNormalization(t *testing.T) {
	// A5: Out-of-range resilience thresholds must be rejected on config load.
	for _, raw := range []string{
		`{"hub":{"shared_pool":{"resilience":{"max_backoff_steps":31}}}}`,
		`{"hub":{"shared_pool":{"resilience":{"base_cooldown_sec":86401}}}}`,
		`{"hub":{"shared_pool":{"resilience":{"retry_after_max_sec":86401}}}}`,
		`{"hub":{"shared_pool":{"resilience":{"cb_reset_sec":86401}}}}`,
		`{"hub":{"shared_pool":{"resilience":{"recovery_probe_sec":3601}}}}`,
		`{"hub":{"shared_pool":{"resilience":{"auth_failure_threshold":101}}}}`,
		`{"hub":{"shared_pool":{"resilience":{"cb_failure_threshold":101}}}}`,
	} {
		t.Run("reject_resilience_"+raw, func(t *testing.T) {
			f := filepath.Join(t.TempDir(), "bad.json")
			if err := os.WriteFile(f, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewConfigStore(f, nil); err == nil {
				t.Fatalf("expected out-of-range resilience config %s to be rejected", raw)
			}
		})
	}

	// A7: Hub.Search normalization (unknown backend rejection, timeout clamping, vendor key redaction).
	badSearch := filepath.Join(t.TempDir(), "bad-search.json")
	if err := os.WriteFile(badSearch, []byte(`{"hub":{"search":{"order":["gemini","unknown_vendor"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewConfigStore(badSearch, nil); err == nil {
		t.Fatal("expected unknown search backend in search.order to be rejected")
	}

	redactor := security.NewRedactor()
	goodSearch := filepath.Join(t.TempDir(), "good-search.json")
	if err := os.WriteFile(goodSearch, []byte(`{"hub":{"search":{"enabled":true,"order":["BRAVE","exa","brave"],"timeout_sec":999,"brave_key":"brv-secret-1","exa_key":"exa-secret-2","tavily_key":"tvly-secret-3"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewConfigStore(goodSearch, redactor)
	if err != nil {
		t.Fatalf("NewConfigStore good-search: %v", err)
	}
	snap := store.Snapshot()
	if snap.Hub.Search.TimeoutSec != 120 {
		t.Fatalf("TimeoutSec = %d, want clamped 120", snap.Hub.Search.TimeoutSec)
	}
	if len(snap.Hub.Search.Order) != 2 || snap.Hub.Search.Order[0] != "brave" || snap.Hub.Search.Order[1] != "exa" {
		t.Fatalf("Search.Order = %v, want [brave exa]", snap.Hub.Search.Order)
	}
	for _, secret := range []string{"brv-secret-1", "exa-secret-2", "tvly-secret-3"} {
		if strings.Contains(redactor.Scrub("leak "+secret), secret) {
			t.Fatalf("search key %q was not redacted", secret)
		}
	}
}
