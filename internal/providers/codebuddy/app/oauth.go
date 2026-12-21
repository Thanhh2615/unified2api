package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	oauthAuthStatePath      = "/v2/plugin/auth/state"
	oauthAuthTokenPath      = "/v2/plugin/auth/token"
	oauthTokenRefresh       = "/v2/plugin/auth/token/refresh"
	oauthLoginAccount       = "/v2/plugin/login/account"
	oauthPendingCode        = 11217
	oauthAccountPendingCode = 12151
	oauthSessionTTL         = 30 * time.Minute
	oauthPollWorkTimeout    = 25 * time.Second
	refreshLeadSeconds      = 300
)

var errRefreshTokenRevoked = errors.New("refresh token revoked")

type transientOAuthPollError struct {
	err error
}

func (e *transientOAuthPollError) Error() string {
	return e.err.Error()
}

func (e *transientOAuthPollError) Unwrap() error {
	return e.err
}

// IsTransientOAuthPollError reports whether a poll failure is temporary and safe to retry.
func IsTransientOAuthPollError(err error) bool {
	var target *transientOAuthPollError
	return errors.As(err, &target)
}

func isOAuthPendingCode(code int) bool {
	return code == oauthPendingCode || code == oauthAccountPendingCode
}

// sanitizeOAuthURLTransportError strips query parameters from *url.Error values so
// the one-time auth state token never leaks into logs or admin error payloads.
func sanitizeOAuthURLTransportError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return fmt.Errorf("%s: timeout", urlErr.Op)
		}
		if urlErr.Temporary() {
			return fmt.Errorf("%s: temporary failure", urlErr.Op)
		}
		return fmt.Errorf("%s failed: %w", urlErr.Op, urlErr.Err)
	}
	return err
}

// OAuthSession tracks an active CLI browser login attempt.
type OAuthSession struct {
	State       string    `json:"auth_state"`
	Region      string    `json:"region"`
	BaseURL     string    `json:"base_url"`
	AuthURL     string    `json:"auth_url"`
	Status      string    `json:"status"` // pending, completed, error, cancelled
	AccountID   string    `json:"account_id,omitempty"`
	AccountName string    `json:"account_name,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// OAuthManager coordinates CodeBuddy CLI OAuth login and singleflight token refreshes.
type OAuthManager struct {
	clientMu         sync.RWMutex
	client           *http.Client
	clientForAccount func(Account) *http.Client

	mu       sync.Mutex
	sessions map[string]*OAuthSession

	pollMu       sync.Mutex
	inflightPoll map[string]*pollCall

	refreshMu       sync.Mutex
	inflightRefresh map[refreshKey]*refreshCall
}

type pollCall struct {
	done chan struct{}
	sess *OAuthSession
	acct *Account
	err  error
}

func (m *OAuthManager) SetHTTPClient(client *http.Client) {
	if client == nil {
		return
	}
	m.clientMu.Lock()
	m.client = client
	m.clientMu.Unlock()
}

func (m *OAuthManager) SetAccountClientResolver(fn func(Account) *http.Client) {
	m.clientMu.Lock()
	m.clientForAccount = fn
	m.clientMu.Unlock()
}

func (m *OAuthManager) httpClient() *http.Client {
	m.clientMu.RLock()
	cl := m.client
	m.clientMu.RUnlock()
	if cl == nil {
		return &http.Client{Timeout: 20 * time.Second}
	}
	return cl
}

func (m *OAuthManager) httpClientForAccount(acct Account) *http.Client {
	m.clientMu.RLock()
	resolver := m.clientForAccount
	cl := m.client
	m.clientMu.RUnlock()
	if resolver != nil {
		if resolved := resolver(acct); resolved != nil {
			return resolved
		}
	}
	if cl == nil {
		return &http.Client{Timeout: 20 * time.Second}
	}
	return cl
}

type refreshKey struct {
	accountID    string
	refreshToken string
}

type refreshCall struct {
	done chan struct{}
	acct Account
	err  error
}

func NewOAuthManager(client *http.Client) *OAuthManager {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &OAuthManager{
		client:          client,
		sessions:        make(map[string]*OAuthSession),
		inflightPoll:    make(map[string]*pollCall),
		inflightRefresh: make(map[refreshKey]*refreshCall),
	}
}

// StartLogin initiates a CodeBuddy CLI OAuth flow for the specified region ("intl" or "cn").
func (m *OAuthManager) StartLogin(ctx context.Context, region string) (*OAuthSession, error) {
	reg := NormalizeRegion(region)
	baseURL := OAuthBaseURL(reg)
	nonce := randomHex(16)
	endpoint := fmt.Sprintf("%s%s?platform=CLI&nonce=%s", baseURL, oauthAuthStatePath, url.QueryEscape(nonce))

	bodyBytes, _ := json.Marshal(map[string]string{"nonce": nonce})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header = BuildOAuthTraceHeaders(baseURL)

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth start request failed: %w", err)
	}
	defer resp.Body.Close()

	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			State   string `json:"state"`
			AuthURL string `json:"authUrl"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode oauth start response: %w", err)
	}
	if resp.StatusCode != http.StatusOK || payload.Code != 0 || payload.Data.State == "" || payload.Data.AuthURL == "" {
		msg := strings.TrimSpace(payload.Msg)
		if msg == "" {
			msg = fmt.Sprintf("upstream returned status %d code %d", resp.StatusCode, payload.Code)
		}
		return nil, errors.New("codebuddy oauth start failed: " + msg)
	}

	now := time.Now().UTC()
	sess := &OAuthSession{
		State:     payload.Data.State,
		Region:    reg,
		BaseURL:   baseURL,
		AuthURL:   payload.Data.AuthURL,
		Status:    "pending",
		CreatedAt: now,
		ExpiresAt: now.Add(oauthSessionTTL),
	}
	m.mu.Lock()
	m.pruneExpiredLocked(now)
	m.sessions[sess.State] = sess
	m.mu.Unlock()

	cp := *sess
	return &cp, nil
}

// PollLogin checks whether the user completed browser authorization for state.
// Returns (session, accountOrNil, error). When authorization is still pending,
// returns (session{Status:"pending"}, nil, nil).
func (m *OAuthManager) PollLogin(ctx context.Context, state string) (*OAuthSession, *Account, error) {
	return m.pollLogin(ctx, state, nil)
}

// PollLoginWithCommit serializes polling per state and commits the resolved account
// before marking the session completed, preventing one-time token consumption races.
func (m *OAuthManager) PollLoginWithCommit(
	ctx context.Context,
	state string,
	commit func(Account) (Account, error),
) (*OAuthSession, error) {
	sess, _, err := m.pollLogin(ctx, state, commit)
	return sess, err
}

func cloneOAuthSession(s *OAuthSession) *OAuthSession {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

func cloneAccount(a *Account) *Account {
	if a == nil {
		return nil
	}
	cp := *a
	return &cp
}

func (m *OAuthManager) pollLogin(
	ctx context.Context,
	state string,
	commit func(Account) (Account, error),
) (*OAuthSession, *Account, error) {
	state = strings.TrimSpace(state)
	if state == "" {
		return nil, nil, errors.New("auth_state is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, &transientOAuthPollError{err: err}
	}

	m.pollMu.Lock()
	if m.inflightPoll == nil {
		m.inflightPoll = make(map[string]*pollCall)
	}
	if existing, ok := m.inflightPoll[state]; ok {
		m.pollMu.Unlock()
		select {
		case <-existing.done:
			return cloneOAuthSession(existing.sess), cloneAccount(existing.acct), existing.err
		case <-ctx.Done():
			return nil, nil, &transientOAuthPollError{err: ctx.Err()}
		}
	}
	call := &pollCall{done: make(chan struct{})}
	m.inflightPoll[state] = call
	m.pollMu.Unlock()

	// Detach from caller cancellation so an in-flight upstream token exchange + commit
	// cannot be aborted mid-flight after CodeBuddy consumes the one-time auth state.
	workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oauthPollWorkTimeout)
	defer cancel()

	defer func() {
		m.pollMu.Lock()
		delete(m.inflightPoll, state)
		m.pollMu.Unlock()
		if r := recover(); r != nil {
			call.sess = nil
			call.acct = nil
			call.err = fmt.Errorf("oauth poll panic: %v", r)
		}
		close(call.done)
	}()

	sess, acct, err := m.doPollLogin(workCtx, state, commit)
	call.sess = cloneOAuthSession(sess)
	call.acct = cloneAccount(acct)
	call.err = err

	return cloneOAuthSession(call.sess), cloneAccount(call.acct), call.err
}

func (m *OAuthManager) doPollLogin(
	ctx context.Context,
	state string,
	commit func(Account) (Account, error),
) (*OAuthSession, *Account, error) {
	m.mu.Lock()
	sess, ok := m.sessions[state]
	if !ok {
		m.mu.Unlock()
		err := errors.New("oauth session not found or expired")
		return &OAuthSession{State: state, Status: "error", Error: err.Error()}, nil, err
	}
	if sess.Status == "cancelled" || sess.Status == "completed" {
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, nil
	}
	if sess.Status == "error" {
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, errors.New(firstNonEmpty(cp.Error, "oauth session failed"))
	}
	if !sess.ExpiresAt.IsZero() && time.Now().UTC().After(sess.ExpiresAt) {
		sess.Status = "error"
		sess.Error = "oauth session expired"
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, errors.New("oauth session expired")
	}
	baseURL := sess.BaseURL
	region := sess.Region
	pendingCopy := *sess
	m.mu.Unlock()

	endpoint := fmt.Sprintf("%s%s?state=%s", baseURL, oauthAuthTokenPath, url.QueryEscape(state))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &pendingCopy, nil, err
	}
	req.Header = BuildOAuthTraceHeaders(baseURL)

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return &pendingCopy, nil, &transientOAuthPollError{err: fmt.Errorf("oauth poll request failed: %w", sanitizeOAuthURLTransportError(err))}
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return &pendingCopy, nil, &transientOAuthPollError{err: fmt.Errorf("read oauth poll response: %w", err)}
	}

	var payload struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return &pendingCopy, nil, &transientOAuthPollError{err: fmt.Errorf("decode oauth poll response (HTTP %d): %w", resp.StatusCode, err)}
		}
		msg := fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)
		m.mu.Lock()
		if sess.Status == "pending" {
			sess.Status = "error"
			sess.Error = msg
		}
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, errors.New("codebuddy oauth poll failed: " + msg)
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= http.StatusInternalServerError {
		msg := firstNonEmpty(payload.Msg, fmt.Sprintf("upstream returned HTTP %d code %d", resp.StatusCode, payload.Code))
		return &pendingCopy, nil, &transientOAuthPollError{err: errors.New("codebuddy oauth poll temporary failure: " + msg)}
	}

	if isOAuthPendingCode(payload.Code) {
		m.mu.Lock()
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, nil
	}

	if resp.StatusCode != http.StatusOK || payload.Code != 0 {
		msg := strings.TrimSpace(payload.Msg)
		if msg == "" {
			msg = fmt.Sprintf("upstream returned status %d code %d", resp.StatusCode, payload.Code)
		}
		m.mu.Lock()
		if sess.Status == "pending" {
			sess.Status = "error"
			sess.Error = msg
		}
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, errors.New("codebuddy oauth poll failed: " + msg)
	}

	var tok struct {
		AccessToken    string `json:"accessToken"`
		AccessTokenUS  string `json:"access_token"`
		RefreshToken   string `json:"refreshToken"`
		RefreshTokenUS string `json:"refresh_token"`
		ExpiresIn      int64  `json:"expiresIn"`
		ExpiresInUS    int64  `json:"expires_in"`
		Domain         string `json:"domain"`
		EnterpriseID   string `json:"enterpriseId"`
		EnterpriseUS   string `json:"enterprise_id"`
		TenantID       string `json:"tenantId"`
		TenantUS       string `json:"tenant_id"`
		UID            string `json:"uid"`
	}
	if len(payload.Data) > 0 && string(bytes.TrimSpace(payload.Data)) != "null" {
		if err := json.Unmarshal(payload.Data, &tok); err != nil {
			msg := fmt.Sprintf("decode oauth poll token payload: %v", err)
			m.mu.Lock()
			if sess.Status == "pending" {
				sess.Status = "error"
				sess.Error = msg
			}
			cp := *sess
			m.mu.Unlock()
			return &cp, nil, errors.New("codebuddy oauth poll failed: " + msg)
		}
	}

	accessToken := firstNonEmpty(tok.AccessToken, tok.AccessTokenUS)
	refreshToken := firstNonEmpty(tok.RefreshToken, tok.RefreshTokenUS)
	expiresIn := tok.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = tok.ExpiresInUS
	}
	if accessToken == "" {
		msg := firstNonEmpty(payload.Msg, "upstream returned empty access token")
		m.mu.Lock()
		if sess.Status == "pending" {
			sess.Status = "error"
			sess.Error = msg
		}
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, errors.New("codebuddy oauth poll failed: " + msg)
	}

	enterpriseID := firstNonEmpty(tok.EnterpriseID, tok.EnterpriseUS)
	tenantID := firstNonEmpty(tok.TenantID, tok.TenantUS, enterpriseID)
	acct := buildAccountFromTokens(
		accessToken,
		refreshToken,
		expiresIn,
		tok.Domain,
		tok.UID,
		enterpriseID,
		tenantID,
		region,
	)
	if acct.Name == "" || acct.Email == "" || acct.UserID == "" {
		m.enrichAccountProfile(ctx, baseURL, &acct)
	}

	m.mu.Lock()
	if sess.Status == "cancelled" {
		cp := *sess
		m.mu.Unlock()
		return &cp, nil, nil
	}
	m.mu.Unlock()

	if commit != nil {
		saved, cerr := commit(acct)
		if cerr != nil {
			m.mu.Lock()
			sess.Status = "error"
			sess.Error = cerr.Error()
			cp := *sess
			m.mu.Unlock()
			return &cp, nil, cerr
		}
		acct = saved
	}

	m.mu.Lock()
	sess.Status = "completed"
	sess.AccountID = acct.ID
	sess.AccountName = acct.Name
	sess.Error = ""
	cp := *sess
	m.mu.Unlock()
	return &cp, &acct, nil
}

func (m *OAuthManager) Cancel(state string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state == "" {
		for _, s := range m.sessions {
			if s.Status == "pending" {
				s.Status = "cancelled"
			}
		}
		return
	}
	if s, ok := m.sessions[state]; ok && s.Status == "pending" {
		s.Status = "cancelled"
	}
}

func (m *OAuthManager) pruneExpiredLocked(now time.Time) {
	for k, s := range m.sessions {
		if now.After(s.ExpiresAt) {
			delete(m.sessions, k)
		}
	}
}

// NeedsRefresh reports whether an OAuth account is within 5 minutes of expiry.
func NeedsRefresh(acct Account, now time.Time) bool {
	if acct.AuthKind != AuthKindOAuth || acct.RefreshToken == "" {
		return false
	}
	if acct.ExpiresAt <= 0 {
		return false
	}
	return acct.ExpiresAt <= now.Unix()+refreshLeadSeconds
}

// RefreshAccount refreshes an account's OAuth token with singleflight deduplication.
func (m *OAuthManager) RefreshAccount(ctx context.Context, acct Account) (Account, error) {
	if acct.AuthKind != AuthKindOAuth || strings.TrimSpace(acct.RefreshToken) == "" {
		return acct, errors.New("account does not have a refresh token")
	}

	key := refreshKey{accountID: acct.ID, refreshToken: acct.RefreshToken}
	m.refreshMu.Lock()
	if existing, ok := m.inflightRefresh[key]; ok {
		m.refreshMu.Unlock()
		select {
		case <-existing.done:
			return existing.acct, existing.err
		case <-ctx.Done():
			return acct, ctx.Err()
		}
	}
	call := &refreshCall{done: make(chan struct{})}
	m.inflightRefresh[key] = call
	m.refreshMu.Unlock()

	refreshed, err := func() (Account, error) {
		// Shared refresh must not be aborted by the leader's request context;
		// followers still stop waiting on their own ctx below.
		sharedCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return m.doRefresh(sharedCtx, acct)
	}()
	call.acct = refreshed
	call.err = err
	close(call.done)

	m.refreshMu.Lock()
	delete(m.inflightRefresh, key)
	m.refreshMu.Unlock()
	return refreshed, err
}

func (m *OAuthManager) doRefresh(ctx context.Context, acct Account) (Account, error) {
	endpoint := ChatBaseURL(acct) + oauthTokenRefresh
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte("{}")))
	if err != nil {
		return acct, err
	}
	domain := AccountDomain(acct)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", CodeBuddyUserAgent)
	req.Header.Set("X-Domain", domain)
	req.Header.Set("X-Product", "SaaS")
	req.Header.Set("X-IDE-Name", "CLI")
	req.Header.Set("X-IDE-Type", "CLI")
	req.Header.Set("X-IDE-Version", CodeBuddyCLIVersion)
	req.Header.Set("X-Refresh-Token", strings.TrimSpace(acct.RefreshToken))
	req.Header.Set("X-Auth-Refresh-Source", "plugin")
	if acct.UserID != "" {
		req.Header.Set("X-User-Id", acct.UserID)
	}

	resp, err := m.httpClientForAccount(acct).Do(req)
	if err != nil {
		return acct, fmt.Errorf("token refresh network error: %w", err)
	}
	defer resp.Body.Close()

	var payload struct {
		Code  int    `json:"code"`
		Msg   string `json:"msg"`
		Error string `json:"error"`
		Data  struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresIn    int64  `json:"expiresIn"`
			Domain       string `json:"domain"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return acct, fmt.Errorf("decode token refresh response: %w", err)
	}
	if resp.StatusCode == http.StatusBadRequest && payload.Error == "invalid_grant" {
		return acct, errRefreshTokenRevoked
	}
	if resp.StatusCode != http.StatusOK || payload.Code != 0 || strings.TrimSpace(payload.Data.AccessToken) == "" {
		msg := strings.TrimSpace(payload.Msg)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d code %d", resp.StatusCode, payload.Code)
		}
		return acct, errors.New("token refresh rejected: " + msg)
	}

	updated := acct
	updated.AccessToken = strings.TrimSpace(payload.Data.AccessToken)
	if rt := strings.TrimSpace(payload.Data.RefreshToken); rt != "" {
		updated.RefreshToken = rt
	}
	if payload.Data.ExpiresIn > 0 {
		updated.ExpiresAt = time.Now().UTC().Unix() + payload.Data.ExpiresIn
	} else if exp := extractJWTExp(updated.AccessToken); exp > 0 {
		updated.ExpiresAt = exp
	}
	if d := NormalizeDomain(payload.Data.Domain); d != "" {
		updated.Domain = d
	}
	updated.UpdatedAt = time.Now().UTC()
	return updated, nil
}

func buildAccountFromTokens(accessToken, refreshToken string, expiresIn int64, domain, uid, enterpriseID, tenantID, fallbackRegion string) Account {
	claims := DecodeJWTClaims(accessToken)
	if uid == "" && claims != nil {
		uid = firstNonEmpty(stringVal(claims["sub"]), stringVal(claims["uid"]))
	}
	email := ""
	name := ""
	if claims != nil {
		email = stringVal(claims["email"])
		name = firstNonEmpty(email, stringVal(claims["preferred_username"]), stringVal(claims["name"]), uid)
		if enterpriseID == "" {
			enterpriseID = firstNonEmpty(stringVal(claims["enterprise_id"]), stringVal(claims["enterpriseId"]))
		}
		if tenantID == "" {
			tenantID = firstNonEmpty(stringVal(claims["tenant_id"]), stringVal(claims["tenantId"]), enterpriseID)
		}
	}
	var expiresAt int64
	if expiresIn > 0 {
		expiresAt = time.Now().UTC().Unix() + expiresIn
	} else if exp := extractJWTExp(accessToken); exp > 0 {
		expiresAt = exp
	}
	region := DetectRegion(domain, accessToken, fallbackRegion)
	normDomain := NormalizeDomain(domain)
	if normDomain == "" {
		if region == RegionCN {
			normDomain = "www.codebuddy.cn"
		} else {
			normDomain = "www.codebuddy.ai"
		}
	}
	acct := Account{
		Name:         name,
		Enabled:      true,
		Region:       region,
		AuthKind:     AuthKindOAuth,
		AccessToken:  strings.TrimSpace(accessToken),
		RefreshToken: strings.TrimSpace(refreshToken),
		ExpiresAt:    expiresAt,
		UserID:       strings.TrimSpace(uid),
		Email:        strings.TrimSpace(email),
		Domain:       normDomain,
		EnterpriseID: strings.TrimSpace(enterpriseID),
		TenantID:     strings.TrimSpace(tenantID),
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	acct.ID = deriveAccountID(acct)
	return acct
}

func extractJWTExp(token string) int64 {
	claims := DecodeJWTClaims(token)
	if claims == nil {
		return 0
	}
	if exp, ok := floatVal(claims["exp"]); ok && exp > 0 {
		return int64(exp)
	}
	return 0
}

// ParseImportPayload parses CodeBuddy CLI .info JSON, flat OAuth JSON, JSON arrays,
// or newline-separated ck_... API keys into validated Account structs.
func ParseImportPayload(raw string, defaultRegion string) ([]Account, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if trimmed == "" {
		return nil, errors.New("import payload is empty")
	}

	// Try JSON object or array first.
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return nil, fmt.Errorf("invalid JSON credential payload: %w", err)
		}
		var items []any
		switch v := parsed.(type) {
		case []any:
			items = v
		case map[string]any:
			items = []any{v}
		default:
			return nil, errors.New("JSON payload must be an object or array")
		}
		accounts := make([]Account, 0, len(items))
		for idx, item := range items {
			switch obj := item.(type) {
			case string:
				a, err := parseSingleLineKey(obj, defaultRegion)
				if err != nil {
					return nil, fmt.Errorf("entry %d: %w", idx+1, err)
				}
				accounts = append(accounts, a)
			case map[string]any:
				a, err := parseJSONCredentialObject(obj, defaultRegion)
				if err != nil {
					return nil, fmt.Errorf("entry %d: %w", idx+1, err)
				}
				accounts = append(accounts, a)
			default:
				return nil, fmt.Errorf("entry %d: unsupported credential shape", idx+1)
			}
		}
		if len(accounts) == 0 {
			return nil, errors.New("no valid credentials found in JSON payload")
		}
		return accounts, nil
	}

	// Otherwise parse line-by-line (ck_ API keys or raw bearer tokens).
	lines := strings.Split(trimmed, "\n")
	accounts := make([]Account, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		a, err := parseSingleLineKey(line, defaultRegion)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	if len(accounts) == 0 {
		return nil, errors.New("no valid credentials found in text payload")
	}
	return accounts, nil
}

func parseSingleLineKey(line, defaultRegion string) (Account, error) {
	// Support optional "name|key" or "name|key|region" format.
	name := ""
	key := strings.TrimSpace(line)
	region := NormalizeRegion(defaultRegion)
	if strings.Contains(line, "|") {
		parts := strings.Split(line, "|")
		if len(parts) >= 2 {
			name = strings.TrimSpace(parts[0])
			key = strings.TrimSpace(parts[1])
		}
		if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
			region = NormalizeRegion(parts[2])
		}
	}
	if strings.HasPrefix(key, "ck_") && len(key) > 6 {
		acct := Account{
			Name:      name,
			Enabled:   true,
			Region:    region,
			AuthKind:  AuthKindAPIKey,
			APIKey:    key,
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}
		acct.Domain = AccountDomain(acct)
		acct.ID = deriveAccountID(acct)
		return acct, nil
	}
	// Accept raw JWT access token line as OAuth token.
	if strings.Count(key, ".") == 2 && len(key) > 30 {
		acct := buildAccountFromTokens(key, "", 0, "", "", "", "", region)
		if name != "" {
			acct.Name = name
		}
		return acct, nil
	}
	return Account{}, errors.New("unsupported credential format; expected ck_ API key, JWT token, or .info JSON")
}

func parseJSONCredentialObject(obj map[string]any, defaultRegion string) (Account, error) {
	// Reject encrypted non-string token envelopes cleanly.
	rejectNonStringToken := func(m map[string]any, fields ...string) error {
		for _, f := range fields {
			if val, exists := m[f]; exists && val != nil {
				if _, ok := val.(string); !ok {
					return fmt.Errorf("field %q is not a plaintext string (encrypted envelope is not supported; please use OAuth login)", f)
				}
			}
		}
		return nil
	}

	// Check for ck_ api_key object.
	if rawKey := strings.TrimSpace(firstNonEmpty(stringVal(obj["api_key"]), stringVal(obj["apiKey"]))); strings.HasPrefix(rawKey, "ck_") {
		reg := NormalizeRegion(firstNonEmpty(stringVal(obj["region"]), defaultRegion))
		acct := Account{
			Name:      strings.TrimSpace(stringVal(obj["name"])),
			Enabled:   true,
			Region:    reg,
			AuthKind:  AuthKindAPIKey,
			APIKey:    rawKey,
			Domain:    NormalizeDomain(stringVal(obj["domain"])),
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}
		if acct.Domain == "" {
			acct.Domain = AccountDomain(acct)
		}
		acct.ID = deriveAccountID(acct)
		return acct, nil
	}

	// Support CodeBuddy CLI .info format: { account: {...}, auth: {...} }
	authMap := obj
	if nested, ok := obj["auth"].(map[string]any); ok && nested != nil {
		authMap = nested
	}
	if err := rejectNonStringToken(authMap, "accessToken", "access_token", "bearer_token", "token", "refreshToken", "refresh_token"); err != nil {
		return Account{}, err
	}

	accessToken := strings.TrimSpace(firstNonEmpty(
		stringVal(authMap["accessToken"]),
		stringVal(authMap["access_token"]),
		stringVal(authMap["bearer_token"]),
		stringVal(authMap["token"]),
	))
	refreshToken := strings.TrimSpace(firstNonEmpty(
		stringVal(authMap["refreshToken"]),
		stringVal(authMap["refresh_token"]),
	))
	if accessToken == "" && refreshToken == "" {
		return Account{}, errors.New("missing accessToken / bearer_token / api_key")
	}

	acctMap, _ := obj["account"].(map[string]any)
	if acctMap == nil {
		if arr, ok := obj["accounts"].([]any); ok && len(arr) > 0 {
			acctMap, _ = arr[0].(map[string]any)
		}
	}
	uid := firstNonEmpty(
		stringVal(obj["user_id"]),
		stringVal(obj["userId"]),
		stringVal(obj["uid"]),
	)
	email := stringVal(obj["email"])
	name := stringVal(obj["name"])
	if acctMap != nil {
		uid = firstNonEmpty(uid, stringVal(acctMap["uid"]), stringVal(acctMap["id"]))
		email = firstNonEmpty(email, stringVal(acctMap["email"]))
		name = firstNonEmpty(name, stringVal(acctMap["nickname"]), stringVal(acctMap["label"]), email)
	}
	if userInfo, ok := obj["user_info"].(map[string]any); ok {
		email = firstNonEmpty(email, stringVal(userInfo["email"]))
		name = firstNonEmpty(name, stringVal(userInfo["name"]), email)
		uid = firstNonEmpty(uid, stringVal(userInfo["sub"]))
	}

	domain := firstNonEmpty(
		stringVal(authMap["domain"]),
		stringVal(authMap["issuer"]),
		stringVal(obj["domain"]),
	)
	enterpriseID := firstNonEmpty(
		stringVal(authMap["enterpriseId"]),
		stringVal(authMap["enterprise_id"]),
		stringVal(obj["enterpriseId"]),
		stringVal(obj["enterprise_id"]),
	)
	tenantID := firstNonEmpty(
		stringVal(authMap["tenantId"]),
		stringVal(authMap["tenant_id"]),
		stringVal(obj["tenantId"]),
		stringVal(obj["tenant_id"]),
		enterpriseID,
	)

	var expiresIn int64
	if v, ok := floatVal(authMap["expires_in"]); ok && v > 0 {
		expiresIn = int64(v)
	} else if v, ok := floatVal(authMap["expiresIn"]); ok && v > 0 {
		expiresIn = int64(v)
	}

	regHint := firstNonEmpty(stringVal(obj["region"]), defaultRegion)
	acct := buildAccountFromTokens(accessToken, refreshToken, expiresIn, domain, uid, enterpriseID, tenantID, regHint)
	if expAt, ok := floatVal(authMap["expiresAt"]); ok && expAt > 0 {
		if expAt >= 1e12 {
			acct.ExpiresAt = int64(expAt / 1000)
		} else {
			acct.ExpiresAt = int64(expAt)
		}
	}
	if name != "" {
		acct.Name = strings.TrimSpace(name)
	}
	if email != "" {
		acct.Email = strings.TrimSpace(email)
	}
	return acct, nil
}

func (m *OAuthManager) enrichAccountProfile(ctx context.Context, baseURL string, acct *Account) {
	if acct == nil || acct.AccessToken == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+oauthLoginAccount, nil)
	if err != nil {
		return
	}
	req.Header = BuildOAuthTraceHeaders(baseURL)
	req.Header.Del("X-No-Authorization")
	req.Header.Del("X-No-User-Id")
	req.Header.Set("Authorization", "Bearer "+acct.AccessToken)
	resp, err := m.httpClientForAccount(*acct).Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			UID      string `json:"uid"`
			UserID   string `json:"userId"`
			Nickname string `json:"nickname"`
			Name     string `json:"name"`
			Email    string `json:"email"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&payload); err != nil || payload.Code != 0 {
		return
	}
	if acct.UserID == "" {
		acct.UserID = firstNonEmpty(payload.Data.UID, payload.Data.UserID)
	}
	if acct.Email == "" {
		acct.Email = strings.TrimSpace(payload.Data.Email)
	}
	if acct.Name == "" {
		acct.Name = firstNonEmpty(payload.Data.Nickname, payload.Data.Name, acct.Email, acct.UserID)
	}
	acct.ID = deriveAccountID(*acct)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
