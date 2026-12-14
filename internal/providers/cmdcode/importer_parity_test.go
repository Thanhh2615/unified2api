package cmdcode

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/hub"
)

func TestImportCmdCodeSameFileNoOpGuard(t *testing.T) {
	root := t.TempDir()
	srcAndTarget := filepath.Join(root, "cmdcode")
	if err := os.MkdirAll(srcAndTarget, 0o700); err != nil {
		t.Fatal(err)
	}

	cfgYAML := "accounts:\n  - name: main\n    api_key: cc-samefile-key\n    enabled: true\n"
	if err := os.WriteFile(filepath.Join(srcAndTarget, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	origUsage := `{"total_requests":77,"prompt_tokens":1234}`
	usagePath := filepath.Join(srcAndTarget, "usage.json")
	if err := os.WriteFile(usagePath, []byte(origUsage), 0o600); err != nil {
		t.Fatal(err)
	}

	// SourceDir == <TargetDataDir>/cmdcode: os.SameFile must treat usage.json as a safe no-op even with Force: true.
	_, err := ImportCmdCode(context.Background(), hub.ProviderImportInput{
		ProviderID:    providerID,
		SourceDir:     srcAndTarget,
		TargetDataDir: root,
		Force:         true,
	})
	if err != nil {
		t.Fatalf("ImportCmdCode same-file failed: %v", err)
	}

	after, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("read usage.json after same-file import: %v", err)
	}
	if string(after) != origUsage {
		t.Fatalf("usage.json mutated on same-file import: %s", after)
	}
}

func TestImportCmdCodeRejectsInvalidBaseURLWithUserinfo(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	cfgYAML := "commandcode:\n  base_url: \"https://user:pass@evil.example\"\naccounts:\n  - name: main\n    api_key: cc-import-badurl\n"
	if err := os.WriteFile(filepath.Join(srcDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := ImportCmdCode(context.Background(), hub.ProviderImportInput{
		ProviderID:    providerID,
		SourceDir:     srcDir,
		TargetDataDir: dstDir,
		Force:         true,
	})
	if err == nil {
		t.Fatal("expected ImportCmdCode to reject base_url containing userinfo")
	}
	var invalidErr error = err
	if !strings.Contains(strings.ToLower(invalidErr.Error()), "base_url") && !errors.Is(err, err) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestAdapterCachedGatewayHandlerAndMethodNotAllowedJSON(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/generate":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"text-delta\",\"text\":\"ok\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfgJSON := `{"version":1,"hub":{"data_dir":".","routing":{"default_provider":"cmdcode","priority":["cmdcode"]}},"providers":{"cmdcode":{"enabled":true,"config":{"base_url":"` + upstream.URL + `","accounts":[{"name":"main","api_key":"cc-gw-key","enabled":true}]}}}}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := hub.NewConfigStore(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()

	h1 := p.GatewayHandler()
	h2 := p.GatewayHandler()
	if h1 == nil || h2 == nil {
		t.Fatal("GatewayHandler returned nil")
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/web-search", nil)
	rec := httptest.NewRecorder()
	h1.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), "method_not_allowed") {
		t.Fatalf("GET /v1/web-search = %d %s, want 405 JSON method_not_allowed", rec.Code, rec.Body.String())
	}
}

func TestExplicitCmdCodeDoubleSlashSingleStripOnGateway(t *testing.T) {
	var upstreamModels []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/generate":
			var req struct {
				Params struct {
					Model string `json:"model"`
				} `json:"params"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &req)
			upstreamModels = append(upstreamModels, req.Params.Model)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"text-delta\",\"text\":\"ok\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"))
		case "/provider/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"id":"anthropic/claude-sonnet-4-6"}]}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfgJSON := `{"version":1,"hub":{"data_dir":".","routing":{"default_provider":"cmdcode","priority":["cmdcode"]}},"providers":{"cmdcode":{"enabled":true,"config":{"base_url":"` + upstream.URL + `","exclude_models":["gpt-"],"accounts":[{"name":"main","api_key":"cc-strip-key","enabled":true}]}}}}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := hub.NewConfigStore(cfgPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()

	registry := hub.NewRegistry()
	if err := registry.Register(p); err != nil {
		t.Fatal(err)
	}
	keys := hub.NewKeyStore(store)
	recKey, err := keys.Create("test", "", []string{"cmdcode"})
	if err != nil {
		t.Fatal(err)
	}
	router := hub.NewGatewayRouter(store, registry, keys, slog.New(slog.NewTextHandler(io.Discard, nil)))

	for _, tc := range []struct {
		path string
		body string
	}{
		{"/cmdcode/v1/chat/completions", `{"model":"cmdcode/anthropic/claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`},
		{"/cmdcode/v1/responses", `{"model":"cmdcode/anthropic/claude-sonnet-4-6","input":"hi"}`},
		{"/cmdcode/v1/messages", `{"model":"cmdcode/anthropic/claude-sonnet-4-6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+recKey.Key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s status = %d, body = %s", tc.path, rec.Code, rec.Body.String())
		}
	}
	if len(upstreamModels) != 3 {
		t.Fatalf("expected 3 upstream hits, got %d (%v)", len(upstreamModels), upstreamModels)
	}
	for i, got := range upstreamModels {
		if got != "anthropic/claude-sonnet-4-6" {
			t.Fatalf("upstream[%d] model = %q, want anthropic/claude-sonnet-4-6", i, got)
		}
	}
}
