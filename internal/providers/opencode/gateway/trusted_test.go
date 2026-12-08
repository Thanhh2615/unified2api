package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/telemetry"
)

func TestTrustedHandlerAndModelSnapshot(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	cfg := config.DefaultConfig()
	cfg.Anonymous = true
	cfg.ServerKeys = nil
	cfg.WebUI.Enabled = false

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ctl, err := RuntimeManagerWithOptions(ctx, RuntimeOptions{
		SidecarPrefix: prefix,
		Persist:       func(config.Config) error { return nil },
		Reload:        func() (config.Config, error) { return cfg, nil },
	}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), telemetry.Monitor(), telemetry.LogHub(100), config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	// Without authenticated caller context, TrustedHandler rejects /v1/models when no ServerKeys exist.
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	rec := httptest.NewRecorder()
	ctl.TrustedHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without caller context, got %d", rec.Code)
	}

	// With WithAuthenticatedCaller, TrustedHandler admits the call cleanly.
	authReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	authReq = authReq.WithContext(WithAuthenticatedCaller(authReq.Context(), "key-hub-1"))
	authRec := httptest.NewRecorder()
	ctl.TrustedHandler().ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with authenticated caller, got %d: %s", authRec.Code, authRec.Body.String())
	}
	var payload struct {
		Object string `json:"object"`
	}
	if err := json.Unmarshal(authRec.Body.Bytes(), &payload); err != nil || payload.Object != "list" {
		t.Fatalf("unexpected /v1/models response: %s", authRec.Body.String())
	}

	// Canceled context must safely return empty / false.
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if ctl.HasModel(canceledCtx, "gpt-5") {
		t.Fatal("expected HasModel to respect canceled context")
	}
	if list := ctl.ListModelsSnapshot(canceledCtx); list != nil {
		t.Fatalf("expected nil snapshot on canceled context, got %v", list)
	}
}
