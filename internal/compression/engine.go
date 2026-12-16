package compression

import (
	"context"
	"slices"
	"sort"
	"sync"
)

// CacheImpact classifies how much a compression engine may perturb prompt-cache prefixes.
type CacheImpact string

const (
	CacheImpactNone     CacheImpact = "none"
	CacheImpactLow      CacheImpact = "low"
	CacheImpactModerate CacheImpact = "moderate"
	CacheImpactHigh     CacheImpact = "high"
)

// EngineMeta describes static capabilities and ordering for a registered compression engine.
type EngineMeta struct {
	ID            EngineID    `json:"id"`
	Label         string      `json:"label"`
	StackPriority int         `json:"stack_priority"`
	Levels        []string    `json:"levels,omitempty"`
	Lossy         bool        `json:"lossy"`
	CacheImpact   CacheImpact `json:"cache_impact"`
	Description   string      `json:"description"`
}

// ApplyOptions carries per-request execution boundaries and settings into an Engine.
type ApplyOptions struct {
	Config               Config
	Intensity            string
	LiveStartIndex       int
	PreserveSystemPrompt bool
	SupportsVision       *bool
	AllowLossy           bool
	ProviderID           string
	Model                string
}

// StepStats reports token deltas, applied techniques/rules, warnings, and fallback flags for one engine step.
type StepStats struct {
	OriginalTokens      int
	CompressedTokens    int
	TechniquesUsed      []string
	RulesApplied        []string
	ValidationWarnings  []string
	ValidationErrors    []string
	FallbackApplied     bool
	PreservedBlockCount int
	RawOutputPointers   []RawOutputPointer
}

// Engine is the shared contract implemented by all compression pipeline engines.
type Engine interface {
	ID() EngineID
	Meta() EngineMeta
	Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error)
}

// Registry stores compression engines indexed by EngineID and exposes sorted metadata.
type Registry struct {
	mu      sync.RWMutex
	engines map[EngineID]Engine
}

// NewRegistry returns an initialized empty engine Registry.
func NewRegistry() *Registry {
	return &Registry{
		engines: make(map[EngineID]Engine),
	}
}

// Register adds or replaces an engine in the registry. Nil engines or empty IDs are ignored.
func (r *Registry) Register(e Engine) {
	if r == nil || e == nil {
		return
	}
	id := e.ID()
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.engines == nil {
		r.engines = make(map[EngineID]Engine)
	}
	r.engines[id] = e
}

// Get looks up a registered engine by ID.
func (r *Registry) Get(id EngineID) (Engine, bool) {
	if r == nil || id == "" {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.engines[id]
	return e, ok
}

// ListMeta returns metadata for all registered engines sorted by StackPriority ascending.
func (r *Registry) ListMeta() []EngineMeta {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]EngineMeta, 0, len(r.engines))
	for _, e := range r.engines {
		meta := e.Meta()
		meta.Levels = slices.Clone(meta.Levels)
		out = append(out, meta)
	}
	r.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].StackPriority != out[j].StackPriority {
			return out[i].StackPriority < out[j].StackPriority
		}
		return out[i].ID < out[j].ID
	})
	return out
}
