package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StaticFallbackModels provides curated baseline catalogs for International and CN
// accounts when live /v3/config or /console/enterprises/<scope>/models discovery has not yet run.
func StaticFallbackModels() []ModelInfo {
	return []ModelInfo{
		// International catalog (modern + compatible baselines)
		{ID: "gpt-6.2-astra", Name: "GPT-6.2 Astra", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gpt-6.2-sol", Name: "GPT-6.2 Sol", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gpt-6.1-terra", Name: "GPT-6.1 Terra", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high", SupportsImages: true, SupportsTools: true},
		{ID: "gpt-6-sol", Name: "GPT-6 Sol", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen", Vendor: "Google", Region: RegionIntl, ContextWindow: 1000000, MaxOutputTokens: 65536, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gemini-4-argon", Name: "Gemini 4 Argon", Vendor: "Google", Region: RegionIntl, ContextWindow: 1000000, MaxOutputTokens: 65536, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash", Vendor: "Google", Region: RegionIntl, ContextWindow: 1000000, MaxOutputTokens: 65536, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "grok-4.7", Name: "Grok 4.7", Vendor: "xAI", Region: RegionIntl, ContextWindow: 256000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Vendor: "Anthropic", Region: RegionIntl, ContextWindow: 200000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "max"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Vendor: "Anthropic", Region: RegionIntl, ContextWindow: 200000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "max"}, DefaultEffort: "high", SupportsImages: true, SupportsTools: true},
		{ID: "gpt-5.4", Name: "GPT-5.4", Vendor: "OpenAI", Region: RegionIntl, ContextWindow: 400000, MaxOutputTokens: 128000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		// Shared / China catalog
		{ID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", Vendor: "DeepSeek", Region: "both", ContextWindow: 256000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "glm-5.4", Name: "GLM 5.4", Vendor: "Zhipu", Region: "both", ContextWindow: 256000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "glm-5.3-flash", Name: "GLM 5.3 Flash", Vendor: "Zhipu", Region: "both", ContextWindow: 256000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "kimi-k3.1-pro", Name: "Kimi K3.1 Pro", Vendor: "Moonshot", Region: "both", ContextWindow: 256000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: true, SupportsTools: true},
		{ID: "minimax-m4", Name: "MiniMax M4", Vendor: "MiniMax", Region: "both", ContextWindow: 256000, MaxOutputTokens: 64000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "step-5", Name: "Step 5", Vendor: "StepFun", Region: "both", ContextWindow: 256000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "hy4std", Name: "Hunyuan 4", Vendor: "Tencent", Region: RegionCN, ContextWindow: 256000, MaxOutputTokens: 32000, SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", SupportsImages: false, SupportsTools: true},
		{ID: "hy4flash-free", Name: "Hunyuan 4 Flash", Vendor: "Tencent", Region: RegionCN, ContextWindow: 128000, MaxOutputTokens: 32000, SupportsReasoning: false, SupportsImages: false, SupportsTools: true, IsFree: true},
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

// FetchForAccount queries CodeBuddy's /v3/config and /console/enterprises/<scope>/models
// using proper CLI/WorkBuddy headers and merges the discovered model catalogs.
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
		applyCatalogHeaders(req.Header, acct, token)
		return c.httpClientForAccount(acct).Do(req)
	}

	fetchEndpoint := func(path string) ([]ModelInfo, int, error) {
		resp, err := doReq(path)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return nil, resp.StatusCode, catalogHTTPStatusError{status: resp.StatusCode}
		}
		discovered, err := decodeCatalogModels(io.LimitReader(resp.Body, 4<<20), acct.Region)
		if err != nil {
			return nil, resp.StatusCode, err
		}
		return discovered, resp.StatusCode, nil
	}

	primaryModels, primaryStatus, primaryErr := fetchEndpoint("/v3/config")
	if primaryStatus == http.StatusUnauthorized {
		return nil, primaryErr
	}

	scope := firstNonEmpty(acct.EnterpriseID, "personal")
	enterpriseModels, enterpriseStatus, enterpriseErr := fetchEndpoint("/console/enterprises/" + url.PathEscape(scope) + "/models")
	if enterpriseStatus == http.StatusUnauthorized && len(primaryModels) == 0 {
		return nil, enterpriseErr
	}

	merged := mergeCatalogModelLists(primaryModels, enterpriseModels)
	if len(merged) > 0 {
		return merged, nil
	}
	if primaryErr != nil && enterpriseErr != nil {
		return nil, enterpriseErr
	}
	if primaryErr != nil {
		return nil, primaryErr
	}
	if enterpriseErr != nil {
		return nil, enterpriseErr
	}
	return merged, nil
}

func applyCatalogHeaders(h http.Header, acct Account, token string) {
	domain := AccountDomain(acct)
	origin := "https://" + domain

	h.Set("Accept", "application/json")
	h.Set("Authorization", "Bearer "+token)
	h.Set("X-Product", "SaaS")
	h.Set("X-Domain", domain)
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("Origin", origin)
	h.Set("Referer", origin+"/")

	isWorkBuddy := acct.AuthKind == AuthKindAPIKey || strings.Contains(domain, "workbuddy")
	if isWorkBuddy {
		product := "WorkBuddy"
		if NormalizeRegion(acct.Region) == RegionIntl {
			product = "workbuddy-ai"
		}
		h.Set("User-Agent", fmt.Sprintf("WorkBuddy/%s %s/%s CLI/%s", WorkBuddyVersion, product, WorkBuddyVersion, CodeBuddyCLIVersion))
		h.Set("X-IDE-Type", "WorkBuddy")
		h.Set("X-IDE-Name", "WorkBuddy")
		h.Set("X-IDE-Version", WorkBuddyVersion)
		if acct.AuthKind == AuthKindAPIKey {
			h.Set("X-API-Key", token)
		}
	} else {
		h.Set("User-Agent", CodeBuddyUserAgent)
		h.Set("X-IDE-Name", "CLI")
		h.Set("X-IDE-Type", "CLI")
		h.Set("X-IDE-Version", CodeBuddyCLIVersion)
		h.Set("X-Product-Version", CodeBuddyCLIVersion)
		h.Set("X-Client-Platform", "web")
	}

	if acct.UserID != "" {
		h.Set("X-User-Id", acct.UserID)
	}
	if acct.EnterpriseID != "" {
		h.Set("X-Enterprise-Id", acct.EnterpriseID)
	}
	tenantID := firstNonEmpty(acct.TenantID, acct.EnterpriseID)
	if tenantID != "" {
		h.Set("X-Tenant-Id", tenantID)
	}
}

type rawCatalogModel struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Vendor            string   `json:"vendor"`
	IconID            string   `json:"iconId"`
	Credits           string   `json:"credits"`
	Disabled          bool     `json:"disabled"`
	MaxInputTokens    int      `json:"maxInputTokens"`
	MaxAllowedSize    int      `json:"maxAllowedSize"`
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
		DefaultEffort    string   `json:"defaultEffort"`
		SupportedEfforts []string `json:"supportedEfforts"`
	} `json:"reasoning"`
}

type rawCatalogPromotion struct {
	Enabled  bool     `json:"enabled"`
	ModelIDs []string `json:"modelIds"`
	Discount *struct {
		DiscountedCredits string   `json:"discountedCredits"`
		Factor            *float64 `json:"factor"`
	} `json:"discount"`
	Schedule *struct {
		ValidFrom  string `json:"validFrom"`
		ValidUntil string `json:"validUntil"`
	} `json:"schedule"`
}

func isZeroCredits(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return false
	}
	if s == "free" {
		return true
	}
	s = strings.TrimPrefix(s, "x")
	s = strings.TrimSuffix(s, "x")
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	v, err := strconv.ParseFloat(s, 64)
	return err == nil && v == 0
}

func isPromotionActiveAt(p rawCatalogPromotion, now time.Time) bool {
	if !p.Enabled || p.Discount == nil {
		return false
	}
	isZero := (p.Discount.Factor != nil && *p.Discount.Factor == 0) || isZeroCredits(p.Discount.DiscountedCredits)
	if !isZero {
		return false
	}
	if p.Schedule != nil {
		if raw := strings.TrimSpace(p.Schedule.ValidFrom); raw != "" {
			if from, err := time.Parse(time.RFC3339, raw); err == nil && now.Before(from) {
				return false
			}
		}
		if raw := strings.TrimSpace(p.Schedule.ValidUntil); raw != "" {
			if until, err := time.Parse(time.RFC3339, raw); err == nil && !now.Before(until) {
				return false
			}
		}
	}
	return true
}

func decodeCatalogModels(r io.Reader, region string) ([]ModelInfo, error) {
	var payload struct {
		Code int `json:"code"`
		Data struct {
			Agents []struct {
				Name   string   `json:"name"`
				Models []string `json:"models"`
			} `json:"agents"`
			ModelPromotions []rawCatalogPromotion `json:"modelPromotions"`
			Models          []rawCatalogModel     `json:"models"`
		} `json:"data"`
		Models []rawCatalogModel `json:"models"`
	}
	if err := json.NewDecoder(r).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode model discovery response: %w", err)
	}
	if payload.Code != 0 {
		return nil, fmt.Errorf("model discovery returned code %d", payload.Code)
	}

	rawModels := payload.Data.Models
	if len(rawModels) == 0 && len(payload.Models) > 0 {
		rawModels = payload.Models
	}

	now := time.Now().UTC()
	promoFreeSet := map[string]bool{}
	for _, promo := range payload.Data.ModelPromotions {
		if !isPromotionActiveAt(promo, now) {
			continue
		}
		for _, id := range promo.ModelIDs {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				promoFreeSet[trimmed] = true
			}
		}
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

	discovered := make([]ModelInfo, 0, len(rawModels))
	seen := map[string]bool{}
	for _, entry := range rawModels {
		id := strings.TrimSpace(entry.ID)
		if id == "" || entry.Disabled || seen[id] {
			continue
		}
		// Skip media-only generation models since CodeBuddy integration is coding-agent text/tools only.
		if isMediaOnlyTags(entry.Tags) {
			continue
		}
		if len(cliSet) > 0 && !cliSet[id] {
			continue
		}
		seen[id] = true
		m := ModelInfo{
			ID:                id,
			Name:              firstNonEmpty(entry.Name, id),
			Vendor:            normalizeCodeBuddyVendor(entry.Vendor, entry.IconID, id, entry.Name),
			Region:            region,
			MaxOutputTokens:   entry.MaxOutputTokens,
			SupportsImages:    entry.SupportsImages,
			SupportsReasoning: entry.SupportsReasoning,
			SupportsTools:     entry.SupportsToolCall,
			IsFree:            promoFreeSet[id] || isZeroCredits(entry.Credits) || strings.HasSuffix(strings.ToLower(id), "-free"),
		}
		if entry.ContextWindow != nil && entry.ContextWindow.DefaultLength > 0 {
			m.ContextWindow = entry.ContextWindow.DefaultLength
		} else if entry.MaxInputTokens > 0 {
			m.ContextWindow = entry.MaxInputTokens
		} else if entry.MaxAllowedSize > 0 {
			m.ContextWindow = entry.MaxAllowedSize
		}
		sanitizeCatalogTokenLimits(&m)
		if entry.Reasoning != nil {
			m.DefaultEffort = firstNonEmpty(strings.TrimSpace(entry.Reasoning.DefaultEffort), strings.TrimSpace(entry.Reasoning.Effort))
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

func mergeCatalogModelLists(primary, secondary []ModelInfo) []ModelInfo {
	if len(primary) == 0 {
		return secondary
	}
	if len(secondary) == 0 {
		return primary
	}
	out := make([]ModelInfo, 0, len(primary)+len(secondary))
	indexByID := make(map[string]int, len(primary)+len(secondary))
	upsert := func(m ModelInfo) {
		if idx, exists := indexByID[m.ID]; exists {
			out[idx] = mergeModelInfo(out[idx], m)
			return
		}
		indexByID[m.ID] = len(out)
		out = append(out, m)
	}
	for _, m := range primary {
		upsert(m)
	}
	for _, m := range secondary {
		upsert(m)
	}
	return out
}

func sanitizeCatalogTokenLimits(m *ModelInfo) {
	if m != nil && m.ContextWindow > 0 && m.MaxOutputTokens >= m.ContextWindow {
		m.MaxOutputTokens = 0
	}
}

func mergeModelInfo(base, incoming ModelInfo) ModelInfo {
	if base.Name == "" || base.Name == base.ID {
		base.Name = firstNonEmpty(incoming.Name, base.Name)
	}
	if base.Vendor == "" {
		base.Vendor = incoming.Vendor
	}
	if incoming.ContextWindow > base.ContextWindow {
		base.ContextWindow = incoming.ContextWindow
	}
	sanitizeCatalogTokenLimits(&base)
	if incoming.MaxOutputTokens > base.MaxOutputTokens && (base.ContextWindow == 0 || incoming.MaxOutputTokens < base.ContextWindow) {
		base.MaxOutputTokens = incoming.MaxOutputTokens
	}
	sanitizeCatalogTokenLimits(&base)
	if len(incoming.SupportedEfforts) > len(base.SupportedEfforts) {
		base.SupportedEfforts = append([]string(nil), incoming.SupportedEfforts...)
	}
	if base.DefaultEffort == "" {
		base.DefaultEffort = incoming.DefaultEffort
	}
	base.SupportsReasoning = base.SupportsReasoning || incoming.SupportsReasoning
	base.SupportsImages = base.SupportsImages || incoming.SupportsImages
	base.SupportsTools = base.SupportsTools || incoming.SupportsTools
	base.IsFree = base.IsFree || incoming.IsFree
	base.IsEnterprise = base.IsEnterprise || incoming.IsEnterprise
	if base.Region != "" && incoming.Region != "" && base.Region != incoming.Region {
		base.Region = "both"
	} else if base.Region == "" {
		base.Region = incoming.Region
	}
	return base
}

func normalizeCodeBuddyVendor(rawVendor, iconID, modelID, modelName string) string {
	trimmed := strings.TrimSpace(rawVendor)
	if len(trimmed) > 2 {
		return trimmed
	}
	for _, hint := range []string{iconID, modelID, modelName} {
		low := strings.ToLower(strings.TrimSpace(hint))
		if low == "" {
			continue
		}
		switch {
		case strings.Contains(low, "openai") || strings.HasPrefix(low, "gpt-") || strings.HasPrefix(low, "o1") || strings.HasPrefix(low, "o3") || strings.HasPrefix(low, "o4"):
			return "OpenAI"
		case strings.Contains(low, "gemini") || strings.Contains(low, "google"):
			return "Google"
		case strings.Contains(low, "claude") || strings.Contains(low, "anthropic"):
			return "Anthropic"
		case strings.Contains(low, "deepseek"):
			return "DeepSeek"
		case strings.Contains(low, "glm") || strings.Contains(low, "zhipu"):
			return "Zhipu"
		case strings.Contains(low, "kimi") || strings.Contains(low, "moonshot"):
			return "Moonshot"
		case strings.Contains(low, "minimax"):
			return "MiniMax"
		case strings.Contains(low, "grok") || strings.Contains(low, "xai"):
			return "xAI"
		case strings.Contains(low, "step-") || strings.HasPrefix(low, "step ") || strings.Contains(low, "stepfun"):
			return "StepFun"
		case strings.Contains(low, "qwen") || strings.Contains(low, "alibaba"):
			return "Alibaba"
		case strings.Contains(low, "hunyuan") || strings.HasPrefix(low, "hy3") || strings.HasPrefix(low, "hy4"):
			return "Tencent"
		case low == "auto" || low == "max-model" || low == "default-model" || low == "fast-model" || low == "balanced-model" || low == "primary-model":
			return "CodeBuddy"
		}
	}
	return trimmed
}

func isMediaOnlyTags(tags []string) bool {
	for _, tag := range tags {
		lower := strings.ToLower(strings.TrimSpace(tag))
		switch lower {
		case "text-to-image", "image-to-image", "image-generation",
			"text-to-video", "image-to-video", "video-generation":
			return true
		}
	}
	return false
}

// ApplyDiscoveredForRegion merges a freshly probed region model list directly into the live catalog.
func (c *CatalogStore) ApplyDiscoveredForRegion(region string, list []ModelInfo) {
	if len(list) == 0 {
		return
	}
	normRegion := NormalizeRegion(region)

	c.mu.Lock()
	defer c.mu.Unlock()

	merged := map[string]ModelInfo{}
	if c.dynamicCount > 0 {
		for _, existing := range c.models {
			if existing.Region == normRegion {
				continue
			}
			if existing.Region == "both" {
				if normRegion == RegionIntl {
					existing.Region = RegionCN
				} else {
					existing.Region = RegionIntl
				}
			}
			merged[existing.ID] = existing
		}
	}
	for _, m := range list {
		m.Region = normRegion
		if existing, ok := merged[m.ID]; ok {
			merged[m.ID] = mergeModelInfo(existing, m)
		} else {
			merged[m.ID] = m
		}
	}
	out := make([]ModelInfo, 0, len(merged))
	for _, m := range merged {
		out = append(out, m)
	}
	c.lastError = ""
	c.lastRefresh = time.Now().UTC()
	c.setModelsLocked(out, len(out))
}

// Refresh queries active accounts per region (failing over across accounts within each region)
// and updates the live model catalog.
func (c *CatalogStore) Refresh(ctx context.Context, accounts []Account) (int, error) {
	return c.RefreshWithAccountFetch(ctx, accounts, c.FetchForAccount)
}

// RefreshWithAccountFetch runs multi-account per-region catalog discovery using a caller-provided fetch hook.
func (c *CatalogStore) RefreshWithAccountFetch(
	ctx context.Context,
	accounts []Account,
	fetchFn func(context.Context, Account) ([]ModelInfo, error),
) (int, error) {
	if fetchFn == nil {
		fetchFn = c.FetchForAccount
	}
	byRegion := map[string][]Account{}
	regionOrder := make([]string, 0, 2)
	for _, a := range accounts {
		if !a.Enabled {
			continue
		}
		region := NormalizeRegion(a.Region)
		if _, exists := byRegion[region]; !exists {
			regionOrder = append(regionOrder, region)
		}
		byRegion[region] = append(byRegion[region], a)
	}
	if len(byRegion) == 0 {
		return len(c.Get()), nil
	}

	merged := map[string]ModelInfo{}
	var lastErr error
	dynamicTotal := 0
	for _, region := range regionOrder {
		candidates := byRegion[region]
		var regionErr error
		regionSucceeded := false
		for _, acct := range candidates {
			list, err := fetchFn(ctx, acct)
			if err != nil {
				regionErr = err
				continue
			}
			if len(list) == 0 {
				continue
			}
			regionSucceeded = true
			dynamicTotal += len(list)
			for _, m := range list {
				m.Region = region
				if existing, ok := merged[m.ID]; ok {
					merged[m.ID] = mergeModelInfo(existing, m)
				} else {
					merged[m.ID] = m
				}
			}
			break
		}
		if !regionSucceeded && regionErr != nil {
			lastErr = regionErr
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
	if lastErr != nil {
		c.lastError = lastErr.Error()
	} else {
		c.lastError = ""
	}
	c.lastRefresh = time.Now().UTC()

	out := make([]ModelInfo, 0, len(merged))
	for _, m := range merged {
		out = append(out, m)
	}
	c.setModelsLocked(out, len(out))
	return len(out), lastErr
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
