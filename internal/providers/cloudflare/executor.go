// Package cloudflare integrates Cloudflare Workers AI (OpenAI-compatible endpoint)
// with Bearer/Global auth, message normalization, strict reasoning promotion, and account detection.
package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"unified2api/internal/freekit"
	"unified2api/internal/security"
)

const (
	DocsURL             = "https://developers.cloudflare.com/workers-ai/platform/pricing/"
	GetKeyURL           = "https://dash.cloudflare.com/profile/api-tokens"
	defaultClientV4Base = "https://api.cloudflare.com/client/v4"
)

// AccountInfo describes a Cloudflare account discovered via GET /client/v4/accounts.
type AccountInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Executor implements freekit.UpstreamExecutor for Cloudflare Workers AI.
type Executor struct {
	redactor *security.Redactor
}

// NewExecutor constructs a Cloudflare Workers AI executor.
func NewExecutor(redactor *security.Redactor) *Executor {
	return &Executor{redactor: redactor}
}

func (e *Executor) ProviderID() string {
	return freekit.ProviderCloudflare
}

// Send normalizes messages, applies Bearer or Global X-Auth headers, resolves
// /accounts/<account_id>/ai/v1/chat/completions, and promotes reasoning-only answers
// strictly when thinking was explicitly disabled.
func (e *Executor) Send(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig, req *freekit.ChatRequest) (*freekit.SendResult, error) {
	if req == nil {
		return nil, errors.New("request is required")
	}
	aiBase, err := resolveAccountAIBase(baseURL, key.AccountID)
	if err != nil {
		return nil, &freekit.UpstreamCallError{
			Classified: freekit.ClassifiedError{
				Class:       freekit.ErrClassAuth,
				StatusCode:  http.StatusUnauthorized,
				Retryable:   true,
				PenalizeKey: true,
				Code:        "missing_account_id",
				Message:     err.Error(),
			},
			Sanitized: &freekit.SanitizedError{
				StatusCode: http.StatusUnauthorized,
				Class:      freekit.ErrClassAuth,
				Code:       "missing_account_id",
				Message:    err.Error(),
			},
		}
	}

	payload, err := freekit.BuildOpenAIChatPayload(req)
	if err != nil {
		return nil, err
	}
	normalizeMessagesPayload(payload)

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	headers, err := buildAuthHeaders(key)
	if err != nil {
		return nil, &freekit.UpstreamCallError{
			Classified: freekit.ClassifiedError{
				Class:       freekit.ErrClassAuth,
				StatusCode:  http.StatusUnauthorized,
				Retryable:   true,
				PenalizeKey: true,
				Code:        "invalid_credentials",
				Message:     err.Error(),
			},
			Sanitized: &freekit.SanitizedError{
				StatusCode: http.StatusUnauthorized,
				Class:      freekit.ErrClassAuth,
				Code:       "invalid_credentials",
				Message:    err.Error(),
			},
		}
	}

	endpoint := aiBase + "/chat/completions"
	res, err := freekit.SendOpenAIChat(ctx, client, endpoint, headers, body, freekit.ProviderCloudflare, req.Model, req.Stream, e.redactor)
	if err != nil {
		return nil, err
	}

	if isThinkingExplicitlyDisabled(req) {
		if res.Stream != nil {
			res.Stream = &promoteReasoningStream{inner: res.Stream}
		}
		if res.Response != nil {
			promoteReasoningResponse(res.Response)
		}
	}
	return res, nil
}

// FetchModels queries Cloudflare /accounts/<id>/ai/models/search and falls back to OpenAI /models if needed.
func (e *Executor) FetchModels(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig) ([]freekit.ModelEntry, error) {
	accountID := strings.TrimSpace(key.AccountID)
	if accountID == "" {
		if detected, detErr := e.ResolveAccountID(ctx, client, baseURL, key); detErr == nil {
			accountID = detected
		}
	}
	aiBase, err := resolveAccountAIBase(baseURL, accountID)
	if err != nil {
		return nil, err
	}
	headers, err := buildAuthHeaders(key)
	if err != nil {
		return nil, err
	}

	const (
		modelsPerPage = 100
		maxPages      = 10
	)
	searchBase := strings.TrimSuffix(aiBase, "/ai/v1") + "/ai/models/search"
	out := make([]freekit.ModelEntry, 0, 128)
	seen := make(map[string]struct{}, 128)

	for page := 1; page <= maxPages; page++ {
		searchURL := fmt.Sprintf("%s?per_page=%d&page=%d", searchBase, modelsPerPage, page)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Accept", "application/json")
		for k, vals := range headers {
			for _, v := range vals {
				httpReq.Header.Set(k, v)
			}
		}

		resp, err := freekit.DoRequestAndPeek(ctx, client, httpReq, freekit.ProviderCloudflare, false, e.redactor, time.Minute)
		if err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if readErr != nil {
			if page == 1 {
				return nil, readErr
			}
			break
		}

		resArr := gjson.GetBytes(raw, "result")
		if !resArr.IsArray() {
			if page > 1 {
				break
			}
			// Fallback for generic OpenAI-shaped /models test stubs.
			if dataArr := gjson.GetBytes(raw, "data"); dataArr.IsArray() {
				for _, item := range dataArr.Array() {
					id := strings.TrimSpace(item.Get("id").String())
					if id == "" {
						continue
					}
					out = append(out, freekit.ModelEntry{
						ID:         id,
						ProviderID: freekit.ProviderCloudflare,
						Name:       id,
						Free:       true,
						Source:     "upstream",
					})
				}
				return out, nil
			}
			return nil, errors.New("cloudflare models response missing result array")
		}

		items := resArr.Array()
		for _, item := range items {
			name := strings.TrimSpace(item.Get("name").String())
			if name == "" {
				name = strings.TrimSpace(item.Get("id").String())
			}
			if name == "" {
				continue
			}
			task := classifyWorkersAITask(item.Get("task.name").String(), name)
			if task == "" {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			entry := freekit.ModelEntry{
				ID:         name,
				ProviderID: freekit.ProviderCloudflare,
				Name:       name,
				Free:       true,
				Source:     "upstream",
			}
			if task != freekit.TaskChat {
				entry.Task = task
			}
			out = append(out, entry)
		}

		totalPages := int(gjson.GetBytes(raw, "result_info.total_pages").Int())
		if len(items) < modelsPerPage || (totalPages > 0 && page >= totalPages) {
			break
		}
	}
	return out, nil
}

// classifyWorkersAITask maps a Workers AI task label (and, as a fallback, the
// model name) to a gateway task. It returns "" for tasks the gateway cannot
// serve so image, speech, and translation models never pollute the catalog.
func classifyWorkersAITask(taskName, modelName string) string {
	lowerTask := strings.ToLower(strings.TrimSpace(taskName))
	lowerName := strings.ToLower(modelName)
	// Safety classifiers are labelled Text Generation upstream but cannot serve
	// /chat/completions, so keep them out of the chat catalog.
	if strings.Contains(lowerName, "guard") {
		return ""
	}
	switch {
	case strings.Contains(lowerTask, "rerank") || strings.Contains(lowerName, "reranker"):
		return freekit.TaskRerank
	case strings.Contains(lowerTask, "embed") || strings.Contains(lowerName, "bge-"):
		return freekit.TaskEmbedding
	case strings.EqualFold(strings.TrimSpace(taskName), "Text Generation"):
		return freekit.TaskChat
	default:
		return ""
	}
}

// ResolveAccountID discovers the primary Cloudflare account_id from GET /client/v4/accounts.
func (e *Executor) ResolveAccountID(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig) (string, error) {
	accounts, err := e.detectAccounts(ctx, client, baseURL, key)
	if err != nil {
		return "", err
	}
	if len(accounts) == 0 {
		return "", errors.New("no cloudflare accounts accessible for key")
	}
	return accounts[0].ID, nil
}

func (e *Executor) detectAccounts(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig) ([]AccountInfo, error) {
	headers, err := buildAuthHeaders(key)
	if err != nil {
		return nil, err
	}
	endpoint := resolveClientV4Base(baseURL) + "/accounts?per_page=50"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	for k, vals := range headers {
		for _, v := range vals {
			httpReq.Header.Set(k, v)
		}
	}

	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := freekit.DoRequestAndPeek(ctx, client, httpReq, freekit.ProviderCloudflare, false, e.redactor, time.Minute)
	if err != nil {
		msg := strings.ReplaceAll(err.Error(), key.APIKey, "***")
		return nil, errors.New(freekit.SanitizeLogText(msg, e.redactor))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	arr := gjson.GetBytes(raw, "result")
	if !arr.IsArray() {
		return nil, errors.New("cloudflare accounts response missing result array")
	}

	accounts := make([]AccountInfo, 0, len(arr.Array()))
	for _, item := range arr.Array() {
		id := strings.TrimSpace(item.Get("id").String())
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.Get("name").String())
		if name == "" {
			name = id
		}
		accounts = append(accounts, AccountInfo{ID: id, Name: name})
	}
	return accounts, nil
}

func buildAuthHeaders(key freekit.KeyConfig) (http.Header, error) {
	h := http.Header{}
	secret := strings.TrimSpace(key.APIKey)
	if secret == "" {
		return nil, errors.New("cloudflare api_key is required")
	}
	authType := strings.ToLower(strings.TrimSpace(key.AuthType))
	switch authType {
	case "", "bearer":
		h.Set("Authorization", "Bearer "+secret)
	case "global", "global_key":
		email := strings.TrimSpace(key.Email)
		if email == "" {
			return nil, errors.New("cloudflare global auth requires email")
		}
		h.Set("X-Auth-Email", email)
		h.Set("X-Auth-Key", secret)
	default:
		return nil, fmt.Errorf("unsupported cloudflare auth_type %q", key.AuthType)
	}
	return h, nil
}

func resolveClientV4Base(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return defaultClientV4Base
	}
	if idx := strings.Index(trimmed, "/accounts"); idx >= 0 {
		trimmed = strings.TrimRight(trimmed[:idx], "/")
	}
	if strings.HasSuffix(trimmed, "/client/v4") {
		return trimmed
	}
	return trimmed + "/client/v4"
}

func resolveAccountAIBase(baseURL, accountID string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		trimmed = defaultClientV4Base
	}
	acct := strings.TrimSpace(accountID)

	if strings.Contains(trimmed, "{account_id}") {
		if acct == "" {
			return "", errors.New("cloudflare account_id is required")
		}
		replaced := strings.ReplaceAll(trimmed, "{account_id}", url.PathEscape(acct))
		if strings.HasSuffix(replaced, "/ai/v1") {
			return replaced, nil
		}
		return strings.TrimRight(replaced, "/") + "/ai/v1", nil
	}

	if strings.Contains(trimmed, "/accounts/") {
		if strings.HasSuffix(trimmed, "/ai/v1") {
			return trimmed, nil
		}
		return trimmed + "/ai/v1", nil
	}

	if acct == "" {
		return "", errors.New("cloudflare account_id is required")
	}
	return resolveClientV4Base(trimmed) + "/accounts/" + url.PathEscape(acct) + "/ai/v1", nil
}

func normalizeMessagesPayload(payload map[string]any) {
	msgs, ok := payload["messages"].([]any)
	if !ok {
		return
	}
	for _, item := range msgs {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		content, exists := msg["content"]
		if !exists || content == nil {
			msg["content"] = ""
			continue
		}
		if parts, isArr := content.([]any); isArr {
			if flattened, allText := flattenAllTextParts(parts); allText {
				msg["content"] = flattened
			}
		}
	}
}

func flattenAllTextParts(parts []any) (string, bool) {
	if len(parts) == 0 {
		return "", true
	}
	texts := make([]string, 0, len(parts))
	for _, rawPart := range parts {
		switch p := rawPart.(type) {
		case string:
			texts = append(texts, p)
		case map[string]any:
			partType, _ := p["type"].(string)
			if !strings.EqualFold(strings.TrimSpace(partType), "text") {
				return "", false
			}
			txt, _ := p["text"].(string)
			texts = append(texts, txt)
		default:
			return "", false
		}
	}
	return strings.Join(texts, "\n"), true
}

func isThinkingExplicitlyDisabled(req *freekit.ChatRequest) bool {
	if req == nil {
		return false
	}
	if req.EnableThinking != nil && !*req.EnableThinking {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(req.ReasoningEffort), "none") {
		return true
	}
	for k, raw := range req.Extra {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "enable_thinking":
			var b bool
			if json.Unmarshal(raw, &b) == nil && !b {
				return true
			}
		case "reasoning_effort":
			var eff string
			if json.Unmarshal(raw, &eff) == nil && strings.EqualFold(strings.TrimSpace(eff), "none") {
				return true
			}
		case "thinking":
			var b bool
			if json.Unmarshal(raw, &b) == nil && !b {
				return true
			}
			var obj struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &obj) == nil && strings.EqualFold(strings.TrimSpace(obj.Type), "disabled") {
				return true
			}
		}
	}
	return false
}

func promoteReasoningResponse(resp *freekit.ChatResponse) {
	if resp == nil {
		return
	}
	if strings.TrimSpace(resp.Content) == "" && len(resp.ToolCalls) == 0 && resp.ReasoningContent != "" {
		resp.Content = resp.ReasoningContent
		resp.ReasoningContent = ""
	}
}

type promoteReasoningStream struct {
	inner       freekit.UpstreamStream
	sawContent  bool
	sawToolCall bool
}

func (s *promoteReasoningStream) Next() (freekit.StreamDelta, error) {
	delta, err := s.inner.Next()
	if err != nil {
		return delta, err
	}
	if delta.Content != "" {
		s.sawContent = true
	}
	if len(delta.ToolCalls) > 0 {
		s.sawToolCall = true
	}
	if !s.sawContent && !s.sawToolCall && delta.Content == "" && delta.ReasoningContent != "" {
		delta.Content = delta.ReasoningContent
		delta.ReasoningContent = ""
	}
	return delta, nil
}

func (s *promoteReasoningStream) Close() error {
	return s.inner.Close()
}
