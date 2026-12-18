package hub

import (
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"unified2api/internal/buildinfo"
)

func (s *AdminServer) handleOverview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	providers := s.buildProviderSummaries(r)
	overall := "ok"
	modelsSeen := make(map[string]struct{})

	for _, summary := range providers {
		if summary.Enabled && summary.Status != "ok" {
			overall = "degraded"
		}
		if !summary.Enabled {
			continue
		}
		if p, ok := s.registry.Get(summary.ID); ok {
			if models, err := p.Models(r.Context()); err == nil {
				for _, m := range models {
					if m.ID != "" {
						modelsSeen[m.ID] = struct{}{}
					}
				}
			}
		}
	}

	maskedKeys := s.keys.ListMasked()
	enabledKeys := 0
	var totalRequests int64
	for _, k := range maskedKeys {
		if k.Enabled {
			enabledKeys++
		}
		totalRequests += k.Usage.Requests
	}

	resp := hubOverviewResponse{
		Version:          buildinfo.Version,
		Channel:          string(s.channel),
		Status:           overall,
		UptimeSeconds:    max(int64(0), int64(time.Since(s.startedAt).Seconds())),
		RestartSupported: s.onRestart != nil,
		Listeners:        s.buildListenerSummary(),
		APIKeys: apiKeysSummary{
			Total:         len(maskedKeys),
			Enabled:       enabledKeys,
			TotalRequests: totalRequests,
		},
		ModelsTotal: len(modelsSeen),
		Providers:   providers,
	}
	if snap, ok := s.updates.CachedSnapshot(); ok {
		resp.Updates = &snap
	}
	writeAuthJSON(w, http.StatusOK, resp)
}

func (s *AdminServer) handleProviders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"providers": s.buildProviderSummaries(r),
	})
}

func (s *AdminServer) buildProviderSummaries(r *http.Request) []providerSummaryView {
	all := s.registry.All()
	out := make([]providerSummaryView, 0, len(all))
	for _, p := range all {
		st := p.Status(r.Context())
		mirrorActive := false
		if entry, ok := s.store.ProviderEntry(p.ID()); ok && entry.Mirror != nil {
			mirrorActive = entry.Mirror.Enabled
		}
		out = append(out, providerSummaryView{
			ID:           st.ID,
			Name:         st.Name,
			Enabled:      st.Enabled,
			Status:       st.Status,
			ModelsCount:  st.ModelsCount,
			MaxBodyBytes: st.MaxBodyBytes,
			HasMirror:    st.HasMirror,
			MirrorListen: st.MirrorListen,
			MirrorActive: mirrorActive,
			Capabilities: st.Capabilities,
			Summary:      st.Summary,
		})
	}
	return out
}

func (s *AdminServer) handleModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	targetProvider := strings.TrimSpace(r.URL.Query().Get("provider"))
	if targetProvider != "" && !strings.EqualFold(targetProvider, "auto") {
		p, ok := s.registry.Get(ProviderID(targetProvider))
		if !ok || !p.Enabled() {
			writeAuthJSON(w, http.StatusOK, map[string]any{"models": []unifiedModelView{}})
			return
		}
		models, err := p.Models(r.Context())
		if err != nil {
			writeAuthJSON(w, http.StatusOK, map[string]any{"models": []unifiedModelView{}})
			return
		}
		pid := string(p.ID())
		seen := make(map[string]struct{}, len(models))
		out := make([]unifiedModelView, 0, len(models))
		for _, m := range models {
			if m.ID == "" {
				continue
			}
			if _, dup := seen[m.ID]; dup {
				continue
			}
			seen[m.ID] = struct{}{}
			out = append(out, unifiedModelView{
				ID:        m.ID,
				Name:      m.Name,
				OwnedBy:   m.OwnedBy,
				Provider:  pid,
				Providers: []string{pid},
			})
		}
		writeAuthJSON(w, http.StatusOK, map[string]any{"models": out})
		return
	}

	snap := s.store.Snapshot()
	ordered := orderedRegisteredProviders(s.registry, snap.Hub.Routing)

	byID := make(map[string]*unifiedModelView)
	order := make([]string, 0)
	for _, p := range ordered {
		if !p.Enabled() {
			continue
		}
		models, err := p.Models(r.Context())
		if err != nil {
			continue
		}
		pid := string(p.ID())
		for _, m := range models {
			if m.ID == "" {
				continue
			}
			item, exists := byID[m.ID]
			if !exists {
				item = &unifiedModelView{
					ID:        m.ID,
					Name:      m.Name,
					OwnedBy:   m.OwnedBy,
					Provider:  pid,
					Providers: []string{pid},
				}
				byID[m.ID] = item
				order = append(order, m.ID)
				continue
			}
			if !slices.Contains(item.Providers, pid) {
				item.Providers = append(item.Providers, pid)
			}
		}
	}

	out := make([]unifiedModelView, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{"models": out})
}

func orderedRegisteredProviders(reg *Registry, routing RoutingConfig) []Provider {
	seen := make(map[ProviderID]struct{})
	out := make([]Provider, 0)
	addID := func(id ProviderID) {
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		if p, ok := reg.Get(id); ok {
			seen[id] = struct{}{}
			out = append(out, p)
		}
	}
	for _, id := range routing.Priority {
		addID(id)
	}
	addID(routing.DefaultProvider)
	for _, p := range reg.All() {
		addID(p.ID())
	}
	return out
}

func (s *AdminServer) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, s.buildSettingsView())
}

func (s *AdminServer) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read settings payload.")
		return
	}
	var input struct {
		GatewayListen    *string              `json:"gateway_listen"`
		WebUIListen      *string              `json:"webui_listen"`
		WebUIEnabled     *bool                `json:"webui_enabled"`
		PublicGatewayURL *string              `json:"public_gateway_url"`
		Routing          *RoutingConfig       `json:"routing"`
		Search           *searchSettingsInput `json:"search"`
		ProviderToggles  map[string]bool      `json:"provider_toggles"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	for idStr := range input.ProviderToggles {
		id := ProviderID(strings.TrimSpace(idStr))
		if _, ok := s.registry.Get(id); !ok {
			writeAuthError(w, http.StatusBadRequest, "unknown_provider", "Unknown provider in provider_toggles: "+idStr)
			return
		}
	}

	if input.GatewayListen != nil {
		addr := strings.TrimSpace(*input.GatewayListen)
		if _, _, err := net.SplitHostPort(addr); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_listen_address", "gateway_listen must be host:port.")
			return
		}
		*input.GatewayListen = addr
	}
	if input.WebUIListen != nil {
		addr := strings.TrimSpace(*input.WebUIListen)
		if _, _, err := net.SplitHostPort(addr); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_listen_address", "webui_listen must be host:port.")
			return
		}
		*input.WebUIListen = addr
	}
	if input.PublicGatewayURL != nil {
		trimmed := strings.TrimSpace(*input.PublicGatewayURL)
		if trimmed == "" {
			*input.PublicGatewayURL = ""
		} else {
			normalized, ok := sanitizeOrigin(trimmed)
			if !ok {
				writeAuthError(w, http.StatusBadRequest, "invalid_public_gateway_url", "public_gateway_url must be an http(s) origin such as https://api.example.com.")
				return
			}
			*input.PublicGatewayURL = normalized
		}
	}
	if input.Routing != nil {
		if err := s.validateRoutingUpdate(input.Routing); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_routing", err.Error())
			return
		}
	}
	if input.Search != nil && input.Search.Order != nil {
		order, err := normalizeSearchOrder(*input.Search.Order)
		if err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_search", err.Error())
			return
		}
		*input.Search.Order = order
	}

	if input.GatewayListen != nil || input.WebUIListen != nil || input.WebUIEnabled != nil ||
		input.PublicGatewayURL != nil || input.Routing != nil || input.Search != nil {
		_, err = s.store.UpdateHub(func(cfg *HubConfig) error {
			if input.GatewayListen != nil {
				cfg.GatewayListen = *input.GatewayListen
			}
			if input.WebUIListen != nil {
				cfg.WebUIListen = *input.WebUIListen
			}
			if input.WebUIEnabled != nil {
				cfg.WebUIEnabled = *input.WebUIEnabled
			}
			if input.PublicGatewayURL != nil {
				cfg.PublicGatewayURL = *input.PublicGatewayURL
			}
			if input.Routing != nil {
				cfg.Routing = cloneRouting(*input.Routing)
			}
			if input.Search != nil {
				applySearchSettingsInput(&cfg.Search, input.Search)
			}
			return nil
		})
		if err != nil {
			writeAuthError(w, http.StatusBadRequest, "settings_rejected", err.Error())
			return
		}
	}

	for idStr, enabled := range input.ProviderToggles {
		if err := s.store.SetProviderEnabled(ProviderID(strings.TrimSpace(idStr)), enabled); err != nil {
			writeAuthError(w, http.StatusBadRequest, "provider_toggle_failed", err.Error())
			return
		}
	}

	s.refreshAllSecrets()
	writeAuthJSON(w, http.StatusOK, s.buildSettingsView())
}

// searchSettingsInput is the writable half of the search settings contract;
// absent fields stay untouched, and an empty key clears the stored credential.
type searchSettingsInput struct {
	Enabled    *bool     `json:"enabled"`
	Order      *[]string `json:"order"`
	TimeoutSec *int      `json:"timeout_sec"`
	BraveKey   *string   `json:"brave_key"`
	ExaKey     *string   `json:"exa_key"`
	TavilyKey  *string   `json:"tavily_key"`
}

func applySearchSettingsInput(cfg *SearchConfig, input *searchSettingsInput) {
	if input == nil || cfg == nil {
		return
	}
	if input.Enabled != nil {
		cfg.Enabled = *input.Enabled
	}
	if input.Order != nil {
		cfg.Order = slices.Clone(*input.Order)
	}
	if input.TimeoutSec != nil {
		cfg.TimeoutSec = *input.TimeoutSec
	}
	if input.BraveKey != nil {
		cfg.BraveKey = strings.TrimSpace(*input.BraveKey)
	}
	if input.ExaKey != nil {
		cfg.ExaKey = strings.TrimSpace(*input.ExaKey)
	}
	if input.TavilyKey != nil {
		cfg.TavilyKey = strings.TrimSpace(*input.TavilyKey)
	}
}

func (s *AdminServer) validateRoutingUpdate(r *RoutingConfig) error {
	r.DefaultProvider = ProviderID(strings.TrimSpace(string(r.DefaultProvider)))
	if r.DefaultProvider != "" {
		if _, ok := s.registry.Get(r.DefaultProvider); !ok {
			return errors.New("default_provider does not match a registered provider")
		}
	}
	cleanedPriority := make([]ProviderID, 0, len(r.Priority))
	for _, id := range r.Priority {
		trimmed := ProviderID(strings.TrimSpace(string(id)))
		if trimmed == "" {
			continue
		}
		if _, ok := s.registry.Get(trimmed); !ok {
			return errors.New("priority contains unknown provider: " + string(trimmed))
		}
		if !slices.Contains(cleanedPriority, trimmed) {
			cleanedPriority = append(cleanedPriority, trimmed)
		}
	}
	r.Priority = cleanedPriority
	if r.Rules == nil {
		r.Rules = []RoutingRule{}
	}
	for i := range r.Rules {
		r.Rules[i].Match = strings.TrimSpace(r.Rules[i].Match)
		for j, id := range r.Rules[i].Providers {
			trimmed := ProviderID(strings.TrimSpace(string(id)))
			if _, ok := s.registry.Get(trimmed); !ok {
				return errors.New("routing rule contains unknown provider: " + string(trimmed))
			}
			r.Rules[i].Providers[j] = trimmed
		}
	}
	return nil
}

func cloneRouting(r RoutingConfig) RoutingConfig {
	out := r
	if out.Priority == nil {
		out.Priority = []ProviderID{}
	} else {
		out.Priority = slices.Clone(out.Priority)
	}
	if out.Rules == nil {
		out.Rules = []RoutingRule{}
	} else {
		out.Rules = slices.Clone(out.Rules)
		for i := range out.Rules {
			out.Rules[i].Providers = slices.Clone(out.Rules[i].Providers)
		}
	}
	return out
}

func (s *AdminServer) buildSettingsView() hubSettingsView {
	snap := s.store.Snapshot()
	routing := cloneRouting(snap.Hub.Routing)

	var restartFields []string
	if snap.Hub.GatewayListen != s.effective.GatewayListen {
		restartFields = append(restartFields, "hub.gateway_listen")
	}
	if snap.Hub.WebUIListen != s.effective.WebUIListen {
		restartFields = append(restartFields, "hub.webui_listen")
	}
	if snap.Hub.WebUIEnabled != s.effective.WebUIEnabled {
		restartFields = append(restartFields, "hub.webui_enabled")
	}

	allProviders := s.registry.All()
	provViews := make([]providerSettingsSummary, 0, len(allProviders))
	for _, p := range allProviders {
		_, hasMirror := p.(MirrorProvider)
		summary := providerSettingsSummary{
			ID:        string(p.ID()),
			Name:      p.Name(),
			Enabled:   p.Enabled(),
			HasMirror: hasMirror,
		}
		if hasMirror {
			cur := s.currentMirrorConfig(p.ID())
			if len(s.providerMirrorRestartFields(p.ID())) > 0 {
				restartFields = append(restartFields, "providers."+string(p.ID())+".mirror")
			}
			summary.Mirror = &cur
		}
		provViews = append(provViews, summary)
	}
	if restartFields == nil {
		restartFields = []string{}
	}

	return hubSettingsView{
		GatewayListen:          snap.Hub.GatewayListen,
		WebUIListen:            snap.Hub.WebUIListen,
		WebUIEnabled:           snap.Hub.WebUIEnabled,
		PublicGatewayURL:       snap.Hub.PublicGatewayURL,
		DataDir:                snap.Hub.DataDir,
		RequireReauthForReveal: snap.Hub.Auth.RequireReauthForRevealEnabled(),
		Routing:                routing,
		Search: searchSettingsView{
			Enabled:      snap.Hub.Search.Enabled,
			Order:        slices.Clone(snap.Hub.Search.Order),
			TimeoutSec:   snap.Hub.Search.TimeoutSec,
			HasBraveKey:  snap.Hub.Search.BraveKey != "",
			HasExaKey:    snap.Hub.Search.ExaKey != "",
			HasTavilyKey: snap.Hub.Search.TavilyKey != "",
		},
		Effective: EffectiveListeners{
			GatewayListen: s.effective.GatewayListen,
			WebUIListen:   s.effective.WebUIListen,
			WebUIEnabled:  s.effective.WebUIEnabled,
			Mirrors:       maps.Clone(s.effective.Mirrors),
		},
		RestartRequired: len(restartFields) > 0,
		RestartFields:   restartFields,
		Providers:       provViews,
	}
}

func (s *AdminServer) requireReauthForReveal() bool {
	if s == nil || s.store == nil {
		return true
	}
	return s.store.RequireReauthForReveal()
}

func (s *AdminServer) handlePutRevealPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Reveal policy payload exceeds 64 KiB.")
			return
		}
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read reveal policy payload.")
		return
	}
	var input struct {
		Password               string `json:"password"`
		RequireReauthForReveal *bool  `json:"require_reauth_for_reveal"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.Password == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Admin password is required.")
		return
	}
	if input.RequireReauthForReveal == nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "require_reauth_for_reveal is required.")
		return
	}
	if !s.verifyReauthRequest(w, r, input.Password, http.StatusForbidden, "invalid_credentials", "Admin password is incorrect.") {
		return
	}
	next := *input.RequireReauthForReveal
	if _, err := s.store.UpdateHub(func(cfg *HubConfig) error {
		v := next
		cfg.Auth.RequireReauthForReveal = &v
		return nil
	}); err != nil {
		writeAuthError(w, http.StatusInternalServerError, "reveal_policy_update_failed", err.Error())
		return
	}
	if s.logger != nil {
		s.logger.Info("Secret reveal password policy updated", "event", "reveal_policy_updated", "require_reauth_for_reveal", next)
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"require_reauth_for_reveal": next,
	})
}
