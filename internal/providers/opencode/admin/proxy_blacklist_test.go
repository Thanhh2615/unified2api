package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/gateway"
	"unified2api/internal/providers/opencode/telemetry"
)

func TestProxyBlacklistAdminEndpointsReloadAndMonitor(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "opencode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(dir, "config.json")
	proxy1 := "http://alice:secretpass@10.0.0.1:8080"
	proxy2 := "http://bob:secretpass@10.0.0.2:8081"
	fp1 := config.Fingerprint(proxy1)
	fp2 := config.Fingerprint(proxy2)

	// Seed a valid sidecar blacklist containing proxy1 before startup.
	expires := time.Now().UTC().Add(6 * time.Hour).Truncate(time.Second)
	seedJSON, err := json.Marshal(map[string]any{
		"version":    1,
		"timezone":   "UTC",
		"updated_at": time.Now().UTC(),
		"entries": map[string]any{
			fp1: map[string]any{
				"id":             fp1,
				"proxy":          config.RedactURL(proxy1),
				"host":           "10.0.0.1",
				"reason":         "body:daily_limit",
				"model":          "deepseek-v4.1-flash-free",
				"day":            time.Now().UTC().Format("2006-01-02"),
				"hits":           2,
				"blacklisted_at": time.Now().UTC(),
				"expires_at":     expires,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prefix+".proxy-blacklist.json", seedJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Anonymous = true
	cfg.Proxies = []string{proxy1, proxy2}
	cfg.WebUI.Enabled = false

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := telemetry.Monitor()
	logs := telemetry.LogHub(100)
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, gateway.RuntimeOptions{
		SidecarPrefix: prefix,
		Persist:       func(config.Config) error { return nil },
		Reload:        func() (config.Config, error) { return cfg, nil },
	}, cfg, logger, monitor, logs, config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	srv := New(ctl, monitor, logs, logger)
	handler := srv.APIHandler(hub.AdminDeps{})

	// 1. GET /proxies/blacklist returns active entry without leaking credentials.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/proxies/blacklist", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /proxies/blacklist = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secretpass") || strings.Contains(rec.Body.String(), "alice") {
		t.Fatalf("GET /proxies/blacklist leaked credentials: %s", rec.Body.String())
	}
	var snap gateway.ProxyBlacklistSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal blacklist snapshot: %v", err)
	}
	if snap.TotalProxies != 2 || snap.Available != 1 || snap.Blacklisted429 != 1 || len(snap.Entries) != 1 {
		t.Fatalf("unexpected snapshot counts: %+v", snap)
	}
	if snap.Entries[0].ID != fp1 || snap.Timezone != "UTC" {
		t.Fatalf("unexpected snapshot entry: %+v", snap.Entries[0])
	}

	// 2. GET /monitor exposes resources.anonymous_pool and per-proxy rate-limit status.
	monRec := httptest.NewRecorder()
	handler.ServeHTTP(monRec, httptest.NewRequest(http.MethodGet, "/monitor", nil))
	if monRec.Code != http.StatusOK {
		t.Fatalf("GET /monitor = %d, want 200: %s", monRec.Code, monRec.Body.String())
	}
	var monPayload struct {
		Resources gateway.ResourceSnapshot `json:"resources"`
	}
	if err := json.Unmarshal(monRec.Body.Bytes(), &monPayload); err != nil {
		t.Fatalf("unmarshal monitor: %v", err)
	}
	if monPayload.Resources.AnonymousPool == nil || monPayload.Resources.AnonymousPool.Blacklisted429 != 1 || monPayload.Resources.AnonymousPool.Available != 1 {
		t.Fatalf("unexpected resources.anonymous_pool: %+v", monPayload.Resources.AnonymousPool)
	}
	foundMarked := false
	for _, p := range monPayload.Resources.Proxies {
		if p.ID == fp1 && p.RateLimitTier == "daily" && p.RateLimitedUntil != nil {
			foundMarked = true
		}
	}
	if !foundMarked {
		t.Fatalf("expected proxy1 marked daily rate-limited in monitor resources: %+v", monPayload.Resources.Proxies)
	}

	// 3. Reloading config must preserve active daily blacklist entries.
	reloadRec := httptest.NewRecorder()
	handler.ServeHTTP(reloadRec, httptest.NewRequest(http.MethodPost, "/config/reload", nil))
	if reloadRec.Code != http.StatusOK {
		t.Fatalf("POST /config/reload = %d, want 200: %s", reloadRec.Code, reloadRec.Body.String())
	}
	if afterReload := ctl.ProxyBlacklist(); afterReload.Blacklisted429 != 1 {
		t.Fatalf("after reload Blacklisted429 = %d, want 1", afterReload.Blacklisted429)
	}

	// 4. DELETE /proxies/blacklist?id=<fp1> clears the targeted entry.
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/proxies/blacklist?id="+fp1, nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /proxies/blacklist?id = %d, want 200: %s", delRec.Code, delRec.Body.String())
	}
	var delResp struct {
		Cleared  int                            `json:"cleared"`
		Snapshot gateway.ProxyBlacklistSnapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &delResp); err != nil {
		t.Fatalf("unmarshal delete response: %v", err)
	}
	if delResp.Cleared != 1 || delResp.Snapshot.Blacklisted429 != 0 || delResp.Snapshot.Available != 2 {
		t.Fatalf("unexpected delete response: %+v", delResp)
	}

	// 5. Re-seed both proxies via JSON body clear-all test (empty id clears all).
	_ = fp2
	clearAllRec := httptest.NewRecorder()
	handler.ServeHTTP(clearAllRec, httptest.NewRequest(http.MethodDelete, "/proxies/blacklist", bytes.NewReader([]byte(`{}`))))
	if clearAllRec.Code != http.StatusOK {
		t.Fatalf("DELETE /proxies/blacklist clear-all = %d, want 200: %s", clearAllRec.Code, clearAllRec.Body.String())
	}
}

func TestPutConfigPreservesRateLimitResetTimezoneWhenOmitted(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	cfg := config.DefaultConfig()
	cfg.Anonymous = true
	cfg.WebUI.Enabled = false
	cfg.Performance.RateLimitResetTimezone = "Asia/Ho_Chi_Minh"

	var persisted config.Config
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := telemetry.Monitor()
	logs := telemetry.LogHub(100)
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, gateway.RuntimeOptions{
		SidecarPrefix: prefix,
		Persist:       func(next config.Config) error { persisted = next; return nil },
		Reload:        func() (config.Config, error) { return cfg, nil },
	}, cfg, logger, monitor, logs, config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	srv := New(ctl, monitor, logs, logger)
	handler := srv.APIHandler(hub.AdminDeps{})

	// Simulate partial PUT /config from WebUI that omits rate_limit_reset_timezone.
	body := `{"anonymous":true,"prefer":"go","upstream":{"zen":"https://opencode.ai/zen","go":"https://opencode.ai/zen/go","anonymous":"https://opencode.ai/inference"},"retry":{"max_attempts":3,"timeout_seconds":300},"models":{"refresh_seconds":300},"performance":{"max_idle_conns":2048,"max_idle_conns_per_host":256,"idle_conn_timeout_seconds":120,"connect_timeout_seconds":5,"failure_cooldown_seconds":15},"logging":{"level":"info","ring_size":2000}}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /config = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if persisted.Performance.RateLimitResetTimezone != "Asia/Ho_Chi_Minh" {
		t.Fatalf("omitted rate_limit_reset_timezone was overwritten to %q, want Asia/Ho_Chi_Minh", persisted.Performance.RateLimitResetTimezone)
	}
}
