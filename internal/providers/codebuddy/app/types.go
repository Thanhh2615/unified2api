// Package app implements the native CodeBuddy (Tencent CN + International)
// provider runtime for unified2api.
package app

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"unified2api/internal/search"
	"unified2api/internal/webtools"
)

const (
	Version             = "1.0.0"
	MaxChatRequestBytes = 20 << 20
	CodeBuddyCLIVersion = "2.165.0"
	WorkBuddyVersion    = "5.9.3"
	CodeBuddyUserAgent  = "CLI/2.165.0 CodeBuddy/2.165.0"

	RegionIntl = "intl"
	RegionCN   = "cn"

	AuthKindOAuth  = "oauth"
	AuthKindAPIKey = "api_key"

	NewModelsExpose = "expose"
	NewModelsHide   = "hide"
)

// WebToolsCallbacks injects Hub's hosted web_search and web_fetch services without
// introducing an import cycle with internal/hub.
type WebToolsCallbacks struct {
	SearchEnabled     func() bool
	Search            func(ctx context.Context, req search.Request) ([]search.Result, error)
	Fetch             func(ctx context.Context, rawURL string) (webtools.FetchedPage, error)
	FetchWithURLCheck func(ctx context.Context, rawURL string, checkURL func(*url.URL) error) (webtools.FetchedPage, error)
}

// AccountScope mirrors hub.ProviderScope for scoped API key access.
type AccountScope struct {
	PinnedID string   `json:"-"`
	Mode     string   `json:"mode,omitempty"`
	Accounts []string `json:"accounts,omitempty"`
	Plans    []string `json:"plans,omitempty"`
}

// CreditSegment represents one active credit package slice returned by CodeBuddy billing.
type CreditSegment struct {
	Remaining   float64 `json:"remaining"`
	Total       float64 `json:"total"`
	ExpiresAt   *int64  `json:"expires_at,omitempty"`
	Source      string  `json:"source,omitempty"`
	PackageCode string  `json:"package_code,omitempty"`
}

// QuotaSnapshot stores the latest synced billing/quota view for an account.
type QuotaSnapshot struct {
	Remaining     float64         `json:"remaining"`
	Total         float64         `json:"total"`
	Unlimited     bool            `json:"unlimited,omitempty"`
	Plan          string          `json:"plan,omitempty"`
	Segments      []CreditSegment `json:"segments,omitempty"`
	SoonestExpiry *int64          `json:"soonest_expiry,omitempty"`
	LastCheckedAt *time.Time      `json:"last_checked_at,omitempty"`
	Error         string          `json:"error,omitempty"`
}

// CheckinRecord stores the latest daily check-in result for an account.
type CheckinRecord struct {
	State   string     `json:"state"`
	Message string     `json:"message"`
	Date    string     `json:"date,omitempty"`
	At      *time.Time `json:"at,omitempty"`
}

// Account represents one persisted CodeBuddy credential (OAuth or ck_ API key).
type Account struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	Enabled          bool           `json:"enabled"`
	Region           string         `json:"region"`
	AuthKind         string         `json:"auth_kind"`
	AccessToken      string         `json:"access_token,omitempty"`
	RefreshToken     string         `json:"refresh_token,omitempty"`
	APIKey           string         `json:"api_key,omitempty"`
	ExpiresAt        int64          `json:"expires_at,omitempty"`
	UserID           string         `json:"user_id,omitempty"`
	Email            string         `json:"email,omitempty"`
	Domain           string         `json:"domain,omitempty"`
	EnterpriseID     string         `json:"enterprise_id,omitempty"`
	TenantID         string         `json:"tenant_id,omitempty"`
	Proxy            string         `json:"proxy,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	CooldownUntil    *time.Time     `json:"cooldown_until,omitempty"`
	LastError        string         `json:"last_error,omitempty"`
	FailCount        int            `json:"fail_count,omitempty"`
	TotalRequests    int64          `json:"total_requests,omitempty"`
	PromptTokens     int64          `json:"prompt_tokens,omitempty"`
	CompletionTokens int64          `json:"completion_tokens,omitempty"`
	Quota            *QuotaSnapshot `json:"quota,omitempty"`
	Checkin          *CheckinRecord `json:"checkin,omitempty"`
}

// AccountView is the secret-safe admin representation of an Account.
type AccountView struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	Enabled          bool           `json:"enabled"`
	Status           string         `json:"status"`
	Region           string         `json:"region"`
	AuthKind         string         `json:"auth_kind"`
	CredentialMasked string         `json:"credential_masked"`
	HasRefreshToken  bool           `json:"has_refresh_token"`
	ExpiresAt        int64          `json:"expires_at,omitempty"`
	UserID           string         `json:"user_id,omitempty"`
	Email            string         `json:"email,omitempty"`
	Domain           string         `json:"domain,omitempty"`
	EnterpriseID     string         `json:"enterprise_id,omitempty"`
	TenantID         string         `json:"tenant_id,omitempty"`
	Proxy            string         `json:"proxy,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	CooldownUntil    *time.Time     `json:"cooldown_until,omitempty"`
	LastError        string         `json:"last_error,omitempty"`
	FailCount        int            `json:"fail_count"`
	TotalRequests    int64          `json:"total_requests"`
	PromptTokens     int64          `json:"prompt_tokens"`
	CompletionTokens int64          `json:"completion_tokens"`
	Quota            *QuotaSnapshot `json:"quota,omitempty"`
	Checkin          *CheckinRecord `json:"checkin,omitempty"`
}

// ModelInfo describes a model available on CodeBuddy CN or International.
type ModelInfo struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Vendor            string   `json:"vendor,omitempty"`
	Region            string   `json:"region"`
	ContextWindow     int      `json:"context_window,omitempty"`
	MaxOutputTokens   int      `json:"max_output_tokens,omitempty"`
	SupportsReasoning bool     `json:"supports_reasoning"`
	SupportedEfforts  []string `json:"supported_efforts,omitempty"`
	DefaultEffort     string   `json:"default_effort,omitempty"`
	SupportsImages    bool     `json:"supports_images"`
	SupportsTools     bool     `json:"supports_tools"`
	IsFree            bool     `json:"is_free,omitempty"`
	IsEnterprise      bool     `json:"is_enterprise,omitempty"`
}

// PersistedConfig is stored inside Hub's providers.codebuddy.config JSON object.
type PersistedConfig struct {
	DefaultRegion         string    `json:"default_region,omitempty"`
	AutoCheckin           bool      `json:"auto_checkin"`
	AutoCheckinHour       int       `json:"auto_checkin_hour,omitempty"`
	ServerToolsEnabled    *bool     `json:"server_tools_enabled,omitempty"`
	SanitizeAgentPrompt   *bool     `json:"sanitize_agent_prompt,omitempty"`
	ThinkingLadderEnabled *bool     `json:"thinking_ladder_enabled,omitempty"`
	PromptCacheEnabled    *bool     `json:"prompt_cache_enabled,omitempty"`
	ProxyURL              string    `json:"proxy_url,omitempty"`
	NewModelsDefault      string    `json:"new_models_default,omitempty"`
	ExcludeModels         []string  `json:"exclude_models,omitempty"`
	ExposeModels          []string  `json:"expose_models,omitempty"`
	Debug                 bool      `json:"debug,omitempty"`
	Accounts              []Account `json:"accounts,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

// DefaultPersistedConfig returns sensible defaults for a fresh CodeBuddy installation.
func DefaultPersistedConfig() PersistedConfig {
	return PersistedConfig{
		DefaultRegion:         RegionIntl,
		AutoCheckin:           false,
		AutoCheckinHour:       9,
		ServerToolsEnabled:    boolPtr(true),
		SanitizeAgentPrompt:   boolPtr(true),
		ThinkingLadderEnabled: boolPtr(true),
		PromptCacheEnabled:    boolPtr(true),
		NewModelsDefault:      NewModelsExpose,
	}
}

// DecodePersistedConfig parses raw JSON from Hub ConfigStore and applies defaults.
func DecodePersistedConfig(raw json.RawMessage) (PersistedConfig, error) {
	cfg := DefaultPersistedConfig()
	if len(strings.TrimSpace(string(raw))) == 0 || string(bytesTrim(raw)) == "null" {
		return cfg, nil
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, err
	}
	cfg.Normalize()
	return cfg, nil
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

// Normalize enforces valid defaults on PersistedConfig fields.
func (c *PersistedConfig) Normalize() {
	c.DefaultRegion = NormalizeRegion(c.DefaultRegion)
	if c.AutoCheckinHour < 0 || c.AutoCheckinHour > 23 {
		c.AutoCheckinHour = 9
	}
	if c.ServerToolsEnabled == nil {
		c.ServerToolsEnabled = boolPtr(true)
	}
	if c.SanitizeAgentPrompt == nil {
		c.SanitizeAgentPrompt = boolPtr(true)
	}
	if c.ThinkingLadderEnabled == nil {
		c.ThinkingLadderEnabled = boolPtr(true)
	}
	if c.PromptCacheEnabled == nil {
		c.PromptCacheEnabled = boolPtr(true)
	}
	policy := strings.ToLower(strings.TrimSpace(c.NewModelsDefault))
	if policy != NewModelsExpose && policy != NewModelsHide {
		c.NewModelsDefault = NewModelsExpose
	} else {
		c.NewModelsDefault = policy
	}
	c.ProxyURL = strings.TrimSpace(c.ProxyURL)
}

func (c PersistedConfig) ServerToolsActive() bool {
	return c.ServerToolsEnabled == nil || *c.ServerToolsEnabled
}

func (c PersistedConfig) SanitizeAgentPromptActive() bool {
	return c.SanitizeAgentPrompt == nil || *c.SanitizeAgentPrompt
}

func (c PersistedConfig) ThinkingLadderActive() bool {
	return c.ThinkingLadderEnabled == nil || *c.ThinkingLadderEnabled
}

func (c PersistedConfig) PromptCacheActive() bool {
	return c.PromptCacheEnabled == nil || *c.PromptCacheEnabled
}

// PoolStats summarizes account health for Hub status and admin overview.
type PoolStats struct {
	Total       int `json:"total"`
	Enabled     int `json:"enabled"`
	Active      int `json:"active"`
	RateLimited int `json:"rate_limited"`
	Restricted  int `json:"restricted"`
	AuthError   int `json:"auth_error"`
	IntlCount   int `json:"intl_count"`
	CNCount     int `json:"cn_count"`
}

// LogEntry is one ring-buffered diagnostic log line.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

type clientKeyIDContextKey struct{}

// WithClientKeyID attaches the Hub API key ID to a request context.
func WithClientKeyID(ctx context.Context, keyID string) context.Context {
	return context.WithValue(ctx, clientKeyIDContextKey{}, keyID)
}

func clientKeyIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(clientKeyIDContextKey{}).(string)
	return v
}
