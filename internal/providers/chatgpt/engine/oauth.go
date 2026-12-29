package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	openAIAuthBase         = "https://auth.openai.com"
	openAIPlatformBase     = "https://platform.openai.com"
	openAIPlatformClientID = "app_2SKx67EdpoN0G6j64rFvigXD"
	openAIRedirectURI      = "https://platform.openai.com/auth/callback"
	openAIAudience         = "https://api.openai.com/v1"
	openAIAuth0Client      = "eyJuYW1lIjoiYXV0aDAtc3BhLWpzIiwidmVyc2lvbiI6IjEuMjEuMCJ9"
	oauthMaxSessions       = 64
)

type OAuthStartResult struct {
	SessionID         string `json:"session_id"`
	AuthorizeURL      string `json:"authorize_url"`
	ExpiresIn         int    `json:"expires_in"`
	RedirectURIPrefix string `json:"redirect_uri_prefix"`
}

type oauthSession struct {
	Verifier  string
	State     string
	CreatedAt time.Time
}

type OAuthManager struct {
	proxy    *ProxyManager
	authBase string

	mu       sync.Mutex
	sessions map[string]oauthSession
}

func NewOAuthManager(proxy *ProxyManager) *OAuthManager {
	return &OAuthManager{
		proxy:    proxy,
		authBase: openAIAuthBase,
		sessions: map[string]oauthSession{},
	}
}

func (m *OAuthManager) Start(email string) OAuthStartResult {
	verifier := randomURLSafe(64)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	state := id + "." + randomURLSafe(16)
	params := url.Values{
		"issuer":                {m.authBase},
		"client_id":             {openAIPlatformClientID},
		"audience":              {openAIAudience},
		"redirect_uri":          {openAIRedirectURI},
		"device_id":             {uuid.NewString()},
		"screen_hint":           {"login_or_signup"},
		"max_age":               {"0"},
		"scope":                 {"openid profile email offline_access"},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"state":                 {state},
		"nonce":                 {randomURLSafe(32)},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"auth0Client":           {openAIAuth0Client},
	}
	if trimmed := strings.TrimSpace(email); trimmed != "" {
		params.Set("login_hint", trimmed)
	}
	m.mu.Lock()
	m.sessions[id] = oauthSession{Verifier: verifier, State: state, CreatedAt: time.Now()}
	m.purgeLocked()
	m.mu.Unlock()

	return OAuthStartResult{
		SessionID:         id,
		AuthorizeURL:      m.authBase + "/api/accounts/authorize?" + params.Encode(),
		ExpiresIn:         600,
		RedirectURIPrefix: openAIRedirectURI,
	}
}

func (m *OAuthManager) Cancel(sessionID string) {
	m.mu.Lock()
	delete(m.sessions, strings.TrimSpace(sessionID))
	m.mu.Unlock()
}

func (m *OAuthManager) Finish(ctx context.Context, sessionID, callback string) (Account, error) {
	code := strings.TrimSpace(callback)
	state := ""
	if strings.HasPrefix(code, "http://") || strings.HasPrefix(code, "https://") {
		parsed, err := url.Parse(code)
		if err != nil {
			return Account{}, fmt.Errorf("invalid callback URL: %w", err)
		}
		code = strings.TrimSpace(parsed.Query().Get("code"))
		state = strings.TrimSpace(parsed.Query().Get("state"))
		if code == "" {
			detail := firstNonEmpty(parsed.Query().Get("error_description"), parsed.Query().Get("error"))
			if detail != "" {
				return Account{}, errors.New(detail)
			}
		}
	}
	if code == "" {
		return Account{}, errors.New("authorization code or callback URL is required")
	}
	if state != "" {
		if stateID, _, ok := strings.Cut(state, "."); ok && stateID != "" {
			sessionID = stateID
		}
	}
	m.mu.Lock()
	m.purgeLocked()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	m.mu.Unlock()
	if !ok {
		return Account{}, errors.New("oauth session not found or expired; start a new session")
	}
	if state != "" && state != sess.State {
		return Account{}, errors.New("oauth state mismatch; start a new session")
	}

	payload, _ := json.Marshal(map[string]string{
		"client_id":     openAIPlatformClientID,
		"code_verifier": sess.Verifier,
		"grant_type":    "authorization_code",
		"code":          code,
		"redirect_uri":  openAIRedirectURI,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.authBase+"/api/accounts/oauth/token", strings.NewReader(string(payload)))
	if err != nil {
		return Account{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", upstreamUserAgent)
	req.Header.Set("Origin", openAIPlatformBase)
	req.Header.Set("Referer", openAIPlatformBase+"/")

	resp, err := m.proxy.HTTPClient("").Do(req)
	if err != nil {
		return Account{}, fmt.Errorf("oauth token exchange failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Account{}, err
	}
	var result map[string]any
	_ = json.Unmarshal(body, &result)
	access, _ := result["access_token"].(string)
	refresh, _ := result["refresh_token"].(string)
	idToken, _ := result["id_token"].(string)
	if resp.StatusCode != http.StatusOK || access == "" {
		detail := firstNonEmpty(
			strField(result, "error_description"),
			strField(result, "error"),
			strField(result, "message"),
			string(body),
		)
		detail = truncateRunes(detail, 300)
		return Account{}, fmt.Errorf("openai rejected oauth code (HTTP %d): %s", resp.StatusCode, detail)
	}

	m.mu.Lock()
	delete(m.sessions, sessionID)
	m.mu.Unlock()

	acct := Account{
		AccessToken:  access,
		RefreshToken: refresh,
		IDToken:      idToken,
	}
	if err := ApplyTokenClaims(&acct); err != nil {
		return Account{}, err
	}
	return acct, nil
}

var errOAuthMissingClientID = errors.New("refresh token failed: missing client_id")

// OAuthRefreshError reports a failed /oauth/token response. Definitive is true
// only when the response proves the refresh token is unusable, not for
// network, proxy, rate-limit, or upstream 5xx failures.
type OAuthRefreshError struct {
	StatusCode int
	Detail     string
	Definitive bool
}

func (e *OAuthRefreshError) Error() string {
	return fmt.Sprintf("oauth_refresh_http_%d: %s", e.StatusCode, e.Detail)
}

func isDefinitiveOAuthRefresh(status int, detail string) bool {
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		return true
	}
	if status != http.StatusForbidden {
		return false
	}
	lower := strings.ToLower(detail)
	return strings.Contains(lower, "invalid_grant") ||
		strings.Contains(lower, "invalid_token") ||
		strings.Contains(lower, "revoked") ||
		strings.Contains(lower, "refresh_token")
}

func (m *OAuthManager) RefreshAccountToken(ctx context.Context, acct Account, force bool) (Account, bool, error) {
	if strings.TrimSpace(acct.RefreshToken) == "" {
		return acct, false, nil
	}
	claims := DecodeJWTClaims(acct.AccessToken)
	exp, _ := claims["exp"].(float64)
	if !force && exp > 0 && time.Until(time.Unix(int64(exp), 0)) > 24*time.Hour {
		return acct, false, nil
	}
	clientID, _ := claims["client_id"].(string)
	if strings.TrimSpace(clientID) == "" {
		return acct, false, errOAuthMissingClientID
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {acct.RefreshToken},
		"client_id":     {clientID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.authBase+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return acct, false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", upstreamUserAgent)

	resp, err := m.proxy.HTTPClient(acct.Proxy).Do(req)
	if err != nil {
		return acct, false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return acct, false, err
	}
	var result map[string]any
	_ = json.Unmarshal(body, &result)
	newAccess, _ := result["access_token"].(string)
	if resp.StatusCode != http.StatusOK || newAccess == "" {
		detail := firstNonEmpty(
			strField(result, "error_description"),
			strField(result, "error"),
			strField(result, "message"),
			string(body),
		)
		detail = truncateRunes(detail, 300)
		return acct, false, &OAuthRefreshError{
			StatusCode: resp.StatusCode,
			Detail:     detail,
			Definitive: isDefinitiveOAuthRefresh(resp.StatusCode, detail),
		}
	}
	prevEmail, prevID, prevPlan := acct.Email, acct.ID, acct.Plan
	prevUserID, prevAccountID, prevName := acct.UserID, acct.AccountID, acct.Name
	acct.AccessToken = newAccess
	if freshRefresh, _ := result["refresh_token"].(string); freshRefresh != "" {
		acct.RefreshToken = freshRefresh
	}
	if idToken, _ := result["id_token"].(string); idToken != "" {
		acct.IDToken = idToken
	}
	now := time.Now().UTC()
	acct.LastRefreshAt = &now
	acct.LastError = ""
	if err := ApplyTokenClaims(&acct); err != nil {
		acct.Email, acct.ID, acct.Plan = prevEmail, prevID, prevPlan
		acct.UserID, acct.AccountID, acct.Name = prevUserID, prevAccountID, prevName
	} else {
		// Keep the existing account identity while accepting refreshed plan claims.
		if prevEmail != "" {
			acct.Email = prevEmail
			acct.ID = prevID
		}
		if acct.AccountID == "" {
			acct.AccountID = prevAccountID
		}
		if acct.UserID == "" {
			acct.UserID = prevUserID
		}
		if acct.Name == "" {
			acct.Name = prevName
		}
		// ApplyTokenClaims preserves prevPlan whenever chatgpt_plan_type is missing,
		// so an explicit "free" claim here reflects a real subscription downgrade.
	}
	return acct, true, nil
}

func (m *OAuthManager) purgeLocked() {
	now := time.Now()
	for id, sess := range m.sessions {
		if now.Sub(sess.CreatedAt) > 10*time.Minute {
			delete(m.sessions, id)
		}
	}
	for len(m.sessions) > oauthMaxSessions {
		oldestID := ""
		var oldest time.Time
		for id, sess := range m.sessions {
			if oldestID == "" || sess.CreatedAt.Before(oldest) {
				oldestID, oldest = id, sess.CreatedAt
			}
		}
		delete(m.sessions, oldestID)
	}
}

func DecodeJWTClaims(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[1] == "" {
		return map[string]any{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		padded := parts[1] + strings.Repeat("=", (4-len(parts[1])%4)%4)
		raw, err = base64.URLEncoding.DecodeString(padded)
		if err != nil {
			return map[string]any{}
		}
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// ApplyTokenClaims extracts email, plan, user_id, account_id, and exp from an OpenAI JWT.
func ApplyTokenClaims(acct *Account) error {
	if acct == nil {
		return errors.New("account is nil")
	}
	acct.AccessToken = strings.TrimSpace(acct.AccessToken)
	if acct.AccessToken == "" {
		return errors.New("access_token is required")
	}
	claims := DecodeJWTClaims(acct.AccessToken)
	if len(claims) == 0 {
		return errors.New("invalid access_token JWT format")
	}
	if auth, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
		if plan, _ := auth["chatgpt_plan_type"].(string); plan != "" {
			acct.Plan = strings.ToLower(strings.TrimSpace(plan))
		}
		if uid, _ := auth["chatgpt_user_id"].(string); uid != "" {
			acct.UserID = uid
		}
		if aid, _ := auth["chatgpt_account_id"].(string); aid != "" {
			acct.AccountID = aid
		}
	}
	if profile, ok := claims["https://api.openai.com/profile"].(map[string]any); ok {
		if email, _ := profile["email"].(string); email != "" {
			acct.Email = strings.ToLower(strings.TrimSpace(email))
		}
	}
	if acct.Email == "" {
		if email, _ := claims["email"].(string); email != "" {
			acct.Email = strings.ToLower(strings.TrimSpace(email))
		}
	}
	if acct.Email == "" {
		return errors.New("access_token is missing email claim")
	}
	if exp, ok := claims["exp"].(float64); ok && exp > 0 {
		acct.ExpiresAt = int64(exp)
	}
	if acct.Plan == "" {
		acct.Plan = "free"
	}
	if acct.Name == "" {
		acct.Name = acct.Email
	}
	acct.ID = DeriveAccountID(acct.Email)
	if acct.Status == "" {
		acct.Status = StatusActive
	}
	return nil
}

// ParseImportPayload accepts a single JWT, newline-separated JWTs, a JSON object,
// or a JSON array of account objects (including ChatGPT/Codex/Sub2API/CPA exports).
func ParseImportPayload(raw string) ([]Account, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("import payload is empty")
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []map[string]any
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return nil, fmt.Errorf("invalid JSON array: %w", err)
		}
		out := make([]Account, 0, len(list))
		for _, obj := range list {
			if acct, err := parseAccountObject(obj); err == nil {
				out = append(out, acct)
			}
		}
		if len(out) == 0 {
			return nil, errors.New("no valid ChatGPT accounts found in JSON array")
		}
		return out, nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
			return nil, fmt.Errorf("invalid JSON object: %w", err)
		}
		if arr, ok := obj["accounts"].([]any); ok {
			out := make([]Account, 0, len(arr))
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					if acct, err := parseAccountObject(m); err == nil {
						out = append(out, acct)
					}
				}
			}
			if len(out) > 0 {
				return out, nil
			}
		}
		acct, err := parseAccountObject(obj)
		if err != nil {
			return nil, err
		}
		return []Account{acct}, nil
	}

	var out []Account
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		acct := Account{AccessToken: line}
		if err := ApplyTokenClaims(&acct); err == nil {
			out = append(out, acct)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no valid ChatGPT JWT tokens found in input")
	}
	return out, nil
}

func parseAccountObject(obj map[string]any) (Account, error) {
	if creds, ok := obj["credentials"].(map[string]any); ok {
		merged := map[string]any{}
		for k, v := range obj {
			merged[k] = v
		}
		for k, v := range creds {
			merged[k] = v
		}
		obj = merged
	}
	if tokens, ok := obj["tokens"].(map[string]any); ok {
		merged := map[string]any{}
		for k, v := range obj {
			merged[k] = v
		}
		for k, v := range tokens {
			merged[k] = v
		}
		obj = merged
	}
	access := firstNonEmpty(strField(obj, "access_token"), strField(obj, "accessToken"), strField(obj, "token"))
	if access == "" {
		return Account{}, errors.New("missing access_token")
	}
	acct := Account{
		AccessToken:  access,
		RefreshToken: firstNonEmpty(strField(obj, "refresh_token"), strField(obj, "refreshToken")),
		IDToken:      firstNonEmpty(strField(obj, "id_token"), strField(obj, "idToken")),
		Email:        strField(obj, "email"),
		Name:         strField(obj, "name"),
		Proxy:        strField(obj, "proxy"),
		AccountID:    firstNonEmpty(strField(obj, "account_id"), strField(obj, "chatgpt_account_id")),
	}
	if err := ApplyTokenClaims(&acct); err != nil {
		return Account{}, err
	}
	return acct, nil
}

func randomURLSafe(size int) string {
	data := make([]byte, size)
	_, _ = rand.Read(data)
	return base64.RawURLEncoding.EncodeToString(data)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
