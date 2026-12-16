package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"unified2api/internal/security"
)

type blockingFirstPoolBackend struct {
	*stubPoolBackend
	muFirst sync.Mutex
	claimed bool
	entered chan struct{}
	release chan struct{}
}

func (p *blockingFirstPoolBackend) UpdateProxies(proxies []SharedProxyConfig) error {
	p.muFirst.Lock()
	first := !p.claimed
	p.claimed = true
	p.muFirst.Unlock()
	if first {
		close(p.entered)
		<-p.release
		return errors.New("fixture runtime rejection")
	}
	return p.stubPoolBackend.UpdateProxies(proxies)
}

func TestHubPoolProxySyncFailurePreservesConcurrentPut(t *testing.T) {
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			SharedPool: &SharedPoolConfig{Proxies: []SharedProxyConfig{
				{ID: "px-original", Name: "Original", URL: "http://127.0.0.1:18083", Enabled: true},
			}},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{"proxies":["http://127.0.0.1:18084"]}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	pool := &blockingFirstPoolBackend{stubPoolBackend: &stubPoolBackend{}, entered: make(chan struct{}), release: make(chan struct{})}
	srv, err := NewAdminServer(AdminServerOptions{Store: store, Registry: NewRegistry(), Auth: NewAuthManager(store, nil), Keys: NewKeyStore(store), Pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)
	request := func(method, target, body string) *http.Request {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		return req
	}
	serve := func(req *http.Request) (<-chan struct{}, <-chan *httptest.ResponseRecorder) {
		entered := make(chan struct{})
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			close(entered)
			recorder := httptest.NewRecorder()
			h.ServeHTTP(recorder, req)
			result <- recorder
		}()
		return entered, result
	}
	_, syncResult := serve(request(http.MethodPost, "/api/hub/pool/proxies/sync/from-opencode", `{}`))
	select {
	case <-pool.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("sync did not enter the runtime update")
	}
	putEntered, putResult := serve(request(http.MethodPut, "/api/hub/pool/proxies", `{"proxies":[{"id":"px-new","name":"New","url":"http://127.0.0.1:18085","enabled":true}]}`))
	<-putEntered
	var put *httptest.ResponseRecorder
	select {
	case put = <-putResult:
		// If unserialized, PUT completed before release; wait for release below and inspect final state.
	case <-time.After(80 * time.Millisecond):
		// Serialized implementation blocks PUT at poolUpdateMu until first request finishes.
	}
	close(pool.release)
	var syncResponse *httptest.ResponseRecorder
	select {
	case syncResponse = <-syncResult:
	case <-time.After(5 * time.Second):
		t.Fatal("sync did not complete")
	}
	if put == nil {
		select {
		case put = <-putResult:
		case <-time.After(5 * time.Second):
			t.Fatal("PUT did not complete")
		}
	}
	if syncResponse.Code != http.StatusBadRequest || put.Code != http.StatusOK {
		t.Fatalf("sync status = %d, PUT status = %d; want 400 and 200", syncResponse.Code, put.Code)
	}
	snapshot := store.Snapshot()
	if snapshot.Hub.SharedPool == nil || len(snapshot.Hub.SharedPool.Proxies) != 1 || snapshot.Hub.SharedPool.Proxies[0].ID != "px-new" {
		t.Fatalf("concurrent PUT was lost from persisted config: %+v", snapshot.Hub.SharedPool)
	}
	runtimeProxies := pool.ProxySnapshots()
	if len(runtimeProxies) != 1 || runtimeProxies[0].ID != "px-new" {
		t.Fatalf("concurrent PUT was lost from runtime: %+v", runtimeProxies)
	}
}

func TestHubPoolProxySyncToOpenCodeUsesCommittedPool(t *testing.T) {
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth: AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			SharedPool: &SharedPoolConfig{Proxies: []SharedProxyConfig{
				{ID: "px-original", Name: "Original", URL: "http://127.0.0.1:18083", Enabled: true},
			}},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{"proxies":["http://127.0.0.1:18084"]}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	pool := &blockingFirstPoolBackend{stubPoolBackend: &stubPoolBackend{}, entered: make(chan struct{}), release: make(chan struct{})}
	srv, err := NewAdminServer(AdminServerOptions{Store: store, Registry: NewRegistry(), Auth: NewAuthManager(store, nil), Keys: NewKeyStore(store), Pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	setPoolTestOpenCodeReload(srv)
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)
	serve := func(target string) (<-chan struct{}, <-chan *httptest.ResponseRecorder) {
		entered := make(chan struct{})
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			close(entered)
			req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`))
			req.AddCookie(cookie)
			req.Header.Set("X-CSRF-Token", csrf)
			recorder := httptest.NewRecorder()
			h.ServeHTTP(recorder, req)
			result <- recorder
		}()
		return entered, result
	}
	_, fromResult := serve("/api/hub/pool/proxies/sync/from-opencode")
	select {
	case <-pool.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("sync from OpenCode did not enter runtime update")
	}
	toEntered, toResult := serve("/api/hub/pool/proxies/sync/to-opencode")
	<-toEntered
	var toResponse *httptest.ResponseRecorder
	select {
	case toResponse = <-toResult:
	case <-time.After(80 * time.Millisecond):
	}
	close(pool.release)
	var fromResponse *httptest.ResponseRecorder
	select {
	case fromResponse = <-fromResult:
	case <-time.After(5 * time.Second):
		t.Fatal("sync from OpenCode did not complete")
	}
	if toResponse == nil {
		select {
		case toResponse = <-toResult:
		case <-time.After(5 * time.Second):
			t.Fatal("sync to OpenCode did not complete")
		}
	}
	if fromResponse.Code != http.StatusBadRequest || toResponse.Code != http.StatusOK {
		t.Fatalf("sync-from status = %d, sync-to status = %d", fromResponse.Code, toResponse.Code)
	}
	entry, ok := store.ProviderEntry("opencode")
	if !ok {
		t.Fatal("OpenCode config missing")
	}
	var cfg struct {
		Proxies []string `json:"proxies"`
	}
	if err := json.Unmarshal(entry.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Proxies) != 1 || cfg.Proxies[0] != "http://127.0.0.1:18083" {
		t.Fatalf("OpenCode received an uncommitted Pool snapshot: %v", cfg.Proxies)
	}
}

func TestHubPoolSyncToOpenCodeSerializedWithConcurrentProviderConfigWrite(t *testing.T) {
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:       AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			SharedPool: &SharedPoolConfig{Proxies: []SharedProxyConfig{{ID: "px-1", Name: "P1", URL: "http://127.0.0.1:18083", Enabled: true}}},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{"proxies":[]}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewAdminServer(AdminServerOptions{Store: store, Registry: NewRegistry(), Auth: NewAuthManager(store, nil), Keys: NewKeyStore(store)})
	if err != nil {
		t.Fatal(err)
	}

	enteredReload := make(chan struct{})
	releaseReload := make(chan struct{})
	putEnteredHandler := make(chan struct{}, 1)
	srv.providerAdmins["opencode"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/providers/opencode/config/reload", "/config/reload":
			close(enteredReload)
			<-releaseReload
			writeAuthJSON(w, http.StatusOK, map[string]any{"reloaded": true})
		case "/api/providers/opencode/config", "/config":
			select {
			case putEnteredHandler <- struct{}{}:
			default:
			}
			writeAuthJSON(w, http.StatusOK, map[string]any{"updated": true})
		default:
			http.NotFound(w, r)
		}
	})

	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)
	doReq := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	syncDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		syncDone <- doReq(http.MethodPost, "/api/hub/pool/proxies/sync/to-opencode", `{}`)
	}()

	select {
	case <-enteredReload:
	case <-time.After(5 * time.Second):
		t.Fatal("sync/to-opencode did not enter OpenCode reload")
	}

	putDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		putDone <- doReq(http.MethodPut, "/api/providers/opencode/config", `{"server_keys":["sk-oc-1"]}`)
	}()

	select {
	case <-putEnteredHandler:
		close(releaseReload)
		<-syncDone
		<-putDone
		t.Fatal("PUT /api/providers/opencode/config entered OpenCode handler while sync/to-opencode reload was still in flight")
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseReload)
	syncRec := <-syncDone
	putRec := <-putDone
	if syncRec.Code != http.StatusOK || putRec.Code != http.StatusOK {
		t.Fatalf("sync status=%d put status=%d, want 200 and 200", syncRec.Code, putRec.Code)
	}
	select {
	case <-putEnteredHandler:
	default:
		t.Fatal("PUT /api/providers/opencode/config did not run after sync/to-opencode released lock")
	}
}

type blockingProbePoolBackend struct {
	*stubPoolBackend
	entered chan struct{}
	release chan struct{}
}

func (b *blockingProbePoolBackend) ProbeProxies(_ context.Context, _ []string) ([]PoolProxyView, error) {
	b.entered <- struct{}{}
	<-b.release
	return []PoolProxyView{}, nil
}

func TestHubPoolProbeConcurrencyCapReturns429(t *testing.T) {
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth: AuthConfig{Username: "admin", Password: "correct-horse-battery"},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	pool := &blockingProbePoolBackend{
		stubPoolBackend: &stubPoolBackend{},
		entered:         make(chan struct{}, 4),
		release:         make(chan struct{}),
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginPoolTestAdmin(t, h)

	doProbe := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/hub/pool/proxies/probe", strings.NewReader(`{}`))
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	done := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() { done <- doProbe() }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-pool.entered:
		case <-time.After(3 * time.Second):
			t.Fatal("in-flight probes did not enter backend")
		}
	}

	// 3rd concurrent batch probe MUST be rejected immediately with 429.
	third := doProbe()
	if third.Code != http.StatusTooManyRequests {
		close(pool.release)
		t.Fatalf("3rd concurrent pool probe = %d, want 429: %s", third.Code, third.Body.String())
	}
	close(pool.release)
	for i := 0; i < 2; i++ {
		if rec := <-done; rec.Code != http.StatusOK {
			t.Fatalf("in-flight probe %d = %d, want 200", i+1, rec.Code)
		}
	}
}
