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
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

const (
	chatGPTBaseURL      = "https://chatgpt.com"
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
}

func (e *UpstreamHTTPError) Error() string {
	body := e.Body
	if len(body) > 300 {
		body = body[:300]
	}
	return fmt.Sprintf("%s failed: HTTP %d: %s", e.Context, e.StatusCode, body)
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
	var httpErr *UpstreamHTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == fhttp.StatusTooManyRequests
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
		return nil, &UpstreamHTTPError{Context: path, StatusCode: resp.StatusCode, Body: string(raw)}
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
	upstreamErr := ""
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
			upstreamErr = fmt.Sprint(v)
		} else if v := event["error_code"]; v != nil {
			upstreamErr = fmt.Sprint(v)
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
		if upstreamErr != "" {
			return conversationID, fmt.Errorf("chatgpt sse completed without assistant text (upstream_error=%s)", upstreamErr)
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
