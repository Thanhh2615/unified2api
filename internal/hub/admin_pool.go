package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"unified2api/internal/security"
)

const maxPoolAdminBodyBytes = 256 << 10

// poolSchemeRune reports whether r can appear in a URL scheme (RFC 3986).
func poolSchemeRune(r byte) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.'
}

// redactPoolErrorCredentials replaces URL userinfo with "***" in arbitrary error
// text, splitting at the LAST "@" of the authority so credentials containing a
// literal "@" cannot leave a visible tail. Mirrors freekit.ScrubURLCredentials
// (defence in depth); intentionally duplicated because internal/hub must not
// import internal/freekit.
func redactPoolErrorCredentials(text string) string {
	if text == "" || !strings.Contains(text, "://") {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	rest := text
	for {
		schemeEnd := strings.Index(rest, "://")
		if schemeEnd < 0 {
			out.WriteString(rest)
			return out.String()
		}
		schemeStart := schemeEnd
		for schemeStart > 0 && poolSchemeRune(rest[schemeStart-1]) {
			schemeStart--
		}
		out.WriteString(rest[:schemeStart])
		out.WriteString(rest[schemeStart : schemeEnd+3])

		authority := rest[schemeEnd+3:]
		end := strings.IndexAny(authority, "/?# \t\r\n\"'`")
		if end < 0 {
			end = len(authority)
		}
		segment := authority[:end]
		if at := strings.LastIndexByte(segment, '@'); at > 0 {
			out.WriteString("***")
			segment = segment[at:]
		}
		out.WriteString(segment)
		rest = authority[end:]
	}
}

// sanitizePoolError scrubs registered secrets and URL userinfo from proxy error
// text before it reaches the operator UI.
func (s *AdminServer) sanitizePoolError(text string) string {
	if text == "" {
		return ""
	}
	if s.store != nil && s.store.redactor != nil {
		text = s.store.redactor.Scrub(text)
	}
	return strings.TrimSpace(redactPoolErrorCredentials(text))
}

// PoolProxyView represents one redacted shared proxy entry returned by /api/hub/pool/proxies.
type PoolProxyView struct {
	ID                  string         `json:"id"`
	Name                string         `json:"name"`
	URL                 string         `json:"url"`
	MaskedURL           string         `json:"masked_url"`
	Kind                string         `json:"kind"`
	Type                string         `json:"type"`
	Enabled             bool           `json:"enabled"`
	Paused              bool           `json:"paused"`
	Trashed             bool           `json:"trashed,omitempty"`
	TrashedAt           string         `json:"trashed_at,omitempty"`
	ConsecutiveFailures int            `json:"consecutive_failures"`
	LatencyMS           int64          `json:"latency_ms"`
	ExitIP              string         `json:"exit_ip,omitempty"`
	ExitIPv4            string         `json:"exit_ipv4,omitempty"`
	ExitIPv6            string         `json:"exit_ipv6,omitempty"`
	IPVersion           string         `json:"ip_version,omitempty"`
	CountryCode         string         `json:"country_code,omitempty"`
	Country             string         `json:"country,omitempty"`
	Region              string         `json:"region,omitempty"`
	City                string         `json:"city,omitempty"`
	Timezone            string         `json:"timezone,omitempty"`
	ISP                 string         `json:"isp,omitempty"`
	Org                 string         `json:"org,omitempty"`
	ASN                 string         `json:"asn,omitempty"`
	IPType              string         `json:"ip_type,omitempty"`
	CleanScore          *int           `json:"clean_score,omitempty"`
	CleanLevel          string         `json:"clean_level,omitempty"`
	RiskFlags           []string       `json:"risk_flags,omitempty"`
	IPv4LatencyMS       int64          `json:"ipv4_latency_ms,omitempty"`
	IPv6LatencyMS       int64          `json:"ipv6_latency_ms,omitempty"`
	SpeedTier           string         `json:"speed_tier,omitempty"`
	IntelSource         string         `json:"intel_source,omitempty"`
	IntelCheckedAt      *time.Time     `json:"intel_checked_at,omitempty"`
	LastProbedAt        *time.Time     `json:"last_probed_at,omitempty"`
	LastCheckedAt       string         `json:"last_checked_at,omitempty"`
	LastError           string         `json:"last_error,omitempty"`
	AssignedCount       int            `json:"assigned_count"`
	AssignedByProvider  map[string]int `json:"assigned_by_provider,omitempty"`
}

// PoolCooldownView represents one active cooldown item across providers for /api/hub/pool/cooldowns.
type PoolCooldownView struct {
	ID           string     `json:"id,omitempty"`
	ProviderID   string     `json:"provider_id"`
	ProviderName string     `json:"provider_name,omitempty"`
	QuotaGroup   string     `json:"quota_group"`
	KeyID        string     `json:"key_id"`
	KeyName      string     `json:"key_name,omitempty"`
	Model        string     `json:"model,omitempty"`
	Scope        string     `json:"scope"`
	Reason       string     `json:"reason"`
	RemainingSec int        `json:"remaining_sec"`
	ResetsAt     *time.Time `json:"resets_at,omitempty"`
	DailyUsed    int        `json:"daily_used,omitempty"`
	DailyLimit   int        `json:"daily_limit,omitempty"`
}

// PoolAdminBackend decouples internal/hub from internal/freekit and internal/providers/*.
type PoolAdminBackend interface {
	ProxySnapshots() []PoolProxyView
	UpdateProxies(proxies []SharedProxyConfig) error
	ProbeProxies(ctx context.Context, ids []string) ([]PoolProxyView, error)
	AssignProxies(ctx context.Context, req ProxyAssignRequest) (ProxyAssignResponse, error)
	Cooldowns() []PoolCooldownView
	ClearCooldowns(providerID, keyID, quotaGroup, model string) int
	Resilience() SharedResilienceConfig
	UpdateResilience(cfg SharedResilienceConfig) error
	SyncFromConfig(cfg *SharedPoolConfig) error
	Secrets() []string
}

func (s *AdminServer) allSecrets() []string {
	seen := make(map[string]struct{})
	var out []string
	appendUnique := func(items []string) {
		for _, item := range items {
			if item == "" {
				continue
			}
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	if s.registry != nil {
		appendUnique(s.registry.AllSecrets())
	}
	if s.pool != nil {
		appendUnique(s.pool.Secrets())
	}
	return out
}

func (s *AdminServer) refreshAllSecrets() {
	if s.store == nil {
		return
	}
	s.store.RefreshRedactor(s.allSecrets()...)
}

func (s *AdminServer) handleReloadConfigWithPool(w http.ResponseWriter, _ *http.Request) {
	s.poolUpdateMu.Lock()
	defer s.poolUpdateMu.Unlock()
	snap, err := s.store.Reload()
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "reload_failed", err.Error())
		return
	}
	var poolSyncWarning string
	if s.pool != nil {
		if syncErr := s.pool.SyncFromConfig(snap.Hub.SharedPool); syncErr != nil {
			s.logger.Warn("shared pool sync failed on reload", "error", syncErr)
			poolSyncWarning = s.sanitizePoolError(syncErr.Error())
		}
	}
	s.refreshAllSecrets()
	view := s.buildSettingsView()
	view.PoolSyncWarning = poolSyncWarning
	writeAuthJSON(w, http.StatusOK, view)
}

func (s *AdminServer) handleGetPoolProxies(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"proxies": s.maskedPoolProxies(),
	})
}

func (s *AdminServer) handleRevealPoolProxies(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read proxy reveal payload.")
		return
	}
	var input struct {
		Password string   `json:"password"`
		IDs      []string `json:"ids"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	requireReauth := s.requireReauthForReveal()
	if requireReauth && input.Password == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Password is required.")
		return
	}
	if len(input.IDs) == 0 {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "At least one proxy ID is required.")
		return
	}
	if len(input.IDs) > 1000 {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Too many proxy IDs requested.")
		return
	}
	for _, rawID := range input.IDs {
		if strings.TrimSpace(rawID) == "" {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", "Proxy ID must not be empty.")
			return
		}
	}
	if requireReauth && !s.verifyReauthRequest(w, r, input.Password, http.StatusForbidden, "invalid_credentials", "Admin password is incorrect.") {
		return
	}

	rawByID := make(map[string]string)
	if snap := s.store.Snapshot(); snap.Hub.SharedPool != nil {
		for _, proxy := range snap.Hub.SharedPool.Proxies {
			rawByID[proxy.ID] = proxy.URL
		}
	}
	type revealedProxy struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	out := make([]revealedProxy, 0, len(input.IDs))
	for _, rawID := range input.IDs {
		id := strings.TrimSpace(rawID)
		rawURL, ok := rawByID[id]
		if !ok {
			writeAuthError(w, http.StatusNotFound, "proxy_not_found", "Shared proxy not found: "+id)
			return
		}
		out = append(out, revealedProxy{ID: id, URL: rawURL})
	}
	if s.logger != nil {
		s.logger.Info("Shared pool proxies revealed", "event", "pool_proxies_revealed", "count", len(out))
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{"proxies": out})
}

func (s *AdminServer) normalizePoolProxyViews(raw []PoolProxyView) []PoolProxyView {
	out := make([]PoolProxyView, 0, len(raw))
	for _, item := range raw {
		red := security.RedactURL(item.URL)
		item.URL = red
		item.MaskedURL = red
		if item.Type == "" {
			item.Type = item.Kind
		}
		if item.LastCheckedAt == "" && item.LastProbedAt != nil {
			item.LastCheckedAt = item.LastProbedAt.UTC().Format(time.RFC3339)
		}
		item.LastError = s.sanitizePoolError(item.LastError)
		out = append(out, item)
	}
	return out
}

func (s *AdminServer) maskedPoolProxies() []PoolProxyView {
	if s.pool != nil {
		return s.normalizePoolProxyViews(s.pool.ProxySnapshots())
	}

	snap := s.store.Snapshot()
	if snap.Hub.SharedPool == nil {
		return []PoolProxyView{}
	}
	out := make([]PoolProxyView, 0, len(snap.Hub.SharedPool.Proxies))
	for _, p := range snap.Hub.SharedPool.Proxies {
		red := security.RedactURL(p.URL)
		kind := "static"
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.URL)), "pool+") || strings.HasSuffix(strings.ToLower(strings.TrimSpace(p.URL)), "#pool") {
			kind = "rotating"
		}
		out = append(out, PoolProxyView{
			ID:        p.ID,
			Name:      p.Name,
			URL:       red,
			MaskedURL: red,
			Kind:      kind,
			Type:      kind,
			Enabled:   p.Enabled,
			Paused:    p.Paused,
			Trashed:   p.Trashed,
			TrashedAt: p.TrashedAt,
		})
	}
	return out
}

func (s *AdminServer) handlePutPoolProxies(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPoolAdminBodyBytes))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read proxies payload.")
		return
	}
	var input struct {
		Proxies []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			URL       string `json:"url"`
			Enabled   *bool  `json:"enabled"`
			Paused    bool   `json:"paused"`
			Trashed   bool   `json:"trashed"`
			TrashedAt string `json:"trashed_at"`
		} `json:"proxies"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	s.poolUpdateMu.Lock()
	defer s.poolUpdateMu.Unlock()
	existingByID := make(map[string]SharedProxyConfig)
	if snap := s.store.Snapshot(); snap.Hub.SharedPool != nil {
		for _, ex := range snap.Hub.SharedPool.Proxies {
			existingByID[ex.ID] = ex
		}
	}

	seenIDs := make(map[string]struct{}, len(input.Proxies))
	nextProxies := make([]SharedProxyConfig, 0, len(input.Proxies))
	for _, item := range input.Proxies {
		id := strings.TrimSpace(item.ID)
		rawURL := strings.TrimSpace(item.URL)
		if id != "" {
			if prev, exists := existingByID[id]; exists && rawURL == security.RedactURL(prev.URL) {
				rawURL = prev.URL
			}
		}
		if rawURL == "" {
			writeAuthError(w, http.StatusBadRequest, "invalid_proxy", "Proxy URL is required.")
			return
		}
		if id == "" {
			id = "px-" + security.Fingerprint(rawURL)[:8]
			if _, dup := seenIDs[id]; dup {
				id = "px-" + security.Fingerprint(rawURL + strings.TrimSpace(item.Name))[:10]
			}
		}
		if _, dup := seenIDs[id]; dup {
			writeAuthError(w, http.StatusBadRequest, "duplicate_proxy", "Duplicate proxy ID: "+id)
			return
		}
		seenIDs[id] = struct{}{}

		clean := stripPoolMarkers(rawURL)
		u, parseErr := url.Parse(clean)
		if parseErr != nil || u.Host == "" || u.Hostname() == "" {
			writeAuthError(w, http.StatusBadRequest, "invalid_proxy", "Invalid proxy URL.")
			return
		}
		enabled := true
		if item.Enabled != nil {
			enabled = *item.Enabled
		}
		trashed := item.Trashed
		trashedAt := strings.TrimSpace(item.TrashedAt)
		if trashed {
			enabled = false
			if trashedAt == "" {
				if prev, exists := existingByID[id]; exists && prev.Trashed && strings.TrimSpace(prev.TrashedAt) != "" {
					trashedAt = strings.TrimSpace(prev.TrashedAt)
				} else {
					trashedAt = time.Now().UTC().Format(time.RFC3339)
				}
			}
		} else {
			trashedAt = ""
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = security.RedactURL(rawURL)
		}
		nextProxies = append(nextProxies, SharedProxyConfig{
			ID:        id,
			Name:      name,
			URL:       rawURL,
			Enabled:   enabled,
			Paused:    item.Paused,
			Trashed:   trashed,
			TrashedAt: trashedAt,
		})
	}

	if _, err := normalizeSharedPoolConfig(SharedPoolConfig{Proxies: slices.Clone(nextProxies)}); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_proxy", s.sanitizePoolError(err.Error()))
		return
	}

	var prevHadPool bool
	var prevProxies []SharedProxyConfig
	if _, err := s.store.UpdateHub(func(cfg *HubConfig) error {
		if cfg.SharedPool != nil {
			prevHadPool = true
			prevProxies = slices.Clone(cfg.SharedPool.Proxies)
		} else {
			cfg.SharedPool = &SharedPoolConfig{}
		}
		cfg.SharedPool.Proxies = slices.Clone(nextProxies)
		return nil
	}); err != nil {
		writeAuthError(w, http.StatusBadRequest, "update_proxies_failed", s.sanitizePoolError(err.Error()))
		return
	}

	if s.pool != nil {
		if err := s.pool.UpdateProxies(nextProxies); err != nil {
			if _, rbErr := s.store.UpdateHub(func(cfg *HubConfig) error {
				if !prevHadPool && (cfg.SharedPool == nil || cfg.SharedPool.Resilience == nil) {
					cfg.SharedPool = nil
					return nil
				}
				if cfg.SharedPool == nil {
					cfg.SharedPool = &SharedPoolConfig{}
				}
				cfg.SharedPool.Proxies = slices.Clone(prevProxies)
				return nil
			}); rbErr != nil && s.logger != nil {
				s.logger.Warn("failed to roll back shared pool proxies after live update error", "error", rbErr)
			}
			s.refreshAllSecrets()
			writeAuthError(w, http.StatusBadRequest, "pool_update_failed", s.sanitizePoolError(err.Error()))
			return
		}
	}
	s.refreshAllSecrets()

	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"proxies": s.maskedPoolProxies(),
	})
}

func (s *AdminServer) handleProbePoolProxies(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs []string `json:"ids"`
	}
	if r.Body != nil {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPoolAdminBodyBytes))
		if err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read probe payload.")
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := decodeStrictObject(body, &input); err != nil {
				writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
		}
	}

	if s.poolProbeSem != nil {
		select {
		case s.poolProbeSem <- struct{}{}:
			defer func() { <-s.poolProbeSem }()
		default:
			w.Header().Set("Cache-Control", "no-store")
			writeAuthError(w, http.StatusTooManyRequests, "probe_rate_limited", "Too many concurrent proxy probe requests.")
			return
		}
	}

	var snaps []PoolProxyView
	if s.pool != nil {
		var err error
		snaps, err = s.pool.ProbeProxies(r.Context(), input.IDs)
		if err != nil {
			writeAuthError(w, http.StatusBadGateway, "probe_failed", s.sanitizePoolError(err.Error()))
			return
		}
		snaps = s.normalizePoolProxyViews(snaps)
	} else {
		snaps = s.maskedPoolProxies()
	}

	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"proxies": snaps,
	})
}

func (s *AdminServer) handleAssignPoolProxies(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPoolAdminBodyBytes))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read proxy assign payload.")
		return
	}
	var req ProxyAssignRequest
	if err := decodeStrictObject(body, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
	switch req.Mode {
	case ProxyAssignModeOneToOne, ProxyAssignModeBalanced, ProxyAssignModeSingle, ProxyAssignModeUnassign:
	default:
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Unsupported proxy assignment mode.")
		return
	}
	if len(req.Targets) == 0 {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "At least one target account is required.")
		return
	}
	defaultTrue := true
	if req.OnlyUnassigned == nil {
		req.OnlyUnassigned = &defaultTrue
	}
	if req.SkipUnhealthy == nil {
		req.SkipUnhealthy = &defaultTrue
	}
	if s.pool == nil {
		writeAuthError(w, http.StatusServiceUnavailable, "pool_unavailable", "Shared pool backend is unavailable.")
		return
	}

	s.poolUpdateMu.Lock()
	defer s.poolUpdateMu.Unlock()

	resp, err := s.pool.AssignProxies(r.Context(), req)
	if err != nil {
		msg := s.sanitizePoolError(err.Error())
		if errors.Is(err, ErrInvalidProxyAssignRequest) {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		writeAuthError(w, http.StatusInternalServerError, "assign_failed", msg)
		return
	}

	if resp.Proxies != nil {
		resp.Proxies = s.normalizePoolProxyViews(resp.Proxies)
	}
	if resp.Items == nil {
		resp.Items = []ProxyAssignPlanItem{}
	}
	if resp.Proxies == nil {
		resp.Proxies = s.maskedPoolProxies()
	}
	if !req.DryRun && resp.AppliedCount > 0 {
		s.refreshAllSecrets()
	}

	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, resp)
}

func (s *AdminServer) handleGetPoolCooldowns(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var items []PoolCooldownView
	if s.pool != nil {
		items = s.pool.Cooldowns()
	}
	if items == nil {
		items = []PoolCooldownView{}
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"cooldowns": items,
	})
}

func (s *AdminServer) handleClearPoolCooldowns(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProviderID string `json:"provider_id"`
		KeyID      string `json:"key_id"`
		QuotaGroup string `json:"quota_group"`
		Model      string `json:"model"`
	}
	if r.Body != nil {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPoolAdminBodyBytes))
		if err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read cooldown clear payload.")
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := decodeStrictObject(body, &input); err != nil {
				writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
		}
	}

	cleared := 0
	if s.pool != nil {
		cleared = s.pool.ClearCooldowns(
			strings.TrimSpace(input.ProviderID),
			strings.TrimSpace(input.KeyID),
			strings.TrimSpace(input.QuotaGroup),
			strings.TrimSpace(input.Model),
		)
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"cleared": cleared,
	})
}

func (s *AdminServer) handleSyncPoolProxiesFromOpenCode(w http.ResponseWriter, r *http.Request) {
	_ = r
	s.poolUpdateMu.Lock()
	defer s.poolUpdateMu.Unlock()
	entry, ok := s.store.ProviderEntry("opencode")
	if !ok || len(strings.TrimSpace(string(entry.Config))) == 0 {
		writeAuthError(w, http.StatusBadRequest, "opencode_unconfigured", "OpenCode provider configuration is not available.")
		return
	}
	var rawCfg struct {
		Proxies []string `json:"proxies"`
	}
	if err := json.Unmarshal(entry.Config, &rawCfg); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_opencode_config", s.sanitizePoolError(err.Error()))
		return
	}

	existing := map[string]SharedProxyConfig{}
	var nextProxies []SharedProxyConfig
	if snap := s.store.Snapshot(); snap.Hub.SharedPool != nil {
		nextProxies = slices.Clone(snap.Hub.SharedPool.Proxies)
		for _, ex := range nextProxies {
			existing[canonicalPoolProxyURL(ex.URL)] = ex
		}
	}
	seenIDs := make(map[string]struct{}, len(nextProxies))
	for _, ex := range nextProxies {
		seenIDs[ex.ID] = struct{}{}
	}

	imported := 0
	skipped := 0
	for _, raw := range rawCfg.Proxies {
		rawURL := strings.TrimSpace(raw)
		if rawURL == "" {
			skipped++
			continue
		}
		lower := strings.ToLower(rawURL)
		if lower == "direct" || lower == "direct4" || lower == "direct6" {
			skipped++
			continue
		}
		clean := stripPoolMarkers(rawURL)
		u, err := url.Parse(clean)
		if err != nil || u.Host == "" || u.Hostname() == "" {
			skipped++
			continue
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			skipped++
			continue
		}
		canonicalKey := canonicalPoolProxyURL(rawURL)
		if _, dup := existing[canonicalKey]; dup {
			skipped++
			continue
		}
		id := "px-" + security.Fingerprint(rawURL)[:8]
		if _, dup := seenIDs[id]; dup {
			id = "px-" + security.Fingerprint(rawURL + rawURL)[:10]
		}
		seenIDs[id] = struct{}{}
		name := security.RedactURL(rawURL)
		entryCfg := SharedProxyConfig{
			ID:      id,
			Name:    name,
			URL:     rawURL,
			Enabled: true,
		}
		nextProxies = append(nextProxies, entryCfg)
		existing[canonicalKey] = entryCfg
		imported++
	}

	if imported > 0 {
		if _, err := normalizeSharedPoolConfig(SharedPoolConfig{Proxies: slices.Clone(nextProxies)}); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_proxy", s.sanitizePoolError(err.Error()))
			return
		}
		var prevHadPool bool
		var prevProxies []SharedProxyConfig
		if _, err := s.store.UpdateHub(func(cfg *HubConfig) error {
			if cfg.SharedPool != nil {
				prevHadPool = true
				prevProxies = slices.Clone(cfg.SharedPool.Proxies)
			} else {
				cfg.SharedPool = &SharedPoolConfig{}
			}
			cfg.SharedPool.Proxies = slices.Clone(nextProxies)
			return nil
		}); err != nil {
			writeAuthError(w, http.StatusBadRequest, "update_proxies_failed", s.sanitizePoolError(err.Error()))
			return
		}
		if s.pool != nil {
			if err := s.pool.UpdateProxies(nextProxies); err != nil {
				if _, rbErr := s.store.UpdateHub(func(cfg *HubConfig) error {
					if !prevHadPool && (cfg.SharedPool == nil || cfg.SharedPool.Resilience == nil) {
						cfg.SharedPool = nil
						return nil
					}
					if cfg.SharedPool == nil {
						cfg.SharedPool = &SharedPoolConfig{}
					}
					cfg.SharedPool.Proxies = slices.Clone(prevProxies)
					return nil
				}); rbErr != nil && s.logger != nil {
					s.logger.Warn("failed to roll back shared pool proxies after live sync error", "error", rbErr)
				}
				s.refreshAllSecrets()
				writeAuthError(w, http.StatusBadRequest, "pool_update_failed", s.sanitizePoolError(err.Error()))
				return
			}
		}
		s.refreshAllSecrets()
	}

	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"proxies":  s.maskedPoolProxies(),
		"imported": imported,
		"skipped":  skipped,
	})
}

func (s *AdminServer) handleSyncPoolProxiesToOpenCode(w http.ResponseWriter, _ *http.Request) {
	s.poolUpdateMu.Lock()
	defer s.poolUpdateMu.Unlock()
	var shared []SharedProxyConfig
	if snap := s.store.Snapshot(); snap.Hub.SharedPool != nil {
		shared = slices.Clone(snap.Hub.SharedPool.Proxies)
	}
	synced := make([]string, 0, len(shared))
	seen := make(map[string]struct{}, len(shared))
	for _, p := range shared {
		if !p.Enabled || p.Paused || p.Trashed {
			continue
		}
		u := strings.TrimSpace(p.URL)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		synced = append(synced, u)
	}

	entry, ok := s.store.ProviderEntry("opencode")
	var rawMap map[string]json.RawMessage
	if ok && len(entry.Config) > 0 {
		if err := json.Unmarshal(entry.Config, &rawMap); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_opencode_config", s.sanitizePoolError(err.Error()))
			return
		}
	}
	if rawMap == nil {
		rawMap = make(map[string]json.RawMessage)
	}
	encodedProxies, err := json.Marshal(synced)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "encode_failed", err.Error())
		return
	}
	rawMap["proxies"] = encodedProxies
	nextCfg, err := json.Marshal(rawMap)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "encode_failed", err.Error())
		return
	}
	if err := s.store.SaveProviderConfig("opencode", nextCfg); err != nil {
		writeAuthError(w, http.StatusBadRequest, "save_opencode_failed", s.sanitizePoolError(err.Error()))
		return
	}

	// Config persistence and runtime reload are separate operations; report partial success honestly.
	status, _, reloadErr := s.callProviderAdminJSON(context.Background(), "opencode", http.MethodPost, "/config/reload", map[string]any{})
	s.refreshAllSecrets()
	if reloadErr != nil || status < http.StatusOK || status >= http.StatusMultipleChoices {
		writeAuthError(w, http.StatusBadGateway, "opencode_reload_failed", "OpenCode configuration was saved, but the runtime could not be reloaded. Check OpenCode configuration and retry.")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"synced":  len(synced),
		"skipped": len(shared) - len(synced),
		"proxies": s.maskedPoolProxies(),
	})
}

func (s *AdminServer) effectiveResilienceConfig() SharedResilienceConfig {
	def := SharedResilienceConfig{
		BaseCooldownSec:      15,
		MaxBackoffSteps:      5,
		RetryAfterMaxSec:     300,
		AuthFailureThreshold: 2,
		CBFailureThreshold:   5,
		CBResetSec:           60,
		RecoveryProbeSec:     60,
	}
	var cur SharedResilienceConfig
	if s.pool != nil {
		cur = s.pool.Resilience()
	} else if snap := s.store.Snapshot(); snap.Hub.SharedPool != nil && snap.Hub.SharedPool.Resilience != nil {
		cur = *snap.Hub.SharedPool.Resilience
	}
	if cur.BaseCooldownSec <= 0 {
		cur.BaseCooldownSec = def.BaseCooldownSec
	}
	if cur.MaxBackoffSteps <= 0 {
		cur.MaxBackoffSteps = def.MaxBackoffSteps
	}
	if cur.RetryAfterMaxSec <= 0 {
		cur.RetryAfterMaxSec = def.RetryAfterMaxSec
	}
	if cur.AuthFailureThreshold <= 0 {
		cur.AuthFailureThreshold = def.AuthFailureThreshold
	}
	if cur.CBFailureThreshold <= 0 {
		cur.CBFailureThreshold = def.CBFailureThreshold
	}
	if cur.CBResetSec <= 0 {
		cur.CBResetSec = def.CBResetSec
	}
	if cur.RecoveryProbeSec <= 0 {
		cur.RecoveryProbeSec = def.RecoveryProbeSec
	}
	if cur.AutoPauseProxy == nil {
		cur.AutoPauseProxy = boolPtr(true)
	} else {
		cur.AutoPauseProxy = cloneBoolPtr(cur.AutoPauseProxy)
	}
	if cur.SingleFlightRecovery == nil {
		cur.SingleFlightRecovery = boolPtr(true)
	} else {
		cur.SingleFlightRecovery = cloneBoolPtr(cur.SingleFlightRecovery)
	}
	return cur
}

func (s *AdminServer) handleGetPoolResilience(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, s.effectiveResilienceConfig())
}

func (s *AdminServer) handlePutPoolResilience(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPoolAdminBodyBytes))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read resilience payload.")
		return
	}
	var patch struct {
		BaseCooldownSec      *int  `json:"base_cooldown_sec"`
		MaxBackoffSteps      *int  `json:"max_backoff_steps"`
		RetryAfterMaxSec     *int  `json:"retry_after_max_sec"`
		AuthFailureThreshold *int  `json:"auth_failure_threshold"`
		CBFailureThreshold   *int  `json:"cb_failure_threshold"`
		CBResetSec           *int  `json:"cb_reset_sec"`
		RecoveryProbeSec     *int  `json:"recovery_probe_sec"`
		AutoPauseProxy       *bool `json:"auto_pause_proxy"`
		SingleFlightRecovery *bool `json:"single_flight_recovery"`
	}
	if err := decodeStrictObject(body, &patch); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	s.poolUpdateMu.Lock()
	defer s.poolUpdateMu.Unlock()
	next := s.effectiveResilienceConfig()
	if patch.BaseCooldownSec != nil {
		next.BaseCooldownSec = *patch.BaseCooldownSec
	}
	if patch.MaxBackoffSteps != nil {
		next.MaxBackoffSteps = *patch.MaxBackoffSteps
	}
	if patch.RetryAfterMaxSec != nil {
		next.RetryAfterMaxSec = *patch.RetryAfterMaxSec
	}
	if patch.AuthFailureThreshold != nil {
		next.AuthFailureThreshold = *patch.AuthFailureThreshold
	}
	if patch.CBFailureThreshold != nil {
		next.CBFailureThreshold = *patch.CBFailureThreshold
	}
	if patch.CBResetSec != nil {
		next.CBResetSec = *patch.CBResetSec
	}
	if patch.RecoveryProbeSec != nil {
		next.RecoveryProbeSec = *patch.RecoveryProbeSec
	}
	if patch.AutoPauseProxy != nil {
		next.AutoPauseProxy = boolPtr(*patch.AutoPauseProxy)
	}
	if patch.SingleFlightRecovery != nil {
		next.SingleFlightRecovery = boolPtr(*patch.SingleFlightRecovery)
	}
	if next.BaseCooldownSec <= 0 || next.MaxBackoffSteps <= 0 || next.RetryAfterMaxSec <= 0 ||
		next.AuthFailureThreshold <= 0 || next.CBFailureThreshold <= 0 || next.CBResetSec <= 0 || next.RecoveryProbeSec <= 0 {
		writeAuthError(w, http.StatusBadRequest, "invalid_resilience", "All resilience thresholds must be positive integers.")
		return
	}
	if next.MaxBackoffSteps > maxBackoffStepsLimit || next.BaseCooldownSec > maxCooldownSecondsLimit ||
		next.RetryAfterMaxSec > maxCooldownSecondsLimit || next.CBResetSec > maxCooldownSecondsLimit ||
		next.RecoveryProbeSec > maxRecoveryProbeSecLimit || next.AuthFailureThreshold > maxFailureThresholdLimit ||
		next.CBFailureThreshold > maxFailureThresholdLimit {
		writeAuthError(w, http.StatusBadRequest, "invalid_resilience", "Resilience thresholds exceed the allowed maximum.")
		return
	}

	var prevHadPool bool
	var prevResilience *SharedResilienceConfig
	if _, err := s.store.UpdateHub(func(cfg *HubConfig) error {
		if cfg.SharedPool != nil {
			prevHadPool = true
			if cfg.SharedPool.Resilience != nil {
				prev := cloneResilienceConfig(*cfg.SharedPool.Resilience)
				prevResilience = &prev
			}
		} else {
			cfg.SharedPool = &SharedPoolConfig{Proxies: []SharedProxyConfig{}}
		}
		copyRes := cloneResilienceConfig(next)
		cfg.SharedPool.Resilience = &copyRes
		return nil
	}); err != nil {
		writeAuthError(w, http.StatusBadRequest, "update_resilience_failed", s.sanitizePoolError(err.Error()))
		return
	}
	if s.pool != nil {
		if err := s.pool.UpdateResilience(cloneResilienceConfig(next)); err != nil {
			if _, rbErr := s.store.UpdateHub(func(cfg *HubConfig) error {
				if !prevHadPool && (cfg.SharedPool == nil || len(cfg.SharedPool.Proxies) == 0) {
					cfg.SharedPool = nil
					return nil
				}
				if cfg.SharedPool == nil {
					cfg.SharedPool = &SharedPoolConfig{}
				}
				if prevResilience != nil {
					restored := cloneResilienceConfig(*prevResilience)
					cfg.SharedPool.Resilience = &restored
				} else {
					cfg.SharedPool.Resilience = nil
				}
				return nil
			}); rbErr != nil && s.logger != nil {
				s.logger.Warn("failed to roll back shared pool resilience after live update error", "error", rbErr)
			}
			s.refreshAllSecrets()
			writeAuthError(w, http.StatusBadRequest, "pool_update_failed", s.sanitizePoolError(err.Error()))
			return
		}
	}
	s.refreshAllSecrets()
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, next)
}

func canonicalPoolProxyURL(raw string) string {
	clean := strings.TrimSpace(stripPoolMarkers(raw))
	if clean == "" {
		return ""
	}
	parsed, err := url.Parse(clean)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return clean
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "socks" || scheme == "socks5" {
		scheme = "socks5h"
	}
	parsed.Scheme = scheme
	return parsed.String()
}
