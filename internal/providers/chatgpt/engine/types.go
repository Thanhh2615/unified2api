package engine

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const (
	Version         = "1.0.0"
	DefaultModelID  = "auto"
	NewModelsExpose = "expose"
	NewModelsHide   = "hide"

	StatusActive      = "active"
	StatusDisabled    = "disabled"
	StatusRateLimited = "rate_limited"
	StatusError       = "error"

	SourceKindCPA     = "cpa"
	SourceKindSub2API = "sub2api"

	ClearanceModeNone        = "none"
	ClearanceModeManual      = "manual"
	ClearanceModeFlareSolver = "flaresolverr"

	MaxChatRequestBytes int64 = 16 << 20
)

// PersistedConfig is stored inside Hub's providers.chatgpt.config JSON block.
// Account credentials and import sources live in <DataDir>/chatgpt/chatgpt.db.
type PersistedConfig struct {
	DefaultModel       string   `json:"default_model,omitempty"`
	ThinkingEffort     string   `json:"thinking_effort,omitempty"`
	SystemPrompt       string   `json:"system_prompt,omitempty"`
	ProxyURL           string   `json:"proxy_url,omitempty"`
	ClearanceMode      string   `json:"clearance_mode,omitempty"` // none | manual | flaresolverr
	FlareSolverrURL    string   `json:"flaresolverr_url,omitempty"`
	CFClearance        string   `json:"cf_clearance,omitempty"`
	CFCookies          string   `json:"cf_cookies,omitempty"`
	ClearanceUserAgent string   `json:"clearance_user_agent,omitempty"`
	AutoRefresh        *bool    `json:"auto_refresh,omitempty"`
	RefreshIntervalMin int      `json:"refresh_interval_min,omitempty"`
	AutoRemoveInvalid  bool     `json:"auto_remove_invalid,omitempty"`
	RemoveConversation *bool    `json:"remove_conversation,omitempty"`
	TimeoutSec         int      `json:"timeout_sec,omitempty"`
	NewModelsDefault   string   `json:"new_models_default,omitempty"`
	ExcludeModels      []string `json:"exclude_models,omitempty"`
	ExposeModels       []string `json:"expose_models,omitempty"`
	Debug              bool     `json:"debug,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func DefaultPersistedConfig() PersistedConfig {
	return PersistedConfig{
		DefaultModel:       DefaultModelID,
		ClearanceMode:      ClearanceModeNone,
		AutoRefresh:        boolPtr(true),
		RefreshIntervalMin: 30,
		RemoveConversation: boolPtr(true),
		TimeoutSec:         180,
		NewModelsDefault:   NewModelsExpose,
	}
}

func DecodePersistedConfig(raw json.RawMessage) (PersistedConfig, error) {
	cfg := DefaultPersistedConfig()
	if len(strings.TrimSpace(string(raw))) == 0 || string(raw) == "null" {
		cfg.Normalize()
		return cfg, nil
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return DefaultPersistedConfig(), err
	}
	cfg.Normalize()
	return cfg, nil
}

func (c *PersistedConfig) Normalize() {
	c.DefaultModel = strings.TrimSpace(c.DefaultModel)
	if c.DefaultModel == "" {
		c.DefaultModel = DefaultModelID
	}
	c.ThinkingEffort = strings.ToLower(strings.TrimSpace(c.ThinkingEffort))
	c.ProxyURL = strings.TrimSpace(c.ProxyURL)
	c.FlareSolverrURL = strings.TrimRight(strings.TrimSpace(c.FlareSolverrURL), "/")
	c.ClearanceMode = strings.ToLower(strings.TrimSpace(c.ClearanceMode))
	switch c.ClearanceMode {
	case ClearanceModeManual, ClearanceModeFlareSolver:
	default:
		c.ClearanceMode = ClearanceModeNone
	}
	if c.AutoRefresh == nil {
		c.AutoRefresh = boolPtr(true)
	}
	if c.RefreshIntervalMin <= 0 {
		c.RefreshIntervalMin = 30
	}
	if c.RefreshIntervalMin > 1440 {
		c.RefreshIntervalMin = 1440
	}
	if c.RemoveConversation == nil {
		c.RemoveConversation = boolPtr(true)
	}
	if c.TimeoutSec <= 0 {
		c.TimeoutSec = 180
	}
	if c.TimeoutSec > 600 {
		c.TimeoutSec = 600
	}
	switch strings.ToLower(strings.TrimSpace(c.NewModelsDefault)) {
	case NewModelsHide:
		c.NewModelsDefault = NewModelsHide
	default:
		c.NewModelsDefault = NewModelsExpose
	}
}

func (c PersistedConfig) AutoRefreshEnabled() bool {
	return c.AutoRefresh == nil || *c.AutoRefresh
}

func (c PersistedConfig) RemoveConversationEnabled() bool {
	return c.RemoveConversation == nil || *c.RemoveConversation
}

// Account is stored in SQLite (<DataDir>/chatgpt/chatgpt.db).
type Account struct {
	ID            string     `gorm:"primaryKey;size:64" json:"id"`
	Email         string     `gorm:"uniqueIndex;size:255" json:"email"`
	Name          string     `gorm:"size:255" json:"name"`
	Plan          string     `gorm:"size:64;index" json:"plan"`
	Status        string     `gorm:"size:32;index" json:"status"`
	Enabled       bool       `gorm:"index" json:"enabled"`
	UserID        string     `gorm:"size:128" json:"user_id"`
	AccountID     string     `gorm:"size:128" json:"account_id"`
	AccessToken   string     `gorm:"type:text" json:"-"`
	RefreshToken  string     `gorm:"type:text" json:"-"`
	IDToken       string     `gorm:"type:text" json:"-"`
	Proxy         string     `gorm:"size:512" json:"proxy"`
	ExpiresAt     int64      `json:"expires_at"`
	TotalRequests int64      `json:"total_requests"`
	PromptTokens  int64      `json:"prompt_tokens"`
	CompTokens    int64      `json:"completion_tokens"`
	FailCount      int        `json:"fail_count"`
	LastError      string     `gorm:"type:text" json:"last_error"`
	CooldownUntil  *time.Time `gorm:"index" json:"cooldown_until,omitempty"`
	CooldownReason string     `gorm:"type:text" json:"cooldown_reason,omitempty"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	LastRefreshAt  *time.Time `json:"last_refresh_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// EffectiveStatus returns StatusRateLimited while an enabled active account is
// inside an active cooldown window; otherwise it returns the persisted Status.
func (a Account) EffectiveStatus(now time.Time) string {
	if a.Enabled && a.Status == StatusActive && a.CooldownUntil != nil && a.CooldownUntil.After(now) {
		return StatusRateLimited
	}
	return a.Status
}

// AccountView is the secret-safe API projection returned by admin endpoints.
type AccountView struct {
	ID               string     `json:"id"`
	Email            string     `json:"email"`
	Name             string     `json:"name"`
	Plan             string     `json:"plan"`
	Status           string     `json:"status"`
	Enabled          bool       `json:"enabled"`
	UserID           string     `json:"user_id,omitempty"`
	AccountID        string     `json:"account_id,omitempty"`
	TokenMasked      string     `json:"token_masked"`
	HasRefreshToken  bool       `json:"has_refresh_token"`
	Proxy            string     `json:"proxy,omitempty"`
	ExpiresAt        int64      `json:"expires_at,omitempty"`
	TotalRequests    int64      `json:"total_requests"`
	PromptTokens     int64      `json:"prompt_tokens"`
	CompletionTokens int64      `json:"completion_tokens"`
	FailCount        int        `json:"fail_count"`
	LastError        string     `json:"last_error,omitempty"`
	CooldownUntil    *time.Time `json:"cooldown_until,omitempty"`
	CooldownReason   string     `json:"cooldown_reason,omitempty"`
	CooldownActive   bool       `json:"cooldown_active,omitempty"`
	LastUsedAt       *time.Time `json:"last_used_at,omitempty"`
	LastRefreshAt    *time.Time `json:"last_refresh_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func (a Account) View() AccountView {
	now := time.Now().UTC()
	cooling := a.CooldownUntil != nil && a.CooldownUntil.After(now)
	var cdUntil *time.Time
	cdReason := ""
	if cooling {
		t := a.CooldownUntil.UTC()
		cdUntil = &t
		cdReason = a.CooldownReason
	}
	return AccountView{
		ID:               a.ID,
		Email:            a.Email,
		Name:             a.Name,
		Plan:             a.Plan,
		Status:           a.Status,
		Enabled:          a.Enabled,
		UserID:           a.UserID,
		AccountID:        a.AccountID,
		TokenMasked:      MaskSecret(a.AccessToken),
		HasRefreshToken:  strings.TrimSpace(a.RefreshToken) != "",
		Proxy:            RedactProxyCredentials(a.Proxy),
		ExpiresAt:        a.ExpiresAt,
		TotalRequests:    a.TotalRequests,
		PromptTokens:     a.PromptTokens,
		CompletionTokens: a.CompTokens,
		FailCount:        a.FailCount,
		LastError:        a.LastError,
		CooldownUntil:    cdUntil,
		CooldownReason:   cdReason,
		CooldownActive:   cooling,
		LastUsedAt:       a.LastUsedAt,
		LastRefreshAt:    a.LastRefreshAt,
		CreatedAt:        a.CreatedAt,
		UpdatedAt:        a.UpdatedAt,
	}
}

// ImportSource persists a CPA or Sub2API upstream account sync source in SQLite.
type ImportSource struct {
	ID            string     `gorm:"primaryKey;size:64" json:"id"`
	Kind          string     `gorm:"size:32;index" json:"kind"` // cpa | sub2api
	Name          string     `gorm:"size:255" json:"name"`
	BaseURL       string     `gorm:"size:512" json:"base_url"`
	SecretKey     string     `gorm:"type:text" json:"-"`
	APIKey        string     `gorm:"type:text" json:"-"`
	Email         string     `gorm:"size:255" json:"email,omitempty"`
	Password      string     `gorm:"type:text" json:"-"`
	GroupID       string     `gorm:"size:128" json:"group_id,omitempty"`
	LastSyncAt    *time.Time `json:"last_sync_at,omitempty"`
	LastSyncAdded int        `json:"last_sync_added"`
	LastSyncError string     `gorm:"type:text" json:"last_sync_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type ImportSourceView struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	Name          string     `json:"name"`
	BaseURL       string     `json:"base_url"`
	Email         string     `json:"email,omitempty"`
	GroupID       string     `json:"group_id,omitempty"`
	HasSecret     bool       `json:"has_secret"`
	LastSyncAt    *time.Time `json:"last_sync_at,omitempty"`
	LastSyncAdded int        `json:"last_sync_added"`
	LastSyncError string     `json:"last_sync_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (s ImportSource) View() ImportSourceView {
	return ImportSourceView{
		ID:            s.ID,
		Kind:          s.Kind,
		Name:          s.Name,
		BaseURL:       s.BaseURL,
		Email:         s.Email,
		GroupID:       s.GroupID,
		HasSecret:     s.SecretKey != "" || s.APIKey != "" || s.Password != "",
		LastSyncAt:    s.LastSyncAt,
		LastSyncAdded: s.LastSyncAdded,
		LastSyncError: s.LastSyncError,
		CreatedAt:     s.CreatedAt,
		UpdatedAt:     s.UpdatedAt,
	}
}

// AccountScope mirrors hub.ProviderKeyScope for API-key sub-scoping.
type AccountScope struct {
	PinnedID string
	Mode     string
	Accounts []string
	Plans    []string
}

func (s AccountScope) Allows(a Account) bool {
	if s.PinnedID != "" && a.ID != s.PinnedID {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(s.Mode))
	switch mode {
	case "", "all":
		// Still honor explicit Plans or Accounts slices if populated directly by callers.
		if len(s.Plans) > 0 && !matchesPlanList(a.Plan, s.Plans) {
			return false
		}
		if len(s.Accounts) > 0 && !matchesAccountList(a, s.Accounts) {
			return false
		}
		return true
	case "accounts":
		return matchesAccountList(a, s.Accounts)
	case "plans":
		return matchesPlanList(a.Plan, s.Plans)
	default:
		// Fail closed on unrecognized scope modes.
		return false
	}
}

func matchesPlanList(plan string, plans []string) bool {
	if len(plans) == 0 {
		return false
	}
	for _, p := range plans {
		if trimmed := strings.TrimSpace(p); trimmed != "" && strings.EqualFold(trimmed, plan) {
			return true
		}
	}
	return false
}

func matchesAccountList(a Account, accounts []string) bool {
	if len(accounts) == 0 {
		return false
	}
	for _, ref := range accounts {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		if ref == a.ID || strings.EqualFold(ref, a.Email) || strings.EqualFold(ref, a.Name) {
			return true
		}
	}
	return false
}

// PoolStats summarizes account counts across plans and statuses.
type PoolStats struct {
	Total       int            `json:"total"`
	Enabled     int            `json:"enabled"`
	Active      int            `json:"active"`
	RateLimited int            `json:"rate_limited"`
	ErrorCount  int            `json:"error_count"`
	ByPlan      map[string]int `json:"by_plan"`
}

// ModelInfo describes one exposed text/chat ChatGPT model.
type ModelInfo struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Category      string   `json:"category,omitempty"`
	Plans         []string `json:"plans,omitempty"`
	ContextWindow int      `json:"context_window,omitempty"`
	Exposed       bool     `json:"exposed"`
}

// LogEntry holds one diagnostic line in the bounded admin log ring.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

type LogRing struct {
	mu      sync.Mutex
	entries []LogEntry
}

const maxLogRingSize = 200

func NewLogRing() *LogRing {
	return &LogRing{entries: make([]LogEntry, 0, maxLogRingSize)}
}

func normalizeLogLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error", "err":
		return "error"
	case "warn", "warning":
		return "warn"
	default:
		return "info"
	}
}

func sanitizeSingleLineLog(msg string) string {
	cleaned := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(msg)
	return strings.TrimSpace(cleaned)
}

func (r *LogRing) Add(level, msg string) {
	if r == nil {
		return
	}
	cleaned := sanitizeSingleLineLog(msg)
	if cleaned == "" {
		return
	}
	lvl := normalizeLogLevel(level)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entries) >= maxLogRingSize {
		copy(r.entries, r.entries[1:])
		r.entries = r.entries[:maxLogRingSize-1]
	}
	r.entries = append(r.entries, LogEntry{
		Time:    time.Now().UTC(),
		Level:   lvl,
		Message: cleaned,
	})
}

func (r *LogRing) Snapshot() []LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]LogEntry, len(r.entries))
	copy(out, r.entries)
	return out
}

func MaskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "***"
	}
	if len(s) <= 12 {
		return s[:2] + "..." + s[len(s)-2:]
	}
	return s[:6] + "..." + s[len(s)-4:]
}
