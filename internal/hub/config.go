package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"unified2api/internal/compression"
	"unified2api/internal/fsutil"
	"unified2api/internal/security"
)

type MirrorConfig struct {
	Enabled          bool   `json:"enabled"`
	Listen           string `json:"listen"`
	LegacyAPIEnabled bool   `json:"legacy_api_enabled"`
}

type ProviderEntry struct {
	Enabled bool            `json:"enabled"`
	Mirror  *MirrorConfig   `json:"mirror,omitempty"`
	Config  json.RawMessage `json:"config"`
}

type RoutingRule struct {
	Match     string       `json:"match"`
	Providers []ProviderID `json:"providers"`
}

type RoutingConfig struct {
	DefaultProvider      ProviderID    `json:"default_provider"`
	Priority             []ProviderID  `json:"priority"`
	Rules                []RoutingRule `json:"rules"`
	CrossFailover        bool          `json:"cross_failover"`
	ExposePrefixedModels bool          `json:"expose_prefixed_models"`
}

type ProviderKeyScope struct {
	Mode     string   `json:"mode"`
	Accounts []string `json:"accounts,omitempty"`
	Plans    []string `json:"plans,omitempty"`
}

type APIKeyRecord struct {
	ID             string                          `json:"id"`
	Name           string                          `json:"name"`
	Key            string                          `json:"key"`
	Scopes         []string                        `json:"scopes"`
	ProviderScopes map[ProviderID]ProviderKeyScope `json:"provider_scopes,omitempty"`
	Compression    *compression.KeyOverride        `json:"compression,omitempty"`
	Enabled        bool                            `json:"enabled"`
	CreatedAt      string                          `json:"created_at"`
}

type AuthConfig struct {
	Username               string `json:"username"`
	Password               string `json:"password,omitempty"`
	PasswordHash           string `json:"password_hash,omitempty"`
	SessionTTLMinutes      int    `json:"session_ttl_minutes"`
	RequireReauthForReveal *bool  `json:"require_reauth_for_reveal,omitempty"`
}

// RequireReauthForRevealEnabled reports whether copying or revealing secrets
// requires re-entering the admin password (defaults to true when omitted/nil).
func (a AuthConfig) RequireReauthForRevealEnabled() bool {
	if a.RequireReauthForReveal == nil {
		return true
	}
	return *a.RequireReauthForReveal
}

type SharedProxyConfig struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	URL       string `json:"url"`
	Enabled   bool   `json:"enabled"`
	Paused    bool   `json:"paused,omitempty"`
	Trashed   bool   `json:"trashed,omitempty"`
	TrashedAt string `json:"trashed_at,omitempty"`
}

// Upper bounds for resilience knobs shared between config load and admin API validation.
const (
	maxBackoffStepsLimit     = 30
	maxCooldownSecondsLimit  = 86400
	maxRecoveryProbeSecLimit = 3600
	maxFailureThresholdLimit = 100
)

type SharedResilienceConfig struct {
	BaseCooldownSec      int   `json:"base_cooldown_sec"`
	MaxBackoffSteps      int   `json:"max_backoff_steps"`
	RetryAfterMaxSec     int   `json:"retry_after_max_sec"`
	AuthFailureThreshold int   `json:"auth_failure_threshold"`
	CBFailureThreshold   int   `json:"cb_failure_threshold"`
	CBResetSec           int   `json:"cb_reset_sec"`
	RecoveryProbeSec     int   `json:"recovery_probe_sec"`
	AutoPauseProxy       *bool `json:"auto_pause_proxy,omitempty"`
	SingleFlightRecovery *bool `json:"single_flight_recovery,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneResilienceConfig(r SharedResilienceConfig) SharedResilienceConfig {
	r.AutoPauseProxy = cloneBoolPtr(r.AutoPauseProxy)
	r.SingleFlightRecovery = cloneBoolPtr(r.SingleFlightRecovery)
	return r
}

// AutoPauseEnabled reports whether automatic proxy pausing is enabled (default true when nil).
func (r SharedResilienceConfig) AutoPauseEnabled() bool {
	if r.AutoPauseProxy == nil {
		return true
	}
	return *r.AutoPauseProxy
}

// SingleFlightEnabled reports whether single-flight recovery probing is enabled (default true when nil).
func (r SharedResilienceConfig) SingleFlightEnabled() bool {
	if r.SingleFlightRecovery == nil {
		return true
	}
	return *r.SingleFlightRecovery
}

type SharedPoolConfig struct {
	Proxies    []SharedProxyConfig     `json:"proxies"`
	Resilience *SharedResilienceConfig `json:"resilience,omitempty"`
}

type UpdatesConfig struct {
	Channel     string `json:"channel,omitempty"`      // auto | dev | production
	ReleaseRepo string `json:"release_repo,omitempty"` // owner/repo; defaults to Thanhh2615/unified2api
}

type HubConfig struct {
	GatewayListen    string              `json:"gateway_listen"`
	WebUIListen      string              `json:"webui_listen"`
	WebUIEnabled     bool                `json:"webui_enabled"`
	PublicGatewayURL string              `json:"public_gateway_url,omitempty"`
	Tunnel           *TunnelConfig       `json:"tunnel,omitempty"`
	SharedPool       *SharedPoolConfig   `json:"shared_pool,omitempty"`
	Updates          *UpdatesConfig      `json:"updates,omitempty"`
	DataDir          string              `json:"data_dir"`
	Routing          RoutingConfig       `json:"routing"`
	Auth             AuthConfig          `json:"auth"`
	Search           SearchConfig        `json:"search"`
	Compression      *compression.Config `json:"compression,omitempty"`
	APIKeys          []APIKeyRecord      `json:"api_keys"`
}

// SearchConfig configures hosted web search: which backends to try, in what
// order, and the credential for each vendor.
type SearchConfig struct {
	Enabled    bool     `json:"enabled"`
	Order      []string `json:"order,omitempty"`
	BraveKey   string   `json:"brave_key,omitempty"`
	ExaKey     string   `json:"exa_key,omitempty"`
	TavilyKey  string   `json:"tavily_key,omitempty"`
	TimeoutSec int      `json:"timeout_sec,omitempty"`
}

// SearchBackendNames lists the backend identifiers accepted in search.order.
var SearchBackendNames = []string{"gemini", "brave", "exa", "tavily"}

type RootConfig struct {
	Version   int                          `json:"version"`
	Hub       HubConfig                    `json:"hub"`
	Providers map[ProviderID]ProviderEntry `json:"providers"`
}

type ConfigStore struct {
	mu        sync.Mutex
	path      string
	current   RootConfig
	published atomic.Pointer[RootConfig]
	redactor  *security.Redactor
	extra     []string
}

func NewConfigStore(path string, redactor *security.Redactor) (*ConfigStore, error) {
	s := &ConfigStore{path: path, redactor: redactor}
	if _, err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// SaveInitialConfig seeds an absent file. The caller must own initialization
// of the path and use a single ConfigStore for subsequent writes.
func SaveInitialConfig(path string, cfg RootConfig, redactor *security.Redactor) (*ConfigStore, error) {
	s := &ConfigStore{path: path, redactor: redactor}
	if _, err := os.Lstat(path); err == nil {
		return nil, os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := s.publish(cloneRoot(cfg), true); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *ConfigStore) Path() string { return s.path }

func (s *ConfigStore) readOnlySnapshot() *RootConfig {
	if snap := s.published.Load(); snap != nil {
		return snap
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap := s.published.Load(); snap != nil {
		return snap
	}
	snap := s.current
	return &snap
}

func (s *ConfigStore) DataDir() string {
	dir := s.readOnlySnapshot().Hub.DataDir
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(filepath.Dir(s.path), dir)
}

func (s *ConfigStore) Snapshot() RootConfig {
	return cloneRoot(*s.readOnlySnapshot())
}

// CompressionConfig returns a deep-cloned Hub.Compression without cloning the full RootConfig.
func (s *ConfigStore) CompressionConfig() *compression.Config {
	if s == nil {
		return nil
	}
	return compression.CloneConfig(s.readOnlySnapshot().Hub.Compression)
}

// RequireReauthForReveal reports whether secret reveal/copy operations require
// admin password confirmation without cloning the full RootConfig.
func (s *ConfigStore) RequireReauthForReveal() bool {
	if s == nil {
		return true
	}
	return s.readOnlySnapshot().Hub.Auth.RequireReauthForRevealEnabled()
}

func (s *ConfigStore) UpdateHub(fn func(*HubConfig) error) (RootConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneRoot(s.current)
	if err := fn(&next.Hub); err != nil {
		return RootConfig{}, err
	}
	if err := s.publish(cloneRoot(next), true); err != nil {
		return RootConfig{}, err
	}
	return cloneRoot(s.current), nil
}

func (s *ConfigStore) SetProviderEnabled(id ProviderID, enabled bool) error {
	return s.updateProvider(id, func(entry *ProviderEntry) { entry.Enabled = enabled })
}

func (s *ConfigStore) ProviderEntry(id ProviderID) (ProviderEntry, bool) {
	entry, ok := s.readOnlySnapshot().Providers[id]
	return cloneProviderEntry(entry), ok
}

func (s *ConfigStore) SaveProviderConfig(id ProviderID, raw json.RawMessage) error {
	return s.updateProvider(id, func(entry *ProviderEntry) { entry.Config = slices.Clone(raw) })
}

func (s *ConfigStore) SaveProviderMirror(id ProviderID, m MirrorConfig) error {
	return s.updateProvider(id, func(entry *ProviderEntry) { entry.Mirror = &m })
}

func (s *ConfigStore) updateProvider(id ProviderID, update func(*ProviderEntry)) error {
	if !validProviderID(id) {
		return errors.New("invalid provider ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneRoot(s.current)
	entry := next.Providers[id]
	update(&entry)
	next.Providers[id] = entry
	return s.publish(next, true)
}

func (s *ConfigStore) Reload() (RootConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := readRootConfig(s.path)
	if err != nil {
		return RootConfig{}, err
	}
	if err := s.publish(next, false); err != nil {
		return RootConfig{}, err
	}
	return cloneRoot(s.current), nil
}

// ReadConfig validates a configuration without publishing it or migrating credentials.
func ReadConfig(path string) (RootConfig, error) {
	next, err := readRootConfig(path)
	if err != nil {
		return RootConfig{}, err
	}
	if err := normalizeRoot(&next); err != nil {
		return RootConfig{}, err
	}
	return next, nil
}

func readRootConfig(path string) (RootConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return RootConfig{}, err
	}
	data, err = stripJSONC(data)
	if err != nil {
		return RootConfig{}, err
	}
	var next RootConfig
	if err := decodeStrictObject(data, &next); err != nil {
		return RootConfig{}, err
	}
	return next, nil
}

// publish validates and persists an isolated candidate before replacing live state.
func (s *ConfigStore) publish(next RootConfig, save bool) error {
	if err := normalizeRoot(&next); err != nil {
		return err
	}
	plaintext := next.Hub.Auth.Password
	if plaintext != "" {
		hash, err := security.HashPassword(plaintext)
		if err != nil {
			return err
		}
		next.Hub.Auth.PasswordHash = hash
		next.Hub.Auth.Password = ""
	}
	if save || plaintext != "" {
		data, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return errors.New("could not encode configuration")
		}
		if plaintext != "" {
			if err := os.Remove(s.path + ".bak"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove potentially plaintext backup: %w", err)
			}
		}
		if err := fsutil.WriteFileAtomic(s.path, append(data, '\n'), plaintext == ""); err != nil {
			return err
		}
	}
	snap := next
	s.current = snap
	s.published.Store(&snap)
	s.refreshRedactor(plaintext)
	return nil
}

func normalizeRoot(cfg *RootConfig) error {
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	hub := &cfg.Hub
	if hub.GatewayListen == "" {
		hub.GatewayListen = "127.0.0.1:8080"
	}
	if hub.WebUIListen == "" {
		hub.WebUIListen = "127.0.0.1:8081"
	}
	if hub.DataDir == "" {
		hub.DataDir = "."
	}
	if hub.Auth.Username == "" {
		hub.Auth.Username = "admin"
	}
	if hub.Auth.SessionTTLMinutes == 0 {
		hub.Auth.SessionTTLMinutes = 720
	}
	if hub.Auth.SessionTTLMinutes < 5 || hub.Auth.SessionTTLMinutes > 10080 {
		return errors.New("auth session TTL must be between 5 and 10080 minutes")
	}
	if rawPublicURL := strings.TrimSpace(hub.PublicGatewayURL); rawPublicURL == "" {
		hub.PublicGatewayURL = ""
	} else {
		normalized, ok := sanitizeOrigin(rawPublicURL)
		if !ok {
			return errors.New("hub.public_gateway_url must be an http(s) origin such as https://api.example.com")
		}
		hub.PublicGatewayURL = normalized
	}
	order, err := normalizeSearchOrder(hub.Search.Order)
	if err != nil {
		return err
	}
	hub.Search.Order = order
	switch {
	case hub.Search.TimeoutSec <= 0:
		hub.Search.TimeoutSec = 20
	case hub.Search.TimeoutSec < 3:
		hub.Search.TimeoutSec = 3
	case hub.Search.TimeoutSec > 120:
		hub.Search.TimeoutSec = 120
	}
	hub.Search.BraveKey = strings.TrimSpace(hub.Search.BraveKey)
	hub.Search.ExaKey = strings.TrimSpace(hub.Search.ExaKey)
	hub.Search.TavilyKey = strings.TrimSpace(hub.Search.TavilyKey)
	if hub.Tunnel != nil {
		normalizedTunnel, err := normalizeTunnelConfig(*hub.Tunnel)
		if err != nil {
			return fmt.Errorf("hub.tunnel: %w", err)
		}
		hub.Tunnel = &normalizedTunnel
	}
	if hub.SharedPool != nil {
		normalizedPool, err := normalizeSharedPoolConfig(*hub.SharedPool)
		if err != nil {
			return fmt.Errorf("hub.shared_pool: %w", err)
		}
		hub.SharedPool = &normalizedPool
	}
	if hub.Updates != nil {
		normalizedUpdates, err := normalizeUpdatesConfig(*hub.Updates)
		if err != nil {
			return fmt.Errorf("hub.updates: %w", err)
		}
		hub.Updates = &normalizedUpdates
	}
	if hub.Compression != nil {
		normalizedComp, err := compression.NormalizeConfig(*hub.Compression)
		if err != nil {
			return fmt.Errorf("hub.compression: %w", err)
		}
		hub.Compression = &normalizedComp
	}
	for i := range hub.APIKeys {
		if hub.APIKeys[i].Compression != nil {
			normalizedOverride, err := compression.NormalizeKeyOverride(hub.APIKeys[i].Compression)
			if err != nil {
				return fmt.Errorf("hub.api_keys[%d].compression: %w", i, err)
			}
			hub.APIKeys[i].Compression = normalizedOverride
		}
	}
	for i := range hub.Routing.Rules {
		rule := &hub.Routing.Rules[i]
		if _, err := path.Match(rule.Match, "probe"); err != nil || len(rule.Providers) == 0 {
			return fmt.Errorf("routing rule %d requires a valid glob and at least one provider", i+1)
		}
		for j, id := range rule.Providers {
			id = ProviderID(strings.TrimSpace(string(id)))
			if !validProviderID(id) {
				return fmt.Errorf("routing rule %d contains an invalid provider ID", i+1)
			}
			rule.Providers[j] = id
		}
	}
	if cfg.Providers == nil {
		cfg.Providers = make(map[ProviderID]ProviderEntry)
	}
	seen := make(map[string]struct{}, len(cfg.Providers))
	for id, entry := range cfg.Providers {
		if !validProviderID(id) {
			return errors.New("invalid provider ID")
		}
		folded := strings.Map(foldJSONRune, string(id))
		if _, exists := seen[folded]; exists {
			return errors.New("duplicate provider ID")
		}
		seen[folded] = struct{}{}
		if len(entry.Config) == 0 {
			continue
		}
		configJSON, stripErr := stripJSONC(entry.Config)
		if stripErr != nil {
			return errors.New("invalid provider configuration JSON")
		}
		decoder := json.NewDecoder(bytes.NewReader(configJSON))
		decoder.UseNumber()
		if !utf8.Valid(entry.Config) || !json.Valid(configJSON) || scanJSON(decoder) != nil {
			return errors.New("invalid provider configuration JSON")
		}
		entry.Config = json.RawMessage(configJSON)
		cfg.Providers[id] = entry
	}
	return nil
}

func validProviderID(id ProviderID) bool {
	return id != "" && id != "*" && utf8.ValidString(string(id)) && strings.IndexFunc(string(id), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}

func cloneRoot(cfg RootConfig) RootConfig {
	cfg.Hub.Auth.RequireReauthForReveal = cloneBoolPtr(cfg.Hub.Auth.RequireReauthForReveal)
	cfg.Hub.Routing.Priority = slices.Clone(cfg.Hub.Routing.Priority)
	cfg.Hub.Search.Order = slices.Clone(cfg.Hub.Search.Order)
	cfg.Hub.Routing.Rules = slices.Clone(cfg.Hub.Routing.Rules)
	for i := range cfg.Hub.Routing.Rules {
		rule := &cfg.Hub.Routing.Rules[i]
		rule.Providers = slices.Clone(rule.Providers)
	}
	cfg.Hub.APIKeys = slices.Clone(cfg.Hub.APIKeys)
	for i := range cfg.Hub.APIKeys {
		key := &cfg.Hub.APIKeys[i]
		key.Scopes = slices.Clone(key.Scopes)
		key.ProviderScopes = cloneProviderKeyScopes(key.ProviderScopes)
		key.Compression = compression.CloneKeyOverride(key.Compression)
	}
	cfg.Hub.Compression = compression.CloneConfig(cfg.Hub.Compression)
	if cfg.Hub.Tunnel != nil {
		tunnel := *cfg.Hub.Tunnel
		cfg.Hub.Tunnel = &tunnel
	}
	if cfg.Hub.SharedPool != nil {
		pool := SharedPoolConfig{
			Proxies: slices.Clone(cfg.Hub.SharedPool.Proxies),
		}
		if cfg.Hub.SharedPool.Resilience != nil {
			res := cloneResilienceConfig(*cfg.Hub.SharedPool.Resilience)
			pool.Resilience = &res
		}
		cfg.Hub.SharedPool = &pool
	}
	if cfg.Hub.Updates != nil {
		upd := *cfg.Hub.Updates
		cfg.Hub.Updates = &upd
	}
	providers := make(map[ProviderID]ProviderEntry, len(cfg.Providers))
	for id, entry := range cfg.Providers {
		providers[id] = cloneProviderEntry(entry)
	}
	cfg.Providers = providers
	return cfg
}

func cloneProviderKeyScopes(in map[ProviderID]ProviderKeyScope) map[ProviderID]ProviderKeyScope {
	if len(in) == 0 {
		return nil
	}
	out := make(map[ProviderID]ProviderKeyScope, len(in))
	for id, scope := range in {
		out[id] = ProviderKeyScope{
			Mode:     scope.Mode,
			Accounts: slices.Clone(scope.Accounts),
			Plans:    slices.Clone(scope.Plans),
		}
	}
	return out
}

// normalizeSearchOrder lowercases, dedupes, and validates backend identifiers
// so a typo surfaces at config load instead of silently disabling search.
func normalizeSearchOrder(order []string) ([]string, error) {
	cleaned := make([]string, 0, len(order))
	for _, name := range order {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		if !slices.Contains(SearchBackendNames, key) {
			return nil, errors.New("search.order contains unknown backend: " + key)
		}
		if !slices.Contains(cleaned, key) {
			cleaned = append(cleaned, key)
		}
	}
	return cleaned, nil
}

func cloneProviderEntry(entry ProviderEntry) ProviderEntry {
	entry.Config = slices.Clone(entry.Config)
	if entry.Mirror != nil {
		mirror := *entry.Mirror
		entry.Mirror = &mirror
	}
	return entry
}

func (s *ConfigStore) RefreshRedactor(extra ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extra = slices.Clone(extra)
	s.refreshRedactor("")
}

func (s *ConfigStore) refreshRedactor(plaintext string) {
	if s.redactor == nil {
		return
	}
	secrets := slices.Clone(s.extra)
	secrets = append(secrets, plaintext, s.current.Hub.Auth.Password)
	for _, key := range s.current.Hub.APIKeys {
		secrets = append(secrets, key.Key)
	}
	if s.current.Hub.Tunnel != nil {
		secrets = append(secrets, s.current.Hub.Tunnel.CloudflareToken, s.current.Hub.Tunnel.NgrokAuthToken)
	}
	secrets = append(secrets, s.current.Hub.Search.BraveKey, s.current.Hub.Search.ExaKey, s.current.Hub.Search.TavilyKey)
	if s.current.Hub.SharedPool != nil {
		for _, proxy := range s.current.Hub.SharedPool.Proxies {
			secrets = appendProxySecrets(secrets, proxy.URL, true)
			if clean := stripPoolMarkers(proxy.URL); clean != "" && clean != strings.TrimSpace(proxy.URL) {
				secrets = appendProxySecrets(secrets, clean, true)
			}
		}
	}
	for _, entry := range s.current.Providers {
		decoder := json.NewDecoder(bytes.NewReader(entry.Config))
		decoder.UseNumber()
		var value any
		if decoder.Decode(&value) == nil {
			secrets = appendProxySecrets(secrets, value, false)
		}
	}
	s.redactor.ReplaceValues(secrets)
}

func appendProxySecrets(secrets []string, value any, proxyField bool) []string {
	switch value := value.(type) {
	case map[string]any:
		for key, item := range value {
			key = strings.ToLower(key)
			proxy := proxyField || key == "proxy" || key == "proxies" || key == "proxy_url" ||
				strings.HasSuffix(key, "_proxy") || strings.HasSuffix(key, "_proxies")
			secrets = appendProxySecrets(secrets, item, proxy)
		}
	case []any:
		for _, item := range value {
			secrets = appendProxySecrets(secrets, item, proxyField)
		}
	case string:
		trimmed := strings.TrimSpace(value)
		raw := trimmed
		if strings.HasPrefix(strings.ToLower(raw), "pool+") {
			raw = raw[len("pool+"):]
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (!proxyField && u.User == nil) {
			return secrets
		}
		secrets = append(secrets, trimmed)
		if u.User != nil {
			secrets = append(secrets, u.User.String())
			if password, ok := u.User.Password(); ok {
				secrets = append(secrets, password)
			}
		}
	}
	return secrets
}

func normalizeUpdatesConfig(cfg UpdatesConfig) (UpdatesConfig, error) {
	rawCh := strings.ToLower(strings.TrimSpace(cfg.Channel))
	if rawCh == "auto" {
		cfg.Channel = "auto"
	} else if rawCh != "" {
		ch, _, err := ParseReleaseChannel(rawCh)
		if err != nil {
			return UpdatesConfig{}, err
		}
		cfg.Channel = string(ch)
	} else {
		cfg.Channel = ""
	}
	if strings.TrimSpace(cfg.ReleaseRepo) != "" {
		repo, err := NormalizeReleaseRepo(cfg.ReleaseRepo)
		if err != nil {
			return UpdatesConfig{}, err
		}
		cfg.ReleaseRepo = repo
	} else {
		cfg.ReleaseRepo = ""
	}
	return cfg, nil
}

func normalizeSharedPoolConfig(cfg SharedPoolConfig) (SharedPoolConfig, error) {
	seenIDs := make(map[string]struct{}, len(cfg.Proxies))
	outProxies := make([]SharedProxyConfig, 0, len(cfg.Proxies))
	for i, p := range cfg.Proxies {
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.URL = strings.TrimSpace(p.URL)
		if p.ID == "" {
			return SharedPoolConfig{}, fmt.Errorf("proxy %d requires an id", i+1)
		}
		if _, dup := seenIDs[p.ID]; dup {
			return SharedPoolConfig{}, fmt.Errorf("duplicate proxy id %q", p.ID)
		}
		seenIDs[p.ID] = struct{}{}
		clean := stripPoolMarkers(p.URL)
		u, err := url.Parse(clean)
		if err != nil || u.Host == "" || u.Hostname() == "" {
			return SharedPoolConfig{}, fmt.Errorf("proxy %q has an invalid URL", p.ID)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return SharedPoolConfig{}, fmt.Errorf("proxy %q has unsupported scheme %q", p.ID, u.Scheme)
		}
		outProxies = append(outProxies, p)
	}
	cfg.Proxies = outProxies
	if cfg.Resilience != nil {
		r := cloneResilienceConfig(*cfg.Resilience)
		if r.BaseCooldownSec < 0 || r.MaxBackoffSteps < 0 || r.RetryAfterMaxSec < 0 ||
			r.AuthFailureThreshold < 0 || r.CBFailureThreshold < 0 || r.CBResetSec < 0 || r.RecoveryProbeSec < 0 {
			return SharedPoolConfig{}, errors.New("resilience thresholds cannot be negative")
		}
		if r.MaxBackoffSteps > maxBackoffStepsLimit ||
			r.BaseCooldownSec > maxCooldownSecondsLimit ||
			r.RetryAfterMaxSec > maxCooldownSecondsLimit ||
			r.CBResetSec > maxCooldownSecondsLimit ||
			r.RecoveryProbeSec > maxRecoveryProbeSecLimit ||
			r.AuthFailureThreshold > maxFailureThresholdLimit ||
			r.CBFailureThreshold > maxFailureThresholdLimit {
			return SharedPoolConfig{}, errors.New("resilience thresholds exceed the allowed maximum")
		}
		if r.AutoPauseProxy == nil {
			r.AutoPauseProxy = boolPtr(true)
		}
		if r.SingleFlightRecovery == nil {
			r.SingleFlightRecovery = boolPtr(true)
		}
		cfg.Resilience = &r
	}
	return cfg, nil
}

func stripPoolMarkers(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "pool+") {
		trimmed = strings.TrimSpace(trimmed[len("pool+"):])
	}
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		if strings.EqualFold(strings.TrimSpace(u.Fragment), "pool") {
			u.Fragment = ""
			trimmed = u.String()
		}
	} else if idx := strings.LastIndex(trimmed, "#"); idx >= 0 && strings.EqualFold(strings.TrimSpace(trimmed[idx+1:]), "pool") {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	return trimmed
}

func decodeStrictObject(data []byte, target any) error {
	data = bytes.Trim(data, " \t\r\n")
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return errors.New("expected one JSON object")
	}
	check := json.NewDecoder(bytes.NewReader(data))
	check.UseNumber()
	if err := scanJSON(check); err != nil {
		return err
	}
	if _, err := check.Token(); err != io.EOF {
		return errors.New("unexpected content after JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("JSON object contains unknown fields or invalid values")
	}
	return nil
}

func scanJSON(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return errors.New("invalid JSON syntax")
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]struct{})
		for decoder.More() {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return errors.New("invalid JSON object key")
			}
			folded := strings.Map(foldJSONRune, name)
			if _, found := seen[folded]; found {
				return errors.New("duplicate JSON object key")
			}
			seen[folded] = struct{}{}
			if err := scanJSON(decoder); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err := scanJSON(decoder); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	if _, err := decoder.Token(); err != nil {
		return errors.New("invalid JSON syntax")
	}
	return nil
}

func foldJSONRune(r rune) rune {
	for next := unicode.SimpleFold(r); next > r; next = unicode.SimpleFold(r) {
		r = next
	}
	return unicode.SimpleFold(r)
}

func stripJSONC(data []byte) ([]byte, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("configuration must be UTF-8")
	}
	out := slices.Clone(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	inString := false
	for i := 0; i < len(out); i++ {
		if inString {
			switch out[i] {
			case '\\':
				i++
			case '"':
				inString = false
			}
			continue
		}
		if out[i] == '"' {
			inString = true
			continue
		}
		if out[i] != '/' || i+1 == len(out) {
			continue
		}
		end := i
		switch out[i+1] {
		case '/':
			end = i + 2
			for end < len(out) && out[end] != '\n' && out[end] != '\r' {
				end++
			}
		case '*':
			closing := bytes.Index(out[i+2:], []byte("*/"))
			if closing < 0 {
				return nil, errors.New("unterminated block comment")
			}
			end = i + 2 + closing + 2
		default:
			continue
		}
		for ; i < end; i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
		i--
	}
	return out, nil
}
