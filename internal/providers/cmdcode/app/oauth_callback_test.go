package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func parseLoopbackCallbackAndState(t *testing.T, authURL string) (string, string) {
	t.Helper()
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse auth URL %q: %v", authURL, err)
	}
	callbackURL := parsed.Query().Get("callback")
	state := parsed.Query().Get("state")
	if callbackURL == "" || state == "" {
		t.Fatalf("auth URL missing callback/state: %q", authURL)
	}
	return callbackURL, state
}

func waitForOAuthTerminalState(t *testing.T, rt *Runtime, timeout time.Duration) OAuthStatusView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := rt.OAuthStatus()
		if st.State != "pending" {
			return st
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for OAuth state to leave pending (last=%+v)", rt.OAuthStatus())
	return OAuthStatusView{}
}

func TestOAuthLoopbackCallbackJSONAndFormRedirect(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)

	rt, err := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// 1. JSON loopback POST with trusted Origin succeeds and writes zero CWD scratch files.
	authURL, already, err := rt.StartOAuth("")
	if err != nil || already {
		t.Fatalf("StartOAuth JSON: url=%q already=%v err=%v", authURL, already, err)
	}
	callbackURL, state := parseLoopbackCallbackAndState(t, authURL)

	payload, _ := json.Marshal(map[string]string{
		"apiKey":   "cc-oauth-json-key",
		"state":    state,
		"userId":   "u-json",
		"userName": "json@example.com",
		"keyName":  "cli",
	})
	req, _ := http.NewRequest(http.MethodPost, callbackURL, strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://commandcode.ai")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("POST loopback JSON: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("JSON callback status = %d, body = %s", resp.StatusCode, bodyBytes)
	}

	st := waitForOAuthTerminalState(t, rt, 3*time.Second)
	if st.State != "success" || st.AccountName != "json@example.com" {
		t.Fatalf("status = %+v, want success/json@example.com", st)
	}

	for _, forbidden := range []string{".oauth_state", ".oauth_url", "config.yaml", "usage.json"} {
		if _, statErr := os.Stat(forbidden); !os.IsNotExist(statErr) {
			t.Fatalf("unexpected scratch file %q created in CWD (err=%v)", forbidden, statErr)
		}
	}

	// 2. Form POST issues 303 See Other to /callback/complete, and complete page renders 200 HTML.
	rt.CancelOAuth()
	authURL2, _, err := rt.StartOAuth("")
	if err != nil {
		t.Fatalf("StartOAuth Form: %v", err)
	}
	callbackURL2, state2 := parseLoopbackCallbackAndState(t, authURL2)

	form := url.Values{
		"apiKey":   {"cc-oauth-form-key"},
		"state":    {state2},
		"userId":   {"u-form"},
		"userName": {"form@example.com"},
		"keyName":  {"cli"},
	}
	noRedirectClient := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	formReq, _ := http.NewRequest(http.MethodPost, callbackURL2, strings.NewReader(form.Encode()))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formResp, err := noRedirectClient.Do(formReq)
	if err != nil {
		t.Fatalf("POST loopback form: %v", err)
	}
	_ = formResp.Body.Close()
	if formResp.StatusCode != http.StatusSeeOther || formResp.Header.Get("Location") != "/callback/complete" {
		t.Fatalf("form redirect = %d loc=%q, want 303 /callback/complete", formResp.StatusCode, formResp.Header.Get("Location"))
	}

	cbParsed, _ := url.Parse(callbackURL2)
	completeResp, err := (&http.Client{Timeout: 3 * time.Second}).Get(fmt.Sprintf("http://%s/callback/complete", cbParsed.Host))
	if err != nil {
		t.Fatalf("GET /callback/complete: %v", err)
	}
	completeHTML, _ := io.ReadAll(completeResp.Body)
	_ = completeResp.Body.Close()
	if completeResp.StatusCode != http.StatusOK || !strings.Contains(string(completeHTML), "Authorization Complete") {
		t.Fatalf("complete page = %d %s", completeResp.StatusCode, completeHTML)
	}

	st2 := waitForOAuthTerminalState(t, rt, 3*time.Second)
	if st2.State != "success" || st2.AccountName != "form@example.com" {
		t.Fatalf("second status = %+v, want success/form@example.com", st2)
	}
}

func TestOAuthCallbackRejectsMissingStateOnErrorAndUntrustedOrigin(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	authURL, _, err := rt.StartOAuth("")
	if err != nil {
		t.Fatalf("StartOAuth: %v", err)
	}
	callbackURL, state := parseLoopbackCallbackAndState(t, authURL)
	client := &http.Client{Timeout: 3 * time.Second}

	// 1. Untrusted Origin must be rejected with 403 even with valid state.
	validBody, _ := json.Marshal(map[string]string{
		"apiKey":   "cc-untrusted-origin",
		"state":    state,
		"userName": "evil@example.com",
	})
	req, _ := http.NewRequest(http.MethodPost, callbackURL, strings.NewReader(string(validBody)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST untrusted Origin: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("untrusted Origin status = %d, want 403", resp.StatusCode)
	}
	if rt.OAuthStatus().State != "pending" {
		t.Fatalf("flow left pending after untrusted Origin: %+v", rt.OAuthStatus())
	}

	// 2. Error callback with empty state (body OR query) must be rejected with 403 so unauthenticated CSRF cannot abort pending flow.
	for _, tc := range []struct {
		name string
		url  string
		body string
	}{
		{name: "json empty state", url: callbackURL, body: `{"error":"access_denied"}`},
		{name: "query error empty state", url: callbackURL + "?error=access_denied", body: `{}`},
	} {
		errReq, _ := http.NewRequest(http.MethodPost, tc.url, strings.NewReader(tc.body))
		errReq.Header.Set("Content-Type", "application/json")
		errResp, err := client.Do(errReq)
		if err != nil {
			t.Fatalf("%s request: %v", tc.name, err)
		}
		_ = errResp.Body.Close()
		if errResp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s status = %d, want 403", tc.name, errResp.StatusCode)
		}
		if rt.OAuthStatus().State != "pending" {
			t.Fatalf("%s aborted pending OAuth flow: %+v", tc.name, rt.OAuthStatus())
		}
	}

	// 3. Error callback with valid state sanitizes control characters and fails the flow.
	rawErr := "denied\r\ninjected-log\x00" + strings.Repeat("a", 300)
	signedErrBody, _ := json.Marshal(map[string]string{
		"state": state,
		"error": rawErr,
	})
	signedReq, _ := http.NewRequest(http.MethodPost, callbackURL, strings.NewReader(string(signedErrBody)))
	signedReq.Header.Set("Content-Type", "application/json")
	signedResp, err := client.Do(signedReq)
	if err != nil {
		t.Fatalf("signed error callback: %v", err)
	}
	_ = signedResp.Body.Close()
	if signedResp.StatusCode != http.StatusOK {
		t.Fatalf("signed error callback status = %d, want 200", signedResp.StatusCode)
	}

	st := waitForOAuthTerminalState(t, rt, 3*time.Second)
	if st.State != "failed" {
		t.Fatalf("state after signed error = %+v, want failed", st)
	}
	if strings.ContainsAny(st.Error, "\r\n\x00") || len(st.Error) > 260 {
		t.Fatalf("unsanitized/unbounded oauth error: %q (len=%d)", st.Error, len(st.Error))
	}
}

func TestOAuthFinalizeSinglePassAndPersistFailure(t *testing.T) {
	t.Run("concurrent loopback callback and CompleteOAuth finalize once", func(t *testing.T) {
		var saveCount atomic.Int32
		rt, err := NewRuntime(RuntimeOptions{
			DataDir: t.TempDir(),
			OnSave: func(cfg PersistedConfig) error {
				saveCount.Add(1)
				time.Sleep(25 * time.Millisecond)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		defer func() { _ = rt.Shutdown(context.Background()) }()

		authURL, _, err := rt.StartOAuth("")
		if err != nil {
			t.Fatalf("StartOAuth: %v", err)
		}
		callbackURL, state := parseLoopbackCallbackAndState(t, authURL)
		redirectURL := fmt.Sprintf("%s?apiKey=%s&state=%s&userName=%s",
			callbackURL,
			url.QueryEscape("cc-race-key"),
			url.QueryEscape(state),
			url.QueryEscape("race@example.com"),
		)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			payload := fmt.Sprintf(`{"apiKey":"cc-race-key","state":%q,"userName":"race@example.com"}`, state)
			resp, err := (&http.Client{Timeout: 3 * time.Second}).Post(callbackURL, "application/json", strings.NewReader(payload))
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		go func() {
			defer wg.Done()
			_, _ = rt.CompleteOAuth(redirectURL)
		}()
		wg.Wait()

		st := waitForOAuthTerminalState(t, rt, 3*time.Second)
		if st.State != "success" {
			t.Fatalf("status = %+v, want success", st)
		}
		if got := saveCount.Load(); got != 1 {
			t.Fatalf("OnSave called %d times, want 1 (no double finalization)", got)
		}
		if rt.Pool().Len() != 1 {
			t.Fatalf("pool len = %d, want 1", rt.Pool().Len())
		}
	})

	t.Run("PersistConfig failure returns 500 and keeps pool clean", func(t *testing.T) {
		rt, err := NewRuntime(RuntimeOptions{
			DataDir: t.TempDir(),
			OnSave: func(_ PersistedConfig) error {
				return errors.New("disk full")
			},
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		defer func() { _ = rt.Shutdown(context.Background()) }()

		authURL, _, err := rt.StartOAuth("")
		if err != nil {
			t.Fatalf("StartOAuth: %v", err)
		}
		callbackURL, state := parseLoopbackCallbackAndState(t, authURL)
		redirectURL := fmt.Sprintf("%s?apiKey=%s&state=%s&userName=%s",
			callbackURL,
			url.QueryEscape("cc-fail-persist"),
			url.QueryEscape(state),
			url.QueryEscape("fail@example.com"),
		)

		adminSrv := httptest.NewServer(rt.AdminHandler(AdminCallbacks{}))
		defer adminSrv.Close()

		reqBody, _ := json.Marshal(map[string]string{"callback_url": redirectURL})
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Post(adminSrv.URL+"/oauth/complete", "application/json", strings.NewReader(string(reqBody)))
		if err != nil {
			t.Fatalf("POST /oauth/complete: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("/oauth/complete status = %d on OnSave error, want 500", resp.StatusCode)
		}
		if rt.Pool().Len() != 0 {
			t.Fatalf("pool len = %d after failed save, want 0 (rollback)", rt.Pool().Len())
		}
		if st := rt.OAuthStatus(); st.State != "failed" {
			t.Fatalf("oauth state = %+v after failed save, want failed", st)
		}
	})
}

func TestOAuthCallbackBrowserFormPostRedirects(t *testing.T) {
	origins := []string{
		"https://www.commandcode.ai",
		"https://studio.commandcode.ai",
		"https://app.commandcode.ai",
		"null",
	}

	for _, origin := range origins {
		t.Run("origin_"+origin, func(t *testing.T) {
			rt, err := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
			if err != nil {
				t.Fatalf("NewRuntime: %v", err)
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			authURL, _, err := rt.StartOAuth("")
			if err != nil {
				t.Fatalf("StartOAuth: %v", err)
			}
			callbackURL, state := parseLoopbackCallbackAndState(t, authURL)

			form := url.Values{}
			form.Set("apiKey", "cc-form-key-"+origin)
			form.Set("state", state)
			form.Set("userName", "go-plan@example.com")

			req, _ := http.NewRequest(http.MethodPost, callbackURL, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", origin)

			noRedirectClient := &http.Client{
				Timeout: 3 * time.Second,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
			resp, err := noRedirectClient.Do(req)
			if err != nil {
				t.Fatalf("POST form with Origin %q: %v", origin, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("POST form with Origin %q status = %d body=%s, want 303", origin, resp.StatusCode, strings.TrimSpace(string(body)))
			}
			st := waitForOAuthTerminalState(t, rt, 3*time.Second)
			if st.State != "success" {
				t.Fatalf("oauth state = %+v, want success", st)
			}
		})
	}
}

func TestOAuthCallbackOriginSecurityBoundaries(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	authURL, _, err := rt.StartOAuth("")
	if err != nil {
		t.Fatalf("StartOAuth: %v", err)
	}
	callbackURL, state := parseLoopbackCallbackAndState(t, authURL)
	client := &http.Client{Timeout: 3 * time.Second}

	// Untrusted JSON and lookalike origins must all return 403 without mutating pending flow.
	blockedJSONOrigins := []string{
		"null",
		"https://evilcommandcode.ai",
		"https://commandcode.ai.evil.com",
		"http://commandcode.ai",
		"https://commandcode.ai:8443",
		"https://user:pass@commandcode.ai",
	}
	for _, origin := range blockedJSONOrigins {
		body, _ := json.Marshal(map[string]string{
			"apiKey": "cc-blocked-" + origin,
			"state":  state,
		})
		req, _ := http.NewRequest(http.MethodPost, callbackURL, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("POST json origin %q: %v", origin, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("POST json origin %q status = %d, want 403", origin, resp.StatusCode)
		}
	}

	// Form POST with Origin: null must still reject bad/empty state (CSRF check stays intact).
	badForm := url.Values{}
	badForm.Set("apiKey", "cc-bad-state")
	badForm.Set("state", "wrong-state")
	badReq, _ := http.NewRequest(http.MethodPost, callbackURL, strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.Header.Set("Origin", "null")
	badResp, err := client.Do(badReq)
	if err != nil {
		t.Fatalf("POST form bad state: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST form Origin=null with bad state status = %d, want 403", badResp.StatusCode)
	}

	// OPTIONS preflight reflects trusted subdomain origin and never echoes "null".
	optReq, _ := http.NewRequest(http.MethodOptions, callbackURL, nil)
	optReq.Header.Set("Origin", "https://studio.commandcode.ai")
	optResp, err := client.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS trusted subdomain: %v", err)
	}
	_ = optResp.Body.Close()
	if got := optResp.Header.Get("Access-Control-Allow-Origin"); got != "https://studio.commandcode.ai" {
		t.Fatalf("OPTIONS Allow-Origin = %q, want https://studio.commandcode.ai", got)
	}

	nullOptReq, _ := http.NewRequest(http.MethodOptions, callbackURL, nil)
	nullOptReq.Header.Set("Origin", "null")
	nullOptResp, err := client.Do(nullOptReq)
	if err != nil {
		t.Fatalf("OPTIONS Origin=null: %v", err)
	}
	_ = nullOptResp.Body.Close()
	if got := nullOptResp.Header.Get("Access-Control-Allow-Origin"); got != "https://commandcode.ai" {
		t.Fatalf("OPTIONS Origin=null Allow-Origin = %q, want https://commandcode.ai", got)
	}

	if st := rt.OAuthStatus(); st.State != "pending" {
		t.Fatalf("flow left pending after rejected requests: %+v", st)
	}
}
