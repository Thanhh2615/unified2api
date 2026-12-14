package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"unified2api/internal/hub"
)

func TestArtifactTicketDoesNotExposeCredential(t *testing.T) {
	token, err := issueArtifactTicket("admin-secret", "user@example.com")
	if err != nil || strings.Contains(token, "admin-secret") {
		t.Fatalf("invalid ticket: %q %v", token, err)
	}
	credential, email, path, ok := artifactAuth(authPrefix + token + "/artifact")
	if !ok || credential != "admin-secret" || email != "user@example.com" || path != "/artifact" {
		t.Fatalf("ticket lookup failed: %q %q %q %v", credential, email, path, ok)
	}
	if cookies := mergeProxyCookies("claude2api_auth=admin-secret; browser=1", "sessionKey=2"); strings.Contains(cookies, "admin-secret") {
		t.Fatalf("auth cookie leaked upstream: %s", cookies)
	}
}

func TestMergeProxyCookiesStripsHubAndMirrorCookies(t *testing.T) {
	browser := "unified2api_session=hub-secret; unified2api_mirror_session=mirror-secret; unified2api_custom=custom-secret; csrf_token=csrf-secret; claude2api_auth=legacy-secret; pool_acct=user@example.com; pool_cid=cid-1; mirror=claude; browser_pref=dark; sessionKey=stale-browser-key"
	account := "sessionKey=sk-ant-real; anthropic-device-id=dev-123"

	got := mergeProxyCookies(browser, account)

	for _, forbidden := range []string{
		"unified2api_session",
		"unified2api_mirror_session",
		"unified2api_custom",
		"csrf_token",
		"claude2api_auth",
		"pool_acct",
		"pool_cid",
		"mirror=",
		"hub-secret",
		"mirror-secret",
		"custom-secret",
		"csrf-secret",
		"legacy-secret",
		"stale-browser-key",
	} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("forbidden token %q leaked into merged cookies: %q", forbidden, got)
		}
	}

	for _, required := range []string{
		"sessionKey=sk-ant-real",
		"anthropic-device-id=dev-123",
		"browser_pref=dark",
	} {
		if !strings.Contains(got, required) {
			t.Fatalf("expected cookie %q in merged cookies: %q", required, got)
		}
	}
}

func TestInjectPoolBarAutoHidesInIframe(t *testing.T) {
	in := []byte("<html><body><main>chat</main></body></html>")
	out := string(injectPoolBar(in, "alice@example.com"))

	if !strings.Contains(out, "__pool_bar__") {
		t.Fatalf("expected __pool_bar__ in output: %s", out)
	}
	if !strings.Contains(out, "alice@example.com") {
		t.Fatalf("expected escaped email in output: %s", out)
	}
	if !strings.Contains(out, "window.self !== window.top") {
		t.Fatalf("expected iframe self!==top hide script in output: %s", out)
	}
}

func TestMirrorAuthFailureEmitsParentPostMessageWithPrimaryOrigin(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/new", nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	req.Header.Set("Accept", "text/html")

	opts := hub.MirrorOptions{
		ValidateCredential: func(string) bool { return false },
		WebUIOrigins:       func() []string { return []string{"http://127.0.0.1:8081", "http://localhost:8081"} },
	}
	ServeMirrorReverseProxy(rec, req, true, opts)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "unified2api:mirror-auth-needed") {
		t.Fatalf("expected postMessage event type in body: %s", body)
	}
	if !strings.Contains(body, `"http://127.0.0.1:8081"`) {
		t.Fatalf("expected primary WebUI origin in postMessage targetOrigin, got: %s", body)
	}
	if strings.Contains(body, `"*"`) {
		t.Fatalf("must not use wildcard targetOrigin when primary origin is known: %s", body)
	}
}

func TestIsUCHostAndArtifactUnauthorized(t *testing.T) {
	if !IsUCHost("uc.localhost:8789") || !IsUCHost("uc.example.com") {
		t.Fatal("expected uc.* host to route to artifact sandbox")
	}
	if IsUCHost("127.0.0.1:8789") {
		t.Fatal("127.0.0.1 must not route as UC host")
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/artifact", nil)
	req.Host = "uc.localhost:8789"
	ServeMirrorReverseProxy(rec, req, false, hub.MirrorOptions{
		ValidateCredential: func(string) bool { return false },
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("UC unauthorized status = %d, want 401", rec.Code)
	}
}

func TestMirrorAuthFailurePostsToAllAllowedWebUIOriginsAndRendersFallback(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/new", nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	req.Header.Set("Accept", "text/html")

	opts := hub.MirrorOptions{
		ValidateCredential: func(string) bool { return false },
		WebUIOrigins:       func() []string { return []string{"http://127.0.0.1:8081", "http://localhost:8081"} },
	}
	ServeMirrorReverseProxy(rec, req, true, opts)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"http://127.0.0.1:8081"`,
		`"http://localhost:8081"`,
		"unified2api:mirror-auth-needed",
		"background:#0b0e14",
		"Mirror session",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in mirror auth fallback body: %s", want, body)
		}
	}
	if strings.Contains(body, `"*"`) {
		t.Fatalf("must not use wildcard targetOrigin when origins are known: %s", body)
	}
}

func TestIsUCHostDoesNotHijackLocalhostMainMirror(t *testing.T) {
	if IsUCHost("localhost:8789") {
		t.Fatal("bare localhost must not be hijacked as UC artifact host when WebUCHost is unset")
	}
	if !IsUCHost("uc.localhost:8789") {
		t.Fatal("uc.localhost must route as UC artifact host")
	}
}

// TestMirrorAuthFailureFailsClosedWithoutWebUIOrigins pins L-2: with no known
// WebUI origin the fallback page must stay dark (no wildcard postMessage), so a
// signed-in email can never be broadcast to an arbitrary parent frame.
func TestMirrorAuthFailureFailsClosedWithoutWebUIOrigins(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/new", nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	req.Header.Set("Accept", "text/html")

	ServeMirrorReverseProxy(rec, req, true, hub.MirrorOptions{
		ValidateCredential: func(string) bool { return false },
	})

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `"*"`) {
		t.Fatalf("must not fall back to wildcard postMessage targets: %s", body)
	}
	if !strings.Contains(body, "unified2api:mirror-auth-needed") {
		t.Fatalf("expected the fallback page to still render: %s", body)
	}
}
