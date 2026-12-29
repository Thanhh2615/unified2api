package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

const (
	Version        = "v0.4.5"
	DefaultBaseURL = "https://api.commandcode.ai"

	NewModelsExpose = "expose"
	NewModelsHide   = "hide"

	ZDRInherit     = "inherit"
	ZDROn          = "on"
	ZDROff         = "off"
	ZDRPassthrough = "passthrough"

	MoatCreditsInherit     = "inherit"
	MoatCreditsOn          = "on"
	MoatCreditsOff         = "off"
	MoatCreditsPassthrough = "passthrough"
)

// AccountConfig is one upstream Command Code credential.
type AccountConfig struct {
	Name              string  `json:"name" yaml:"name"`
	APIKey            string  `json:"api_key" yaml:"api_key"`
	Enabled           *bool   `json:"enabled,omitempty" yaml:"enabled,omitempty"` // nil means enabled
	PauseBelowCredits float64 `json:"pause_below_credits,omitempty" yaml:"pause_below_credits,omitempty"`
	ZDR               string  `json:"zdr,omitempty" yaml:"zdr,omitempty"`
	MoatCredits       string  `json:"moat_credits,omitempty" yaml:"moat_credits,omitempty"`
}

func (a AccountConfig) IsEnabled() bool {
	return a.Enabled == nil || *a.Enabled
}

// LegacyClientKeyConfig is used only when importing legacy cmdcode2api config.yaml.
type LegacyClientKeyConfig struct {
	Name    string `yaml:"name"`
	Key     string `yaml:"key"`
	Enabled *bool  `yaml:"enabled,omitempty"`
}

func (k LegacyClientKeyConfig) IsEnabled() bool {
	return k.Enabled == nil || *k.Enabled
}

// LegacyYAMLConfig mirrors cmdcode2api's standalone config.yaml for read-only import.
type LegacyYAMLConfig struct {
	APIKey        string                  `yaml:"api_key,omitempty"`
	APIKeys       []LegacyClientKeyConfig `yaml:"api_keys,omitempty"`
	AdminPassword string                  `yaml:"admin_password,omitempty"`
	WebUI         *bool                   `yaml:"webui,omitempty"`
	Host          string                  `yaml:"host"`
	Port          int                     `yaml:"port"`
	CommandCode   struct {
		APIKey      string          `yaml:"api_key,omitempty"`
		BaseURL     string          `yaml:"base_url,omitempty"`
		ZDR         string          `yaml:"zdr,omitempty"`
		MoatCredits string          `yaml:"moat_credits,omitempty"`
		Accounts    []AccountConfig `yaml:"accounts,omitempty"`
	} `yaml:"commandcode"`
	ExcludeModels          []string `yaml:"exclude_models"`
	ExposeModels           []string `yaml:"expose_models,omitempty"`
	NewModelsDefault       string   `yaml:"new_models_default,omitempty"`
	DisableSessionIdentity bool     `yaml:"disable_session_identity,omitempty"`
}

// ParseLegacyYAML parses a standalone cmdcode2api config.yaml file without mutating it.
func ParseLegacyYAML(data []byte) (LegacyYAMLConfig, error) {
	var cfg LegacyYAMLConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return LegacyYAMLConfig{}, fmt.Errorf("parse legacy config.yaml: %w", err)
	}
	if len(cfg.CommandCode.Accounts) == 0 && strings.TrimSpace(cfg.CommandCode.APIKey) != "" {
		cfg.CommandCode.Accounts = []AccountConfig{{Name: "default", APIKey: strings.TrimSpace(cfg.CommandCode.APIKey)}}
	}
	if len(cfg.APIKeys) == 0 && strings.TrimSpace(cfg.APIKey) != "" {
		cfg.APIKeys = []LegacyClientKeyConfig{{Name: "default", Key: strings.TrimSpace(cfg.APIKey)}}
	}
	return cfg, nil
}

// PersistedConfig is the JSON schema stored inside unified2api's providers.cmdcode.config.
type PersistedConfig struct {
	BaseURL                string          `json:"base_url"`
	ZDR                    string          `json:"zdr"`
	MoatCredits            string          `json:"moat_credits"`
	Accounts               []AccountConfig `json:"accounts"`
	ExcludeModels          []string        `json:"exclude_models"`
	ExposeModels           []string        `json:"expose_models"`
	NewModelsDefault       string          `json:"new_models_default"`
	DisableSessionIdentity bool            `json:"disable_session_identity"`
	Debug                  bool            `json:"debug"`
}

// DefaultPersistedConfig returns the baseline provider configuration.
func DefaultPersistedConfig() PersistedConfig {
	return PersistedConfig{
		BaseURL:          DefaultBaseURL,
		ZDR:              ZDROff,
		Accounts:         []AccountConfig{},
		ExcludeModels:    []string{"gpt-", "claude-", "gemini-"},
		ExposeModels:     []string{},
		NewModelsDefault: NewModelsExpose,
	}
}

// DecodePersistedConfig decodes providers.cmdcode.config JSON with sensible defaults
// while preserving an explicit empty exclude_models list.
func DecodePersistedConfig(raw json.RawMessage) (PersistedConfig, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) || bytes.Equal(trimmed, []byte("null")) {
		return DefaultPersistedConfig(), nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return PersistedConfig{}, fmt.Errorf("decode cmdcode config object: %w", err)
	}

	var cfg PersistedConfig
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return PersistedConfig{}, fmt.Errorf("decode cmdcode config: %w", err)
	}

	if _, hasExcludes := fields["exclude_models"]; !hasExcludes {
		cfg.ExcludeModels = []string{"gpt-", "claude-", "gemini-"}
	}
	return NormalizePersistedConfig(cfg), nil
}

// NormalizePersistedConfig applies safe defaults and canonicalizes persisted fields.
func NormalizePersistedConfig(cfg PersistedConfig) PersistedConfig {
	return normalizePersistedConfig(cfg)
}

// ValidateBaseURL verifies that raw is an HTTP(S) URL without userinfo, query, or fragment.
func ValidateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("base_url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid base_url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", errors.New("base_url must be a valid http or https URL with a host")
	}
	if u.User != nil {
		return "", errors.New("base_url must not contain embedded credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("base_url must not contain query parameters or fragments")
	}
	return trimmed, nil
}

func normalizePersistedConfig(cfg PersistedConfig) PersistedConfig {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if zdr, ok := normalizeGlobalZDRMode(cfg.ZDR); ok {
		cfg.ZDR = zdr
	} else {
		cfg.ZDR = ZDROff
	}
	if moat, ok := normalizeGlobalMoatCreditsMode(cfg.MoatCredits); ok && moat != MoatCreditsPassthrough {
		cfg.MoatCredits = moat
	} else {
		cfg.MoatCredits = ""
	}
	if strings.EqualFold(strings.TrimSpace(cfg.NewModelsDefault), NewModelsHide) {
		cfg.NewModelsDefault = NewModelsHide
	} else {
		cfg.NewModelsDefault = NewModelsExpose
	}
	if cfg.Accounts == nil {
		cfg.Accounts = []AccountConfig{}
	}
	if cfg.ExcludeModels == nil {
		cfg.ExcludeModels = []string{}
	}
	if cfg.ExposeModels == nil {
		cfg.ExposeModels = []string{}
	}
	return cfg
}

func normalizeZDRMode(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", ZDRInherit:
		return ZDRInherit, true
	case ZDROn:
		return ZDROn, true
	case ZDROff:
		return ZDROff, true
	default:
		return "", false
	}
}

func normalizeGlobalZDRMode(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", ZDROff, "false":
		return ZDROff, true
	case ZDROn, "true":
		return ZDROn, true
	case ZDRPassthrough:
		return ZDRPassthrough, true
	default:
		return "", false
	}
}

// Config is the concurrency-safe live configuration owned by a single Runtime.
type Config struct {
	mu                     sync.RWMutex
	baseURL                string
	zdr                    string
	moatCredits            string
	excludeModels          []string
	exposeModels           []string
	newModelsDefault       string
	disableSessionIdentity bool
	debug                  bool
	catalog                *CatalogStore
}

func NewConfig(initial PersistedConfig, catalog *CatalogStore) *Config {
	norm := normalizePersistedConfig(initial)
	return &Config{
		baseURL:                norm.BaseURL,
		zdr:                    norm.ZDR,
		moatCredits:            norm.MoatCredits,
		excludeModels:          append([]string(nil), norm.ExcludeModels...),
		exposeModels:           append([]string(nil), norm.ExposeModels...),
		newModelsDefault:       norm.NewModelsDefault,
		disableSessionIdentity: norm.DisableSessionIdentity,
		debug:                  norm.Debug,
		catalog:                catalog,
	}
}

func (c *Config) Snapshot(accounts []AccountConfig) PersistedConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if accounts == nil {
		accounts = []AccountConfig{}
	}
	zdr := c.zdr
	if zdr == "" {
		zdr = ZDROff
	}
	moatCredits := c.moatCredits
	if mode, ok := normalizeGlobalMoatCreditsMode(moatCredits); !ok || mode == MoatCreditsPassthrough {
		moatCredits = ""
	} else {
		moatCredits = mode
	}
	policy := c.newModelsDefault
	if policy != NewModelsHide {
		policy = NewModelsExpose
	}
	return PersistedConfig{
		BaseURL:                c.baseURL,
		ZDR:                    zdr,
		MoatCredits:            moatCredits,
		Accounts:               accounts,
		ExcludeModels:          append([]string{}, c.excludeModels...),
		ExposeModels:           append([]string{}, c.exposeModels...),
		NewModelsDefault:       policy,
		DisableSessionIdentity: c.disableSessionIdentity,
		Debug:                  c.debug,
	}
}

func (c *Config) Excludes() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]string{}, c.excludeModels...)
}

func (c *Config) SetExcludes(list []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if list == nil {
		c.excludeModels = []string{}
	} else {
		c.excludeModels = append([]string{}, list...)
	}
}

func (c *Config) Exposed() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]string{}, c.exposeModels...)
}

func (c *Config) SetExposed(list []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if list == nil {
		c.exposeModels = []string{}
	} else {
		c.exposeModels = append([]string{}, list...)
	}
}

func (c *Config) NewModelsPolicy() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.newModelsDefault == NewModelsHide {
		return NewModelsHide
	}
	return NewModelsExpose
}

func (c *Config) SetNewModelsDefault(policy string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if policy == NewModelsHide {
		c.newModelsDefault = NewModelsHide
	} else {
		c.newModelsDefault = NewModelsExpose
	}
}

func (c *Config) SessionIdentityDisabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.disableSessionIdentity
}

func (c *Config) SetSessionIdentityDisabled(disabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disableSessionIdentity = disabled
}

func (c *Config) DebugEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.debug
}

func (c *Config) SetDebug(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.debug = enabled
}

func (c *Config) IsModelExposed(model string) bool {
	c.mu.RLock()
	policy := c.newModelsDefault
	excludes := append([]string(nil), c.excludeModels...)
	exposed := append([]string(nil), c.exposeModels...)
	catalog := c.catalog
	c.mu.RUnlock()
	if policy == NewModelsHide {
		return isModelIncludedWithCatalog(catalog, model, exposed)
	}
	return !isModelExcluded(model, excludes)
}

func (c *Config) SwitchNewModelsPolicy(target string, catalog []ModelInfo) {
	if target != NewModelsHide {
		target = NewModelsExpose
	}
	if c.NewModelsPolicy() == target {
		return
	}
	known := make(map[string]bool, len(catalog))
	for _, m := range catalog {
		known[m.ID] = true
	}
	if target == NewModelsHide {
		nextExposed := make([]string, 0, len(catalog))
		seen := make(map[string]bool, len(catalog))
		for _, m := range catalog {
			if c.IsModelExposed(m.ID) && !seen[m.ID] {
				nextExposed = append(nextExposed, m.ID)
				seen[m.ID] = true
			}
		}
		for _, e := range c.Exposed() {
			if !known[e] && !seen[e] {
				nextExposed = append(nextExposed, e)
				seen[e] = true
			}
		}
		c.mu.Lock()
		c.exposeModels = nextExposed
		c.newModelsDefault = NewModelsHide
		c.mu.Unlock()
		return
	}

	nextExcludes := make([]string, 0, len(catalog))
	seen := make(map[string]bool, len(catalog))
	for _, m := range catalog {
		if !c.IsModelExposed(m.ID) && !seen[m.ID] {
			nextExcludes = append(nextExcludes, m.ID)
			seen[m.ID] = true
		}
	}
	for _, e := range c.Excludes() {
		if known[e] || seen[e] {
			continue
		}
		matchesCatalog := false
		for id := range known {
			if isModelExcluded(id, []string{e}) {
				matchesCatalog = true
				break
			}
		}
		if !matchesCatalog {
			nextExcludes = append(nextExcludes, e)
			seen[e] = true
		}
	}
	c.mu.Lock()
	c.excludeModels = nextExcludes
	c.newModelsDefault = NewModelsExpose
	c.mu.Unlock()
}

func (c *Config) UpstreamBaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.baseURL == "" {
		return DefaultBaseURL
	}
	return c.baseURL
}

func (c *Config) SetUpstreamBaseURL(raw string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.baseURL = strings.TrimRight(strings.TrimSpace(raw), "/")
}

func (c *Config) ZDRMode() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if mode, ok := normalizeGlobalZDRMode(c.zdr); ok {
		return mode
	}
	return ZDROff
}

func (c *Config) SetZDRMode(mode string) {
	norm, ok := normalizeGlobalZDRMode(mode)
	if !ok {
		norm = ZDROff
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.zdr = norm
}

func normalizeGlobalMoatCreditsMode(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", MoatCreditsPassthrough:
		return MoatCreditsPassthrough, true
	case MoatCreditsOn, "true":
		return MoatCreditsOn, true
	case MoatCreditsOff, "false":
		return MoatCreditsOff, true
	default:
		return "", false
	}
}

func normalizeMoatCreditsMode(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", MoatCreditsInherit:
		return MoatCreditsInherit, true
	case MoatCreditsOn:
		return MoatCreditsOn, true
	case MoatCreditsOff:
		return MoatCreditsOff, true
	default:
		return "", false
	}
}

func (c *Config) MoatCreditsMode() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if mode, ok := normalizeGlobalMoatCreditsMode(c.moatCredits); ok {
		return mode
	}
	return MoatCreditsPassthrough
}

func (c *Config) SetMoatCreditsMode(mode string) {
	norm, ok := normalizeGlobalMoatCreditsMode(mode)
	if !ok {
		norm = MoatCreditsPassthrough
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if norm == MoatCreditsPassthrough {
		c.moatCredits = ""
	} else {
		c.moatCredits = norm
	}
}

func normalizeExcludeModels(list []string) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}
