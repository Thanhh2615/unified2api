package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Registry manages registered providers in deterministic registration order.
type Registry struct {
	mu        sync.RWMutex
	order     []ProviderID
	providers map[ProviderID]Provider
}

// NewRegistry creates an empty provider registry.
func NewRegistry() *Registry {
	return &Registry{
		providers: make(map[ProviderID]Provider),
	}
}

// Register adds p to the registry, rejecting nil providers, empty IDs, and duplicate IDs.
func (r *Registry) Register(p Provider) error {
	if p == nil {
		return errors.New("provider cannot be nil")
	}
	id := p.ID()
	if strings.TrimSpace(string(id)) == "" {
		return errors.New("provider ID cannot be empty")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[id]; exists {
		return fmt.Errorf("provider %q already registered", id)
	}
	r.providers[id] = p
	r.order = append(r.order, id)
	return nil
}

// Get returns the registered provider for id, if present.
func (r *Registry) Get(id ProviderID) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[id]
	return p, ok
}

// All returns all registered providers in registration order.
func (r *Registry) All() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.providers[id])
	}
	return out
}

// Mirrors returns all registered providers implementing MirrorProvider in registration order.
func (r *Registry) Mirrors() []MirrorProvider {
	all := r.All()
	out := make([]MirrorProvider, 0, len(all))
	for _, p := range all {
		if mp, ok := p.(MirrorProvider); ok {
			out = append(out, mp)
		}
	}
	return out
}

// UpstreamSources collects upstream status entries from all providers implementing UpstreamSourceProvider.
func (r *Registry) UpstreamSources(ctx context.Context) []UpstreamInfo {
	all := r.All()
	var out []UpstreamInfo
	for _, p := range all {
		if up, ok := p.(UpstreamSourceProvider); ok {
			out = append(out, up.UpstreamSources(ctx)...)
		}
	}
	return out
}

// UpstreamRepos returns source repository metadata in registration order.
func (r *Registry) UpstreamRepos() []UpstreamRepoMeta {
	var out []UpstreamRepoMeta
	for _, p := range r.All() {
		if repo, ok := p.(UpstreamRepoProvider); ok {
			out = append(out, repo.UpstreamRepo())
		}
	}
	return out
}

// AllSecrets gathers unique non-empty secrets from all providers implementing SecretContributor.
func (r *Registry) AllSecrets() []string {
	all := r.All()
	seen := make(map[string]struct{})
	var out []string
	for _, p := range all {
		sc, ok := p.(SecretContributor)
		if !ok {
			continue
		}
		for _, secret := range sc.Secrets() {
			if secret == "" {
				continue
			}
			if _, exists := seen[secret]; exists {
				continue
			}
			seen[secret] = struct{}{}
			out = append(out, secret)
		}
	}
	return out
}

// ShutdownAll shuts down every registered provider and returns any joined errors.
func (r *Registry) ShutdownAll(ctx context.Context) error {
	all := r.All()
	var errs []error
	for _, p := range all {
		if err := p.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("shutdown provider %s: %w", p.ID(), err))
		}
	}
	return errors.Join(errs...)
}
