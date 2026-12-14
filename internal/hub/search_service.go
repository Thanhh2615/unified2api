package hub

import (
	"context"
	"time"

	"unified2api/internal/search"
)

// searchBackend is satisfied by providers that can serve hosted web search.
// It is discovered through the registry so hub never imports a provider package.
type searchBackend interface {
	Search(ctx context.Context, req search.Request) ([]search.Result, error)
}

// namedSearchBackend gives a provider backend the identifier the search order uses.
type namedSearchBackend struct {
	name  string
	inner searchBackend
}

func (n namedSearchBackend) Name() string { return n.name }

func (n namedSearchBackend) Search(ctx context.Context, req search.Request) ([]search.Result, error) {
	return n.inner.Search(ctx, req)
}

// SearchService exposes hosted web search to the gateway. The manager is rebuilt
// per call from the live config snapshot, so key and order edits apply without a
// restart and no secret is ever cached in a derived value.
type SearchService struct {
	store    *ConfigStore
	registry *Registry
}

// NewSearchService wires hosted search to the config store and provider registry.
func NewSearchService(store *ConfigStore, registry *Registry) *SearchService {
	return &SearchService{store: store, registry: registry}
}

// Enabled reports the live hub.search.enabled flag.
func (s *SearchService) Enabled() bool {
	if s == nil || s.store == nil {
		return false
	}
	return s.store.readOnlySnapshot().Hub.Search.Enabled
}

// Manager builds the backend set and returns a manager with the configured order.
func (s *SearchService) Manager() *search.Manager {
	if s == nil || s.store == nil {
		return nil
	}
	cfg := s.store.readOnlySnapshot().Hub.Search

	backends := make(map[string]search.Backend, len(SearchBackendNames))
	if s.registry != nil {
		for _, provider := range s.registry.All() {
			if !provider.Enabled() {
				continue
			}
			backend, ok := provider.(searchBackend)
			if !ok {
				continue
			}
			backends[string(provider.ID())] = namedSearchBackend{name: string(provider.ID()), inner: backend}
		}
	}
	if cfg.BraveKey != "" {
		backends["brave"] = search.NewBraveBackend(cfg.BraveKey, nil)
	}
	if cfg.ExaKey != "" {
		backends["exa"] = search.NewExaBackend(cfg.ExaKey, nil)
	}
	if cfg.TavilyKey != "" {
		backends["tavily"] = search.NewTavilyBackend(cfg.TavilyKey, nil)
	}
	if len(backends) == 0 {
		return nil
	}

	order := cfg.Order
	if len(order) == 0 {
		order = SearchBackendNames
	}
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	return search.NewManager(order, backends, timeout)
}
