package freekit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	ProviderGemini     = "gemini"
	ProviderOpenRouter = "openrouter"
	ProviderCloudflare = "cloudflare"
	ProviderNvidiaNIM  = "nvidia-nim"
)

// defaultSpecs seeds each provider's persisted defaults. DefaultFreeOnly is
// true for OpenRouter only: its catalog mixes ":free" and paid models, so the
// free-tier view must filter by default. Every other provider is free-only at
// the account level, so filtering there would hide models the key can use.
var defaultSpecs = map[string]ProviderSpec{
	ProviderOpenRouter: {
		ID:                    ProviderOpenRouter,
		DisplayName:           "OpenRouter",
		DefaultBaseURL:        "https://openrouter.ai/api/v1",
		DefaultFreeOnly:       true,
		DefaultRPM:            20,
		DefaultMaxConcurrency: 4,
		MaxBodyBytes:          DefaultMaxBodyBytes,
		KeylessModels:         true,
	},
	ProviderCloudflare: {
		ID:                    ProviderCloudflare,
		DisplayName:           "Cloudflare Workers AI",
		DefaultBaseURL:        "https://api.cloudflare.com/client/v4",
		DefaultFreeOnly:       false,
		DefaultRPM:            60,
		DefaultMaxConcurrency: 4,
		RequiresAccountID:     true,
		MaxBodyBytes:          DefaultMaxBodyBytes,
	},
	ProviderNvidiaNIM: {
		ID:                    ProviderNvidiaNIM,
		DisplayName:           "NVIDIA NIM",
		DefaultBaseURL:        "https://integrate.api.nvidia.com/v1",
		DefaultFreeOnly:       false,
		DefaultRPM:            40,
		DefaultMaxConcurrency: 6,
		MaxBodyBytes:          DefaultMaxBodyBytes,
		KeylessModels:         true,
	},
}

var defaultCatalogs = map[string][]ModelEntry{
	ProviderOpenRouter: {
		{
			ID: "nvidia/nemotron-3-ultra-550b-a55b:free", ProviderID: ProviderOpenRouter, Name: "NVIDIA Nemotron 3 Ultra 550B (Free)",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "20 RPM / 50 RPD (1000 RPD w/ $10+ credits)", SupportsReasoning: true, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "openrouter/free", ProviderID: ProviderOpenRouter, Name: "OpenRouter Free Router",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "20 RPM / 50 RPD (1000 RPD w/ $10+ credits)", SupportsReasoning: true, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "deepseek/deepseek-r1-0528:free", ProviderID: ProviderOpenRouter, Name: "DeepSeek R1 0528 (Free)",
			ContextWindow: 163840, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "20 RPM / 50 RPD (1000 RPD w/ $10+ credits)", SupportsReasoning: true, SupportsTools: false, Source: "catalog",
		},
		{
			ID: "deepseek/deepseek-chat-v3-0324:free", ProviderID: ProviderOpenRouter, Name: "DeepSeek V3 0324 (Free)",
			ContextWindow: 163840, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "20 RPM / 50 RPD (1000 RPD w/ $10+ credits)", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "qwen/qwen3-235b-a22b:free", ProviderID: ProviderOpenRouter, Name: "Qwen 3 235B A22B (Free)",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "20 RPM / 50 RPD (1000 RPD w/ $10+ credits)", SupportsReasoning: true, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "meta-llama/llama-3.3-70b-instruct:free", ProviderID: ProviderOpenRouter, Name: "Llama 3.3 70B Instruct (Free)",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "20 RPM / 50 RPD (1000 RPD w/ $10+ credits)", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
	},
	ProviderCloudflare: {
		{
			ID: "@cf/zai-org/glm-4.7-flash", ProviderID: ProviderCloudflare, Name: "GLM 4.7 Flash (Workers AI)",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "10,000 Neurons / day (free tier)", SupportsReasoning: true, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "@cf/meta/llama-3.3-70b-instruct-fp8-fast", ProviderID: ProviderCloudflare, Name: "Llama 3.3 70B FP8 Fast",
			ContextWindow: 24576, MaxOutput: 8192, Modalities: []string{"text"},
			Free: true, RateLimitHint: "10,000 Neurons / day (free tier)", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "@cf/meta/llama-3.1-8b-instruct-fast", ProviderID: ProviderCloudflare, Name: "Llama 3.1 8B Fast",
			ContextWindow: 128000, MaxOutput: 8192, Modalities: []string{"text"},
			Free: true, RateLimitHint: "10,000 Neurons / day (free tier)", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "@cf/qwen/qwen2.5-coder-32b-instruct", ProviderID: ProviderCloudflare, Name: "Qwen 2.5 Coder 32B",
			ContextWindow: 32768, MaxOutput: 8192, Modalities: []string{"text"},
			Free: true, RateLimitHint: "10,000 Neurons / day (free tier)", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "@cf/deepseek-ai/deepseek-r1-distill-qwen-32b", ProviderID: ProviderCloudflare, Name: "DeepSeek R1 Distill Qwen 32B",
			ContextWindow: 81920, MaxOutput: 8192, Modalities: []string{"text"},
			Free: true, RateLimitHint: "10,000 Neurons / day (free tier)", SupportsReasoning: true, SupportsTools: false, Source: "catalog",
		},
	},
	ProviderNvidiaNIM: {
		{
			ID: "nvidia/nemotron-3-ultra-550b-a55b", ProviderID: ProviderNvidiaNIM, Name: "NVIDIA Nemotron 3 Ultra 550B",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "40 RPM / 6 concurrent", SupportsReasoning: true, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "nvidia/llama-3.3-nemotron-super-49b-v1.5", ProviderID: ProviderNvidiaNIM, Name: "Llama 3.3 Nemotron Super 49B v1.5",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "40 RPM / 6 concurrent", SupportsReasoning: true, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "meta/llama-3.3-70b-instruct", ProviderID: ProviderNvidiaNIM, Name: "Meta Llama 3.3 70B Instruct",
			ContextWindow: 131072, MaxOutput: 8192, Modalities: []string{"text"},
			Free: true, RateLimitHint: "40 RPM / 6 concurrent", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "deepseek-ai/deepseek-r1", ProviderID: ProviderNvidiaNIM, Name: "DeepSeek R1 (NIM)",
			ContextWindow: 128000, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "40 RPM / 6 concurrent", SupportsReasoning: true, SupportsTools: false, Source: "catalog",
		},
		{
			ID: "qwen/qwen3-235b-a22b", ProviderID: ProviderNvidiaNIM, Name: "Qwen 3 235B A22B (NIM)",
			ContextWindow: 131072, MaxOutput: 16384, Modalities: []string{"text"},
			Free: true, RateLimitHint: "40 RPM / 6 concurrent", SupportsReasoning: true, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "meta/llama-3.1-70b-instruct", ProviderID: ProviderNvidiaNIM, Name: "Meta Llama 3.1 70B Instruct",
			ContextWindow: 131072, MaxOutput: 8192, Modalities: []string{"text"},
			Free: true, RateLimitHint: "40 RPM / 6 concurrent", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
		{
			ID: "nvidia/nemotron-4-340b-instruct", ProviderID: ProviderNvidiaNIM, Name: "NVIDIA Nemotron-4 340B Instruct",
			ContextWindow: 4096, MaxOutput: 4096, Modalities: []string{"text"},
			Free: true, RateLimitHint: "40 RPM / 6 concurrent", SupportsReasoning: false, SupportsTools: true, Source: "catalog",
		},
	},
}

// DefaultSpec returns the canonical ProviderSpec for one of the 5 free-tier providers.
func DefaultSpec(providerID string) (ProviderSpec, bool) {
	spec, ok := defaultSpecs[strings.TrimSpace(providerID)]
	return spec, ok
}

// DefaultCatalog returns a defensive copy of the curated default models for providerID.
func DefaultCatalog(providerID string) []ModelEntry {
	entries := defaultCatalogs[strings.TrimSpace(providerID)]
	if len(entries) == 0 {
		return nil
	}
	return cloneModelEntries(entries)
}

// AllDefaultCatalogModelIDs returns a set of all curated default catalog model IDs.
func AllDefaultCatalogModelIDs() map[string]struct{} {
	set := make(map[string]struct{})
	for _, entries := range defaultCatalogs {
		for _, m := range entries {
			set[m.ID] = struct{}{}
		}
	}
	return set
}

func cloneModelEntries(entries []ModelEntry) []ModelEntry {
	out := make([]ModelEntry, len(entries))
	for i, e := range entries {
		e.Modalities = slices.Clone(e.Modalities)
		out[i] = e
	}
	return out
}

// CatalogStore maintains the thread-safe in-memory model catalog for one provider,
// combining curated defaults with live upstream /models sync results. When a cache
// path is configured, every successful MergeUpstream is persisted atomically so a
// restart keeps the synced catalog instead of falling back to the curated seeds.
type CatalogStore struct {
	mu            sync.RWMutex
	providerID    string
	entries       []ModelEntry
	byID          map[string]ModelEntry
	lastRefreshed time.Time
	cachePath     string
	persistMu     sync.Mutex
}

// catalogCacheFile is the on-disk shape of a synced catalog.
type catalogCacheFile struct {
	RefreshedAt time.Time    `json:"refreshed_at"`
	Models      []ModelEntry `json:"models"`
}

// NewCatalogStore initializes a CatalogStore seeded with DefaultCatalog(providerID).
func NewCatalogStore(providerID string) *CatalogStore {
	return NewCatalogStoreWithCache(providerID, "")
}

// NewCatalogStoreWithCache seeds the store from DefaultCatalog(providerID) and, when
// cachePath points at a readable catalog file, replays the last synced upstream
// models through the same merge path so curated metadata is preserved.
func NewCatalogStoreWithCache(providerID, cachePath string) *CatalogStore {
	seed := DefaultCatalog(providerID)
	s := &CatalogStore{
		providerID: providerID,
		byID:       make(map[string]ModelEntry, len(seed)),
		cachePath:  strings.TrimSpace(cachePath),
	}
	s.replaceLocked(seed)
	s.loadCache()
	return s
}

// loadCache replays the persisted catalog, ignoring any unreadable or corrupt file:
// a stale cache must never prevent the provider from booting.
func (s *CatalogStore) loadCache() {
	if s.cachePath == "" {
		return
	}
	raw, err := os.ReadFile(s.cachePath)
	if err != nil {
		return
	}
	var cached catalogCacheFile
	if err := json.Unmarshal(raw, &cached); err != nil || len(cached.Models) == 0 {
		return
	}
	merged := s.merge(curatedByID(s.providerID), cached.Models)
	if len(merged) == 0 {
		return
	}
	s.mu.Lock()
	s.replaceLocked(merged)
	s.lastRefreshed = cached.RefreshedAt
	s.mu.Unlock()
}

// persist writes the merged catalog atomically. Errors are intentionally swallowed:
// the sync already succeeded in memory and a read-only data dir must not surface as
// a request failure.
func (s *CatalogStore) persist(entries []ModelEntry, refreshedAt time.Time) {
	if s.cachePath == "" {
		return
	}
	payload, err := json.MarshalIndent(catalogCacheFile{RefreshedAt: refreshedAt, Models: entries}, "", "  ")
	if err != nil {
		return
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	_ = writeFileAtomic(s.cachePath, payload)
}

// writeFileAtomic writes data to path through a temp file in the same directory and
// an atomic rename, so a crash never leaves a half-written catalog behind.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".catalog-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("install catalog cache: %w", err)
	}
	return nil
}

func (s *CatalogStore) replaceLocked(entries []ModelEntry) {
	cloned := cloneModelEntries(entries)
	sort.Slice(cloned, func(i, j int) bool {
		if cloned[i].Free != cloned[j].Free {
			return cloned[i].Free
		}
		return cloned[i].ID < cloned[j].ID
	})
	s.entries = cloned
	s.byID = make(map[string]ModelEntry, len(cloned))
	for _, e := range cloned {
		s.byID[e.ID] = e
	}
}

// MergeUpstream refreshes the catalog with live upstream models while preserving
// curated metadata (hints, reasoning/tool flags) when upstream omits them. A
// successful merge is persisted to the configured cache path.
func (s *CatalogStore) MergeUpstream(upstream []ModelEntry, refreshedAt time.Time) {
	if len(upstream) == 0 {
		return
	}
	merged := s.merge(curatedByID(s.providerID), upstream)
	if len(merged) == 0 {
		return
	}

	s.mu.Lock()
	s.replaceLocked(merged)
	s.lastRefreshed = refreshedAt
	s.mu.Unlock()

	s.persist(merged, refreshedAt)
}

// curatedByID indexes the curated defaults for one provider.
func curatedByID(providerID string) map[string]ModelEntry {
	curated := make(map[string]ModelEntry)
	for _, e := range DefaultCatalog(providerID) {
		curated[e.ID] = e
	}
	return curated
}

// merge folds upstream entries onto the curated metadata. It is pure so both the
// live sync path and the disk-cache replay share exactly one implementation.
func (s *CatalogStore) merge(curated map[string]ModelEntry, upstream []ModelEntry) []ModelEntry {
	merged := make([]ModelEntry, 0, len(upstream))
	seen := make(map[string]struct{}, len(upstream))
	for _, m := range upstream {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		m.ID = id
		m.ProviderID = s.providerID
		if m.Source == "" {
			m.Source = "upstream"
		}
		if base, ok := curated[id]; ok {
			if m.Name == "" {
				m.Name = base.Name
			}
			if m.ContextWindow == 0 {
				m.ContextWindow = base.ContextWindow
			}
			if m.MaxOutput == 0 {
				m.MaxOutput = base.MaxOutput
			}
			if len(m.Modalities) == 0 {
				m.Modalities = slices.Clone(base.Modalities)
			}
			if m.Task == "" {
				m.Task = base.Task
			}
			if m.RateLimitHint == "" {
				m.RateLimitHint = base.RateLimitHint
			}
			if !m.SupportsReasoning {
				m.SupportsReasoning = base.SupportsReasoning
			}
			if !m.SupportsTools {
				m.SupportsTools = base.SupportsTools
			}
		}
		merged = append(merged, m)
	}
	return merged
}

// LastRefreshed returns when MergeUpstream last succeeded.
func (s *CatalogStore) LastRefreshed() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastRefreshed
}

// All returns all catalog entries unfiltered.
func (s *CatalogStore) All() []ModelEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneModelEntries(s.entries)
}

// Visible returns catalog entries filtered by FreeOnly, ExposedModels, and HiddenModels.
func (s *CatalogStore) Visible(cfg ProviderConfig) []ModelEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ModelEntry, 0, len(s.entries))
	for _, m := range s.entries {
		if isModelVisible(m, cfg) {
			out = append(out, m)
		}
	}
	return cloneModelEntries(out)
}

// Lookup returns a model entry by ID from the in-memory catalog.
func (s *CatalogStore) Lookup(id string) (ModelEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.byID[strings.TrimSpace(id)]
	if ok {
		m.Modalities = slices.Clone(m.Modalities)
	}
	return m, ok
}

// HandlesModel reports whether requestedModel is handled under cfg without doing I/O.
func (s *CatalogStore) HandlesModel(requestedModel string, cfg ProviderConfig) bool {
	resolved, ok := s.ResolveModel(requestedModel, cfg)
	return ok && resolved != ""
}

// ResolveModel resolves explicit <provider>/<model> prefixes, user aliases, and
// checks visibility (ExposedModels / HiddenModels / FreeOnly).
func (s *CatalogStore) ResolveModel(requestedModel string, cfg ProviderConfig) (string, bool) {
	req := strings.TrimSpace(requestedModel)
	if req == "" {
		return "", false
	}

	explicitPrefix := s.providerID + "/"
	explicit := false
	if stripped, ok := strings.CutPrefix(req, explicitPrefix); ok {
		req = strings.TrimSpace(stripped)
		explicit = true
		if req == "" {
			return "", false
		}
	}

	// Explicit <provider>/<model> always wins; aliases apply only to non-prefixed requests.
	target := req
	if !explicit && len(cfg.Aliases) > 0 {
		if mapped, ok := cfg.Aliases[req]; ok && strings.TrimSpace(mapped) != "" {
			target = strings.TrimSpace(mapped)
		}
	}

	s.mu.RLock()
	entry, known := s.byID[target]
	s.mu.RUnlock()

	if known {
		if !isModelVisible(entry, cfg) {
			return "", false
		}
		return entry.ID, true
	}

	// Check if explicitly listed in ExposedModels even if not yet in catalog.
	if len(cfg.ExposedModels) > 0 && slices.Contains(cfg.ExposedModels, target) && !slices.Contains(cfg.HiddenModels, target) {
		if cfg.FreeOnly && s.providerID == ProviderOpenRouter && !strings.HasSuffix(target, ":free") && target != "openrouter/free" {
			return "", false
		}
		return target, true
	}

	return "", false
}

func isModelVisible(m ModelEntry, cfg ProviderConfig) bool {
	if cfg.FreeOnly && !m.Free {
		return false
	}
	if slices.Contains(cfg.HiddenModels, m.ID) {
		return false
	}
	if len(cfg.ExposedModels) > 0 && !slices.Contains(cfg.ExposedModels, m.ID) {
		return false
	}
	return true
}
