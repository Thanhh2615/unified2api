// Package freekit provides the shared multi-key pool, proxy routing,
// cooldown classification, protocol translation, and runtime primitives
// used by unified2api's free-tier API providers.
package freekit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

const (
	// DefaultMaxBodyBytes pins the default maximum gateway request body size (8 MiB).
	DefaultMaxBodyBytes int64 = 8 << 20
	// MaxAllowedBodyBytes caps configurable provider max_body_bytes overrides (64 MiB).
	MaxAllowedBodyBytes int64 = 64 << 20

	ProxyModeDirect = "direct"
	ProxyModeSticky = "sticky"
	ProxyModeRotate = "rotate"

	ProxyKindStatic   = "static"
	ProxyKindRotating = "rotating"

	StrategyRoundRobin     = "round_robin"
	StrategyWeighted       = "weighted"
	StrategyLeastUsed      = "least_used"
	StrategyFillFirst      = "fill_first"
	StrategyLeastRemaining = "least_remaining"
	StrategySessionSticky  = "session_sticky"

	AuthTypeBearer = "bearer"
	AuthTypeAPIKey = "api_key"
	AuthTypeGlobal = "global"
)

// ProviderSpec defines immutable provider-level metadata and defaults.
type ProviderSpec struct {
	ID                    string
	DisplayName           string
	DefaultBaseURL        string
	DefaultFreeOnly       bool
	DefaultRPM            int
	DefaultMaxConcurrency int
	RequiresAccountID     bool
	MaxBodyBytes          int64
	// KeylessModels marks a provider whose GET /models endpoint is public, so the
	// catalog can refresh without an API key. Inference still requires a key; only
	// the read-only catalog call uses the keyless path.
	KeylessModels bool
}

// EffectiveMaxBodyBytes returns MaxBodyBytes or DefaultMaxBodyBytes when unset.
func (s ProviderSpec) EffectiveMaxBodyBytes() int64 {
	if s.MaxBodyBytes > 0 {
		return s.MaxBodyBytes
	}
	return DefaultMaxBodyBytes
}

// KeyConfig describes a single configured upstream API credential.
type KeyConfig struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	APIKey     string `json:"api_key"`
	AccountID  string `json:"account_id,omitempty"`
	QuotaGroup string `json:"quota_group,omitempty"`
	AuthType   string `json:"auth_type,omitempty"`
	Email      string `json:"email,omitempty"`
	Note       string `json:"note,omitempty"`
	Weight     int    `json:"weight,omitempty"`
	Enabled    *bool  `json:"enabled,omitempty"`
	ProxyID    string `json:"proxy_id,omitempty"`
}

// IsEnabled reports whether the key is enabled (nil defaults to true).
func (k KeyConfig) IsEnabled() bool {
	return k.Enabled == nil || *k.Enabled
}

// EffectiveWeight returns a positive selection weight (defaulting to 1).
func (k KeyConfig) EffectiveWeight() int {
	if k.Weight <= 0 {
		return 1
	}
	return k.Weight
}

// EffectiveQuotaGroup returns the quota-ownership group for daily limits,
// defaulting to QuotaGroup, AccountID, Email, or finally the key's ID.
func (k KeyConfig) EffectiveQuotaGroup() string {
	for _, v := range []string{k.QuotaGroup, k.AccountID, k.Email, k.ID} {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return "default"
}

// EffectiveAuthType returns the normalized lowercase auth type.
func (k KeyConfig) EffectiveAuthType() string {
	if trimmed := strings.ToLower(strings.TrimSpace(k.AuthType)); trimmed != "" {
		return trimmed
	}
	return AuthTypeBearer
}

// ProviderConfig is the persisted per-provider configuration stored under providers.<id>.config.
type ProviderConfig struct {
	BaseURL        string            `json:"base_url"`
	Strategy       string            `json:"strategy"`
	ProxyMode      string            `json:"proxy_mode"`
	FreeOnly       bool              `json:"free_only"`
	Referer        string            `json:"referer,omitempty"`
	Title          string            `json:"title,omitempty"`
	DefaultRPM     int               `json:"default_rpm,omitempty"`
	MaxConcurrency int               `json:"max_concurrency,omitempty"`
	MaxBodyBytes   int64             `json:"max_body_bytes,omitempty"`
	ExposedModels  []string          `json:"exposed_models,omitempty"`
	HiddenModels   []string          `json:"hidden_models,omitempty"`
	Aliases        map[string]string `json:"aliases,omitempty"`
	Keys           []KeyConfig       `json:"keys"`
}

// ProxyProfile defines one shared proxy node.
type ProxyProfile struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	URL       string `json:"url"`
	Enabled   bool   `json:"enabled"`
	Paused    bool   `json:"paused,omitempty"`
	Trashed   bool   `json:"trashed,omitempty"`
	TrashedAt string `json:"trashed_at,omitempty"`
}

// ResilienceConfig governs shared cooldown backoff, auth invalidation,
// circuit breaker, and proxy recovery behavior.
type ResilienceConfig struct {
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

// AutoPauseEnabled reports whether repeated proxy failures should auto-pause a proxy (nil defaults to true).
func (r ResilienceConfig) AutoPauseEnabled() bool {
	return r.AutoPauseProxy == nil || *r.AutoPauseProxy
}

// SingleFlightEnabled reports whether paused proxies may run automatic single-flight recovery probes (nil defaults to true).
func (r ResilienceConfig) SingleFlightEnabled() bool {
	return r.SingleFlightRecovery == nil || *r.SingleFlightRecovery
}

// DefaultResilienceConfig returns baseline resilience parameters.
func DefaultResilienceConfig() ResilienceConfig {
	return ResilienceConfig{
		BaseCooldownSec:      15,
		MaxBackoffSteps:      5,
		RetryAfterMaxSec:     300,
		AuthFailureThreshold: 2,
		CBFailureThreshold:   5,
		CBResetSec:           60,
		RecoveryProbeSec:     60,
		AutoPauseProxy:       boolPtr(true),
		SingleFlightRecovery: boolPtr(true),
	}
}

// Normalized fills unset positive fields with defaults.
func (r ResilienceConfig) Normalized() ResilienceConfig {
	def := DefaultResilienceConfig()
	if r.BaseCooldownSec <= 0 {
		r.BaseCooldownSec = def.BaseCooldownSec
	}
	if r.MaxBackoffSteps <= 0 {
		r.MaxBackoffSteps = def.MaxBackoffSteps
	}
	if r.RetryAfterMaxSec <= 0 {
		r.RetryAfterMaxSec = def.RetryAfterMaxSec
	}
	if r.AuthFailureThreshold <= 0 {
		r.AuthFailureThreshold = def.AuthFailureThreshold
	}
	if r.CBFailureThreshold <= 0 {
		r.CBFailureThreshold = def.CBFailureThreshold
	}
	if r.CBResetSec <= 0 {
		r.CBResetSec = def.CBResetSec
	}
	if r.RecoveryProbeSec <= 0 {
		r.RecoveryProbeSec = def.RecoveryProbeSec
	}
	autoPause := r.AutoPauseEnabled()
	singleFlight := r.SingleFlightEnabled()
	r.AutoPauseProxy = &autoPause
	r.SingleFlightRecovery = &singleFlight
	return r
}

// ModelEntry describes one routable model exposed by a provider.
// Model task kinds. A model serves exactly one task; an empty Task means chat
// because every catalog entry written before this field existed is a chat model.
// The values come from hub so gateway routing and provider executors can never
// drift apart.
const (
	TaskChat      = hub.GatewayTaskChat
	TaskEmbedding = hub.GatewayTaskEmbedding
	TaskRerank    = hub.GatewayTaskRerank
	TaskImage     = "image"
	TaskAudio     = "audio"
)

type ModelEntry struct {
	ID                string   `json:"id"`
	ProviderID        string   `json:"provider_id"`
	Name              string   `json:"name,omitempty"`
	Task              string   `json:"task,omitempty"`
	ContextWindow     int      `json:"context_window,omitempty"`
	MaxOutput         int      `json:"max_output,omitempty"`
	Modalities        []string `json:"modalities,omitempty"`
	Free              bool     `json:"free"`
	RateLimitHint     string   `json:"rate_limit_hint,omitempty"`
	SupportsReasoning bool     `json:"supports_reasoning,omitempty"`
	SupportsTools     bool     `json:"supports_tools,omitempty"`
	Source            string   `json:"source,omitempty"`
}

// IsChat reports whether the entry serves /chat/completions style inference.
func (m ModelEntry) IsChat() bool {
	return m.Task == "" || m.Task == TaskChat
}

// RateLimitInfo captures parsed upstream rate-limit telemetry headers.
type RateLimitInfo struct {
	RequestsLimit     int           `json:"requests_limit,omitempty"`
	RequestsRemaining int           `json:"requests_remaining,omitempty"`
	RequestsReset     time.Time     `json:"requests_reset,omitempty"`
	TokensLimit       int           `json:"tokens_limit,omitempty"`
	TokensRemaining   int           `json:"tokens_remaining,omitempty"`
	TokensReset       time.Time     `json:"tokens_reset,omitempty"`
	DailyLimit        int           `json:"daily_limit,omitempty"`
	DailyRemaining    int           `json:"daily_remaining,omitempty"`
	RetryAfter        time.Duration `json:"retry_after,omitempty"`
}

// ProxySnapshot is the canonical GET /proxies JSON payload item.
type ProxySnapshot struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	URL                 string     `json:"url"`
	Kind                string     `json:"kind"` // "static" | "rotating"
	Enabled             bool       `json:"enabled"`
	Paused              bool       `json:"paused"`
	Trashed             bool       `json:"trashed,omitempty"`
	TrashedAt           string     `json:"trashed_at,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	LatencyMS           int64      `json:"latency_ms"`
	ExitIP              string     `json:"exit_ip,omitempty"`
	ExitIPv4            string     `json:"exit_ipv4,omitempty"`
	ExitIPv6            string     `json:"exit_ipv6,omitempty"`
	IPVersion           string     `json:"ip_version,omitempty"`
	CountryCode         string     `json:"country_code,omitempty"`
	Country             string     `json:"country,omitempty"`
	Region              string     `json:"region,omitempty"`
	City                string     `json:"city,omitempty"`
	Timezone            string     `json:"timezone,omitempty"`
	ISP                 string     `json:"isp,omitempty"`
	Org                 string     `json:"org,omitempty"`
	ASN                 string     `json:"asn,omitempty"`
	IPType              string     `json:"ip_type,omitempty"`
	CleanScore          *int       `json:"clean_score,omitempty"`
	CleanLevel          string     `json:"clean_level,omitempty"`
	RiskFlags           []string   `json:"risk_flags,omitempty"`
	IPv4LatencyMS       int64      `json:"ipv4_latency_ms,omitempty"`
	IPv6LatencyMS       int64      `json:"ipv6_latency_ms,omitempty"`
	SpeedTier           string     `json:"speed_tier,omitempty"`
	IntelSource         string     `json:"intel_source,omitempty"`
	IntelCheckedAt      *time.Time `json:"intel_checked_at,omitempty"`
	LastProbedAt        *time.Time `json:"last_probed_at,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
}

// CooldownItem is the canonical GET /cooldowns JSON payload item.
type CooldownItem struct {
	ProviderID   string     `json:"provider_id"`
	QuotaGroup   string     `json:"quota_group"`
	KeyID        string     `json:"key_id"`
	Model        string     `json:"model,omitempty"`
	Scope        string     `json:"scope"` // "key" | "key_model" | "quota_group" | "circuit"
	Reason       string     `json:"reason"`
	RemainingSec int        `json:"remaining_sec"`
	ResetsAt     *time.Time `json:"resets_at,omitempty"`
	DailyUsed    int        `json:"daily_used,omitempty"`
	DailyLimit   int        `json:"daily_limit,omitempty"`
}

// KeySnapshot is the canonical GET /keys JSON payload item.
type KeySnapshot struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	MaskedKey       string         `json:"masked_key"`
	QuotaGroup      string         `json:"quota_group"`
	AccountID       string         `json:"account_id,omitempty"`
	AuthType        string         `json:"auth_type,omitempty"`
	Email           string         `json:"email,omitempty"`
	Note            string         `json:"note,omitempty"`
	Weight          int            `json:"weight"`
	Enabled         bool           `json:"enabled"`
	ProxyID         string         `json:"proxy_id,omitempty"`
	Status          string         `json:"status"` // "ok" | "cooldown" | "auth_error" | "circuit_open" | "capped" | "disabled"
	ActiveCooldowns []CooldownItem `json:"active_cooldowns,omitempty"`
	DailyUsed       int            `json:"daily_used"`
	DailyLimit      int            `json:"daily_limit"`
	RPMUsed         int            `json:"rpm_used"`
	RPMLimit        int            `json:"rpm_limit"`
	LastError       string         `json:"last_error,omitempty"`
}

// TrafficBucket records a 1-minute rolling bucket for overview telemetry.
type TrafficBucket struct {
	Minute           time.Time `json:"minute"`
	Requests         int       `json:"requests"`
	Errors           int       `json:"errors"`
	Failovers        int       `json:"failovers"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	CachedTokens     int64     `json:"cached_tokens,omitempty"`
}

// OverviewSnapshot summarizes provider health, keys, quota, and 60m traffic.
type OverviewSnapshot struct {
	ProviderID               string          `json:"provider_id"`
	DisplayName              string          `json:"display_name"`
	Enabled                  bool            `json:"enabled"`
	Status                   string          `json:"status"`
	BaseURL                  string          `json:"base_url"`
	Strategy                 string          `json:"strategy"`
	ProxyMode                string          `json:"proxy_mode"`
	FreeOnly                 bool            `json:"free_only"`
	DefaultRPM               int             `json:"default_rpm"`
	MaxConcurrency           int             `json:"max_concurrency"`
	KeysTotal                int             `json:"keys_total"`
	KeysEnabled              int             `json:"keys_enabled"`
	KeysActive               int             `json:"keys_active"`
	KeysCooldown             int             `json:"keys_cooldown"`
	KeysAuthError            int             `json:"keys_auth_error"`
	ModelsCount              int             `json:"models_count"`
	RequestsLastHour         int             `json:"requests_last_hour"`
	SuccessLastHour          int             `json:"success_last_hour"`
	ErrorsLastHour           int             `json:"errors_last_hour"`
	FailoversLastHour        int             `json:"failovers_last_hour"`
	PromptTokensLastHour     int64           `json:"prompt_tokens_last_hour"`
	CompletionTokensLastHour int64           `json:"completion_tokens_last_hour"`
	CachedTokensLastHour     int64           `json:"cached_tokens_last_hour"`
	DailyUsed                int             `json:"daily_used"`
	DailyLimit               int             `json:"daily_limit"`
	Cooldowns                []CooldownItem  `json:"cooldowns"`
	Buckets                  []TrafficBucket `json:"buckets,omitempty"`
	UpdatedAt                time.Time       `json:"updated_at"`
}

// DefaultProviderConfig builds baseline defaults from a ProviderSpec.
func DefaultProviderConfig(spec ProviderSpec) ProviderConfig {
	return ProviderConfig{
		BaseURL:        strings.TrimRight(strings.TrimSpace(spec.DefaultBaseURL), "/"),
		Strategy:       StrategyRoundRobin,
		ProxyMode:      ProxyModeDirect,
		FreeOnly:       spec.DefaultFreeOnly,
		DefaultRPM:     spec.DefaultRPM,
		MaxConcurrency: spec.DefaultMaxConcurrency,
		Keys:           []KeyConfig{},
	}
}

// DecodeProviderConfig strictly decodes raw JSON into ProviderConfig using
// DisallowUnknownFields, duplicate case-folded key checks, and spec defaults.
func DecodeProviderConfig(spec ProviderSpec, raw json.RawMessage) (ProviderConfig, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) || bytes.Equal(trimmed, []byte("null")) {
		return DefaultProviderConfig(spec), nil
	}
	if trimmed[0] != '{' || !utf8.Valid(trimmed) {
		return ProviderConfig{}, errors.New("provider config must be a UTF-8 JSON object")
	}

	check := json.NewDecoder(bytes.NewReader(trimmed))
	check.UseNumber()
	if err := scanStrictJSON(check); err != nil {
		return ProviderConfig{}, err
	}
	if _, err := check.Token(); err != io.EOF {
		return ProviderConfig{}, errors.New("unexpected content after provider config JSON object")
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return ProviderConfig{}, fmt.Errorf("decode provider config fields: %w", err)
	}

	var cfg ProviderConfig
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return ProviderConfig{}, fmt.Errorf("decode %s config: %w", spec.ID, err)
	}

	if _, hasFreeOnly := fields["free_only"]; !hasFreeOnly {
		cfg.FreeOnly = spec.DefaultFreeOnly
	}
	return cfg.Normalized(spec), nil
}

// Normalized returns a normalized copy of ProviderConfig with defaults applied.
func (c ProviderConfig) Normalized(spec ProviderSpec) ProviderConfig {
	out := c
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	if out.BaseURL == "" {
		out.BaseURL = strings.TrimRight(strings.TrimSpace(spec.DefaultBaseURL), "/")
	}
	out.Strategy = strings.ToLower(strings.TrimSpace(out.Strategy))
	if out.Strategy == "" {
		out.Strategy = StrategyRoundRobin
	}
	out.ProxyMode = strings.ToLower(strings.TrimSpace(out.ProxyMode))
	if out.ProxyMode == "" {
		out.ProxyMode = ProxyModeDirect
	}
	out.Referer = strings.TrimSpace(out.Referer)
	out.Title = strings.TrimSpace(out.Title)
	if out.DefaultRPM == 0 {
		out.DefaultRPM = spec.DefaultRPM
	}
	if out.MaxConcurrency == 0 {
		out.MaxConcurrency = spec.DefaultMaxConcurrency
	}
	out.ExposedModels = cleanStringList(out.ExposedModels)
	out.HiddenModels = cleanStringList(out.HiddenModels)

	if len(out.Aliases) > 0 {
		aliases := make(map[string]string, len(out.Aliases))
		for k, v := range out.Aliases {
			tk := strings.TrimSpace(k)
			tv := strings.TrimSpace(v)
			if tk != "" || tv != "" {
				aliases[tk] = tv
			}
		}
		out.Aliases = aliases
	}

	keys := make([]KeyConfig, 0, len(out.Keys))
	for _, k := range out.Keys {
		k.ID = strings.TrimSpace(k.ID)
		k.Name = strings.TrimSpace(k.Name)
		k.APIKey = strings.TrimSpace(k.APIKey)
		k.AccountID = strings.TrimSpace(k.AccountID)
		k.QuotaGroup = strings.TrimSpace(k.QuotaGroup)
		k.AuthType = strings.ToLower(strings.TrimSpace(k.AuthType))
		k.Email = strings.TrimSpace(k.Email)
		k.Note = strings.TrimSpace(k.Note)
		k.ProxyID = strings.TrimSpace(k.ProxyID)
		if k.QuotaGroup == "" {
			if k.AccountID != "" {
				k.QuotaGroup = k.AccountID
			} else if k.Email != "" {
				k.QuotaGroup = k.Email
			}
		}
		keys = append(keys, k)
	}
	out.Keys = keys
	return out
}

// Validate checks ProviderConfig constraints against spec.
func (c ProviderConfig) Validate(spec ProviderSpec) error {
	norm := c.Normalized(spec)
	if err := validateHTTPBaseURL(norm.BaseURL); err != nil {
		return fmt.Errorf("base_url: %w", err)
	}
	switch norm.Strategy {
	case StrategyRoundRobin, StrategyWeighted, StrategyLeastUsed, StrategyFillFirst, StrategyLeastRemaining, StrategySessionSticky:
	default:
		return fmt.Errorf("unsupported strategy %q", norm.Strategy)
	}
	switch norm.ProxyMode {
	case ProxyModeDirect, ProxyModeSticky, ProxyModeRotate:
	default:
		return fmt.Errorf("unsupported proxy_mode %q", norm.ProxyMode)
	}
	if norm.DefaultRPM < 0 {
		return errors.New("default_rpm cannot be negative")
	}
	if norm.MaxConcurrency < 0 {
		return errors.New("max_concurrency cannot be negative")
	}
	if norm.MaxBodyBytes < 0 || norm.MaxBodyBytes > MaxAllowedBodyBytes {
		return fmt.Errorf("max_body_bytes must be between 0 and %d", MaxAllowedBodyBytes)
	}
	if err := ValidateAliases(norm.Aliases); err != nil {
		return fmt.Errorf("aliases: %w", err)
	}

	seenIDs := make(map[string]struct{}, len(norm.Keys))
	for i, k := range norm.Keys {
		if k.ID != "" {
			if _, exists := seenIDs[k.ID]; exists {
				return fmt.Errorf("duplicate key id %q", k.ID)
			}
			seenIDs[k.ID] = struct{}{}
		}
		if k.APIKey == "" {
			return fmt.Errorf("key %d requires non-empty api_key", i+1)
		}
		if k.Weight < 0 {
			return fmt.Errorf("key %d weight cannot be negative", i+1)
		}
		if spec.RequiresAccountID && k.AccountID == "" {
			return fmt.Errorf("key %d requires account_id", i+1)
		}
		authType := k.EffectiveAuthType()
		switch authType {
		case AuthTypeBearer, AuthTypeAPIKey, AuthTypeGlobal:
		default:
			return fmt.Errorf("key %d has unsupported auth_type %q", i+1, k.AuthType)
		}
		if authType == AuthTypeGlobal && k.Email == "" {
			return fmt.Errorf("key %d with auth_type=global requires email", i+1)
		}
	}
	return nil
}

// ValidateAliases rejects empty entries, self-maps, alias chains, and aliases
// that shadow a real default-catalog model ID.
func ValidateAliases(aliases map[string]string) error {
	return ValidateAliasesWithCatalog(aliases, nil)
}

// ValidateAliasesWithCatalog extends ValidateAliases with provider-specific
// known upstream model IDs.
func ValidateAliasesWithCatalog(aliases map[string]string, knownModelIDs []string) error {
	if len(aliases) == 0 {
		return nil
	}
	catalogSet := AllDefaultCatalogModelIDs()
	for _, id := range knownModelIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			catalogSet[trimmed] = struct{}{}
		}
	}

	normalized := make(map[string]string, len(aliases))
	for rawAlias, rawTarget := range aliases {
		alias := strings.TrimSpace(rawAlias)
		target := strings.TrimSpace(rawTarget)
		if alias == "" || target == "" {
			return errors.New("alias name and target must be non-empty")
		}
		if strings.EqualFold(alias, target) {
			return fmt.Errorf("alias %q cannot map to itself", alias)
		}
		if _, shadows := catalogSet[alias]; shadows {
			return fmt.Errorf("alias %q cannot shadow real model ID", alias)
		}
		normalized[alias] = target
	}
	for alias, target := range normalized {
		if _, isChain := normalized[target]; isChain {
			return fmt.Errorf("alias %q targets another alias %q (chains are not allowed)", alias, target)
		}
	}
	return nil
}

// Secrets collects and deduplicates sensitive credentials from configured keys.
func (c ProviderConfig) Secrets() []string {
	out := make([]string, 0, len(c.Keys))
	for _, k := range c.Keys {
		if trimmed := strings.TrimSpace(k.APIKey); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return DedupeStrings(out)
}

// Secrets collects and deduplicates sensitive proxy URLs/credentials.
func (p ProxyProfile) Secrets() []string {
	return ExtractProxySecrets(p.URL)
}

// ParseProxyEntry splits an optional rotating pool marker ("pool+" scheme prefix
// or "#pool" fragment) and returns the clean dial URL alongside whether it is rotating.
func ParseProxyEntry(raw string) (cleanURL string, rotating bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "pool+") {
		trimmed = strings.TrimSpace(trimmed[len("pool+"):])
		rotating = true
	}
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		if strings.EqualFold(strings.TrimSpace(u.Fragment), "pool") {
			rotating = true
			u.Fragment = ""
			trimmed = u.String()
		}
	} else if idx := strings.LastIndex(trimmed, "#"); idx >= 0 && strings.EqualFold(strings.TrimSpace(trimmed[idx+1:]), "pool") {
		rotating = true
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	return trimmed, rotating
}

// ValidateProxyURL verifies that raw uses http, https, socks5, or socks5h
// (with optional pool+ / #pool marker) and has a valid host.
func ValidateProxyURL(raw string) error {
	clean, _ := ParseProxyEntry(raw)
	if clean == "" {
		return errors.New("proxy URL must not be empty")
	}
	u, err := url.Parse(clean)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("invalid proxy URL %q", security.RedactURL(raw))
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return nil
	default:
		return fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
}

// ExtractProxySecrets returns all sensitive forms of a proxy URL (full entry,
// stripped URL, userinfo, and password) suitable for Redactor registration.
func ExtractProxySecrets(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	clean, _ := ParseProxyEntry(trimmed)
	u, err := url.Parse(clean)
	if err != nil || u.Host == "" {
		return nil
	}
	secrets := []string{trimmed}
	if clean != "" && clean != trimmed {
		secrets = append(secrets, clean)
	}
	if u.User != nil {
		secrets = append(secrets, u.User.String())
		if pw, ok := u.User.Password(); ok && pw != "" {
			secrets = append(secrets, pw)
		}
	}
	return DedupeStrings(secrets)
}

// DedupeStrings trims empty strings and returns unique items preserving first-seen order.
func DedupeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func validateHTTPBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return errors.New("must be a valid http(s) URL")
	}
	if u.User != nil {
		return errors.New("must not contain userinfo")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
}

func cleanStringList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	return DedupeStrings(items)
}

func scanStrictJSON(decoder *json.Decoder) error {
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
				return fmt.Errorf("duplicate JSON object key %q", name)
			}
			seen[folded] = struct{}{}
			if err := scanStrictJSON(decoder); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err := scanStrictJSON(decoder); err != nil {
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

func CloneKeys(keys []KeyConfig) []KeyConfig {
	if len(keys) == 0 {
		return nil
	}
	out := make([]KeyConfig, len(keys))
	for i, k := range keys {
		if k.Enabled != nil {
			v := *k.Enabled
			k.Enabled = &v
		}
		out[i] = k
	}
	return out
}

func CloneConfig(cfg ProviderConfig) ProviderConfig {
	cfg.ExposedModels = slices.Clone(cfg.ExposedModels)
	cfg.HiddenModels = slices.Clone(cfg.HiddenModels)
	if cfg.Aliases != nil {
		aliases := make(map[string]string, len(cfg.Aliases))
		for k, v := range cfg.Aliases {
			aliases[k] = v
		}
		cfg.Aliases = aliases
	}
	cfg.Keys = CloneKeys(cfg.Keys)
	return cfg
}
