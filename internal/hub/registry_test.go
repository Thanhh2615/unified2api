package hub

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
)

type stubProvider struct {
	id           ProviderID
	name         string
	enabled      bool
	maxBodyBytes int64
	models       []ProviderModel
	shutdownErr  error
	shutdownSeen *[]ProviderID
}

func (p *stubProvider) ID() ProviderID      { return p.id }
func (p *stubProvider) Name() string        { return p.name }
func (p *stubProvider) Enabled() bool       { return p.enabled }
func (p *stubProvider) MaxBodyBytes() int64 { return p.maxBodyBytes }
func (p *stubProvider) Models(context.Context) ([]ProviderModel, error) {
	return p.models, nil
}
func (p *stubProvider) HandlesModel(_ context.Context, modelID string) bool {
	for _, m := range p.models {
		if m.ID == modelID {
			return true
		}
	}
	return false
}
func (p *stubProvider) Status(context.Context) ProviderStatus {
	return ProviderStatus{ID: p.id, Name: p.name, Enabled: p.enabled, Status: "ok"}
}
func (p *stubProvider) GatewayHandler() http.Handler        { return http.NotFoundHandler() }
func (p *stubProvider) AdminHandler(AdminDeps) http.Handler { return http.NotFoundHandler() }
func (p *stubProvider) Shutdown(context.Context) error {
	if p.shutdownSeen != nil {
		*p.shutdownSeen = append(*p.shutdownSeen, p.id)
	}
	return p.shutdownErr
}

type repoStubProvider struct {
	stubProvider
	meta UpstreamRepoMeta
}

func (p *repoStubProvider) UpstreamRepo() UpstreamRepoMeta { return p.meta }

func TestRegistryUpstreamReposKeepsRegistrationOrder(t *testing.T) {
	reg := NewRegistry()
	for _, p := range []Provider{
		&repoStubProvider{stubProvider: stubProvider{id: "second"}, meta: UpstreamRepoMeta{ProviderID: "second", Repo: "owner/second"}},
		&stubProvider{id: "plain"},
		&repoStubProvider{stubProvider: stubProvider{id: "first"}, meta: UpstreamRepoMeta{ProviderID: "first", Repo: "owner/first"}},
	} {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	got := reg.UpstreamRepos()
	if len(got) != 2 || got[0].ProviderID != "second" || got[0].Repo != "owner/second" || got[1].ProviderID != "first" {
		t.Fatalf("unexpected upstream repos: %+v", got)
	}
}

func TestRegistry_RegisterAndOrder(t *testing.T) {
	reg := NewRegistry()

	if err := reg.Register(nil); err == nil {
		t.Fatal("expected error registering nil provider")
	}
	if err := reg.Register(&stubProvider{id: ""}); err == nil {
		t.Fatal("expected error registering empty provider ID")
	}

	first := &stubProvider{id: "opencode", name: "OpenCode", enabled: true}
	second := &stubProvider{id: "claude", name: "Claude", enabled: true}
	if err := reg.Register(first); err != nil {
		t.Fatalf("Register(opencode) failed: %v", err)
	}
	if err := reg.Register(second); err != nil {
		t.Fatalf("Register(claude) failed: %v", err)
	}
	if err := reg.Register(&stubProvider{id: "opencode", name: "Duplicate"}); err == nil {
		t.Fatal("expected error registering duplicate provider ID")
	}

	got, ok := reg.Get("claude")
	if !ok || got.Name() != "Claude" {
		t.Fatalf("Get(claude) = (%v, %v), want Claude", got, ok)
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatal("expected missing provider lookup to return false")
	}

	all := reg.All()
	if len(all) != 2 || all[0].ID() != "opencode" || all[1].ID() != "claude" {
		t.Fatalf("All() order mismatch: %#v", all)
	}
}

type richStubProvider struct {
	*stubProvider
	mirrorListen string
	upstreams    []UpstreamInfo
	secrets      []string
}

func (p *richStubProvider) MirrorHandler(MirrorOptions) (http.Handler, error) {
	return http.NotFoundHandler(), nil
}
func (p *richStubProvider) MirrorListenAddr() string { return p.mirrorListen }
func (p *richStubProvider) UpstreamSources(context.Context) []UpstreamInfo {
	return p.upstreams
}
func (p *richStubProvider) Secrets() []string { return p.secrets }

func TestRegistry_FiltersAndShutdown(t *testing.T) {
	reg := NewRegistry()
	var shutdownOrder []ProviderID
	errFirst := errors.New("shutdown failed")

	plain := &stubProvider{
		id:           "plain",
		name:         "Plain",
		enabled:      true,
		shutdownErr:  errFirst,
		shutdownSeen: &shutdownOrder,
	}
	rich := &richStubProvider{
		stubProvider: &stubProvider{
			id:           "claude",
			name:         "Claude",
			enabled:      true,
			shutdownSeen: &shutdownOrder,
		},
		mirrorListen: "127.0.0.1:8787",
		upstreams: []UpstreamInfo{
			{Provider: "claude", Name: "claude.ai", Status: "ok", Configured: true, ActiveCount: 2, TotalCount: 2},
		},
		secrets: []string{"sk-claude-1", "", "shared-secret"},
	}

	rich2 := &richStubProvider{
		stubProvider: &stubProvider{
			id:           "opencode",
			name:         "OpenCode",
			enabled:      true,
			shutdownSeen: &shutdownOrder,
		},
		mirrorListen: "127.0.0.1:9000",
		upstreams: []UpstreamInfo{
			{Provider: "opencode", Name: "zen", Status: "ok", Configured: true},
		},
		secrets: []string{"shared-secret", "sk-opencode-1"},
	}

	if err := reg.Register(plain); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(rich); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(rich2); err != nil {
		t.Fatal(err)
	}

	mirrors := reg.Mirrors()
	if len(mirrors) != 2 || mirrors[0].ID() != "claude" || mirrors[1].ID() != "opencode" {
		t.Fatalf("Mirrors() mismatch: %#v", mirrors)
	}

	upstreams := reg.UpstreamSources(context.Background())
	if len(upstreams) != 2 || upstreams[0].Provider != "claude" || upstreams[1].Provider != "opencode" {
		t.Fatalf("UpstreamSources() mismatch: %#v", upstreams)
	}

	secrets := reg.AllSecrets()
	wantSecrets := []string{"sk-claude-1", "shared-secret", "sk-opencode-1"}
	if !reflect.DeepEqual(secrets, wantSecrets) {
		t.Fatalf("AllSecrets() = %#v, want %#v", secrets, wantSecrets)
	}

	err := reg.ShutdownAll(context.Background())
	if !errors.Is(err, errFirst) {
		t.Fatalf("ShutdownAll() err = %v, want %v", err, errFirst)
	}
	wantShutdown := []ProviderID{"plain", "claude", "opencode"}
	if !reflect.DeepEqual(shutdownOrder, wantShutdown) {
		t.Fatalf("ShutdownAll() visited %#v, want %#v", shutdownOrder, wantShutdown)
	}
}
