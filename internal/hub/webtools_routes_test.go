package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/search"
	"unified2api/internal/security"
	"unified2api/internal/webtools"
)

type mockSearchProvider struct {
	*mockGatewayProvider
	results   []search.Result
	searchErr error
}

func (m *mockSearchProvider) Search(_ context.Context, _ search.Request) ([]search.Result, error) {
	if m.searchErr != nil {
		return nil, m.searchErr
	}
	return m.results, nil
}

func newWebToolsTestRouter(t *testing.T, searchEnabled bool) (http.Handler, *ConfigStore, *security.Redactor) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := RootConfig{
		Version: 1,
		Hub: HubConfig{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			DataDir:       dir,
			Auth:          AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Search: SearchConfig{
				Enabled:    searchEnabled,
				Order:      []string{"gemini"},
				BraveKey:   "brave-secret-key-1234",
				TimeoutSec: 5,
			},
			APIKeys: []APIKeyRecord{
				{ID: "key-all", Name: "all", Key: "sk-u2a-all-0001", Scopes: []string{"*"}, Enabled: true},
				{ID: "key-openrouter", Name: "openrouter", Key: "sk-u2a-or-0001", Scopes: []string{"openrouter"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"gemini": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	if _, err := SaveInitialConfig(cfgPath, cfg, nil); err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	redactor := security.NewRedactor()
	store, err := NewConfigStore(cfgPath, redactor)
	if err != nil {
		t.Fatalf("NewConfigStore: %v", err)
	}
	store.RefreshRedactor()

	provider := &mockSearchProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "gemini", name: "gemini", enabled: true, maxBodyBytes: 4096},
		results:             []search.Result{{Title: "Hit", URL: "https://example.com/a", Snippet: "snippet"}},
	}
	reg := NewRegistry()
	if err := reg.Register(provider); err != nil {
		t.Fatalf("Register: %v", err)
	}
	router := NewGatewayRouterWithExtras(store, reg, NewKeyStore(store), nil, GatewayExtras{
		Search: NewSearchService(store, reg),
		Fetch:  &webtools.Fetcher{AllowPrivate: true},
	})
	return router, store, redactor
}

func TestWebSearchRouteDisabledReturns503(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, false)

	rec := doJSONReq(t, router, http.MethodGet, "/v1/search?q=go", "sk-u2a-all-0001", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "search_disabled") {
		t.Fatalf("body = %s, want search_disabled", rec.Body.String())
	}
}

func TestWebSearchRouteReturnsBackendResults(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)

	rec := doJSONReq(t, router, http.MethodGet, "/v1/search?q=go&max_results=3", "sk-u2a-all-0001", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Object string          `json:"object"`
		Data   []search.Result `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Object != "list" || len(payload.Data) != 1 || payload.Data[0].Title != "Hit" {
		t.Fatalf("payload = %s", rec.Body.String())
	}
}

func TestWebSearchRouteRequiresAPIKey(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)

	rec := doJSONReq(t, router, http.MethodGet, "/v1/search?q=go", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestWebFetchRouteRejectsPrivateURL(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	router = replaceFetchWithPublicFetcher(router, t)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/fetch", "sk-u2a-all-0001", []byte(`{"url":"http://127.0.0.1:1/"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "fetch_failed") {
		t.Fatalf("body = %s, want fetch_failed", rec.Body.String())
	}
}

// replaceFetchWithPublicFetcher swaps the test router's permissive fetcher for a
// guarded one so SSRF rejection is exercised through the real HTTP route.
func replaceFetchWithPublicFetcher(router http.Handler, t *testing.T) http.Handler {
	t.Helper()
	g := gatewayRouterFrom(t, router)
	g.extras.Fetch = &webtools.Fetcher{}
	return g
}

func gatewayRouterFrom(t *testing.T, router http.Handler) *gatewayRouter {
	t.Helper()
	g, ok := router.(*gatewayRouter)
	if !ok {
		t.Fatalf("router type = %T, want *gatewayRouter", router)
	}
	return g
}

func mockSearchProviderFrom(t *testing.T, g *gatewayRouter) *mockSearchProvider {
	t.Helper()
	for _, provider := range g.registry.All() {
		if searchProvider, ok := provider.(*mockSearchProvider); ok {
			return searchProvider
		}
	}
	t.Fatal("mock search provider is not registered")
	return nil
}

// keyUsageFor reads the per-provider usage counter under the KeyStore mutex.
func keyUsageFor(t *testing.T, g *gatewayRouter, keyID string, provider ProviderID) int64 {
	t.Helper()
	g.keys.mu.Lock()
	defer g.keys.mu.Unlock()
	return g.keys.usage[keyID].ByProvider[provider]
}

// TestWebToolsRoutesRejectProviderScopedKeys pins A-2: hosted search/fetch
// spend Hub-wide backend quota and fetch on the Hub's behalf, so only wildcard
// keys may reach them.
func TestWebToolsRoutesRejectProviderScopedKeys(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)

	search := doJSONReq(t, g, http.MethodGet, "/v1/search?q=go", "sk-u2a-or-0001", nil)
	if search.Code != http.StatusForbidden {
		t.Fatalf("provider-scoped key search = %d: %s", search.Code, search.Body.String())
	}
	if !strings.Contains(search.Body.String(), "insufficient_scope") {
		t.Fatalf("search body = %s, want insufficient_scope", search.Body.String())
	}

	fetch := doJSONReq(t, g, http.MethodPost, "/v1/fetch", "sk-u2a-or-0001", []byte(`{"url":"https://example.com/"}`))
	if fetch.Code != http.StatusForbidden || !strings.Contains(fetch.Body.String(), "insufficient_scope") {
		t.Fatalf("provider-scoped key fetch = %d: %s", fetch.Code, fetch.Body.String())
	}

	before := keyUsageFor(t, g, "key-openrouter", "webtools")
	rejected := doJSONReq(t, g, http.MethodGet, "/v1/search?q=go", "sk-u2a-or-0001", nil)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("rejected search = %d: %s", rejected.Code, rejected.Body.String())
	}
	if after := keyUsageFor(t, g, "key-openrouter", "webtools"); after != before {
		t.Fatalf("provider-scoped key usage = %d, want %d: rejected calls must not be billed", after, before)
	}
}

// TestWebToolsUsageRecordedUnderWebtoolsScope pins A-2 accounting: authorized
// hosted calls are billed to the caller under the "webtools" usage bucket.
func TestWebToolsUsageRecordedUnderWebtoolsScope(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)

	start := keyUsageFor(t, g, "key-all", "webtools")
	if rec := doJSONReq(t, g, http.MethodGet, "/v1/search?q=go", "sk-u2a-all-0001", nil); rec.Code != http.StatusOK {
		t.Fatalf("search = %d: %s", rec.Code, rec.Body.String())
	}
	if got := keyUsageFor(t, g, "key-all", "webtools") - start; got != 1 {
		t.Fatalf("webtools usage delta = %d, want 1", got)
	}

	g.extras.Fetch = &webtools.Fetcher{AllowPrivate: true}
	_ = doJSONReq(t, g, http.MethodPost, "/v1/fetch", "sk-u2a-all-0001", []byte(`{"url":"http://127.0.0.1:1/"}`))
	if got := keyUsageFor(t, g, "key-all", "webtools") - start; got != 2 {
		t.Fatalf("webtools usage delta after fetch = %d, want 2", got)
	}
}

// TestWebFetchRouteScrubsTransportErrors pins H4: dial/resolver detail stays in
// the server log instead of the client response.
func TestWebFetchRouteScrubsTransportErrors(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)
	g.extras.Fetch = &webtools.Fetcher{AllowPrivate: true}

	rec := doJSONReq(t, g, http.MethodPost, "/v1/fetch", "sk-u2a-all-0001", []byte(`{"url":"http://127.0.0.1:1/"}`))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("transport failure status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "fetch_failed") || !strings.Contains(body, "bad_gateway") {
		t.Fatalf("body = %s, want fetch_failed/bad_gateway", body)
	}
	for _, leak := range []string{"dial", "127.0.0.1", "connectex"} {
		if strings.Contains(strings.ToLower(body), leak) {
			t.Fatalf("body leaked %q: %s", leak, body)
		}
	}
}

// TestWebFetchRouteUpstreamStatusIsBadGateway pins H5: an upstream non-2xx is a
// gateway failure (502), reported without provider internals.
func TestWebFetchRouteUpstreamStatusIsBadGateway(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	g.extras.Fetch = &webtools.Fetcher{AllowPrivate: true}

	rec := doJSONReq(t, g, http.MethodPost, "/v1/fetch", "sk-u2a-all-0001", []byte(`{"url":"`+upstream.URL+`/"}`))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "500") {
		t.Fatalf("upstream failure = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSearchSettingsRoundTripAndClone(t *testing.T) {
	_, store, _ := newWebToolsTestRouter(t, true)

	snap := store.Snapshot()
	if !snap.Hub.Search.Enabled || snap.Hub.Search.BraveKey != "brave-secret-key-1234" {
		t.Fatalf("snapshot search = %#v", snap.Hub.Search)
	}

	cloned := cloneRoot(snap)
	cloned.Hub.Search.Order[0] = "mutated"
	if snap.Hub.Search.Order[0] == "mutated" {
		t.Fatal("cloneRoot did not deep-copy search.order")
	}
}

func TestSearchKeysRedacted(t *testing.T) {
	_, _, redactor := newWebToolsTestRouter(t, true)

	scrubbed := redactor.Scrub("key=brave-secret-key-1234")
	if strings.Contains(scrubbed, "brave-secret-key-1234") {
		t.Fatalf("scrubbed = %q, want the search key redacted", scrubbed)
	}
}

func TestWebToolsRoutesDoNotBillInvalidOrUnavailableRequests(t *testing.T) {
	// 1. Disabled search must not bill usage.
	disabledRouter, _, _ := newWebToolsTestRouter(t, false)
	dg := gatewayRouterFrom(t, disabledRouter)
	beforeDisabled := keyUsageFor(t, dg, "key-all", "webtools")
	rec := doJSONReq(t, dg, http.MethodGet, "/v1/search?q=go", "sk-u2a-all-0001", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled search = %d, want 503", rec.Code)
	}
	if after := keyUsageFor(t, dg, "key-all", "webtools"); after != beforeDisabled {
		t.Fatalf("disabled search billed usage: %d -> %d", beforeDisabled, after)
	}

	// 2. Missing query, invalid JSON, empty URL, unavailable fetch must not bill usage.
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)
	start := keyUsageFor(t, g, "key-all", "webtools")

	if rec := doJSONReq(t, g, http.MethodGet, "/v1/search?q=", "sk-u2a-all-0001", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty q = %d, want 400", rec.Code)
	}
	if rec := doJSONReq(t, g, http.MethodPost, "/v1/fetch", "sk-u2a-all-0001", []byte(`{bad-json`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json fetch = %d, want 400", rec.Code)
	}
	if rec := doJSONReq(t, g, http.MethodPost, "/v1/fetch", "sk-u2a-all-0001", []byte(`{"url":"   "}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty url fetch = %d, want 400", rec.Code)
	}
	g.extras.Fetch = nil
	if rec := doJSONReq(t, g, http.MethodPost, "/v1/fetch", "sk-u2a-all-0001", []byte(`{"url":"https://example.com"}`)); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil fetch = %d, want 503", rec.Code)
	}
	if got := keyUsageFor(t, g, "key-all", "webtools") - start; got != 0 {
		t.Fatalf("invalid/unavailable webtools requests billed %d usage, want 0", got)
	}
}
