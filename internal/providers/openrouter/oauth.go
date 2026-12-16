package openrouter

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/security"
)

const (
	defaultAuthBaseURL = "https://openrouter.ai"
	oauthSessionTTL    = 10 * time.Minute
	maxOAuthBodyBytes  = 64 << 10
)

type oauthSession struct {
	State        string
	CodeVerifier string
	CallbackURL  string
	AuthURL      string
	ExpiresAt    time.Time
}

type oauthManager struct {
	authBaseURL string
	rt          *freekit.Runtime

	mu        sync.Mutex
	pending   map[string]oauthSession
	lastState string
	status    string
	lastErr   string
	keyID     string
	keyName   string
	expiresAt time.Time
}

func newOAuthManager(authBaseURL string, rt *freekit.Runtime) *oauthManager {
	base := strings.TrimRight(strings.TrimSpace(authBaseURL), "/")
	if base == "" {
		base = defaultAuthBaseURL
	}
	return &oauthManager{
		authBaseURL: base,
		rt:          rt,
		pending:     make(map[string]oauthSession),
		status:      "idle",
	}
}

func (m *oauthManager) mountRoutes(mux *http.ServeMux, deps hub.AdminDeps) {
	mux.HandleFunc("POST /oauth/start", m.handleStart)
	mux.HandleFunc("GET /oauth/status", m.handleStatus)
	mux.HandleFunc("POST /oauth/complete", m.handleComplete(deps))
	mux.HandleFunc("POST /oauth/cancel", m.handleCancel)
}

func (m *oauthManager) handleStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CallbackURL string `json:"callback_url"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOAuthBodyBytes))
		if err != nil {
			writeOAuthError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds the limit")
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
				return
			}
		}
	}

	state, err := randomURLSafeToken(32)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "oauth_entropy_failed", "failed to generate OAuth state")
		return
	}
	verifier, err := randomURLSafeToken(32)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "oauth_entropy_failed", "failed to generate PKCE verifier")
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	callbackURL := strings.TrimSpace(body.CallbackURL)
	if callbackURL == "" {
		callbackURL = defaultOAuthCallbackURL(r)
	}
	parsedCB, err := url.Parse(callbackURL)
	if err != nil || (parsedCB.Scheme != "http" && parsedCB.Scheme != "https") || parsedCB.Host == "" || parsedCB.User != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_callback", "callback_url must be a valid http or https URL")
		return
	}
	if !oauthLoopbackHost(parsedCB.Hostname()) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_callback", "callback_url must point at the local host (127.0.0.1, localhost, or ::1)")
		return
	}
	// Embed state inside callback_url itself because OpenRouter redirects back to
	// callback_url appending only ?code=... without preserving top-level state.
	cbQuery := parsedCB.Query()
	if cbQuery.Get("state") == "" {
		cbQuery.Set("state", state)
		parsedCB.RawQuery = cbQuery.Encode()
	}
	callbackURL = parsedCB.String()

	authParsed, err := url.Parse(m.authBaseURL + "/auth")
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "oauth_url_failed", "invalid OpenRouter auth base URL")
		return
	}
	q := authParsed.Query()
	q.Set("callback_url", callbackURL)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	authParsed.RawQuery = q.Encode()
	authURL := authParsed.String()

	now := time.Now().UTC()
	exp := now.Add(oauthSessionTTL)

	m.mu.Lock()
	m.purgeExpiredLocked(now)
	m.pending[state] = oauthSession{
		State:        state,
		CodeVerifier: verifier,
		CallbackURL:  callbackURL,
		AuthURL:      authURL,
		ExpiresAt:    exp,
	}
	m.lastState = state
	m.status = "pending"
	m.lastErr = ""
	m.keyID = ""
	m.keyName = ""
	m.expiresAt = exp
	m.mu.Unlock()

	writeOAuthJSON(w, http.StatusOK, map[string]any{
		"status":          "pending",
		"state_status":    "pending",
		"already_running": false,
		"auth_url":        authURL,
		"state":           state,
		"expires_at":      exp,
	})
}

func (m *oauthManager) handleStatus(w http.ResponseWriter, _ *http.Request) {
	now := time.Now().UTC()

	m.mu.Lock()
	m.purgeExpiredLocked(now)
	if m.status == "pending" {
		if _, ok := m.pending[m.lastState]; !ok {
			m.status = "expired"
			if m.lastErr == "" {
				m.lastErr = "OAuth session expired"
			}
		}
	}
	status := m.status
	errMsg := m.lastErr
	keyID := m.keyID
	keyName := m.keyName
	exp := m.expiresAt
	m.mu.Unlock()

	uiState := status
	switch status {
	case "completed":
		uiState = "success"
	case "error", "expired":
		uiState = "failed"
	case "canceled":
		uiState = "idle"
	case "":
		uiState = "idle"
	}

	resp := map[string]any{
		"state":  uiState,
		"status": status,
	}
	if keyID != "" {
		resp["key_id"] = keyID
	}
	if keyName != "" {
		resp["key_name"] = keyName
	}
	if errMsg != "" {
		resp["error"] = errMsg
	}
	if status == "pending" && !exp.IsZero() {
		resp["expires_at"] = exp
	}
	writeOAuthJSON(w, http.StatusOK, resp)
}

func (m *oauthManager) handleComplete(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code        string `json:"code"`
			State       string `json:"state"`
			CallbackURL string `json:"callback_url"`
			Name        string `json:"name"`
			ProxyID     string `json:"proxy_id"`
			QuotaGroup  string `json:"quota_group"`
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOAuthBodyBytes))
		if err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
			return
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
			return
		}

		code := strings.TrimSpace(body.Code)
		state := strings.TrimSpace(body.State)
		if cbRaw := strings.TrimSpace(body.CallbackURL); cbRaw != "" {
			if parsed, err := url.Parse(cbRaw); err == nil {
				q := parsed.Query()
				if code == "" {
					code = strings.TrimSpace(q.Get("code"))
				}
				if state == "" {
					state = strings.TrimSpace(q.Get("state"))
				}
			}
		}

		if code == "" {
			writeOAuthError(w, http.StatusBadRequest, "missing_code", "OAuth authorization code is required")
			return
		}
		if state == "" {
			writeOAuthError(w, http.StatusForbidden, "invalid_state", "OAuth state is required")
			return
		}

		now := time.Now().UTC()
		m.mu.Lock()
		m.purgeExpiredLocked(now)
		sess, ok := m.pending[state]
		if ok {
			// Enforce single-use CSRF state strictly before exchanging.
			delete(m.pending, state)
		}
		m.mu.Unlock()

		if !ok || now.After(sess.ExpiresAt) {
			m.setFailureStatus("invalid or expired OAuth state")
			writeOAuthError(w, http.StatusForbidden, "invalid_state", "invalid, expired, or already used OAuth state")
			return
		}

		mintedKey, err := m.exchangeCode(r.Context(), code, sess.CodeVerifier, strings.TrimSpace(body.ProxyID))
		if err != nil {
			safeMsg := freekit.SanitizeProxyErrorText(err.Error(), m.redactor())
			m.setFailureStatus(safeMsg)
			writeOAuthError(w, http.StatusBadGateway, "oauth_exchange_failed", safeMsg)
			return
		}

		name := strings.TrimSpace(body.Name)
		if name == "" {
			name = "OpenRouter OAuth"
		}
		enabled := true
		snap, err := m.rt.AddKeyFromOAuth(freekit.KeyConfig{
			Name:       name,
			APIKey:     mintedKey,
			Enabled:    &enabled,
			ProxyID:    strings.TrimSpace(body.ProxyID),
			QuotaGroup: strings.TrimSpace(body.QuotaGroup),
		})
		if err != nil {
			m.setFailureStatus(err.Error())
			writeOAuthError(w, http.StatusBadRequest, "oauth_key_save_failed", err.Error())
			return
		}

		if deps.RefreshSecrets != nil {
			deps.RefreshSecrets()
		}

		m.mu.Lock()
		m.status = "completed"
		m.lastErr = ""
		m.keyID = snap.ID
		m.keyName = snap.Name
		m.mu.Unlock()

		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"state":    "success",
			"status":   "completed",
			"key":      snap,
			"key_id":   snap.ID,
			"key_name": snap.Name,
		})
	}
}

func (m *oauthManager) handleCancel(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	clear(m.pending)
	m.lastState = ""
	m.status = "canceled"
	m.lastErr = ""
	m.keyID = ""
	m.keyName = ""
	m.expiresAt = time.Time{}
	m.mu.Unlock()

	writeOAuthJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"canceled": true,
		"status":   "canceled",
	})
}

func (m *oauthManager) redactor() *security.Redactor {
	if m == nil || m.rt == nil {
		return nil
	}
	return m.rt.Redactor()
}

func (m *oauthManager) setFailureStatus(msg string) {
	m.mu.Lock()
	m.status = "error"
	m.lastErr = freekit.SanitizeProxyErrorText(msg, m.redactor())
	m.mu.Unlock()
}

func (m *oauthManager) purgeExpiredLocked(now time.Time) {
	for k, sess := range m.pending {
		if now.After(sess.ExpiresAt) {
			delete(m.pending, k)
		}
	}
}

func (m *oauthManager) exchangeCode(ctx context.Context, code, codeVerifier, proxyID string) (string, error) {
	reqBody, err := json.Marshal(map[string]string{
		"code":                  code,
		"code_verifier":         codeVerifier,
		"code_challenge_method": "S256",
	})
	if err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, m.authBaseURL+"/api/v1/auth/keys", bytes.NewReader(reqBody))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	redactor := m.redactor()
	if m.rt != nil {
		proxied, perr := m.rt.ProxyClientFor(reqCtx, proxyID, "openrouter-oauth")
		if perr != nil {
			return "", &oauthExchangeErr{status: http.StatusBadGateway, message: freekit.SanitizeProxyErrorText(perr.Error(), redactor)}
		}
		if proxied != nil {
			client = proxied
		}
	} else if proxyID != "" {
		return "", &oauthExchangeErr{status: http.StatusBadGateway, message: freekit.ErrProxyUnavailable.Error()}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", &oauthExchangeErr{status: http.StatusBadGateway, message: freekit.SanitizeProxyErrorText(err.Error(), redactor)}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", &oauthExchangeErr{status: http.StatusBadGateway, message: freekit.SanitizeProxyErrorText(err.Error(), redactor)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := freekit.SanitizeProxyErrorText(string(raw), redactor)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return "", &oauthExchangeErr{status: resp.StatusCode, message: msg}
	}

	var parsed struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || strings.TrimSpace(parsed.Key) == "" {
		return "", &oauthExchangeErr{status: resp.StatusCode, message: "openrouter auth response did not contain a key"}
	}
	return strings.TrimSpace(parsed.Key), nil
}

type oauthExchangeErr struct {
	status  int
	message string
}

func (e *oauthExchangeErr) Error() string {
	if e.message == "" {
		return "openrouter token exchange failed"
	}
	return "openrouter token exchange failed: " + e.message
}

func randomURLSafeToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func writeOAuthJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeOAuthError(w http.ResponseWriter, status int, code, message string) {
	writeOAuthJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

// oauthLoopbackHost reports whether host is a literal loopback name or address.
// A caller-supplied callback_url must never point at a remote host: the OAuth
// authorization code would be delivered there.
func oauthLoopbackHost(host string) bool {
	trimmed := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if trimmed == "localhost" {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func defaultOAuthCallbackURL(r *http.Request) string {
	const fallback = "http://127.0.0.1:8081/oauth/openrouter/callback"
	if r == nil {
		return fallback
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return fallback
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	candidate := scheme + "://" + host + "/oauth/openrouter/callback"
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Path != "/oauth/openrouter/callback" || !oauthLoopbackHost(parsed.Hostname()) {
		return fallback
	}
	return candidate
}
