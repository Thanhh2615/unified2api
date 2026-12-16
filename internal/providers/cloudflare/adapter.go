package cloudflare

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
)

const maxDetectAccountBodyBytes = 64 << 10

// Provider adapts Cloudflare Workers AI to unified2api's Hub contracts.
// Intentionally does NOT implement hub.UpstreamRepoProvider.
type Provider struct {
	*freekit.HubAdapter
	rt   *freekit.Runtime
	exec *Executor
}

// NewProvider initializes Cloudflare Workers AI against store and SharedHub.
func NewProvider(store *hub.ConfigStore, shared *freekit.SharedHub, onSecretsChanged func()) (*Provider, error) {
	return NewProviderWithLogger(store, shared, onSecretsChanged, nil)
}

// NewProviderWithLogger initializes Cloudflare Workers AI with an explicit warning log sink (for tests).
func NewProviderWithLogger(store *hub.ConfigStore, shared *freekit.SharedHub, onSecretsChanged func(), warnLog io.Writer) (*Provider, error) {
	spec, _ := freekit.DefaultSpec(freekit.ProviderCloudflare)
	exec := NewExecutor(nil)

	var rt *freekit.Runtime
	var err error

	rt, err = freekit.NewStoreRuntime(store, shared, freekit.RuntimeOptions{
		Spec:             spec,
		Executor:         exec,
		WarnLogWriter:    warnLog,
		DailyLimit:       10000,
		ResetTimezone:    "UTC",
		ResolveAccountID: exec.ResolveAccountID,
		ExtraAdminRoutes: func(mux *http.ServeMux, _ hub.AdminDeps) {
			mux.HandleFunc("POST /detect-account", func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					APIKey   string `json:"api_key"`
					AuthType string `json:"auth_type"`
					Email    string `json:"email"`
					ProxyID  string `json:"proxy_id"`
				}
				raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDetectAccountBodyBytes))
				if readErr != nil {
					writeCFError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
					return
				}
				if err := json.Unmarshal(raw, &req); err != nil {
					writeCFError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
					return
				}
				secret := strings.TrimSpace(req.APIKey)
				if secret == "" {
					writeCFError(w, http.StatusBadRequest, "missing_api_key", "api_key is required")
					return
				}

				transient := freekit.KeyConfig{
					APIKey:   secret,
					AuthType: strings.TrimSpace(req.AuthType),
					Email:    strings.TrimSpace(req.Email),
					ProxyID:  strings.TrimSpace(req.ProxyID),
				}
				cfg := rt.Config()
				reqCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
				defer cancel()
				client, perr := rt.ProxyClientFor(reqCtx, transient.ProxyID, "cloudflare-detect")
				if perr != nil {
					msg := freekit.SanitizeProxyErrorText(strings.ReplaceAll(perr.Error(), secret, "***"), rt.Redactor())
					writeCFError(w, http.StatusBadGateway, "detect_account_failed", msg)
					return
				}
				accounts, detErr := exec.detectAccounts(reqCtx, client, cfg.BaseURL, transient)
				if detErr != nil {
					msg := freekit.SanitizeProxyErrorText(strings.ReplaceAll(detErr.Error(), secret, "***"), rt.Redactor())
					writeCFError(w, http.StatusBadGateway, "detect_account_failed", msg)
					return
				}
				if len(accounts) == 0 {
					writeCFError(w, http.StatusNotFound, "no_accounts", "no accessible Cloudflare accounts found")
					return
				}
				writeCFJSON(w, http.StatusOK, map[string]any{
					"ok":         true,
					"account_id": accounts[0].ID,
					"accounts":   accounts,
				})
			})
		},
	}, onSecretsChanged)
	if err != nil {
		return nil, err
	}

	return &Provider{
		HubAdapter: freekit.NewHubAdapter(rt),
		rt:         rt,
		exec:       exec,
	}, nil
}

func writeCFJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeCFError(w http.ResponseWriter, status int, code, message string) {
	writeCFJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}
