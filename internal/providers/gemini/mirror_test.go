package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/providers/gemini/engine"
	"unified2api/internal/security"
)

func TestGeminiMirrorDirectorInjectsCookieAndSAPISIDHash(t *testing.T) {
	eng := &engine.Engine{}
	acct := &engine.MirrorAccountSecret{
		ID:       7,
		Label:    "work@example.com",
		Cookie:   "SID=abc; SAPISID=test-sapisid-secret; OSID=osid-val",
		AuthUser: 2,
	}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/", nil)
	req.Header.Set("Cookie", hub.MirrorCookieName+"=secret-session; "+geminiAccountCookie+"=7; pref=dark")
	req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, &geminiMirrorCtx{
		account:      acct,
		eng:          eng,
		mirrorOrigin: "http://127.0.0.1:8790",
	}))

	geminiMirrorDirector(req)

	if req.URL.Scheme != "https" || req.URL.Host != geminiUpstreamHost {
		t.Fatalf("upstream URL = %s://%s, want https://%s", req.URL.Scheme, req.URL.Host, geminiUpstreamHost)
	}
	if req.URL.Path != "/u/2/app" {
		t.Fatalf("rewritten root path = %q, want /u/2/app", req.URL.Path)
	}
	if got := req.Header.Get("Origin"); got != "https://gemini.google.com" {
		t.Fatalf("Origin = %q, want https://gemini.google.com", got)
	}
	if got := req.Header.Get("Authorization"); !strings.HasPrefix(got, "SAPISIDHASH ") {
		t.Fatalf("Authorization = %q, want SAPISIDHASH prefix", got)
	}
	cookie := req.Header.Get("Cookie")
	if strings.Contains(cookie, hub.MirrorCookieName) || strings.Contains(cookie, geminiAccountCookie) {
		t.Fatalf("internal mirror cookies leaked upstream: %q", cookie)
	}
	if !strings.Contains(cookie, "SAPISID=test-sapisid-secret") || strings.Contains(cookie, "pref=dark") {
		t.Fatal("request did not use only the selected account cookie")
	}
}

func TestGeminiMirrorModifyResponseStripsCSPAndHandlesLoginRedirect(t *testing.T) {
	mc := &geminiMirrorCtx{
		account:  &engine.MirrorAccountSecret{ID: 3, Label: "team@example.com"},
		isIframe: true,
		webuiOrigins: func() []string {
			return []string{"http://localhost:8081"}
		},
		mirrorOrigin: "http://localhost:8790",
	}

	t.Run("rewrites html origin and strips frame headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "https://gemini.google.com/app", nil)
		req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, mc))
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":            {"text/html; charset=utf-8"},
				"X-Frame-Options":         {"DENY"},
				"Content-Security-Policy": {"frame-ancestors 'none'"},
				"Set-Cookie":              {"NID=123; Domain=.google.com; Path=/; Secure"},
			},
			Body:    io.NopCloser(bytes.NewBufferString(`<a href="https://gemini.google.com/app">Go</a>`)),
			Request: req,
		}
		if err := geminiMirrorModifyResponse(resp); err != nil {
			t.Fatalf("geminiMirrorModifyResponse error: %v", err)
		}
		if resp.Header.Get("X-Frame-Options") != "" || resp.Header.Get("Content-Security-Policy") != "" {
			t.Fatalf("expected XFO and CSP stripped, got XFO=%q CSP=%q",
				resp.Header.Get("X-Frame-Options"), resp.Header.Get("Content-Security-Policy"))
		}
		if setCookie := resp.Header.Get("Set-Cookie"); setCookie != "" {
			t.Fatal("upstream cookie must not be written to the shared mirror browser jar")
		}
		body, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(body), "http://localhost:8790/app") {
			t.Fatalf("body not rewritten: %s", string(body))
		}
	})

	t.Run("converts iframe ServiceLogin redirect into auth-needed postMessage", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "https://gemini.google.com/app", nil)
		req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, mc))
		resp := &http.Response{
			StatusCode: http.StatusFound,
			Header: http.Header{
				"Location": {"https://accounts.google.com/ServiceLogin?continue=https://gemini.google.com/app"},
			},
			Body:    io.NopCloser(strings.NewReader("")),
			Request: req,
		}
		if err := geminiMirrorModifyResponse(resp); err != nil {
			t.Fatalf("geminiMirrorModifyResponse error: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(body), "unified2api:mirror-auth-needed") {
			t.Fatalf("expected postMessage payload, got: %s", string(body))
		}
	})
}

func TestGeminiMirrorLaunchTicketSetsCookiesAndCSP(t *testing.T) {
	p, accountID := newSeededGeminiMirrorProvider(t)
	broker := hub.NewMirrorBroker()
	ticket, err := broker.IssueTicket(strconv.FormatInt(accountID, 10))
	if err != nil {
		t.Fatalf("IssueTicket failed: %v", err)
	}
	h, err := p.MirrorHandler(hub.MirrorOptions{
		ValidateCredential: broker.ValidateCredential,
		ConsumeTicket:      broker.ConsumeTicket,
		WebUIOrigins:       func() []string { return []string{"http://127.0.0.1:8081"} },
	})
	if err != nil {
		t.Fatalf("MirrorHandler error: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/__hub_launch?ticket="+ticket, nil)
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/u/2/app" {
		t.Fatalf("Location = %q, want /u/2/app", loc)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "http://127.0.0.1:8081") {
		t.Fatalf("CSP = %q, want frame-ancestors with WebUI origin", csp)
	}
	var sessionCookie, accountCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == hub.MirrorCookieName && c.Value != "" {
			sessionCookie = c
		}
		if c.Name == geminiAccountCookie && c.Value == strconv.FormatInt(accountID, 10) {
			accountCookie = c
		}
	}
	if sessionCookie == nil || accountCookie == nil {
		t.Fatal("expected mirror session and selected account cookies to be set")
	}

	// Replaying the consumed single-use ticket WITHOUT a valid session cookie must fail with 401.
	unauthReplayRec := httptest.NewRecorder()
	unauthReplayReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/__hub_launch?ticket="+ticket, nil)
	h.ServeHTTP(unauthReplayRec, unauthReplayReq)
	if unauthReplayRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated replay status = %d, want 401", unauthReplayRec.Code)
	}

	// Replaying the consumed ticket WITH an already-valid mirror session cookie must reuse
	// the active session cleanly instead of flashing 401 in an embedded iframe.
	authReplayRec := httptest.NewRecorder()
	authReplayReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/__hub_launch?ticket="+ticket, nil)
	authReplayReq.AddCookie(sessionCookie)
	authReplayReq.AddCookie(accountCookie)
	h.ServeHTTP(authReplayRec, authReplayReq)
	if authReplayRec.Code != http.StatusFound {
		t.Fatalf("authenticated replay status = %d, want 302: %s", authReplayRec.Code, authReplayRec.Body.String())
	}
	if loc := authReplayRec.Header().Get("Location"); loc != "/u/2/app" {
		t.Fatalf("authenticated replay Location = %q, want /u/2/app", loc)
	}
}

func TestGeminiMirrorAdminRejectsLaunchWhenNotListening(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: tmp,
			Auth:    hub.AuthConfig{Username: "admin", Password: "super-long-admin-password"},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"gemini": {
				Enabled: false,
				Mirror:  &hub.MirrorConfig{Enabled: true, Listen: "127.0.0.1:8790", LegacyAPIEnabled: false},
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}

	p := &Provider{store: store}
	t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
	broker := hub.NewMirrorBroker()
	h := p.AdminHandler(hub.AdminDeps{
		IssueMirrorTicket: broker.IssueTicket,
		MirrorLaunchURLs: func(r *http.Request, ticket string) (string, string) {
			u := "http://127.0.0.1:8790/__hub_launch?ticket=" + ticket
			return u, u
		},
		MirrorListening: func() bool { return false },
	})

	poolRec := httptest.NewRecorder()
	h.ServeHTTP(poolRec, httptest.NewRequest(http.MethodGet, "/mirror/pool", nil))
	if poolRec.Code != http.StatusOK {
		t.Fatalf("GET /mirror/pool = %d: %s", poolRec.Code, poolRec.Body.String())
	}
	var poolResp struct {
		MirrorEnabled   bool   `json:"mirror_enabled"`
		MirrorListen    string `json:"mirror_listen"`
		MirrorListening bool   `json:"mirror_listening"`
		RestartRequired bool   `json:"restart_required"`
	}
	if err := json.Unmarshal(poolRec.Body.Bytes(), &poolResp); err != nil {
		t.Fatalf("decode /mirror/pool: %v", err)
	}
	if !poolResp.MirrorEnabled || poolResp.MirrorListening || !poolResp.RestartRequired || poolResp.MirrorListen != "127.0.0.1:8790" {
		t.Fatalf("unexpected /mirror/pool flags: %+v", poolResp)
	}

	launchRec := httptest.NewRecorder()
	h.ServeHTTP(launchRec, httptest.NewRequest(http.MethodPost, "/mirror/launch", strings.NewReader(`{}`)))
	if launchRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /mirror/launch = %d, want 503: %s", launchRec.Code, launchRec.Body.String())
	}
	if !strings.Contains(launchRec.Body.String(), `"mirror_restart_required"`) || !strings.Contains(launchRec.Body.String(), `"restart_required":true`) {
		t.Fatalf("unexpected 503 body: %s", launchRec.Body.String())
	}
}

func TestGeminiMirrorCompanionHostProxyAndWebChannelAuth(t *testing.T) {
	eng := &engine.Engine{}
	acct := &engine.MirrorAccountSecret{
		ID:       9,
		Label:    "pro@example.com",
		Cookie:   "SID=abc; SAPISID=test-sapisid-secret; OSID=osid-val",
		AuthUser: 1,
	}

	t.Run("routes webchannel companion host and injects SAPISIDHASH into $httpHeaders", func(t *testing.T) {
		rawURL := "http://127.0.0.1:8790/__u2a_host/geminiweb-pa.clients6.google.com/v1/processSession?VER=8&RID=123&%24httpHeaders=X-Goog-Api-Key%3AAIzaTest%0D%0AAuthorization%3ASAPISIDHASH+stale%0D%0AX-WebChannel-Content-Type%3Aapplication%2Fx-protobuf%0D%0A"
		req := httptest.NewRequest(http.MethodPost, rawURL, strings.NewReader("count=0"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Goog-Ext-73010989-Jspb", "[0]")
		req.Header.Set("X-Server-Token", "tok-123")

		targetHost, rewrittenPath, allowed := resolveGeminiMirrorUpstream(req.URL.Path)
		if !allowed || targetHost != "geminiweb-pa.clients6.google.com" || rewrittenPath != "/v1/processSession" {
			t.Fatalf("resolveGeminiMirrorUpstream = (%q, %q, %v)", targetHost, rewrittenPath, allowed)
		}

		req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, &geminiMirrorCtx{
			account:      acct,
			eng:          eng,
			mirrorOrigin: "http://127.0.0.1:8790",
			upstreamHost: targetHost,
			upstreamPath: rewrittenPath,
		}))
		geminiMirrorDirector(req)

		if req.URL.Scheme != "https" || req.URL.Host != "geminiweb-pa.clients6.google.com" || req.Host != "geminiweb-pa.clients6.google.com" {
			t.Fatalf("unexpected upstream URL/Host: %s (Host=%q)", req.URL.String(), req.Host)
		}
		if req.URL.Path != "/v1/processSession" {
			t.Fatalf("unexpected path: %q", req.URL.Path)
		}
		if got := req.Header.Get("X-Goog-Ext-73010989-Jspb"); got != "[0]" {
			t.Fatalf("expected X-Goog-Ext-73010989-Jspb forwarded, got %q", got)
		}
		if got := req.Header.Get("X-Server-Token"); got != "tok-123" {
			t.Fatalf("expected X-Server-Token forwarded, got %q", got)
		}
		if got := req.Header.Get("Sec-Fetch-Site"); got != "same-site" {
			t.Fatalf("Sec-Fetch-Site = %q, want same-site", got)
		}
		httpHeaders := req.URL.Query().Get("$httpHeaders")
		if !strings.Contains(httpHeaders, "X-Goog-Api-Key:AIzaTest") {
			t.Fatalf("$httpHeaders lost API key: %q", httpHeaders)
		}
		if strings.Contains(httpHeaders, "stale") {
			t.Fatalf("$httpHeaders kept stale Authorization: %q", httpHeaders)
		}
		if !strings.Contains(httpHeaders, "Authorization:SAPISIDHASH ") {
			t.Fatalf("$httpHeaders missing fresh SAPISIDHASH: %q", httpHeaders)
		}
		if !strings.Contains(httpHeaders, "X-Goog-AuthUser:1") {
			t.Fatalf("$httpHeaders missing X-Goog-AuthUser:1: %q", httpHeaders)
		}
		if req.Header.Get("Authorization") != "" {
			t.Fatalf("processSession should carry Authorization inside $httpHeaders only, got header %q", req.Header.Get("Authorization"))
		}
	})

	t.Run("strips cookies and auth for public gstatic companion assets", func(t *testing.T) {
		targetHost, rewrittenPath, allowed := resolveGeminiMirrorUpstream("/__u2a_host/www.gstatic.com/bg3/boq-bard-web/islands/assets/test.js")
		if !allowed || targetHost != "www.gstatic.com" || rewrittenPath != "/bg3/boq-bard-web/islands/assets/test.js" {
			t.Fatalf("unexpected gstatic resolution: (%q, %q, %v)", targetHost, rewrittenPath, allowed)
		}
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/__u2a_host/www.gstatic.com/bg3/boq-bard-web/islands/assets/test.js", nil)
		req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, &geminiMirrorCtx{
			account:      acct,
			eng:          eng,
			mirrorOrigin: "http://127.0.0.1:8790",
			upstreamHost: targetHost,
			upstreamPath: rewrittenPath,
		}))
		geminiMirrorDirector(req)
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			t.Fatalf("gstatic request must not leak Cookie or Authorization: cookie=%q auth=%q", req.Header.Get("Cookie"), req.Header.Get("Authorization"))
		}
	})

	t.Run("rejects disallowed companion hosts to prevent SSRF", func(t *testing.T) {
		for _, path := range []string{
			"/__u2a_host/evil.example.com/secret",
			"/__u2a_host/169.254.169.254/latest/meta-data/",
			"/__u2a_host/www.gstatic.com/other/file.js",
		} {
			if _, _, allowed := resolveGeminiMirrorUpstream(path); allowed {
				t.Fatalf("expected disallowed path %q to be rejected", path)
			}
		}
	})

	t.Run("rewrites companion origins in HTML and JSON responses", func(t *testing.T) {
		mc := &geminiMirrorCtx{
			account:      acct,
			mirrorOrigin: "http://localhost:8790",
		}
		req := httptest.NewRequest(http.MethodGet, "https://gemini.google.com/app", nil)
		req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, mc))
		htmlBody := `{"wc":"https://geminiweb-pa.clients6.google.com","up":"https://push.clients6.google.com/upload/","waa":"https://waa-pa.clients6.google.com","s":"https://www.gstatic.com/bg3/boq-bard-web/x.js","g":"https://www.gstatic.com/gemini/spark/glow.svg"}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":      {"text/html; charset=utf-8"},
				"X-Goog-Upload-Url": {"https://push.clients6.google.com/upload/abc"},
			},
			Body:    io.NopCloser(strings.NewReader(htmlBody)),
			Request: req,
		}
		if err := geminiMirrorModifyResponse(resp); err != nil {
			t.Fatalf("modify response: %v", err)
		}
		out, _ := io.ReadAll(resp.Body)
		bodyStr := string(out)
		for _, want := range []string{
			"http://localhost:8790/__u2a_host/geminiweb-pa.clients6.google.com",
			"http://localhost:8790/__u2a_host/push.clients6.google.com/upload/",
			"http://localhost:8790/__u2a_host/waa-pa.clients6.google.com",
			"http://localhost:8790/__u2a_host/www.gstatic.com/bg3/boq-bard-web/x.js",
			"http://localhost:8790/__u2a_host/www.gstatic.com/gemini/spark/glow.svg",
		} {
			if !strings.Contains(bodyStr, want) {
				t.Fatalf("rewritten body missing %q: %s", want, bodyStr)
			}
		}
		if got := resp.Header.Get("X-Goog-Upload-URL"); got != "http://localhost:8790/__u2a_host/push.clients6.google.com/upload/abc" {
			t.Fatalf("X-Goog-Upload-URL = %q", got)
		}
	})
}

func newSeededGeminiMirrorProvider(t *testing.T) (*Provider, int64) {
	t.Helper()
	p, err := NewProvider(newGeminiTestStore(t, true), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { shutdownGeminiProvider(t, p) })
	if !p.Enabled() {
		t.Fatal("Gemini provider did not start")
	}
	seed := httptest.NewRecorder()
	p.AdminHandler(hub.AdminDeps{}).ServeHTTP(seed, httptest.NewRequest(http.MethodPost, "/cookies/sync", strings.NewReader(`{"label":"available","authuser":2,"cookie":"SAPISID=test; __Secure-1PSID=test; OSID=test; SIDCC=old"}`)))
	if seed.Code != http.StatusOK {
		t.Fatalf("seed account: status = %d", seed.Code)
	}
	var result struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(seed.Body.Bytes(), &result); err != nil || result.ID <= 0 {
		t.Fatal("seed account did not return an ID")
	}
	return p, result.ID
}

func TestGeminiMirrorRejectsUnavailableSelectedAccountAtTicketRedemption(t *testing.T) {
	p, _ := newSeededGeminiMirrorProvider(t)
	broker := hub.NewMirrorBroker()
	ticket, err := broker.IssueTicket("999999")
	if err != nil {
		t.Fatal(err)
	}
	h := p.mirrorLaunchHandler(hub.MirrorOptions{
		ConsumeTicket:      broker.ConsumeTicket,
		ValidateCredential: broker.ValidateCredential,
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/__hub_launch?ticket="+ticket, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unavailable selected account: status = %d, want 404", rec.Code)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == hub.MirrorCookieName || cookie.Name == geminiAccountCookie {
			t.Fatalf("unavailable account must not establish a session or account selection")
		}
	}
}

// The proxy must never use a different account when an explicit selection is stale.
func TestGeminiMirrorRejectsStaleSelectedAccountCookie(t *testing.T) {
	p, _ := newSeededGeminiMirrorProvider(t)
	proxyCalled := false
	rp := &httputil.ReverseProxy{
		Director: func(*http.Request) { proxyCalled = true },
		Transport: geminiMirrorRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
		}),
	}
	opts := hub.MirrorOptions{ValidateCredential: func(string) bool { return true }}
	for _, selected := range []string{"999999", "invalid"} {
		req := httptest.NewRequest(http.MethodGet, "/app", nil)
		req.AddCookie(&http.Cookie{Name: hub.MirrorCookieName, Value: "valid-session"})
		req.AddCookie(&http.Cookie{Name: geminiAccountCookie, Value: selected})
		rec := httptest.NewRecorder()
		p.serveMirrorProxy(rec, req, rp, opts)
		if rec.Code != http.StatusUnauthorized || proxyCalled {
			t.Errorf("stale selected account: status = %d, proxy called = %v", rec.Code, proxyCalled)
		}
	}
	// Legacy requests with no explicit selection still retain auto-selection.
	proxyCalled = false
	req := httptest.NewRequest(http.MethodGet, "/app", nil)
	req.AddCookie(&http.Cookie{Name: hub.MirrorCookieName, Value: "valid-session"})
	rec := httptest.NewRecorder()
	p.serveMirrorProxy(rec, req, rp, opts)
	if rec.Code != http.StatusOK || !proxyCalled {
		t.Errorf("automatic selection: status = %d, proxy called = %v", rec.Code, proxyCalled)
	}
}

type geminiMirrorRoundTripFunc func(*http.Request) (*http.Response, error)

func (f geminiMirrorRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// Exercise an upstream refresh and the next request without any real credentials.
func TestGeminiMirrorPersistsRefreshedCookieForNextRequest(t *testing.T) {
	p, id := newSeededGeminiMirrorProvider(t)
	eng := p.activeEngine()
	acct := eng.MirrorAccountByID(id)
	ctx := &geminiMirrorCtx{account: acct, eng: eng, mirrorOrigin: "http://localhost:8790"}
	req := httptest.NewRequest(http.MethodGet, "https://gemini.google.com/app", nil)
	req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, ctx))
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{
		"Set-Cookie": {"SIDCC=fresh; Domain=.google.com; Path=/; Secure"},
	}, Body: io.NopCloser(strings.NewReader("")), Request: req}
	if err := geminiMirrorModifyResponse(resp); err != nil {
		t.Fatal(err)
	}
	updated := eng.MirrorAccountByID(id)
	next := httptest.NewRequest(http.MethodGet, "http://localhost:8790/app", nil)
	next = next.WithContext(context.WithValue(next.Context(), geminiMirrorCtxKey{}, &geminiMirrorCtx{
		account: updated, eng: eng,
	}))
	geminiMirrorDirector(next)
	if !strings.Contains(next.Header.Get("Cookie"), "SIDCC=fresh") || strings.Contains(next.Header.Get("Cookie"), "SIDCC=old") {
		t.Error("refreshed account cookie was not used on the next request")
	}
}

func TestGeminiMirrorDoesNotApplyLateRefreshToReplacedSession(t *testing.T) {
	p, id := newSeededGeminiMirrorProvider(t)
	eng := p.activeEngine()
	old := eng.MirrorAccountByID(id)
	seed := httptest.NewRecorder()
	p.AdminHandler(hub.AdminDeps{}).ServeHTTP(seed, httptest.NewRequest(http.MethodPost, "/cookies/sync", strings.NewReader(`{"label":"available","authuser":2,"cookie":"SAPISID=replacement; __Secure-1PSID=replacement; OSID=test; SIDCC=current"}`)))
	if seed.Code != http.StatusOK {
		t.Fatalf("replace account: status = %d", seed.Code)
	}
	ctx := &geminiMirrorCtx{account: old, eng: eng, mirrorOrigin: "http://localhost:8790"}
	req := httptest.NewRequest(http.MethodGet, "https://gemini.google.com/app", nil)
	req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, ctx))
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{
		"Set-Cookie": {"SIDCC=late; Domain=.google.com; Path=/; Secure"},
	}, Body: io.NopCloser(strings.NewReader("")), Request: req}
	if err := geminiMirrorModifyResponse(resp); err != nil {
		t.Fatal(err)
	}
	current := eng.MirrorAccountByID(id)
	if current == nil || !strings.Contains(current.Cookie, "SIDCC=current") || strings.Contains(current.Cookie, "SIDCC=late") {
		t.Fatal("late response changed a replacement session")
	}
}

func TestGeminiMirrorDirectorKeepsSelectedSlotAndDoesNotMixBrowserAuth(t *testing.T) {
	acct := &engine.MirrorAccountSecret{ID: 1, AuthUser: 2, Cookie: "SAPISID=selected; __Secure-1PSID=selected; OSID=selected"}
	for _, tc := range []struct{ path, want string }{
		{"/", "/u/2/app"},
		{"/app", "/u/2/app"},
		{"/u/2/app", "/u/2/app"},
		{"/u/2/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate", "/u/2/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://localhost:8790"+tc.path, nil)
			req.Header.Set("Cookie", "pref=dark; SID=other-account; __Secure-3PSID=other-account; unified2api_session=synthetic-admin-session")
			req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, &geminiMirrorCtx{
				account: acct, eng: &engine.Engine{},
			}))
			geminiMirrorDirector(req)
			if req.URL.Path != tc.want {
				t.Errorf("upstream path = %q, want %q", req.URL.Path, tc.want)
			}
			cookie := req.Header.Get("Cookie")
			if strings.Contains(cookie, "SID=other-account") || strings.Contains(cookie, "__Secure-3PSID=other-account") || strings.Contains(cookie, "unified2api_session") {
				t.Error("browser account or Hub session leaked into selected account request")
			}
			if !strings.Contains(cookie, "SAPISID=selected") {
				t.Error("selected account cookie missing")
			}
		})
	}
}

func TestGeminiMirrorRejectsMismatchedSlotBeforeUpstream(t *testing.T) {
	p, id := newSeededGeminiMirrorProvider(t)
	called := false
	rp := &httputil.ReverseProxy{
		Director: func(*http.Request) { called = true },
		Transport: geminiMirrorRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
		}),
	}
	opts := hub.MirrorOptions{ValidateCredential: func(string) bool { return true }}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/u/1/_/BardChatUi/data/action"},
		{http.MethodPost, "/_/BardChatUi/data/action"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			called = false
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("payload"))
			req.AddCookie(&http.Cookie{Name: hub.MirrorCookieName, Value: "valid-session"})
			req.AddCookie(&http.Cookie{Name: geminiAccountCookie, Value: strconv.FormatInt(id, 10)})
			rec := httptest.NewRecorder()
			p.serveMirrorProxy(rec, req, rp, opts)
			if rec.Code != http.StatusConflict || rec.Header().Get("Location") != "" || called {
				t.Errorf("slot %s: status = %d, upstream called = %v", tc.path, rec.Code, called)
			}
		})
	}
}

func TestGeminiMirrorDoesNotFollowWrongSlotRedirect(t *testing.T) {
	acct := &engine.MirrorAccountSecret{ID: 1, AuthUser: 2}
	for _, location := range []string{"/app", "https://gemini.google.com/app?redirect=1"} {
		req := httptest.NewRequest(http.MethodGet, "https://gemini.google.com/u/2/app", nil)
		req = req.WithContext(context.WithValue(req.Context(), geminiMirrorCtxKey{}, &geminiMirrorCtx{
			account: acct, isIframe: true, mirrorOrigin: "http://localhost:8790",
		}))
		resp := &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {location}}, Body: io.NopCloser(strings.NewReader("")), Request: req}
		if err := geminiMirrorModifyResponse(resp); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusConflict || resp.Header.Get("Location") != "" {
			t.Errorf("slot redirect status = %d, Location = %q", resp.StatusCode, resp.Header.Get("Location"))
		}
	}
}

func TestGeminiMirrorRefreshOnlyAcceptsSharedRootCookieScope(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://gemini.google.com/u/2/app", nil)
	resp := &http.Response{Request: req, Header: http.Header{"Set-Cookie": {
		"SIDCC=allowed; Domain=.google.com; Path=/; Secure",
		"__Secure-1PSIDCC=wrong-path; Domain=.google.com; Path=/u/2; Secure",
		"__Secure-3PSIDCC=host-only; Path=/; Secure",
		"__Secure-1PSIDTS=default-path; Domain=.google.com; Secure",
		"__Secure-3PSIDTS=wrong-domain; Domain=.example.test; Path=/; Secure",
	}}}
	got := geminiMirrorRefreshCookies(resp)
	if len(got) != 1 || got[0] != "SIDCC=allowed" {
		t.Errorf("accepted %d cookies, want only shared root scope", len(got))
	}
}

func TestGeminiMirrorRejectsCrossSiteAccountSelection(t *testing.T) {
	p, id := newSeededGeminiMirrorProvider(t)
	opts := hub.MirrorOptions{ValidateCredential: func(string) bool { return true }}
	req := httptest.NewRequest(http.MethodGet, "/pool/select?id="+strconv.FormatInt(id, 10), nil)
	req.AddCookie(&http.Cookie{Name: hub.MirrorCookieName, Value: "valid-session"})
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h, err := p.MirrorHandler(opts)
	if err != nil {
		t.Fatal(err)
	}
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || len(rec.Result().Cookies()) != 0 {
		t.Errorf("cross-site account selection: status = %d, cookies = %d", rec.Code, len(rec.Result().Cookies()))
	}
}
