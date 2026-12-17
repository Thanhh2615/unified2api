package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// CatalogStore holds the cached upstream model catalog and ETag state for one Runtime instance.
type CatalogStore struct {
	mu      sync.RWMutex
	models  []ModelInfo
	etag    string
	baseURL string
	lastErr string
	client  *http.Client
	logf    func(format string, args ...any)
}

func NewCatalogStore(client *http.Client, logf func(format string, args ...any)) *CatalogStore {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &CatalogStore{
		client: client,
		logf:   logf,
	}
}

func cloneModelInfo(m ModelInfo) ModelInfo {
	out := m
	if m.Aliases != nil {
		out.Aliases = append([]string(nil), m.Aliases...)
	}
	if m.InputModalities != nil {
		out.InputModalities = append([]string(nil), m.InputModalities...)
	}
	if m.ReasoningEfforts != nil {
		out.ReasoningEfforts = append([]string(nil), m.ReasoningEfforts...)
	}
	if m.ZDR != nil {
		zdr := *m.ZDR
		out.ZDR = &zdr
	}
	if m.MinimumPlan != nil {
		plan := *m.MinimumPlan
		out.MinimumPlan = &plan
	}
	return out
}

func cloneModelCatalog(models []ModelInfo) []ModelInfo {
	if models == nil {
		return nil
	}
	out := make([]ModelInfo, len(models))
	for i, m := range models {
		out[i] = cloneModelInfo(m)
	}
	return out
}

func (s *CatalogStore) Get() []ModelInfo {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneModelCatalog(s.models)
}

func (s *CatalogStore) Set(models []ModelInfo) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models = cloneModelCatalog(models)
	s.etag = ""
	s.baseURL = ""
	s.lastErr = ""
}

func (s *CatalogStore) update(models []ModelInfo, etag, baseURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models = cloneModelCatalog(models)
	s.etag = etag
	s.baseURL = baseURL
	s.lastErr = ""
}

func (s *CatalogStore) setError(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = err.Error()
}

// LastError returns the most recent catalog fetch error, if any.
func (s *CatalogStore) LastError() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastErr
}

// Lookup finds a catalog model by exact ID, alias, or unprefixed /id suffix.
func (s *CatalogStore) Lookup(id string) (ModelInfo, bool) {
	id = strings.TrimSpace(id)
	if id == "" || s == nil {
		return ModelInfo{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, m := range s.models {
		if m.ID == id {
			return cloneModelInfo(m), true
		}
	}
	for _, m := range s.models {
		for _, a := range m.Aliases {
			if a == id {
				return cloneModelInfo(m), true
			}
		}
	}
	if !strings.Contains(id, "/") {
		suffix := "/" + id
		for _, m := range s.models {
			if strings.HasSuffix(m.ID, suffix) {
				return cloneModelInfo(m), true
			}
		}
		for _, m := range s.models {
			for _, a := range m.Aliases {
				if strings.HasSuffix(a, suffix) {
					return cloneModelInfo(m), true
				}
			}
		}
	}
	return ModelInfo{}, false
}

// ResolveCanonical resolves an ID or alias to its canonical catalog ID,
// preserving unprefixed catalog IDs and inferring vendor prefixes only when
// absent from the catalog.
func (s *CatalogStore) ResolveCanonical(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if m, ok := s.Lookup(id); ok {
		return m.ID
	}
	if strings.Contains(id, "/") {
		return id
	}
	switch {
	case strings.HasPrefix(id, "gemini-"):
		return "google/" + id
	case strings.HasPrefix(id, "claude-"):
		return "anthropic/" + id
	case strings.HasPrefix(id, "gpt-"):
		return "openai/" + id
	default:
		return id
	}
}

func (s *CatalogStore) AvailableIDs() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.models))
	for _, m := range s.models {
		out = append(out, m.ID)
	}
	return out
}

func modelInfoFromProvider(m CCProviderModel) ModelInfo {
	out := ModelInfo{
		ID:               m.ID,
		Object:           "model",
		Created:          1700000000,
		OwnedBy:          "commandcode",
		ContextWindow:    m.ContextLength,
		Name:             m.Name,
		Aliases:          append([]string(nil), m.Aliases...),
		Hidden:           m.Hidden,
		MaxOutputTokens:  m.MaxOutputTokens,
		InputModalities:  append([]string(nil), m.InputModalities...),
		ReasoningEfforts: append([]string(nil), m.ReasoningEfforts...),
		Category:         m.Category,
		MinimumPlanSet:   m.MinimumPlanSet,
	}
	if out.ContextWindow > 0 && out.MaxOutputTokens >= out.ContextWindow {
		out.MaxOutputTokens = 0
	}
	if m.ZDR != nil {
		zdr := *m.ZDR
		out.ZDR = &zdr
	}
	if m.MinimumPlan != nil {
		plan := *m.MinimumPlan
		out.MinimumPlan = &plan
	}
	return out
}

func doProviderModelsRequest(ctx context.Context, client *http.Client, targetURL, apiKey, etag string) (*http.Response, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, targetURL, err
	}
	setCCHeaders(req.Header, apiKey)
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	return resp, targetURL, err
}

// Fetch retrieves /provider/v1/models?view=client with ETag/304 support and legacy fallback.
func (s *CatalogStore) Fetch(ctx context.Context, baseURL, apiKey string) int {
	n, _ := s.fetchWithErr(ctx, baseURL, apiKey)
	return n
}

func (s *CatalogStore) fetchWithErr(ctx context.Context, baseURL, apiKey string) (int, error) {
	if s == nil {
		return 0, nil
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.RLock()
	etag := ""
	if s.baseURL == base && len(s.models) > 0 {
		etag = s.etag
	}
	s.mu.RUnlock()

	clientURL := base + "/provider/v1/models?view=client"
	resp, usedURL, err := doProviderModelsRequest(ctx, s.client, clientURL, apiKey, etag)
	if err != nil {
		s.setError(err)
		s.logf("[CmdCode] Fetch models failed: %v (keeping existing catalog)", err)
		return len(s.Get()), err
	}

	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		legacyURL := base + "/provider/v1/models"
		resp, usedURL, err = doProviderModelsRequest(ctx, s.client, legacyURL, apiKey, etag)
		if err != nil {
			s.setError(err)
			s.logf("[CmdCode] Fetch models fallback failed: %v (keeping existing catalog)", err)
			return len(s.Get()), err
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		s.mu.Lock()
		if s.baseURL == base {
			if newETag := strings.TrimSpace(resp.Header.Get("ETag")); newETag != "" {
				s.etag = newETag
			}
		}
		s.lastErr = ""
		s.mu.Unlock()
		return len(s.Get()), nil
	}

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		upErr := normalizeUpstreamError(resp.StatusCode, errBody, resp.Header)
		s.setError(upErr)
		logUpgradeRequired(s.logf, upErr)
		s.logf("[CmdCode] Fetch models unexpected status %d (keeping existing catalog)", resp.StatusCode)
		return len(s.Get()), upErr
	}

	var list CCProviderModelList
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		s.setError(err)
		s.logf("[CmdCode] Fetch models decode failed: %v (keeping existing catalog)", err)
		return len(s.Get()), err
	}

	items := list.Items()
	catalog := make([]ModelInfo, 0, len(items))
	for _, m := range items {
		catalog = append(catalog, modelInfoFromProvider(m))
	}
	newETag := strings.TrimSpace(resp.Header.Get("ETag"))
	s.update(catalog, newETag, base)
	s.logf("[CmdCode] Loaded %d models from %s", len(catalog), usedURL)
	return len(catalog), nil
}

func isModelExcluded(model string, excludes []string) bool {
	if len(excludes) == 0 {
		return false
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	candidates := []string{model}
	if idx := strings.LastIndex(model, "/"); idx >= 0 {
		candidates = append(candidates, strings.TrimSpace(model[idx+1:]))
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		for _, e := range excludes {
			e = strings.TrimSpace(e)
			if e == "" {
				continue
			}
			if strings.HasPrefix(c, e) {
				return true
			}
		}
	}
	return false
}

func isModelIncludedWithCatalog(catalog *CatalogStore, model string, allowed []string) bool {
	model = strings.TrimSpace(model)
	if model == "" || len(allowed) == 0 {
		return false
	}
	resolved := catalog.ResolveCanonical(model)
	info, hasInfo := catalog.Lookup(model)
	for _, a := range allowed {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if a == model || a == resolved {
			return true
		}
		if !strings.Contains(a, "/") && (strings.HasSuffix(model, "/"+a) || strings.HasSuffix(resolved, "/"+a)) {
			return true
		}
		if resolved != "" && catalog.ResolveCanonical(a) == resolved {
			return true
		}
		if hasInfo {
			for _, alias := range info.Aliases {
				if a == alias || (!strings.Contains(a, "/") && strings.HasSuffix(alias, "/"+a)) {
					return true
				}
			}
		}
	}
	return false
}
