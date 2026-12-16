package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInvalidAccountProxyFailsClosed(t *testing.T) {
	var reached atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: DefaultPersistedConfig()})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	client := rt.httpClientForProxy("http://%", time.Second)
	response, err := client.Get(server.URL)
	if response != nil {
		response.Body.Close()
	}
	if err == nil || reached.Load() {
		t.Fatal("invalid configured proxy allowed a direct request")
	}
}

func TestOAuthAccountTestRefreshFailureDoesNotDeleteAccount(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "oauth-one", Name: "OAuth", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "expired", RefreshToken: "refresh", ExpiresAt: time.Now().Add(-time.Hour).Unix()}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return nil, errors.New("temporary refresh network failure")
		}
		return jsonResponse(http.StatusUnauthorized, map[string]any{"error": "expired"}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	result, err := rt.TestAccount(context.Background(), "oauth-one")
	if err != nil {
		t.Fatal(err)
	}
	if result["ok"] != false {
		t.Fatalf("expected failed test: %v", result)
	}
	removed, err := rt.DeleteInvalidAccounts()
	if err != nil || removed != 0 {
		t.Fatalf("refresh failure must not delete OAuth account: removed=%d err=%v", removed, err)
	}
	if _, ok := rt.Pool().Get("oauth-one"); !ok {
		t.Fatal("OAuth account disappeared")
	}
}

func TestRejectInvalidProxyPatchWithoutChangingAccount(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "account-one", Name: "Before", Enabled: true, AuthKind: AuthKindAPIKey, APIKey: "ck_example"}}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	rec := httptest.NewRecorder()
	rt.AdminHandler(AdminCallbacks{}).ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/accounts/account-one", strings.NewReader(`{"name":"After","proxy":"http://%"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid proxy, got %d", rec.Code)
	}
	acct, _ := rt.Pool().Get("account-one")
	if acct.Name != "Before" || acct.Proxy != "" {
		t.Fatal("invalid request modified account")
	}
}

func TestOAuthAccountTestRefreshesExpiredCredential(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "oauth-refresh", Name: "OAuth", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "expired", RefreshToken: "refresh", ExpiresAt: time.Now().Add(-time.Hour).Unix()}}
	var refreshCalls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			refreshCalls.Add(1)
			return jsonResponse(http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"accessToken": "renewed", "expiresIn": 3600}}), nil
		}
		if r.Header.Get("Authorization") != "Bearer renewed" {
			return jsonResponse(http.StatusUnauthorized, map[string]any{}), nil
		}
		return jsonResponse(http.StatusOK, map[string]any{"models": []any{map[string]any{"id": "example"}}}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	result, err := rt.TestAccount(context.Background(), "oauth-refresh")
	if err != nil || result["ok"] != true || refreshCalls.Load() != 1 {
		t.Fatalf("refresh test failed: result=%v refreshes=%d err=%v", result, refreshCalls.Load(), err)
	}
	acct, _ := rt.Pool().Get("oauth-refresh")
	if acct.AccessToken != "renewed" {
		t.Fatal("refreshed credential was not saved")
	}
}

func TestRejectInvalidProxyOnCreateAndSettings(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: DefaultPersistedConfig()})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	admin := rt.AdminHandler(AdminCallbacks{})
	for _, proxy := range []string{"http://%", "http://***@host:8080"} {
		rec := httptest.NewRecorder()
		body := `{"api_key":"ck_example","proxy":"` + proxy + `"}`
		admin.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/accounts", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("create proxy %q: status=%d", proxy, rec.Code)
		}
	}
	before := rt.ConfigSnapshot()
	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings", strings.NewReader(`{"proxy_url":"http://%","debug":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("settings invalid proxy: status=%d", rec.Code)
	}
	after := rt.ConfigSnapshot()
	if after.ProxyURL != before.ProxyURL || after.Debug != before.Debug {
		t.Error("invalid settings modified configuration")
	}
	if len(rt.Pool().SnapshotAccounts()) != 0 {
		t.Error("invalid create added account")
	}
}

func TestConcurrentSettingsKeepProxyClientInSync(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: DefaultPersistedConfig()})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	admin := rt.AdminHandler(AdminCallbacks{})
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			proxy := fmt.Sprintf("http://127.0.0.1:%d", 10000+i)
			rec := httptest.NewRecorder()
			admin.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings", strings.NewReader(`{"proxy_url":"`+proxy+`"}`)))
			if rec.Code != http.StatusOK {
				t.Errorf("settings status=%d", rec.Code)
			}
		}(i)
	}
	wg.Wait()
	transport, ok := rt.baseClient().Transport.(*http.Transport)
	if !ok {
		t.Fatal("unexpected transport")
	}
	proxy, err := transport.Proxy(httptest.NewRequest(http.MethodGet, "http://example.com", nil))
	if err != nil || proxy == nil || proxy.String() != rt.ConfigSnapshot().ProxyURL {
		t.Fatalf("proxy configuration and active client differ: client=%v config=%s error=%v", proxy, rt.ConfigSnapshot().ProxyURL, err)
	}
}

func TestRevokedOAuthRefreshTokenCanBeDeleted(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "oauth-revoked", Name: "OAuth", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "expired", RefreshToken: "revoked", ExpiresAt: time.Now().Add(-time.Hour).Unix()}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return jsonResponse(http.StatusBadRequest, map[string]any{"error": "invalid_grant"}), nil
		}
		return jsonResponse(http.StatusUnauthorized, map[string]any{}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	if _, err := rt.TestAccount(context.Background(), "oauth-revoked"); err != nil {
		t.Fatal(err)
	}
	removed, err := rt.DeleteInvalidAccounts()
	if err != nil || removed != 1 {
		t.Fatalf("revoked credential should be deleted: removed=%d err=%v", removed, err)
	}
}

func TestReplacedOAuthCredentialIsNotDeletedByOldTest(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "oauth-replaced", Name: "OAuth", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "expired", RefreshToken: "old", ExpiresAt: time.Now().Add(-time.Hour).Unix()}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusBadRequest, map[string]any{"error": "invalid_grant"}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	if _, err := rt.TestAccount(context.Background(), "oauth-replaced"); err != nil {
		t.Fatal(err)
	}
	rt.Pool().Update("oauth-replaced", func(a *Account) { a.RefreshToken = "new" })
	removed, err := rt.DeleteInvalidAccounts()
	if err != nil || removed != 0 {
		t.Fatalf("replaced credential was deleted: removed=%d err=%v", removed, err)
	}
}

func TestMaskedProxyWithoutSchemeIsRejected(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: DefaultPersistedConfig()})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	rec := httptest.NewRecorder()
	rt.AdminHandler(AdminCallbacks{}).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/accounts", strings.NewReader(`{"api_key":"ck_example","proxy":"***@host:8080"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("masked proxy without scheme accepted: %d", rec.Code)
	}
}

func TestProxyBindingRejectsInvalidURLsAtomically(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "account", Enabled: true, AuthKind: AuthKindAPIKey, APIKey: "ck_example", Proxy: "http://user:secret@host:8080"}}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	if err := rt.BindAccountsProxyBatch(map[string]string{"account": "***@host:8080"}); err == nil {
		t.Fatal("masked proxy accepted")
	}
	acct, _ := rt.Pool().Get("account")
	if acct.Proxy != "http://user:secret@host:8080" {
		t.Fatal("stored proxy changed")
	}
}

func TestConcurrentPersistenceDoesNotOverwriteNewerSnapshot(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var writesMu sync.Mutex
	var saved string
	var calls atomic.Int32
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: DefaultPersistedConfig(), OnSave: func(cfg PersistedConfig) error {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		writesMu.Lock()
		saved = cfg.ProxyURL
		writesMu.Unlock()
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	rt.cfgMu.Lock()
	rt.cfg.ProxyURL = "http://old:80"
	rt.cfgMu.Unlock()
	first := make(chan struct{})
	go func() { defer close(first); _ = rt.PersistConfig() }()
	<-entered
	rt.cfgMu.Lock()
	rt.cfg.ProxyURL = "http://new:80"
	rt.cfgMu.Unlock()
	second := make(chan struct{})
	go func() { defer close(second); _ = rt.PersistConfig() }()
	select {
	case <-second:
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-first
	<-second
	writesMu.Lock()
	got := saved
	writesMu.Unlock()
	if got != "http://new:80" {
		t.Fatalf("stale snapshot persisted: %s", got)
	}
}

func TestForbiddenAccountTestDoesNotDeleteCredential(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "forbidden-key", Enabled: true, AuthKind: AuthKindAPIKey, APIKey: "ck_example"}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusForbidden, map[string]any{"error": "regional restriction"}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	if _, err := rt.TestAccount(context.Background(), "forbidden-key"); err != nil {
		t.Fatal(err)
	}
	removed, err := rt.DeleteInvalidAccounts()
	if err != nil || removed != 0 {
		t.Fatalf("403 must not confirm invalid credential: removed=%d err=%v", removed, err)
	}
}

func TestReplacedAPIKeyIsNotDeletedByOldTest(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "key-replaced", Enabled: true, AuthKind: AuthKindAPIKey, APIKey: "ck_old"}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusUnauthorized, map[string]any{}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	if _, err := rt.TestAccount(context.Background(), "key-replaced"); err != nil {
		t.Fatal(err)
	}
	rt.Pool().Update("key-replaced", func(a *Account) { a.APIKey = "ck_new"; a.LastError = ""; a.FailCount = 0 })
	removed, err := rt.DeleteInvalidAccounts()
	if err != nil || removed != 0 {
		t.Fatalf("replaced API key was deleted: removed=%d err=%v", removed, err)
	}
}

func TestConcurrentAccountTestDoesNotOverwriteNewOAuthToken(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "oauth-race", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "old-access", RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(-time.Hour).Unix()}}
	started, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			close(started)
			<-release
			return jsonResponse(http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"accessToken": "stale-result", "refreshToken": "stale-refresh"}}), nil
		}
		return jsonResponse(http.StatusOK, map[string]any{"models": []any{map[string]any{"id": "example"}}}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = rt.TestAccount(context.Background(), "oauth-race") }()
	<-started
	rt.Pool().Update("oauth-race", func(a *Account) { a.AccessToken = "new-access"; a.RefreshToken = "new-refresh" })
	close(release)
	<-done
	acct, _ := rt.Pool().Get("oauth-race")
	if acct.AccessToken != "new-access" || acct.RefreshToken != "new-refresh" {
		t.Fatalf("new credentials overwritten: %s", acct.ID)
	}
}

func TestAdminRefreshDoesNotOverwriteReplacedCredential(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "admin-race", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "old-access", RefreshToken: "old-refresh"}}
	started, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-release
		return jsonResponse(http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"accessToken": "stale-access", "refreshToken": "stale-refresh"}}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		rt.AdminHandler(AdminCallbacks{}).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/accounts/admin-race/refresh", nil))
	}()
	<-started
	rt.Pool().Update("admin-race", func(a *Account) { a.AccessToken = "new-access"; a.RefreshToken = "new-refresh" })
	close(release)
	<-done
	acct, _ := rt.Pool().Get("admin-race")
	if acct.RefreshToken != "new-refresh" || rec.Code != http.StatusConflict {
		t.Fatalf("stale refresh changed credential or status: %d", rec.Code)
	}
}

func TestOAuthRefreshRequestUsesLatestCredentialGeneration(t *testing.T) {
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{ID: "generation", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "old", RefreshToken: "old-refresh"}}
	entered, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		token := r.Header.Get("X-Refresh-Token")
		if token == "old-refresh" {
			close(entered)
			<-release
		}
		return jsonResponse(http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"accessToken": token + "-access", "refreshToken": token}}), nil
	})}
	rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	old, _ := rt.Pool().Get("generation")
	done := make(chan struct{})
	go func() { defer close(done); _, _ = rt.oauth.RefreshAccount(context.Background(), old) }()
	<-entered
	newAccount := old
	newAccount.RefreshToken = "new-refresh"
	newDone := make(chan Account, 1)
	go func() {
		refreshed, _ := rt.oauth.RefreshAccount(context.Background(), newAccount)
		newDone <- refreshed
	}()
	select {
	case refreshed := <-newDone:
		if refreshed.RefreshToken != "new-refresh" {
			t.Error("refresh joined an older credential generation")
		}
	case <-time.After(200 * time.Millisecond):
		t.Error("new credential waited for old credential refresh")
	}
	close(release)
	<-done
}

func TestInferenceRefreshDoesNotOverwriteReplacedCredential(t *testing.T) {
	for _, reactive := range []bool{false, true} {
		t.Run(fmt.Sprintf("reactive=%t", reactive), func(t *testing.T) {
			cfg := DefaultPersistedConfig()
			expires := time.Now().Add(-time.Hour).Unix()
			if reactive {
				expires = time.Now().Add(time.Hour).Unix()
			}
			cfg.Accounts = []Account{{ID: "inference-race", Enabled: true, AuthKind: AuthKindOAuth, AccessToken: "old-access", RefreshToken: "old-refresh", ExpiresAt: expires}}
			started, release := make(chan struct{}), make(chan struct{})
			var staleSent atomic.Bool
			var firstRefresh sync.Once
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, oauthTokenRefresh) {
					firstRefresh.Do(func() { close(started); <-release })
					return jsonResponse(http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"accessToken": "stale-access", "refreshToken": "stale-refresh"}}), nil
				}
				if r.Header.Get("Authorization") == "Bearer stale-access" {
					staleSent.Store(true)
				}
				return jsonResponse(http.StatusUnauthorized, map[string]any{}), nil
			})}
			rt, err := NewRuntime(RuntimeOptions{InitialConfig: cfg, HTTPClient: client})
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Shutdown(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _, _, _ = rt.executeUpstreamStream(context.Background(), map[string]any{"model": "example"}, nil, AccountScope{})
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("refresh was not reached")
			}
			rt.Pool().Update("inference-race", func(a *Account) { a.AccessToken = "new-access"; a.RefreshToken = "new-refresh" })
			close(release)
			<-done
			acct, _ := rt.Pool().Get("inference-race")
			if acct.AccessToken != "new-access" || acct.RefreshToken != "new-refresh" || staleSent.Load() {
				t.Fatal("inference applied or sent stale credentials")
			}
		})
	}
}
