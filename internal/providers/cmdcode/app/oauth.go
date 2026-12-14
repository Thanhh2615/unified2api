package app

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	oauthPortStart            = 5959
	oauthPortRange            = 10
	studioBaseURL             = "https://commandcode.ai"
	oauthTimeout              = 10 * time.Minute
	maxOAuthCallbackBodyBytes = 10 * 1024
)

type oauthCallback struct {
	APIKey   string `json:"apiKey"`
	State    string `json:"state"`
	UserID   string `json:"userId"`
	UserName string `json:"userName"`
	KeyName  string `json:"keyName"`
	Error    string `json:"error,omitempty"`
}

func (cb oauthCallback) displayName() string {
	if name := strings.TrimSpace(cb.UserName); name != "" {
		return name
	}
	return strings.TrimSpace(cb.KeyName)
}

type OAuthOptions struct {
	CallbackURL     string
	NoLocalListener bool
}

// OAuthFlow manages one in-memory OAuth authorization session without touching
// the working directory or any global state.
type OAuthFlow struct {
	AuthURL     string
	CallbackURL string
	Port        int
	State       string

	server         *http.Server
	noListener     bool
	resultCh       chan oauthCallback
	errCh          chan error
	done           chan struct{}
	closeOnce      sync.Once
	completeCh     chan struct{}
	completeOnce   sync.Once
	cancelCh       chan struct{}
	cancelOnce     sync.Once
	redirectIssued atomic.Bool
	canceled       atomic.Bool

	mu       sync.Mutex
	accepted bool
	result   *oauthCallback
	err      error
}

func generateState() (string, error) {
	state, err := randomHex(32)
	if err != nil {
		return "", fmt.Errorf("generate oauth state: %w", err)
	}
	return base64.URLEncoding.EncodeToString([]byte(state)), nil
}

// StartOAuthFlow starts an OAuth flow. Unless NoLocalListener is set, it binds
// a temporary loopback listener on 127.0.0.1:5959-5968. No files are written to disk.
func StartOAuthFlow(opts OAuthOptions) (*OAuthFlow, error) {
	if opts.CallbackURL != "" {
		if err := validateCallbackURL(opts.CallbackURL); err != nil {
			return nil, err
		}
	}

	if opts.NoLocalListener {
		return newOAuthFlow(opts, nil)
	}

	listenHost := "127.0.0.1"
	var listener net.Listener
	var err error
	for port := oauthPortStart; port < oauthPortStart+oauthPortRange; port++ {
		listener, err = net.Listen("tcp", fmt.Sprintf("%s:%d", listenHost, port))
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("start callback server: %w", err)
	}

	flow, err := newOAuthFlow(opts, nil)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	flow.Port = listener.Addr().(*net.TCPAddr).Port
	flow.CallbackURL = opts.CallbackURL
	if flow.CallbackURL == "" {
		flow.CallbackURL = fmt.Sprintf("http://127.0.0.1:%d/callback", flow.Port)
	}
	flow.AuthURL = buildAuthURL(flow.CallbackURL, flow.State)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", handleLocalOAuthCallback(flow))
	mux.HandleFunc("/callback/complete", handleLocalOAuthComplete(flow))

	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	server.SetKeepAlivesEnabled(false)
	flow.server = server

	go func() {
		_ = server.Serve(listener)
	}()
	return flow, nil
}

func newOAuthFlow(opts OAuthOptions, server *http.Server) (*OAuthFlow, error) {
	state, err := generateState()
	if err != nil {
		return nil, err
	}
	flow := &OAuthFlow{
		State:      state,
		server:     server,
		resultCh:   make(chan oauthCallback, 1),
		errCh:      make(chan error, 1),
		done:       make(chan struct{}),
		completeCh: make(chan struct{}),
		cancelCh:   make(chan struct{}),
		noListener: opts.NoLocalListener,
	}
	if opts.CallbackURL != "" {
		flow.CallbackURL = opts.CallbackURL
		flow.AuthURL = buildAuthURL(opts.CallbackURL, state)
	}
	return flow, nil
}

func buildAuthURL(callbackURL, state string) string {
	return fmt.Sprintf("%s/studio/auth/cli?callback=%s&state=%s&mode=redirect",
		studioBaseURL, url.QueryEscape(callbackURL), url.QueryEscape(state))
}

func isTrustedCommandCodeOrigin(origin string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return false
	}
	if strings.ToLower(u.Scheme) != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	port := u.Port()
	if port != "" && port != "443" {
		return false
	}
	hostname := strings.ToLower(u.Hostname())
	return hostname == "commandcode.ai" || strings.HasSuffix(hostname, ".commandcode.ai")
}

func isTrustedOAuthOrigin(origin string, port int) bool {
	if isTrustedCommandCodeOrigin(origin) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	if scheme == "http" && port > 0 && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" {
		if host == fmt.Sprintf("127.0.0.1:%d", port) || host == fmt.Sprintf("localhost:%d", port) {
			return true
		}
	}
	return false
}

func isAllowedOAuthCallbackOrigin(r *http.Request, port int, isForm bool) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	if isTrustedOAuthOrigin(origin, port) {
		return true
	}
	// Chromium/Edge serializes Origin as "null" on top-level HTML form POSTs downgraded
	// from HTTPS (https://commandcode.ai, Referrer-Policy: strict-origin-when-cross-origin)
	// to HTTP loopback. The subsequent constant-time 256-bit state check guards against CSRF.
	return isForm && strings.EqualFold(origin, "null")
}

func sanitizeOAuthError(raw string) string {
	clean := sanitizeLogField(strings.TrimSpace(raw))
	const maxLen = 200
	if len(clean) > maxLen {
		clean = clean[:maxLen]
	}
	return clean
}

func handleLocalOAuthCallback(flow *OAuthFlow) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		allowOrigin := studioBaseURL
		if origin != "" && isTrustedOAuthOrigin(origin, flow.Port) {
			allowOrigin = origin
		}
		w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Allow-Private-Network", "true")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if r.Method != http.MethodPost {
			writeOAuthCallbackJSON(w, http.StatusMethodNotAllowed, map[string]any{
				"success": false,
				"error":   "method not allowed",
			})
			return
		}

		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		isForm := mediaType == "application/x-www-form-urlencoded"
		if !isAllowedOAuthCallbackOrigin(r, flow.Port, isForm) {
			writeOAuthCallbackJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"error":   "origin not allowed",
			})
			return
		}

		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, maxOAuthCallbackBodyBytes+1))
		if err != nil {
			writeOAuthCallbackJSON(w, http.StatusBadRequest, map[string]any{
				"success": false,
				"error":   "failed to read request body",
			})
			return
		}
		if len(bodyBytes) > maxOAuthCallbackBodyBytes {
			writeOAuthCallbackJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"success": false,
				"error":   "request body too large",
			})
			return
		}

		var cb oauthCallback
		if isForm {
			vals, err := url.ParseQuery(string(bodyBytes))
			if err != nil {
				writeOAuthCallbackJSON(w, http.StatusBadRequest, map[string]any{
					"success": false,
					"error":   "invalid form payload",
				})
				return
			}
			cb = oauthCallback{
				APIKey:   vals.Get("apiKey"),
				State:    vals.Get("state"),
				UserID:   vals.Get("userId"),
				UserName: vals.Get("userName"),
				KeyName:  vals.Get("keyName"),
				Error:    vals.Get("error"),
			}
		} else {
			if err := json.Unmarshal(bodyBytes, &cb); err != nil {
				writeOAuthCallbackJSON(w, http.StatusBadRequest, map[string]any{
					"success": false,
					"error":   "invalid JSON",
				})
				return
			}
		}

		if cb.Error == "" {
			cb.Error = r.URL.Query().Get("error")
		}
		if cb.Error != "" {
			if cb.State == "" {
				cb.State = r.URL.Query().Get("state")
			}
			if cb.State == "" || subtle.ConstantTimeCompare([]byte(cb.State), []byte(flow.State)) != 1 {
				writeOAuthCallbackJSON(w, http.StatusForbidden, map[string]any{
					"success": false,
					"error":   "state token mismatch",
				})
				return
			}
			if !flow.claimCallback() {
				writeOAuthCallbackJSON(w, http.StatusBadRequest, map[string]any{
					"success": false,
					"error":   "OAuth flow is no longer pending",
				})
				return
			}
			if isForm {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>Authorization Canceled</title></head><body><h1>Authorization Canceled</h1><p>You may close this window.</p></body></html>")
			} else {
				writeOAuthCallbackJSON(w, http.StatusOK, map[string]any{"success": true})
			}
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case flow.errCh <- fmt.Errorf("authorization canceled: %s", sanitizeOAuthError(cb.Error)):
			default:
			}
			return
		}

		if cb.State == "" {
			writeOAuthCallbackJSON(w, http.StatusBadRequest, map[string]any{
				"success": false,
				"error":   "api_key and state are required",
			})
			return
		}
		if subtle.ConstantTimeCompare([]byte(cb.State), []byte(flow.State)) != 1 {
			writeOAuthCallbackJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"error":   "state token mismatch",
			})
			return
		}
		if cb.APIKey == "" {
			writeOAuthCallbackJSON(w, http.StatusBadRequest, map[string]any{
				"success": false,
				"error":   "api_key and state are required",
			})
			return
		}
		if !flow.claimCallback() {
			writeOAuthCallbackJSON(w, http.StatusBadRequest, map[string]any{
				"success": false,
				"error":   "OAuth flow is no longer pending",
			})
			return
		}

		if isForm {
			flow.redirectIssued.Store(true)
			http.Redirect(w, r, "/callback/complete", http.StatusSeeOther)
		} else {
			writeOAuthCallbackJSON(w, http.StatusOK, map[string]any{"success": true})
		}
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}

		select {
		case flow.resultCh <- cb:
		default:
		}
	}
}

func handleLocalOAuthComplete(flow *OAuthFlow) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>Command Code OAuth Complete</title></head><body><h1>Authorization Complete</h1><p>You may close this window and return to unified2api.</p></body></html>")
		}
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		flow.markCompletePageServed()
	}
}

func writeOAuthCallbackJSON(w http.ResponseWriter, status int, payload map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (f *OAuthFlow) deliver(cb oauthCallback) error {
	select {
	case <-f.done:
		return fmt.Errorf("OAuth flow is no longer pending")
	default:
	}
	if subtle.ConstantTimeCompare([]byte(cb.State), []byte(f.State)) != 1 {
		return fmt.Errorf("state token mismatch (possible tampering)")
	}
	if !f.claimCallback() {
		return fmt.Errorf("OAuth flow is no longer pending")
	}
	f.mu.Lock()
	f.result = &cb
	f.mu.Unlock()
	f.finish(nil)
	select {
	case f.resultCh <- cb:
	default:
	}
	return nil
}

func (f *OAuthFlow) Wait(ctx context.Context, timeout time.Duration) (oauthCallback, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case cb := <-f.resultCh:
		if subtle.ConstantTimeCompare([]byte(cb.State), []byte(f.State)) != 1 {
			err := fmt.Errorf("state token mismatch (possible tampering)")
			f.finish(err)
			return oauthCallback{}, err
		}
		f.mu.Lock()
		f.result = &cb
		f.mu.Unlock()
		f.finish(nil)
		return cb, nil
	case err := <-f.errCh:
		f.finish(err)
		return oauthCallback{}, err
	case <-ctx.Done():
		err := fmt.Errorf("OAuth flow canceled")
		f.finish(err)
		return oauthCallback{}, err
	case <-timer.C:
		err := fmt.Errorf("OAuth timed out after %s", timeout)
		f.finish(err)
		return oauthCallback{}, err
	}
}

func (f *OAuthFlow) Cancel() {
	f.canceled.Store(true)
	f.cancelOnce.Do(func() {
		close(f.cancelCh)
	})
	select {
	case f.errCh <- fmt.Errorf("OAuth flow canceled"):
	default:
	}
	f.finish(fmt.Errorf("OAuth flow canceled"))
}

func (f *OAuthFlow) claimCallback() bool {
	select {
	case <-f.done:
		return false
	default:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.accepted {
		return false
	}
	f.accepted = true
	return true
}

func (f *OAuthFlow) markCompletePageServed() {
	f.completeOnce.Do(func() {
		close(f.completeCh)
	})
}

func (f *OAuthFlow) finish(err error) {
	if err != nil {
		f.mu.Lock()
		if f.err == nil {
			f.err = err
		}
		f.mu.Unlock()
	}
	f.closeOnce.Do(func() {
		close(f.done)
		if f.server != nil {
			if f.redirectIssued.Load() && err == nil && !f.canceled.Load() {
				go func() {
					select {
					case <-f.completeCh:
					case <-f.cancelCh:
					case <-time.After(2 * time.Second):
					}
					f.shutdownServer()
				}()
			} else {
				f.shutdownServer()
			}
		}
	})
}

func (f *OAuthFlow) shutdownServer() {
	if f.server == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := f.server.Shutdown(ctx); err != nil {
		_ = f.server.Close()
	}
}

func (f *OAuthFlow) StateName() string {
	select {
	case <-f.done:
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.err != nil {
			return "failed"
		}
		return "success"
	default:
		return "pending"
	}
}

func (f *OAuthFlow) Result() (oauthCallback, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.result == nil {
		return oauthCallback{}, false
	}
	return *f.result, true
}

func (f *OAuthFlow) Err() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

// ParseCallbackURL parses a redirected callback URL locally without making any HTTP request.
func ParseCallbackURL(rawURL string) (oauthCallback, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return oauthCallback{}, fmt.Errorf("callback link is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return oauthCallback{}, fmt.Errorf("parse callback link: %w", err)
	}
	q := parsed.Query()

	if q.Get("callback") != "" && q.Get("apiKey") == "" {
		return oauthCallback{}, fmt.Errorf("that is the authorization link, not the callback link: finish authorizing in the browser, then copy the link from the address bar")
	}
	if errMsg := q.Get("error"); errMsg != "" {
		desc := q.Get("error_description")
		if desc == "" {
			desc = errMsg
		}
		return oauthCallback{}, fmt.Errorf("authorization denied: %s", desc)
	}

	cb := oauthCallback{
		APIKey:   q.Get("apiKey"),
		State:    q.Get("state"),
		UserID:   q.Get("userId"),
		UserName: q.Get("userName"),
		KeyName:  q.Get("keyName"),
	}
	if cb.APIKey == "" || cb.State == "" {
		return oauthCallback{}, fmt.Errorf("the link is missing apiKey / state: copy the full link from the address bar after the redirect")
	}
	return cb, nil
}

func validateCallbackURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse oauth callback url: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("oauth callback url must use http or https")
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("oauth callback url must include a host")
	}
	if !strings.HasSuffix(parsed.Path, "/callback") {
		return fmt.Errorf("oauth callback url path must end with /callback")
	}
	return nil
}
