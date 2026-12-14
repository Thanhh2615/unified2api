package openrouter

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
)

// Options configures optional OpenRouter runtime overrides (for tests).
type Options struct {
	AuthBaseURL string
}

// Provider adapts OpenRouter to unified2api's Hub contracts.
// Intentionally does NOT implement hub.UpstreamRepoProvider.
type Provider struct {
	*freekit.HubAdapter
	rt    *freekit.Runtime
	exec  *Executor
	oauth *oauthManager
}

// NewProvider initializes the OpenRouter free-tier provider against store and SharedHub.
func NewProvider(store *hub.ConfigStore, shared *freekit.SharedHub, onSecretsChanged func()) (*Provider, error) {
	return NewProviderWithOptions(store, shared, onSecretsChanged, Options{})
}

// NewProviderWithOptions initializes the OpenRouter provider with custom options (e.g. test AuthBaseURL).
func NewProviderWithOptions(store *hub.ConfigStore, shared *freekit.SharedHub, onSecretsChanged func(), opts Options) (*Provider, error) {
	spec, _ := freekit.DefaultSpec(freekit.ProviderOpenRouter)
	exec := NewExecutor(nil)

	var oauth *oauthManager
	var rt *freekit.Runtime
	var err error

	rt, err = freekit.NewStoreRuntime(store, shared, freekit.RuntimeOptions{
		Spec:            spec,
		Executor:        exec,
		DailyLimit:      50,
		ResetTimezone:   "UTC",
		ValidateKeyFunc: exec.ValidateKey,
		AllowModelHook: func(modelID string, cfg freekit.ProviderConfig) bool {
			trimmed := strings.TrimSpace(modelID)
			if trimmed != "openrouter/free" && trimmed != "free" {
				return false
			}
			if slices.Contains(cfg.HiddenModels, "openrouter/free") {
				return false
			}
			if len(cfg.ExposedModels) > 0 && !slices.Contains(cfg.ExposedModels, "openrouter/free") {
				return false
			}
			return true
		},
		NormalizeModelHook: func(rawModel string, cfg freekit.ProviderConfig) (string, func(*freekit.ChatRequest), error) {
			candidate := strings.TrimSpace(rawModel)
			if candidate == "free" {
				candidate = "openrouter/free"
			}
			if candidate != "openrouter/free" {
				if stripped, ok := strings.CutPrefix(candidate, freekit.ProviderOpenRouter+"/"); ok {
					stripped = strings.TrimSpace(stripped)
					if stripped == "free" {
						candidate = "openrouter/free"
					} else if stripped != "" {
						candidate = stripped
					}
				}
			}
			if candidate != "openrouter/free" && len(cfg.Aliases) > 0 {
				if mapped, ok := cfg.Aliases[candidate]; ok && strings.TrimSpace(mapped) != "" {
					candidate = strings.TrimSpace(mapped)
				}
			}
			if cfg.FreeOnly && candidate != "openrouter/free" && !strings.HasSuffix(candidate, ":free") {
				// The catalog marks $0 models that lack the ":free" suffix (for
				// example an upstream promo) as Free: true; those must stay usable
				// under free_only instead of being rejected as paid.
				if entry, ok := rt.Catalog().Lookup(candidate); !ok || !entry.Free {
					return "", nil, &freekit.ProtocolError{
						StatusCode: http.StatusForbidden,
						Type:       "permission_error",
						Code:       "free_only_policy",
						Message:    fmt.Sprintf("paid model %q is blocked while free_only is enabled", candidate),
					}
				}
			}
			return candidate, nil, nil
		},
		ExtraAdminRoutes: func(mux *http.ServeMux, deps hub.AdminDeps) {
			if oauth != nil {
				oauth.mountRoutes(mux, deps)
			}
		},
	}, onSecretsChanged)
	if err != nil {
		return nil, err
	}

	exec.setAttributionFunc(func() (string, string) {
		cfg := rt.Config()
		return cfg.Referer, cfg.Title
	})
	oauth = newOAuthManager(opts.AuthBaseURL, rt)

	return &Provider{
		HubAdapter: freekit.NewHubAdapter(rt),
		rt:         rt,
		exec:       exec,
		oauth:      oauth,
	}, nil
}
