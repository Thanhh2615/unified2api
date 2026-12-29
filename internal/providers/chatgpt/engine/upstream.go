package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

const (
	chatGPTBaseURL      = "https://chatgpt.com"
	userSettingsPath    = "/backend-api/settings/user"
	accountUserSetting  = "/backend-api/settings/account_user_setting"
	conversationsPath   = "/backend-api/conversations"
	memoryFeatureName   = "m3m"
	upstreamUserAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36"
	defaultDataBuild    = "5750d92c02e7d1b6aa2ea1ffdb1c1fb376272952"
	upstreamRetryBudget = 4 * time.Second
	upstreamRetryBase   = 500 * time.Millisecond
)

var ErrTokenInvalidated = errors.New("chatgpt upstream access token invalidated")

type UpstreamHTTPError struct {
	Context    string
	StatusCode int
	Body       string
	RetryAfter time.Duration
}

func (e *UpstreamHTTPError) Error() string {
	body := truncateRunes(e.Body, 300)
	return fmt.Sprintf("%s failed: HTTP %d: %s", e.Context, e.StatusCode, body)
}

// UpstreamSSEError represents an inline error returned inside a ChatGPT Web SSE stream.
type UpstreamSSEError struct {
	Code        string
	Message     string
	RateLimited bool
	RetryAfter  time.Duration
}

func (e *UpstreamSSEError) Error() string {
	msg := truncateRunes(firstNonEmpty(e.Message, e.Code), 300)
	return fmt.Sprintf("chatgpt sse completed without assistant text (upstream_error=%s)", msg)
}

func IsInvalidTokenError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrTokenInvalidated) {
		return true
	}
	var httpErr *UpstreamHTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == fhttp.StatusUnauthorized
}

func IsRateLimitError(err error) bool {
	var rlErr *AccountsRateLimitedError
	if errors.As(err, &rlErr) {
		return true
	}
	var httpErr *UpstreamHTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == fhttp.StatusTooManyRequests {
		return true
	}
	var sseErr *UpstreamSSEError
	return errors.As(err, &sseErr) && sseErr.RateLimited
}

func clampRetryAfter(d time.Duration) (time.Duration, bool) {
	if d <= 0 {
		return 0, false
	}
	if d < time.Second {
		return time.Second, true
	}
	if d > 24*time.Hour {
		return 24 * time.Hour, true
	}
	return d, true
}

func parseRetryAfterHeader(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil && secs > 0 {
		d, _ := clampRetryAfter(time.Duration(secs) * time.Second)
		return d
	}
	if t, err := http.ParseTime(raw); err == nil && t.After(now) {
		d, _ := clampRetryAfter(t.Sub(now))
		return d
	}
	return 0
}

func parseJSONNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func parseRetryAfterFromMap(m map[string]any, now time.Time) (time.Duration, bool) {
	if m == nil {
		return 0, false
	}
	for _, key := range []string{"resets_in_seconds", "clears_in", "retry_after"} {
		if raw, ok := m[key]; ok {
			if secs, ok := parseJSONNumber(raw); ok && secs > 0 {
				return clampRetryAfter(time.Duration(secs * float64(time.Second)))
			}
		}
	}
	if raw, ok := m["resets_at"]; ok {
		if ts, ok := parseJSONNumber(raw); ok && ts > 0 {
			var t time.Time
			if ts > 1e12 {
				t = time.UnixMilli(int64(ts))
			} else {
				t = time.Unix(int64(ts), 0)
			}
			if t.After(now) {
				return clampRetryAfter(t.Sub(now))
			}
		} else if s, ok := raw.(string); ok {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(s)); err == nil && t.After(now) {
				return clampRetryAfter(t.Sub(now))
			}
		}
	}
	for _, nestedKey := range []string{"error", "detail", "data"} {
		if nested, ok := m[nestedKey].(map[string]any); ok {
			if d, ok := parseRetryAfterFromMap(nested, now); ok {
				return d, true
			}
		}
	}
	return 0, false
}

// ParseRateLimitRetryAfter extracts a bounded retry delay from an HTTP Retry-After
// header, embedded JSON reset metadata, or an inline SSE error.
func ParseRateLimitRetryAfter(err error, now time.Time) (time.Duration, bool) {
	if err == nil {
		return 0, false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var sseErr *UpstreamSSEError
	if errors.As(err, &sseErr) && sseErr.RetryAfter > 0 {
		return clampRetryAfter(sseErr.RetryAfter)
	}
	var httpErr *UpstreamHTTPError
	if errors.As(err, &httpErr) {
		if httpErr.RetryAfter > 0 {
			return clampRetryAfter(httpErr.RetryAfter)
		}
		if body := strings.TrimSpace(httpErr.Body); body != "" {
			var obj map[string]any
			if json.Unmarshal([]byte(body), &obj) == nil {
				if d, ok := parseRetryAfterFromMap(obj, now); ok {
					return d, true
				}
			}
		}
	}
	return 0, false
}

func containsStandaloneDigits(s, token string) bool {
	offset := 0
	for {
		idx := strings.Index(s[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0 || s[start-1] < '0' || s[start-1] > '9'
		rightOK := end == len(s) || s[end] < '0' || s[end] > '9'
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isRateLimitMarker(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	for _, marker := range []string{"usage_cap", "rate_limit", "too_many_requests", "limit_reached", "quota", "insufficient_quota"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return containsStandaloneDigits(lower, "429")
}

var transientErrFragments = []string{
	"eof",
	"connection reset",
	"connection refused",
	"connection aborted",
	"broken pipe",
	"i/o timeout",
	"tls handshake",
	"stream error",
	"unexpected eof",
	"no such host",
	"network is unreachable",
	"server closed idle connection",
	"http2: ",
}

func isTransientError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var httpErr *UpstreamHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode >= 500
	}
	var oauthErr *OAuthRefreshError
	if errors.As(err, &oauthErr) {
		return !oauthErr.Definitive && (oauthErr.StatusCode >= 500 || oauthErr.StatusCode == http.StatusTooManyRequests)
	}
	lower := strings.ToLower(err.Error())
	for _, frag := range transientErrFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

// BootstrapCache holds per-runtime web build metadata scraped from chatgpt.com.
type BootstrapCache struct {
	mu            sync.Mutex
	completed     bool
	updatedAt     time.Time
	buildNumber   string
	dataBuild     string
	scriptSources []string
}

func NewBootstrapCache() *BootstrapCache {
	return &BootstrapCache{
		dataBuild:     defaultDataBuild,
		scriptSources: []string{"https://chatgpt.com/backend-api/sentinel/sdk.js"},
	}
}

// BackendClient speaks ChatGPT's web backend API for text/chat turns.
type BackendClient struct {
	baseURL       string
	accessToken   string
	accountID     string
	accountProxy  string
	defaultEffort string
	proxy         *ProxyManager
	boot          *BootstrapCache

	sentinel  string
	proof     string
	turnstile string
	deviceID  string
	sessionID string
	build     string
	version   string
	scripts   []string
}

func NewBackendClient(acct Account, defaultEffort string, proxy *ProxyManager, boot *BootstrapCache) *BackendClient {
	if boot == nil {
		boot = NewBootstrapCache()
	}
	return &BackendClient{
		baseURL:       chatGPTBaseURL,
		accessToken:   acct.AccessToken,
		accountID:     acct.AccountID,
		accountProxy:  acct.Proxy,
		defaultEffort: defaultEffort,
		proxy:         proxy,
		boot:          boot,
		deviceID:      uuid.NewString(),
		sessionID:     uuid.NewString(),
		version:       defaultDataBuild,
		scripts:       []string{"https://chatgpt.com/backend-api/sentinel/sdk.js"},
	}
}

func (u *BackendClient) WithBaseURL(baseURL string) *BackendClient {
	if trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/"); trimmed != "" {
		u.baseURL = trimmed
	}
	return u
}

// MemorySettings mirrors ChatGPT web's /backend-api/settings/user memory fields.
type MemorySettings struct {
	MemoryEnabled  bool  `json:"memory_enabled"`
	MemoryOptedOut *bool `json:"memory_opted_out,omitempty"`
}

func (u *BackendClient) MemorySettings(ctx context.Context) (MemorySettings, error) {
	resp, err := u.request(ctx, fhttp.MethodGet, userSettingsPath, nil, nil)
	if err != nil {
		return MemorySettings{}, err
	}
	defer resp.Body.Close()
	var payload struct {
		Settings struct {
			Memory         *bool `json:"m3m"`
			MemoryOptedOut *bool `json:"m3m_opted_out"`
		} `json:"settings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return MemorySettings{}, err
	}
	if payload.Settings.Memory == nil {
		return MemorySettings{}, errors.New("upstream settings/user response missing settings.m3m")
	}
	return MemorySettings{
		MemoryEnabled:  *payload.Settings.Memory,
		MemoryOptedOut: payload.Settings.MemoryOptedOut,
	}, nil
}

func (u *BackendClient) SetMemoryEnabled(ctx context.Context, enabled bool) error {
	path := accountUserSetting + "?feature=" + url.QueryEscape(memoryFeatureName) + "&value=" + strconv.FormatBool(enabled)
	resp, err := u.request(ctx, fhttp.MethodPatch, path, nil, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (u *BackendClient) ClearConversations(ctx context.Context) error {
	resp, err := u.request(ctx, fhttp.MethodPatch, conversationsPath, map[string]any{"is_visible": false}, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	var result struct {
		Success *bool `json:"success"`
	}
	if err := json.Unmarshal(body, &result); err == nil && result.Success != nil && !*result.Success {
		return errors.New("upstream did not confirm clearing all conversations")
	}
	return nil
}

func (u *BackendClient) AccountPlan(ctx context.Context) (string, string, error) {
	resp, err := u.request(ctx, fhttp.MethodGet, "/backend-api/accounts/check/v4-2023-04-27", nil, nil)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	var payload struct {
		Accounts map[string]struct {
			Account struct {
				AccountID string `json:"account_id"`
				PlanType  string `json:"plan_type"`
			} `json:"account"`
			Entitlement struct {
				HasActiveSubscription bool `json:"has_active_subscription"`
			} `json:"entitlement"`
		} `json:"accounts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", "", err
	}
	pick := func(key string) (string, string, bool) {
		entry, ok := payload.Accounts[key]
		if !ok {
			return "", "", false
		}
		plan := strings.ToLower(strings.TrimSpace(entry.Account.PlanType))
		if plan == "" {
			return "", "", false
		}
		return plan, strings.TrimSpace(entry.Account.AccountID), true
	}
	if u.accountID != "" {
		if plan, id, ok := pick(u.accountID); ok {
			return plan, id, nil
		}
	}
	if plan, id, ok := pick("default"); ok {
		return plan, id, nil
	}
	keys := make([]string, 0, len(payload.Accounts))
	for k := range payload.Accounts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		entry := payload.Accounts[k]
		plan := strings.ToLower(strings.TrimSpace(entry.Account.PlanType))
		if plan != "" && plan != "free" && entry.Entitlement.HasActiveSubscription {
			return plan, strings.TrimSpace(entry.Account.AccountID), nil
		}
	}
	for _, k := range keys {
		if plan, id, ok := pick(k); ok {
			return plan, id, nil
		}
	}
	return "", "", errors.New("upstream did not return valid account plan information")
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

func ConvertThinkingEffort(value string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	switch v {
	case "", "auto", "default":
		return ""
	case "extra-high", "extra_high":
		return "xhigh"
	default:
		return v
	}
}

func (u *BackendClient) ListModels(ctx context.Context) ([]map[string]any, error) {
	if err := u.bootstrap(ctx); err != nil {
		return nil, err
	}
	resp, err := u.requestRetry(ctx, fhttp.MethodGet, "/backend-api/models?history_and_training_disabled=false", nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Models, nil
}

func (u *BackendClient) Me(ctx context.Context) (string, error) {
	resp, err := u.requestRetry(ctx, fhttp.MethodGet, "/backend-api/me", nil, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var result struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	return result.Email, nil
}

func (u *BackendClient) DeleteConversation(ctx context.Context, conversationID string) error {
	if strings.TrimSpace(conversationID) == "" {
		return nil
	}
	resp, err := u.request(ctx, fhttp.MethodDelete, "/backend-api/conversation/id/"+conversationID, nil, nil)
	if err == nil && resp != nil {
		resp.Body.Close()
	}
	return err
}

func (u *BackendClient) StartConversation(
	ctx context.Context,
	messages []map[string]any,
	model string,
	effort string,
	search bool,
	delta func(string) error,
) (string, error) {
	if err := u.bootstrap(ctx); err != nil {
		return "", err
	}
	if err := u.chatRequirements(ctx); err != nil {
		return "", err
	}
	converted := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		converted = append(converted, convertTextMessage(msg))
	}
	var hints []string
	if search {
		hints = []string{"search"}
	}
	traceID := uuid.NewString()
	conduit, err := u.prepareConversation(ctx, model, hints, traceID)
	if err != nil {
		return "", err
	}
	payload := u.conversationPayload(converted, model, effort, hints, search)
	if len(hints) > 0 && len(converted) > 0 {
		if md, ok := converted[len(converted)-1]["metadata"].(map[string]any); ok {
			md["system_hints"] = hints
		}
	}
	headers := map[string]string{
		"Accept":                 "text/event-stream",
		"X-OAI-Turn-Trace-Id":    traceID,
		"X-OAI-MCP-Form-Version": "2",
	}
	if conduit != "" {
		headers["X-Conduit-Token"] = conduit
	}
	resp, err := u.request(ctx, fhttp.MethodPost, "/backend-api/f/conversation", payload, headers)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	convID, err := readConversationSSE(resp.Body, delta)
	return convID, err
}

func (u *BackendClient) prepareConversation(ctx context.Context, model string, hints []string, traceID string) (string, error) {
	body := map[string]any{
		"client_prepare_state":    "sent",
		"action":                  "next",
		"model":                   model,
		"parent_message_id":       "client-created-root",
		"timezone":                "UTC",
		"timezone_offset_min":     0,
		"is_do_not_remember":      false,
		"local_function_names":    []string{"local.continue_in_work"},
		"client_prepare_dispatch": "debounced",
		"client_prepare_source":   "composer_editor_state",
	}
	if len(hints) > 0 {
		body["system_hints"] = hints
	}
	resp, err := u.requestRetry(ctx, fhttp.MethodPost, "/backend-api/f/conversation/prepare", body, map[string]string{
		"X-OAI-Turn-Trace-Id":    traceID,
		"X-OAI-MCP-Form-Version": "2",
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var result struct {
		ConduitToken *string `json:"conduit_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if result.ConduitToken == nil {
		return "", nil
	}
	return *result.ConduitToken, nil
}

func (u *BackendClient) conversationPayload(messages []map[string]any, model, effort string, hints []string, search bool) map[string]any {
	payload := map[string]any{
		"turn_attribution":    map[string]string{"turn_trigger": "composer"},
		"action":              "next",
		"messages":            messages,
		"model":               model,
		"parent_message_id":   "client-created-root",
		"timezone":            "UTC",
		"timezone_offset_min": 0,
		"is_do_not_remember":  false,
		"client_contextual_info": map[string]any{
			"app_name":                         "chatgpt.com",
			"app_surface":                      "codex_browser",
			"has_web_push_capabilities":        true,
			"web_push_notification_permission": "default",
		},
		"local_function_names":  []string{"local.continue_in_work"},
		"supported_encodings":   []string{"v1"},
		"genui_state_snapshots": []any{},
		"client_prepare_state":  "success",
	}
	if len(hints) > 0 {
		payload["system_hints"] = hints
	}
	eff := ConvertThinkingEffort(effort)
	if eff == "" {
		eff = ConvertThinkingEffort(u.defaultEffort)
	}
	if eff != "" {
		payload["thinking_effort"] = eff
	}
	if search {
		payload["force_use_search"] = true
		payload["client_reported_search_source"] = "conversation_composer_web_icon"
	}
	return payload
}

func (u *BackendClient) chatRequirements(ctx context.Context) error {
	pow := POW{}
	pToken := pow.BuildPToken(upstreamUserAgent, u.scripts, u.version)
	resp, err := u.requestRetry(ctx, fhttp.MethodPost, "/backend-api/sentinel/chat-requirements/prepare", map[string]string{"p": pToken}, nil)
	if err != nil {
		return err
	}
	var prepare map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&prepare); err != nil {
		resp.Body.Close()
		return err
	}
	resp.Body.Close()

	proof, turnstile := "", ""
	if powObj, ok := prepare["proofofwork"].(map[string]any); ok && powObj["required"] == true {
		proof, err = pow.BuildProofToken(fmt.Sprint(powObj["seed"]), fmt.Sprint(powObj["difficulty"]), upstreamUserAgent, u.scripts, u.version)
		if err != nil {
			return err
		}
	}
	if tsObj, ok := prepare["turnstile"].(map[string]any); ok && tsObj["required"] == true {
		turnstile = (Turnstile{}).Solve(fmt.Sprint(tsObj["dx"]), pToken)
	}
	resp, err = u.requestRetry(ctx, fhttp.MethodPost, "/backend-api/sentinel/chat-requirements/finalize", map[string]any{
		"prepare_token":   prepare["prepare_token"],
		"proof_token":     proof,
		"turnstile_token": turnstile,
	}, nil)
	if err != nil {
		return err
	}
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		resp.Body.Close()
		return err
	}
	resp.Body.Close()

	token, _ := result["token"].(string)
	if token == "" {
		return fmt.Errorf("missing sentinel chat requirements token")
	}
	u.sentinel, u.proof, u.turnstile = token, proof, turnstile
	return nil
}

func (u *BackendClient) bootstrap(ctx context.Context) error {
	u.boot.mu.Lock()
	if u.boot.completed && time.Since(u.boot.updatedAt) < 6*time.Hour {
		u.build = u.boot.buildNumber
		u.version = u.boot.dataBuild
		u.scripts = append([]string(nil), u.boot.scriptSources...)
		u.boot.mu.Unlock()
		return nil
	}
	fallbackBuild := u.boot.buildNumber
	fallbackVersion := u.boot.dataBuild
	u.boot.mu.Unlock()

	resp, err := u.requestRetry(ctx, fhttp.MethodGet, "/", nil, map[string]string{
		"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language":           "en-US,en;q=0.9",
		"Sec-Fetch-Dest":            "document",
		"Sec-Fetch-Mode":            "navigate",
		"Sec-Fetch-Site":            "none",
		"Sec-Fetch-User":            "?1",
		"Upgrade-Insecure-Requests": "1",
	})
	if err != nil {
		// Fall back to default build constants if homepage scrape is blocked.
		u.build = fallbackBuild
		u.version = fallbackVersion
		return nil
	}
	defer resp.Body.Close()
	parser := ScriptSrcParser{}
	parseErr := parser.Parse(resp.Body)

	u.boot.mu.Lock()
	if parseErr == nil {
		if parser.DataBuild != "" {
			u.boot.dataBuild = parser.DataBuild
		}
		if parser.BuildNumber != "" {
			u.boot.buildNumber = parser.BuildNumber
		}
		if len(parser.ScriptSources) > 0 {
			u.boot.scriptSources = parser.ScriptSources
		}
	}
	u.build = u.boot.buildNumber
	u.version = u.boot.dataBuild
	u.scripts = append([]string(nil), u.boot.scriptSources...)
	u.boot.updatedAt = time.Now()
	u.boot.completed = true
	u.boot.mu.Unlock()
	return nil
}

func (u *BackendClient) request(ctx context.Context, method, path string, payload any, extra map[string]string) (*fhttp.Response, error) {
	var body io.Reader
	contentType := ""
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
		contentType = "application/json"
	}
	req, err := fhttp.NewRequestWithContext(ctx, method, u.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	u.applyHeaders(req, path)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	if ua, cookies := u.proxy.UpstreamClearanceForProxy(ctx, u.baseURL, u.accountProxy); len(cookies) > 0 {
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		for name, val := range cookies {
			req.AddCookie(&fhttp.Cookie{Name: name, Value: val})
		}
	}
	client, err := u.proxy.TLSClient(u.accountProxy)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode == fhttp.StatusUnauthorized {
			return nil, ErrTokenInvalidated
		}
		return nil, &UpstreamHTTPError{
			Context:    path,
			StatusCode: resp.StatusCode,
			Body:       string(raw),
			RetryAfter: parseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now().UTC()),
		}
	}
	return resp, nil
}

func (u *BackendClient) requestRetry(ctx context.Context, method, path string, payload any, extra map[string]string) (*fhttp.Response, error) {
	deadline := time.Now().Add(upstreamRetryBudget)
	for attempt := 0; ; attempt++ {
		resp, err := u.request(ctx, method, path, payload, extra)
		if err == nil {
			return resp, nil
		}
		if !isTransientError(err) || time.Now().After(deadline) {
			return nil, err
		}
		delay := upstreamRetryBase * time.Duration(attempt+1)
		if delay > 4*time.Second {
			delay = 4 * time.Second
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (u *BackendClient) applyHeaders(req *fhttp.Request, path string) {
	req.Header.Set("Authorization", "Bearer "+u.accessToken)
	req.Header.Set("User-Agent", upstreamUserAgent)
	req.Header.Set("Origin", u.baseURL)
	req.Header.Set("Referer", u.baseURL+"/")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("Priority", "u=1, i")
	req.Header.Set("Sec-Ch-Ua", `"Not-A.Brand";v="99", "Google Chrome";v="157", "Chromium";v="157"`)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("OAI-Device-Id", u.deviceID)
	req.Header.Set("OAI-DID", u.deviceID)
	req.Header.Set("OAI-Session-Id", u.sessionID)
	req.Header.Set("OAI-Language", "en-US")
	req.Header.Set("Originator", "Codex Browser")
	req.Header.Set("X-OpenAI-Web-Frontend", "codex_webview")
	req.Header.Set("X-OpenAI-Codex-Window-Type", "browser")
	if u.accountID != "" {
		req.Header.Set("ChatGPT-Account-ID", u.accountID)
	}
	if u.build != "" {
		req.Header.Set("OAI-Client-Build-Number", u.build)
	}
	if u.version != "" {
		req.Header.Set("OAI-Client-Version", u.version)
	}
	req.Header.Set("X-OAI-MCP-Form-Version", "2")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	cleanPath := strings.Split(path, "?")[0]
	req.Header.Set("X-OpenAI-Target-Path", cleanPath)
	req.Header.Set("X-OpenAI-Target-Route", cleanPath)
	if u.sentinel != "" {
		req.Header.Set("OpenAI-Sentinel-Chat-Requirements-Token", u.sentinel)
	}
	if u.proof != "" {
		req.Header.Set("OpenAI-Sentinel-Proof-Token", u.proof)
	}
	if u.turnstile != "" {
		req.Header.Set("OpenAI-Sentinel-Turnstile-Token", u.turnstile)
	}
}

func convertTextMessage(message map[string]any) map[string]any {
	role, _ := message["role"].(string)
	if role == "" {
		role = "user"
	}
	if role == "developer" {
		role = "system"
	}
	text := extractMessageText(message["content"])
	messageID := uuid.NewString()
	metadata := map[string]any{}
	if role == "user" {
		metadata["automation_creation_attribution"] = map[string]any{
			"origin":  "conversation",
			"flow_id": messageID,
		}
	}
	return map[string]any{
		"id":          messageID,
		"author":      map[string]any{"role": role, "name": nil, "metadata": map[string]any{}},
		"create_time": float64(time.Now().UnixNano()) / 1e9,
		"update_time": nil,
		"content":     map[string]any{"content_type": "text", "parts": []any{text}},
		"metadata":    metadata,
		"channel":     nil,
		"recipient":   "all",
		"status":      "finished_successfully",
		"end_turn":    nil,
		"weight":      1,
	}
}

func extractMessageText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, raw := range c {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if txt, ok := item["text"].(string); ok && txt != "" {
				b.WriteString(txt)
			}
		}
		return b.String()
	default:
		return ""
	}
}

func readConversationSSE(reader io.Reader, delta func(string) error) (string, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	conversationID, current, messageID := "", "", ""
	var upstreamErr *UpstreamSSEError
	started := false

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "[DONE]" {
			break
		}
		var event map[string]any
		if json.Unmarshal([]byte(raw), &event) != nil {
			continue
		}
		if v := event["error"]; v != nil {
			code := strField(event, "error_code")
			msg := fmt.Sprint(v)
			if errMap, ok := v.(map[string]any); ok {
				code = firstNonEmpty(strField(errMap, "code"), strField(errMap, "type"), code)
				msg = firstNonEmpty(strField(errMap, "message"), msg)
			}
			ra, _ := parseRetryAfterFromMap(event, time.Now().UTC())
			upstreamErr = &UpstreamSSEError{
				Code:        code,
				Message:     msg,
				RateLimited: isRateLimitMarker(code) || isRateLimitMarker(msg),
				RetryAfter:  ra,
			}
		} else if v := event["error_code"]; v != nil {
			code := fmt.Sprint(v)
			ra, _ := parseRetryAfterFromMap(event, time.Now().UTC())
			upstreamErr = &UpstreamSSEError{
				Code:        code,
				Message:     code,
				RateLimited: isRateLimitMarker(code),
				RetryAfter:  ra,
			}
		}
		if id, ok := event["conversation_id"].(string); ok && id != "" {
			conversationID = id
		}
		if nested, ok := event["v"].(map[string]any); ok {
			if id, ok := nested["conversation_id"].(string); ok && id != "" {
				conversationID = id
			}
		}

		text := current
		msg := extractAssistantMessage(event)
		if msg != nil {
			id, _ := msg["id"].(string)
			status, _ := msg["status"].(string)
			if !started && (msg["end_turn"] == true || strings.HasPrefix(status, "finished")) {
				continue
			}
			if messageID != "" && id != "" && id != messageID {
				continue
			}
			started = true
			if messageID == "" {
				messageID = id
			}
			if val := extractAssistantText(msg); val != "" {
				text = val
			}
		} else if started {
			text = applyConversationTextPatch(event, current)
		} else {
			continue
		}
		if text == current {
			continue
		}
		next := text
		if strings.HasPrefix(text, current) {
			next = strings.TrimPrefix(text, current)
		}
		current = text
		if next != "" && delta != nil {
			if err := delta(next); err != nil {
				return conversationID, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return conversationID, err
	}
	if current == "" {
		if upstreamErr != nil {
			return conversationID, upstreamErr
		}
		return conversationID, errors.New("chatgpt sse completed without assistant text")
	}
	return conversationID, nil
}

func extractAssistantMessage(event map[string]any) map[string]any {
	candidates := []map[string]any{event}
	if v, ok := event["v"].(map[string]any); ok {
		candidates = append(candidates, v)
	}
	for _, cand := range candidates {
		msg, _ := cand["message"].(map[string]any)
		if msg == nil {
			continue
		}
		author, _ := msg["author"].(map[string]any)
		md, _ := msg["metadata"].(map[string]any)
		recipient, _ := msg["recipient"].(string)
		channel, _ := msg["channel"].(string)
		if author["role"] == "assistant" &&
			(md["is_visually_hidden_from_conversation"] != true || channel == "final") &&
			(recipient == "" || recipient == "all") &&
			(channel == "" || channel == "final") {
			return msg
		}
	}
	return nil
}

func extractAssistantText(msg map[string]any) string {
	content, _ := msg["content"].(map[string]any)
	parts, _ := content["parts"].([]any)
	var b strings.Builder
	for _, p := range parts {
		if s, ok := p.(string); ok {
			b.WriteString(s)
		}
	}
	if b.Len() == 0 {
		if s, ok := content["text"].(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}

func applyConversationTextPatch(event map[string]any, current string) string {
	if event["p"] == "/message/content/parts/0" {
		val, _ := event["v"].(string)
		if event["o"] == "replace" {
			return val
		}
		return current + val
	}
	if val, ok := event["v"].(string); ok && event["p"] == nil && event["o"] == nil {
		return current + val
	}
	if ops, ok := event["v"].([]any); ok {
		for _, raw := range ops {
			if op, ok := raw.(map[string]any); ok {
				current = applyConversationTextPatch(op, current)
			}
		}
	}
	return current
}
