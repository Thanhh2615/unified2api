package nvidianim

import (
	"unified2api/internal/freekit"
	"unified2api/internal/hub"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
)

// Provider adapts NVIDIA NIM to unified2api's Hub contracts.
// Intentionally does NOT implement hub.UpstreamRepoProvider.
type Provider struct {
	*freekit.HubAdapter
	rt   *freekit.Runtime
	exec *Executor
}

// NewProvider initializes the NVIDIA NIM free-tier provider against store and SharedHub.
func NewProvider(store *hub.ConfigStore, shared *freekit.SharedHub, onSecretsChanged func()) (*Provider, error) {
	spec, _ := freekit.DefaultSpec(freekit.ProviderNvidiaNIM)
	exec := NewExecutor(nil)

	rt, err := freekit.NewStoreRuntime(store, shared, freekit.RuntimeOptions{
		Spec:     spec,
		Executor: exec,
	}, onSecretsChanged)
	if err != nil {
		return nil, err
	}

	exec.setMaxOutLookup(func(model string) int {
		if entry, ok := rt.Catalog().Lookup(model); ok && entry.MaxOutput > 0 {
			return entry.MaxOutput
		}
		return 0
	})

	return &Provider{
		HubAdapter: freekit.NewHubAdapter(rt),
		rt:         rt,
		exec:       exec,
	}, nil
}
