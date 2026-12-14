package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// StaticFallbackModels provides curated baseline catalogs for International and CN
// accounts when live /v3/config discovery has not yet run or is unreachable.
func StaticFallbackModels() []ModelInfo {
	return []ModelInfo{
		// International catalog
		{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Vendor: "Anthropic", Region: RegionIntl, ContextWindow: 200000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "max"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Vendor: "Anthropic", Region: RegionIntl, ContextWindow: 200000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "max"}, DefaultEffort: "high", SupportsImages: true, SupportsTools: true},
		{ID: "claude-sonnet-4-5", Name: "Claude Sonnet 4.5", Vendor: "Anthropic", Region: RegionIntl, ContextWindow: 200000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "claude-opus-4-5", Name: "Claude Opus 4.5", Vendor: "Anthropic", Region: RegionIntl, ContextWindow: 200000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "high", SupportsImages: true, SupportsTools: true},
		{ID: "gpt-5.4", Name: "GPT-5.4", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gpt-5.3-codex", Name: "GPT-5.3 Codex", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high", SupportsImages: true, SupportsTools: true},
		{ID: "gpt-5.2", Name: "GPT-5.2", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gemini-3-pro", Name: "Gemini 3 Pro", Vendor: "Google", Region: RegionIntl, ContextWindow: 1000000, MaxOutputTokens: 65536, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Vendor: "Google", Region: RegionIntl, ContextWindow: 1000000, MaxOutputTokens: 65536, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		// Shared / China catalog
		{ID: "deepseek-v3.2", Name: "DeepSeek V3.2", Vendor: "DeepSeek", Region: "both", ContextWindow: 128000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "deepseek-r1", Name: "DeepSeek R1", Vendor: "DeepSeek", Region: "both", ContextWindow: 128000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "high", SupportsImages: false, SupportsTools: true},
		{ID: "glm-4.7", Name: "GLM 4.7", Vendor: "Zhipu", Region: "both", ContextWindow: 200000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "kimi-k2.5", Name: "Kimi K2.5", Vendor: "Moonshot", Region: "both", ContextWindow: 256000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "qwen3-coder", Name: "Qwen3 Coder", Vendor: "Alibaba", Region: RegionCN, ContextWindow: 256000, MaxOutputTokens: 32000, SupportsReasoning: false, SupportsImages: false, SupportsTools: true},
		{ID: "hunyuan-turbos", Name: "Hunyuan TurboS", Vendor: "Tencent", Region: RegionCN, ContextWindow: 128000, MaxOutputTokens: 16000, SupportsReasoning: false, SupportsImages: false, SupportsTools: true, IsFree: true},
		{ID: "hunyuan-t1", Name: "Hunyuan T1", Vendor: "Tencent", Region: RegionCN, ContextWindow: 128000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "minimax-m2.5", Name: "MiniMax M2.5", Vendor: "MiniMax", Region: RegionCN, ContextWindow: 200000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
	}
}

// CatalogStore holds discovered + fallback CodeBuddy models.
type CatalogStore struct {
	mu               sync.RWMutex
	client           *http.Client
	clientForAccount func(Account) *http.Client
	models           []ModelInfo
	byID             map[string]ModelInfo
	lastRefresh      time.Time
	lastError        string
	dynamicCount     int
}

func NewCatalogStore(client *http.Client) *CatalogStore {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	cs := &CatalogStore{
		client: client,
		byID:   make(map[string]ModelInfo),
	}
	cs.setModelsLocked(StaticFallbackModels(), 0)
	return cs
}

func (c *CatalogStore) setModelsLocked(list []ModelInfo, dynamicCount int) {
	sort.Slice(list, func(i, j int) bool {
		return list[i].ID < list[j].ID
	})
	c.models = list
	c.byID = make(map[string]ModelInfo, len(list))
	for _, m := range list {
		c.byID[m.ID] = m
	}
	c.dynamicCount = dynamicCount
}

func (c *CatalogStore) SetHTTPClient(client *http.Client) {
	if client == nil {
		return
	}
	c.mu.Lock()
	c.client = client
	c.mu.Unlock()
}

func (c *CatalogStore) SetAccountClientResolver(fn func(Account) *http.Client) {
	c.mu.Lock()
	c.clientForAccount = fn
	c.mu.Unlock()
}

func (c *CatalogStore) httpClientForAccount(acct Account) *http.Client {
	c.mu.RLock()
	resolver := c.clientForAccount
	cl := c.client
	c.mu.RUnlock()
	if resolver != nil {
		if resolved := resolver(acct); resolved != nil {
			return resolved
		}
	}
	if cl == nil {
		return &http.Client{Timeout: 15 * time.Second}
	}
	return cl
}

func (c *CatalogStore) Get() []ModelInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ModelInfo, len(c.models))
	copy(out, c.models)
	return out
}

func (c *CatalogStore) Lookup(modelID string) (*ModelInfo, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	known := make(map[string]bool, len(c.byID))
	for id := range c.byID {
		known[id] = true
	}
	base, effort := SplitModelEffortSuffix(modelID, known)
	if m, ok := c.byID[base]; ok {
		cp := m
		return &cp, effort
	}
	return nil, effort
}

func (c *CatalogStore) LastError() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastError
}

func (c *CatalogStore) DynamicCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.dynamicCount
}

type catalogHTTPStatusError struct {
	status int
}

func (e catalogHTTPStatusError) Error() string {
	return fmt.Sprintf("model discovery returned HTTP %d", e.status)
}

// FetchForAccount queries CodeBuddy's /v3/config (falling back to /console/enterprises/<scope>/models).
func (c *CatalogStore) FetchForAccount(ctx context.Context, acct Account) ([]ModelInfo, error) {
	baseURL := ChatBaseURL(acct)
	token := strings.TrimSpace(acct.AccessToken)
	if acct.AuthKind == AuthKindAPIKey {
		token = strings.TrimSpace(acct.APIKey)
	}
	if token == "" {
		return nil, fmt.Errorf("account %s has no usable token", acct.ID)
	}

	doReq := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Product", "SaaS")
		req.Header.Set("X-Domain", AccountDomain(acct))
		if acct.UserID != "" {
			req.Header.Set("X-User-Id", acct.UserID)
		}
		if acct.EnterpriseID != "" {
			req.Header.Set("X-Enterprise-Id", acct.EnterpriseID)
		}
		tenantID := firstNonEmpty(acct.TenantID, acct.EnterpriseID)
		if tenantID != "" {
			req.Header.Set("X-Tenant-Id", tenantID)
		}
		if acct.AuthKind == AuthKindAPIKey {
			req.Header.Set("X-API-Key", token)
		}
		return c.httpClientForAccount(acct).Do(req)
	}

	resp, err := doReq("/v3/config")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		_ = resp.Body.Close()
		scope := firstNonEmpty(acct.EnterpriseID, "personal")
		resp, err = doReq("/console/enterprises/" + url.PathEscape(scope) + "/models")
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, catalogHTTPStatusError{status: resp.StatusCode}
	}

	var payload struct {
		Code int `json:"code"`
		Data struct {
			Agents []struct {
				Name   string   `json:"name"`
				Models []string `json:"models"`
			} `json:"agents"`
			Models []struct {
				ID                string   `json:"id"`
				Name              string   `json:"name"`
				Vendor            string   `json:"vendor"`
				Disabled          bool     `json:"disabled"`
				MaxOutputTokens   int      `json:"maxOutputTokens"`
				SupportsImages    bool     `json:"supportsImages"`
				SupportsReasoning bool     `json:"supportsReasoning"`
				SupportsToolCall  bool     `json:"supportsToolCall"`
				Tags              []string `json:"tags"`
				ContextWindow     *struct {
					DefaultLength int `json:"defaultLength"`
				} `json:"contextWindow"`
				Reasoning *struct {
					Effort           string   `json:"effort"`
					SupportedEfforts []string `json:"supportedEfforts"`
				} `json:"reasoning"`
			} `json:"models"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode model discovery response: %w", err)
	}
	if payload.Code != 0 {
		return nil, fmt.Errorf("model discovery returned code %d", payload.Code)
	}

	cliSet := map[string]bool{}
	for _, agent := range payload.Data.Agents {
		if strings.EqualFold(agent.Name, "cli") {
			for _, id := range agent.Models {
				if trimmed := strings.TrimSpace(id); trimmed != "" {
					cliSet[trimmed] = true
				}
			}
		}
	}

	discovered := make([]ModelInfo, 0, len(payload.Data.Models))
	seen := map[string]bool{}
	for _, entry := range payload.Data.Models {
		id := strings.TrimSpace(entry.ID)
		if id == "" || entry.Disabled || seen[id] {
			continue
		}
		// Skip image-only models since CodeBuddy integration is coding-agent text/tools only.
		if isImageOnlyTags(entry.Tags) {
			continue
		}
		if len(cliSet) > 0 && !cliSet[id] {
			continue
		}
		seen[id] = true
		m := ModelInfo{
			ID:                id,
			Name:              firstNonEmpty(entry.Name, id),
			Vendor:            strings.TrimSpace(entry.Vendor),
			Region:            acct.Region,
			MaxOutputTokens:   entry.MaxOutputTokens,
			SupportsImages:    entry.SupportsImages,
			SupportsReasoning: entry.SupportsReasoning,
			SupportsTools:     entry.SupportsToolCall,
		}
		if entry.ContextWindow != nil && entry.ContextWindow.DefaultLength > 0 {
			m.ContextWindow = entry.ContextWindow.DefaultLength
		}
		if entry.Reasoning != nil {
			m.DefaultEffort = strings.TrimSpace(entry.Reasoning.Effort)
			if len(entry.Reasoning.SupportedEfforts) > 0 {
				m.SupportedEfforts = append([]string(nil), entry.Reasoning.SupportedEfforts...)
				m.SupportsReasoning = true
			}
		}
		for _, tag := range entry.Tags {
			lower := strings.ToLower(strings.TrimSpace(tag))
			if strings.Contains(lower, ":free") || strings.Contains(lower, "\u514d\u8d39") {
				m.IsFree = true
			}
			if strings.Contains(lower, ":enterprise") || strings.Contains(lower, "\u4f01\u4e1a\u7248") {
				m.IsEnterprise = true
			}
		}
		discovered = append(discovered, m)
	}
	return discovered, nil
}

func isImageOnlyTags(tags []string) bool {
	for _, tag := range tags {
		lower := strings.ToLower(strings.TrimSpace(tag))
		if lower == "text-to-image" || lower == "image-generation" {
			return true
		}
	}
	return false
}

// Refresh queries one active account per region and merges discovered models with fallback.
func (c *CatalogStore) Refresh(ctx context.Context, accounts []Account) (int, error) {
	byRegion := map[string]Account{}
	for _, a := range accounts {
		if !a.Enabled {
			continue
		}
		if _, exists := byRegion[a.Region]; !exists {
			byRegion[a.Region] = a
		}
	}
	if len(byRegion) == 0 {
		return len(c.Get()), nil
	}

	merged := map[string]ModelInfo{}
	var lastErr error
	dynamicTotal := 0
	for region, acct := range byRegion {
		list, err := c.FetchForAccount(ctx, acct)
		if err != nil {
			lastErr = err
			continue
		}
		dynamicTotal += len(list)
		for _, m := range list {
			if existing, ok := merged[m.ID]; ok {
				if existing.Region != region {
					existing.Region = "both"
					merged[m.ID] = existing
				}
			} else {
				merged[m.ID] = m
			}
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if dynamicTotal == 0 {
		if lastErr != nil {
			c.lastError = lastErr.Error()
		}
		return len(c.models), lastErr
	}
	c.lastError = ""
	c.lastRefresh = time.Now().UTC()

	out := make([]ModelInfo, 0, len(merged))
	for _, m := range merged {
		out = append(out, m)
	}
	c.setModelsLocked(out, dynamicTotal)
	return len(out), nil
}

// IsModelExposed evaluates exclude_models / expose_models according to new_models_default.
func IsModelExposed(modelID string, cfg PersistedConfig) bool {
	if cfg.NewModelsDefault == NewModelsHide {
		for _, id := range cfg.ExposeModels {
			if strings.EqualFold(strings.TrimSpace(id), modelID) {
				return true
			}
		}
		return false
	}
	for _, id := range cfg.ExcludeModels {
		if strings.EqualFold(strings.TrimSpace(id), modelID) {
			return false
		}
	}
	return true
}
