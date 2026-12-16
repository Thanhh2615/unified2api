// Package hub defines provider contracts and the unified provider registry.
package hub

import (
	"context"
	"net/http"
)

// ProviderID uniquely identifies a registered upstream provider (for example "opencode" or "claude").
type ProviderID string

// ProviderModel represents a routable model exposed by a provider.
type ProviderModel struct {
	ID       string         `json:"id"`
	Name     string         `json:"name,omitempty"`
	OwnedBy  string         `json:"owned_by,omitempty"`
	Provider ProviderID     `json:"provider"`
	Raw      map[string]any `json:"-"`
}

// ProviderStatus summarizes a provider's runtime health, limits, and capabilities.
type ProviderStatus struct {
	ID           ProviderID     `json:"id"`
	Name         string         `json:"name"`
	Enabled      bool           `json:"enabled"`
	Status       string         `json:"status"` // "ok" | "degraded" | "disabled" | "error"
	ModelsCount  int            `json:"models_count"`
	MaxBodyBytes int64          `json:"max_body_bytes"`
	HasMirror    bool           `json:"has_mirror"`
	MirrorListen string         `json:"mirror_listen,omitempty"`
	Capabilities []string       `json:"capabilities,omitempty"`
	Summary      map[string]any `json:"summary,omitempty"`
}

// AdminDeps injects unified control-plane callbacks into a provider's admin handler.
type AdminDeps struct {
	VerifyPassword         func(string) bool
	RequireReauthForReveal func() bool
	IssueMirrorTicket      func(email string) (string, error)
	MirrorLaunchURLs       func(r *http.Request, ticket string) (embeddedURL string, directURL string)
	MirrorListening        func() bool
	RefreshSecrets         func()
}

// ShouldRequireRevealReauth reports whether secret reveal/export endpoints
// must verify the admin password. Defaults fail-closed to true when unset.
func (d AdminDeps) ShouldRequireRevealReauth() bool {
	return d.RequireReauthForReveal == nil || d.RequireReauthForReveal()
}

// MirrorOptions configures a provider's embedded/direct mirror HTTP handler.
type MirrorOptions struct {
	ValidateCredential func(cred string) bool
	ResolveAPIKey      func(cred string) (APIKeyRecord, bool)
	ConsumeTicket      func(ticket string) (email string, sessionToken string, ok bool)
	WebUIOrigins       func() []string
	LegacyAPIEnabled   bool
	APIHandler         http.Handler
}

// Provider is the core contract implemented by each gateway provider backend.
type Provider interface {
	ID() ProviderID
	Name() string
	Enabled() bool
	MaxBodyBytes() int64
	Models(ctx context.Context) ([]ProviderModel, error)
	HandlesModel(ctx context.Context, modelID string) bool
	Status(ctx context.Context) ProviderStatus
	GatewayHandler() http.Handler
	AdminHandler(deps AdminDeps) http.Handler
	Shutdown(ctx context.Context) error
}

// MirrorProvider is implemented by providers that expose a web mirror listener/handler.
type MirrorProvider interface {
	Provider
	MirrorHandler(opts MirrorOptions) (http.Handler, error)
	MirrorListenAddr() string
}

// SecretContributor is implemented by providers that hold sensitive values for redaction.
type SecretContributor interface {
	Secrets() []string
}

// ExtraGatewayRoutes is implemented by providers that mount non-standard gateway endpoints.
type ExtraGatewayRoutes interface {
	RegisterGatewayRoutes(mux *http.ServeMux)
}

// Gateway tasks identify the non-chat inference surfaces a provider may serve.
// They are the single source of truth shared with provider executors.
const (
	GatewayTaskChat      = "chat"
	GatewayTaskEmbedding = "embedding"
	GatewayTaskRerank    = "rerank"
)

// TaskAwareProvider is optionally implemented by providers that route non-chat
// tasks (embeddings, rerank) separately from chat completions.
type TaskAwareProvider interface {
	Provider
	HandlesTask(ctx context.Context, modelID, task string) bool
}

// UpstreamInfo describes one logical upstream source owned by a provider.
type UpstreamInfo struct {
	Provider    ProviderID     `json:"provider"`
	Name        string         `json:"name"`
	Endpoint    string         `json:"endpoint,omitempty"`
	Status      string         `json:"status"` // "ok" | "degraded" | "disabled" | "error"
	Configured  bool           `json:"configured"`
	ActiveCount int            `json:"active_count,omitempty"`
	TotalCount  int            `json:"total_count,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
}

// UpstreamSourceProvider is implemented by providers that report per-upstream health and counts.
type UpstreamSourceProvider interface {
	UpstreamSources(ctx context.Context) []UpstreamInfo
}

// UpstreamRepoMeta describes the source repository for a provider.
type UpstreamRepoMeta struct {
	ProviderID         ProviderID `json:"provider_id"`
	ProviderName       string     `json:"provider_name"`
	Repo               string     `json:"repo"`
	RepoURL            string     `json:"repo_url"`
	ForkRepo           string     `json:"fork_repo,omitempty"`
	Branch             string     `json:"branch"`
	EmbeddedVersion    string     `json:"embedded_version"`
	EmbeddedCommit     string     `json:"embedded_commit"`
	EmbeddedForkCommit string     `json:"embedded_fork_commit,omitempty"`
	RawVersionURL      string     `json:"raw_version_url,omitempty"`
}

type UpstreamRepoProvider interface {
	UpstreamRepo() UpstreamRepoMeta
}
