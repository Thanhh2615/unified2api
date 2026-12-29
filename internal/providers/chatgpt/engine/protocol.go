package engine

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/tiktoken-go/tokenizer"
)

// StaticFallbackModels defines text/chat-only ChatGPT models. Image and audio models are intentionally omitted.
func StaticFallbackModels() []ModelInfo {
	return []ModelInfo{
		{ID: "auto", Name: "ChatGPT Auto", Category: "chat", ContextWindow: 128000},
		{ID: "gpt-6-2", Name: "GPT-6.2", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-6-2-instant", Name: "GPT-6.2 Instant", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-6-2-thinking", Name: "GPT-6.2 Thinking", Category: "reasoning", ContextWindow: 262144},
		{ID: "gpt-6", Name: "GPT-6", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-6-instant", Name: "GPT-6 Instant", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-6-thinking", Name: "GPT-6 Thinking", Category: "reasoning", ContextWindow: 262144},
		{ID: "gpt-6-mini", Name: "GPT-6 Mini", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-5-6", Name: "GPT-5.6", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-5-6-instant", Name: "GPT-5.6 Instant", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-5-6-thinking", Name: "GPT-5.6 Thinking", Category: "reasoning", ContextWindow: 262144},
		{ID: "gpt-5-6-mini", Name: "GPT-5.6 Mini", Category: "chat", ContextWindow: 262144},
		{ID: "gpt-5-3", Name: "GPT-5.3", Category: "chat", ContextWindow: 256000},
		{ID: "gpt-5-2", Name: "GPT-5.2", Category: "chat", ContextWindow: 256000},
		{ID: "gpt-5", Name: "GPT-5", Category: "chat", ContextWindow: 256000},
		{ID: "gpt-5-mini", Name: "GPT-5 Mini", Category: "chat", ContextWindow: 256000},
		{ID: "gpt-4o", Name: "GPT-4o", Category: "chat", ContextWindow: 128000},
		{ID: "gpt-4o-mini", Name: "GPT-4o Mini", Category: "chat", ContextWindow: 128000},
		{ID: "o3", Name: "o3", Category: "reasoning", ContextWindow: 200000},
		{ID: "o4-mini", Name: "o4-mini", Category: "reasoning", ContextWindow: 200000},
	}
}

func isDisallowedMediaModel(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	for _, prefix := range []string{"gpt-image", "dall-e", "whisper", "tts-", "gpt-4o-transcribe", "gpt-4o-mini-tts", "sora"} {
		if strings.HasPrefix(lower, prefix) || strings.Contains(lower, "image-gen") {
			return true
		}
	}
	return false
}

func IsModelExposed(modelID string, cfg PersistedConfig) bool {
	if isDisallowedMediaModel(modelID) {
		return false
	}
	if cfg.NewModelsDefault == NewModelsHide {
		for _, id := range cfg.ExposeModels {
			if strings.EqualFold(strings.TrimSpace(id), modelID) {
				return true
			}
		}
		return false
	}
	for _, id := range cfg.ExcludeModels {
		if strings.EqualFold(strings.TrimSpace(id), modelID) {
			return false
		}
	}
	return true
}

// XML Tool Simulation

type ToolCall struct {
	Name      string
	Arguments map[string]any
}

type toolXMLCall struct {
	ToolName   string            `xml:"tool_name"`
	Name       string            `xml:"name"`
	Function   string            `xml:"function"`
	Parameters toolXMLParameters `xml:"parameters"`
	Input      toolXMLParameters `xml:"input"`
	Arguments  toolXMLParameters `xml:"arguments"`
}

type toolXMLParameters struct {
	Text   string             `xml:",chardata"`
	Values []toolXMLParameter `xml:",any"`
}

type toolXMLParameter struct {
	XMLName xml.Name
	Text    string `xml:",chardata"`
}

func WithToolPrompt(messages []map[string]any, tools any, choice any) []map[string]any {
	items, ok := tools.([]any)
	if !ok || len(items) == 0 {
		return messages
	}
	var blocks strings.Builder
	for _, raw := range items {
		tool, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		fn, _ := tool["function"].(map[string]any)
		name := firstNonEmpty(strField(fn, "name"), strField(tool, "name"))
		if name == "" {
			continue
		}
		schema := fn["parameters"]
		if schema == nil {
			schema = tool["parameters"]
		}
		if schema == nil {
			schema = tool["input_schema"]
		}
		desc := fn["description"]
		if desc == nil {
			desc = tool["description"]
		}
		encoded, _ := json.Marshal(schema)
		blocks.WriteString("Tool: " + name + "\nDescription: " + fmt.Sprint(desc) + "\nParameters: " + string(encoded) + "\n")
	}
	if blocks.Len() == 0 {
		return messages
	}
	required := choice == "any" || choice == "tool" || choice == "function" || choice == "required"
	if m, ok := choice.(map[string]any); ok {
		switch m["type"] {
		case "any", "tool", "function", "required":
			required = true
		}
	}
	reqLine := "Use a provided tool whenever it matches the request."
	if required {
		reqLine = "You must call one or more provided tools."
	}
	prompt := "The client provides these tools:\n" + blocks.String() + reqLine +
		"\nTo call tools, output only: <tool_calls><tool_call><tool_name>NAME</tool_name><parameters><PARAM>VALUE</PARAM></parameters></tool_call></tool_calls>"
	return append([]map[string]any{{"role": "system", "content": prompt}}, messages...)
}

func ParseToolCalls(text string) []ToolCall {
	decoder := xml.NewDecoder(strings.NewReader(text))
	result := []ToolCall{}
	for {
		tok, err := decoder.Token()
		if err != nil {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok || (start.Name.Local != "tool_call" && start.Name.Local != "function_call" && start.Name.Local != "invoke") {
			continue
		}
		var raw toolXMLCall
		if decoder.DecodeElement(&raw, &start) != nil {
			continue
		}
		name := firstNonEmpty(raw.ToolName, raw.Name, raw.Function)
		if name == "" {
			continue
		}
		params := raw.Parameters
		if params.Text == "" && len(params.Values) == 0 {
			params = raw.Input
		}
		if params.Text == "" && len(params.Values) == 0 {
			params = raw.Arguments
		}
		args := map[string]any{}
		if json.Unmarshal([]byte(strings.TrimSpace(params.Text)), &args) != nil {
			for _, p := range params.Values {
				var v any
				if json.Unmarshal([]byte(strings.TrimSpace(p.Text)), &v) != nil {
					v = strings.TrimSpace(p.Text)
				}
				args[p.XMLName.Local] = v
			}
		}
		result = append(result, ToolCall{Name: name, Arguments: args})
	}
	return result
}

func VisibleToolText(text string) string {
	if idx := strings.Index(text, "<tool_calls"); idx >= 0 {
		return strings.TrimSpace(text[:idx])
	}
	return text
}

// Search citation cleaner (uses Unicode escapes for fullwidth punctuation to keep source strictly ASCII/UTF-8 safe).
var (
	searchAnnotationPattern           = regexp.MustCompile("\ue200([^\ue201]*)\ue201")
	unfinishedSearchAnnotationPattern = regexp.MustCompile("\ue200[^\ue201]*$")
	searchPunctuationPattern          = regexp.MustCompile("\\s+([.,;:!?\u3002\uff0c\uff1b\uff1a\uff01\uff1f\u3001])")
	digitsOnlyPattern                 = regexp.MustCompile(`^\d+$`)
	searchURLPattern                  = regexp.MustCompile(`https?://[^\s)]+`)
)

func CleanSearchText(text string) string {
	text = searchAnnotationPattern.ReplaceAllStringFunc(text, func(annotation string) string {
		parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(annotation, "\ue200"), "\ue201"), "\ue202")
		kind := ""
		if len(parts) > 0 {
			kind = strings.ToLower(strings.TrimSpace(parts[0]))
			parts = parts[1:]
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if kind == "url" {
			label, link := "", ""
			if len(parts) > 0 {
				label = parts[0]
			}
			if len(parts) > 1 {
				link = parts[1]
			}
			if label != "" && (strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://")) {
				return label + " (" + link + ")"
			}
			if label != "" {
				return label
			}
			return link
		}
		for _, part := range parts {
			lower := strings.ToLower(part)
			if part != "" && !strings.HasPrefix(lower, "turn") && !strings.HasPrefix(lower, "source") && !digitsOnlyPattern.MatchString(part) {
				return part
			}
		}
		return ""
	})
	text = unfinishedSearchAnnotationPattern.ReplaceAllString(text, "")
	return strings.TrimSpace(searchPunctuationPattern.ReplaceAllString(text, "$1"))
}

func SearchAnnotations(text string) []map[string]any {
	result := []map[string]any{}
	for _, indexes := range searchURLPattern.FindAllStringIndex(text, -1) {
		link := text[indexes[0]:indexes[1]]
		result = append(result, map[string]any{
			"start_index": utf8.RuneCountInString(text[:indexes[0]]),
			"end_index":   utf8.RuneCountInString(text[:indexes[1]]),
			"url":         link,
			"title":       link,
		})
	}
	return result
}

func WebSearchRequested(body map[string]any) bool {
	if searchToolPresent(body["tools"]) || searchToolPresent([]any{body["tool_choice"]}) {
		return true
	}
	if _, ok := body["web_search_options"].(map[string]any); ok {
		return true
	}
	model := strField(body, "model")
	for _, prefix := range []string{"gpt-4o-search-preview", "gpt-4o-mini-search-preview", "gpt-5-search-api"} {
		if model == prefix || strings.HasPrefix(model, prefix+"-") {
			return true
		}
	}
	return false
}

func searchToolPresent(raw any) bool {
	items, _ := raw.([]any)
	for _, item := range items {
		m, _ := item.(map[string]any)
		if strings.Contains(strings.ToLower(strField(m, "type")), "web_search") {
			return true
		}
	}
	return false
}

// Token estimation via tiktoken-go (O200kBase).
var (
	tokOnce sync.Once
	tokEnc  tokenizer.Codec
)

func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	tokOnce.Do(func() {
		enc, err := tokenizer.Get(tokenizer.O200kBase)
		if err == nil {
			tokEnc = enc
		}
	})
	if tokEnc != nil {
		if count, err := tokEnc.Count(text); err == nil {
			return count
		}
	}
	return max(1, (utf8.RuneCountInString(text)+3)/4)
}

func estimateMessagesTokens(messages []map[string]any) int {
	total := 0
	for _, m := range messages {
		total += 4 + EstimateTokens(extractMessageText(m["content"]))
	}
	return total
}

// Protocol input translators

func MessagesFromResponsesInput(input any, instructions any) []map[string]any {
	var result []map[string]any
	if txt := extractMessageText(instructions); txt != "" {
		result = append(result, map[string]any{"role": "system", "content": txt})
	}
	switch v := input.(type) {
	case string:
		result = append(result, map[string]any{"role": "user", "content": v})
	case []any:
		for _, raw := range v {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if item["type"] == "function_call_output" {
				result = append(result, map[string]any{
					"role":    "user",
					"content": "Tool result " + fmt.Sprint(item["call_id"]) + ": " + fmt.Sprint(item["output"]),
				})
				continue
			}
			role := strField(item, "role")
			if role == "" {
				role = "user"
			}
			content := item["content"]
			if content == nil {
				content = []any{item}
			}
			result = append(result, map[string]any{"role": role, "content": content})
		}
	case map[string]any:
		role := strField(v, "role")
		if role == "" {
			role = "user"
		}
		result = append(result, map[string]any{"role": role, "content": v["content"]})
	}
	return result
}

func MessagesFromAnthropic(rawMsgs any, system any) []map[string]any {
	result := MessagesFromResponsesInput(rawMsgs, system)
	for _, msg := range result {
		parts, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		var b strings.Builder
		for _, raw := range parts {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch block["type"] {
			case "text":
				if s, ok := block["text"].(string); ok {
					b.WriteString(s)
				}
			case "tool_use":
				inBytes, _ := json.Marshal(block["input"])
				b.WriteString("<tool_calls><tool_call><tool_name>" + fmt.Sprint(block["name"]) + "</tool_name><parameters>" + string(inBytes) + "</parameters></tool_call></tool_calls>")
			case "tool_result":
				b.WriteString("Tool result " + fmt.Sprint(block["tool_use_id"]) + ": " + fmt.Sprint(block["content"]))
			}
		}
		msg["content"] = b.String()
	}
	return result
}

// Gateway HTTP handlers

func writeGatewayJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

var (
	ErrModelDisabledTextOnly = errors.New("model is not enabled in text-only ChatGPT mode")
	ErrNoAuthorizedAccount   = errors.New("no authorized ChatGPT account available for this key scope")
)

type AccountsRateLimitedError struct {
	RetryAfter time.Duration
	Message    string
	Err        error
}

func (e *AccountsRateLimitedError) Unwrap() error { return e.Err }

func (e *AccountsRateLimitedError) Error() string {
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return "all authorized ChatGPT accounts are rate-limited or cooling down"
}

func retryAfterSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	secs := int((d + time.Second - 1) / time.Second)
	if secs < 1 {
		return 1
	}
	return secs
}

func classifyGatewayError(err error) (status int, errType string, code string, retryAfter int, msg string) {
	if err == nil {
		return http.StatusInternalServerError, "server_error", "internal_error", 0, "unexpected empty error"
	}
	msg = err.Error()
	if errors.Is(err, ErrModelDisabledTextOnly) {
		return http.StatusBadRequest, "invalid_request_error", "model_not_supported", 0, msg
	}
	if errors.Is(err, ErrNoAuthorizedAccount) {
		return http.StatusForbidden, "permission_error", "no_authorized_account", 0, msg
	}
	var rlErr *AccountsRateLimitedError
	if errors.As(err, &rlErr) {
		return http.StatusTooManyRequests, "rate_limit_error", "insufficient_quota", retryAfterSeconds(rlErr.RetryAfter), msg
	}
	if IsRateLimitError(err) {
		wait := 60 * time.Second
		if d, ok := ParseRateLimitRetryAfter(err, time.Now().UTC()); ok {
			wait = d
		}
		return http.StatusTooManyRequests, "rate_limit_error", "insufficient_quota", retryAfterSeconds(wait), msg
	}
	return http.StatusBadGateway, "upstream_error", "upstream_error", 0, msg
}

func writeMappedGatewayError(w http.ResponseWriter, err error) int {
	status, errType, code, retryAfter, msg := classifyGatewayError(err)
	if retryAfter > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
	}
	writeGatewayJSON(w, status, map[string]any{
		"error": map[string]any{
			"type":    errType,
			"code":    code,
			"message": msg,
		},
	})
	return status
}

func writeMappedAnthropicError(w http.ResponseWriter, err error) int {
	status, errType, code, retryAfter, msg := classifyGatewayError(err)
	if retryAfter > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
	}
	anthType := "api_error"
	switch status {
	case http.StatusBadRequest:
		anthType = "invalid_request_error"
	case http.StatusForbidden:
		anthType = "permission_error"
	case http.StatusTooManyRequests:
		anthType = "rate_limit_error"
	default:
		_ = errType
	}
	writeGatewayJSON(w, status, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    anthType,
			"code":    code,
			"message": msg,
		},
	})
	return status
}

func writeGatewayError(w http.ResponseWriter, status int, errType, msg string) {
	writeGatewayJSON(w, status, map[string]any{
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}

func writeAnthropicError(w http.ResponseWriter, status int, errType, msg string) {
	writeGatewayJSON(w, status, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}

func (rt *Runtime) HandleModels(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	if r != nil {
		rt.EnsureCatalogLoaded(r.Context())
	}
	models := rt.Models(scope)
	data := make([]map[string]any, 0, len(models))
	now := time.Now().Unix()
	for _, m := range models {
		entry := map[string]any{
			"id":       m.ID,
			"object":   "model",
			"created":  now,
			"owned_by": "openai",
		}
		if m.Name != "" {
			entry["name"] = m.Name
		}
		if m.ContextWindow > 0 {
			entry["context_window"] = m.ContextWindow
		}
		if len(m.Plans) > 0 {
			entry["plans"] = m.Plans
		}
		data = append(data, entry)
	}
	writeGatewayJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}

type turnMeta struct {
	Account        string
	UpstreamStatus int
	Attempts       int
}

func upstreamStatusFromErr(err error) int {
	var httpErr *UpstreamHTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode > 0 {
		return httpErr.StatusCode
	}
	return 0
}

func firstNonZero(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func channelLabel(scope AccountScope, proto string) string {
	if strings.TrimSpace(scope.PinnedID) != "" {
		return "mirror/" + proto
	}
	return proto
}

func (rt *Runtime) logGatewayRequest(
	scope AccountScope,
	proto string,
	model string,
	account string,
	status int,
	latency time.Duration,
	pTok int,
	cTok int,
	err error,
) {
	ch := channelLabel(scope, proto)
	m := firstNonEmpty(strings.TrimSpace(model), "-")
	acct := firstNonEmpty(strings.TrimSpace(account), strings.TrimSpace(scope.PinnedID), "-")
	ms := latency.Milliseconds()
	if err != nil {
		if status == http.StatusTooManyRequests || IsRateLimitError(err) {
			rt.logWarnf("[ChatGPT] Request failed | Channel = %s | Model = %s | Account = %s | Status = %d | Latency = %dms | Error = %v",
				ch, m, acct, status, ms, err)
			return
		}
		rt.logErrf("[ChatGPT] Request failed | Channel = %s | Model = %s | Account = %s | Status = %d | Latency = %dms | Error = %v",
			ch, m, acct, status, ms, err)
		return
	}
	rt.logf("[ChatGPT] Request completed | Channel = %s | Model = %s | Account = %s | Status = %d | Latency = %dms | Tokens = %d+%d",
		ch, m, acct, status, ms, pTok, cTok)
}

func (rt *Runtime) runTextTurn(
	ctx context.Context,
	scope AccountScope,
	model string,
	messages []map[string]any,
	effort string,
	search bool,
	onDelta func(string) error,
) (string, int, int, error) {
	text, pTok, cTok, _, err := rt.runTextTurnWithMeta(ctx, scope, model, messages, effort, search, onDelta)
	return text, pTok, cTok, err
}

func effectiveRateLimitWait(retryWait time.Duration, lastErr error, now time.Time) time.Duration {
	wait := retryWait
	if d, ok := ParseRateLimitRetryAfter(lastErr, now); ok && d > 0 {
		if wait <= 0 || d < wait {
			wait = d
		}
	}
	if wait <= 0 {
		return 60 * time.Second
	}
	return wait
}

func (rt *Runtime) runTextTurnWithMeta(
	ctx context.Context,
	scope AccountScope,
	model string,
	messages []map[string]any,
	effort string,
	search bool,
	onDelta func(string) error,
) (string, int, int, turnMeta, error) {
	cfg := rt.ConfigSnapshot()
	if strings.TrimSpace(model) == "" {
		model = cfg.DefaultModel
	}
	if isDisallowedMediaModel(model) {
		return "", 0, 0, turnMeta{}, fmt.Errorf("%w: %q", ErrModelDisabledTextOnly, model)
	}
	if cfg.SystemPrompt != "" {
		messages = append([]map[string]any{{"role": "system", "content": cfg.SystemPrompt}}, messages...)
	}

	promptTokens := estimateMessagesTokens(messages)
	allowedPlans := rt.PlansForModel(model)
	excluded := map[string]bool{}
	var lastErr error
	var meta turnMeta

	maxAttempts := 5
	if all, lerr := rt.repo.ListAccounts(ctx); lerr == nil && len(all) > maxAttempts {
		maxAttempts = len(all)
		if maxAttempts > 16 {
			maxAttempts = 16
		}
	}
	triedPlanFallback := false
	for attempts := 0; attempts < maxAttempts; attempts++ {
		if ctx.Err() != nil {
			return "", promptTokens, 0, meta, ctx.Err()
		}
		acct, reason, retryWait, err := rt.repo.NextActiveAccountDetailed(ctx, scope, excluded, allowedPlans)
		if err != nil {
			if len(allowedPlans) > 0 && !triedPlanFallback {
				// Fall back to any active account if dynamic catalog didn't pin the model to a specific plan.
				triedPlanFallback = true
				allowedPlans = nil
				acct, reason, retryWait, err = rt.repo.NextActiveAccountDetailed(ctx, scope, excluded, nil)
			}
			if err != nil {
				if lastErr != nil {
					if IsRateLimitError(lastErr) {
						wait := effectiveRateLimitWait(retryWait, lastErr, time.Now().UTC())
						return "", promptTokens, 0, meta, &AccountsRateLimitedError{RetryAfter: wait, Message: lastErr.Error(), Err: lastErr}
					}
					return "", promptTokens, 0, meta, lastErr
				}
				if reason == AccountSelectAllCooling {
					return "", promptTokens, 0, meta, &AccountsRateLimitedError{RetryAfter: retryWait}
				}
				return "", promptTokens, 0, meta, ErrNoAuthorizedAccount
			}
		}
		excluded[acct.ID] = true
		acctName := accountDisplayLabel(acct)
		meta.Account = acctName
		meta.Attempts = attempts + 1

		// Refresh proactively if near expiration (serialized per account).
		activeBefore := acct.AccessToken
		if strings.TrimSpace(acct.Email) != "" {
			if token, _, rerr := rt.refreshTokenForEmail(ctx, acct.Email, "", false, proactiveRefreshWindow); rerr == nil && token != "" && token != activeBefore {
				if latest, gerr := rt.repo.GetAccount(ctx, acct.ID); gerr == nil {
					acct = latest
					acctName = accountDisplayLabel(acct)
					meta.Account = acctName
				}
			}
		}

		emitted := false
		var out strings.Builder
		var client *BackendClient
		var convID string
		for tokenAttempt := 0; tokenAttempt < 2; tokenAttempt++ {
			emitted = false
			out.Reset()
			rawBuf, cleanBuf := "", ""
			client = rt.newBackendClient(acct, acct.AccessToken)
			convID, err = client.StartConversation(ctx, messages, model, effort, search, func(chunk string) error {
				emitted = true
				if search {
					rawBuf += chunk
					next := CleanSearchText(rawBuf)
					if !strings.HasPrefix(next, cleanBuf) {
						return nil
					}
					chunk = strings.TrimPrefix(next, cleanBuf)
					cleanBuf = next
					if chunk == "" {
						return nil
					}
				}
				out.WriteString(chunk)
				if onDelta != nil {
					return onDelta(chunk)
				}
				return nil
			})
			if err == nil || !IsInvalidTokenError(err) || emitted || ctx.Err() != nil || errors.Is(err, context.Canceled) {
				break
			}
			if tokenAttempt > 0 {
				rt.markInvalidIfTokenMatches(ctx, acct.ID, acct.AccessToken, err.Error())
				rt.logWarnf("[ChatGPT] Account token invalidated | Account = %s | Error = %v", acctName, err)
				break
			}
			failedToken := acct.AccessToken
			if strings.TrimSpace(acct.Email) == "" {
				rt.markInvalidIfTokenMatches(ctx, acct.ID, failedToken, err.Error())
				rt.logWarnf("[ChatGPT] Account token invalidated (empty email) | Account = %s | Error = %v", acctName, err)
				break
			}
			refreshedToken, authFailed, rerr := rt.refreshTokenForEmail(ctx, acct.Email, failedToken, true, 0)
			if ctx.Err() != nil || errors.Is(rerr, context.Canceled) {
				rt.logWarnf("[ChatGPT] Token refresh canceled; account kept | Account = %s", acctName)
				break
			}
			if rerr == nil && refreshedToken != "" && refreshedToken != failedToken {
				if latest, gerr := rt.repo.GetAccount(ctx, acct.ID); gerr == nil {
					acct = latest
				} else {
					acct.AccessToken = refreshedToken
				}
				acctName = accountDisplayLabel(acct)
				meta.Account = acctName
				rt.logf("[ChatGPT] Reactive token refresh recovered | Account = %s", acctName)
				continue
			}
			if rerr != nil && !authFailed {
				rt.logWarnf("[ChatGPT] Token refresh failed; account kept | Account = %s | Error = %v", acctName, rerr)
			} else {
				rt.markInvalidIfTokenMatches(ctx, acct.ID, failedToken, err.Error())
				rt.logWarnf("[ChatGPT] Account token invalidated | Account = %s | Error = %v", acctName, err)
			}
			break
		}
		if err == nil {
			compTokens := EstimateTokens(out.String())
			rt.repo.RecordUsage(ctx, acct.ID, int64(promptTokens), int64(compTokens))
			if cfg.RemoveConversationEnabled() && convID != "" {
				c := client
				id := convID
				rt.runBackgroundTask(10*time.Second, func(delCtx context.Context) {
					_ = c.DeleteConversation(delCtx, id)
				})
			}
			meta.UpstreamStatus = http.StatusOK
			return out.String(), promptTokens, compTokens, meta, nil
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			if emitted {
				return out.String(), promptTokens, EstimateTokens(out.String()), meta, err
			}
			return "", promptTokens, 0, meta, err
		}

		lastErr = err
		meta.UpstreamStatus = upstreamStatusFromErr(err)
		if IsRateLimitError(err) {
			rt.logWarnf("[ChatGPT] Upstream rate-limited | Account = %s | Status = %d | Error = %v",
				acctName, firstNonZero(meta.UpstreamStatus, http.StatusTooManyRequests), err)
		} else {
			rt.logErrf("[ChatGPT] Upstream error | Account = %s | Status = %d | Error = %v",
				acctName, meta.UpstreamStatus, err)
		}
		if IsRateLimitError(err) {
			now := time.Now().UTC()
			wait := 60 * time.Second
			if d, ok := ParseRateLimitRetryAfter(err, now); ok {
				wait = d
			}
			_ = rt.repo.SetCooldown(ctx, acct.ID, now.Add(wait), err.Error())
			rt.repo.RecordFailure(ctx, acct.ID, "", err.Error())
		} else if !IsInvalidTokenError(err) {
			if meta.UpstreamStatus == http.StatusForbidden || meta.UpstreamStatus >= 500 || isTransientError(err) {
				_ = rt.repo.SetCooldown(ctx, acct.ID, time.Now().UTC().Add(2*time.Minute), err.Error())
			}
			rt.repo.RecordFailure(ctx, acct.ID, "", err.Error())
		}

		if emitted {
			return out.String(), promptTokens, EstimateTokens(out.String()), meta, err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("all ChatGPT accounts failed")
	}
	return "", promptTokens, 0, meta, lastErr
}

func decodeGatewayJSON(r *http.Request) (map[string]any, error) {
	if r.Body == nil {
		return nil, errors.New("request body is required")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxChatRequestBytes))
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("invalid JSON request: %w", err)
	}
	return body, nil
}

func (rt *Runtime) HandleChatCompletions(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	started := time.Now()
	body, err := decodeGatewayJSON(r)
	if err != nil {
		rt.logGatewayRequest(scope, "openai_chat", "", "", http.StatusBadRequest, time.Since(started), 0, 0, err)
		writeGatewayError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	model := firstNonEmpty(strField(body, "model"), rt.ConfigSnapshot().DefaultModel)
	stream, _ := body["stream"].(bool)
	effort := firstNonEmpty(strField(body, "reasoning_effort"), strField(body, "thinking_effort"))
	search := WebSearchRequested(body)

	rawMsgs, _ := body["messages"].([]any)
	messages := make([]map[string]any, 0, len(rawMsgs))
	for _, raw := range rawMsgs {
		if m, ok := raw.(map[string]any); ok {
			messages = append(messages, m)
		}
	}
	hasTools := false
	if tools, ok := body["tools"].([]any); ok && len(tools) > 0 && !search {
		messages = WithToolPrompt(messages, tools, body["tool_choice"])
		hasTools = true
	}

	cmplID := "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	created := time.Now().Unix()

	if stream && !hasTools {
		flusher, _ := w.(http.Flusher)
		sentRole := false
		commitSSEHeaders := func() {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.WriteHeader(http.StatusOK)
		}

		_, pTok, cTok, meta, err := rt.runTextTurnWithMeta(r.Context(), scope, model, messages, effort, search, func(chunk string) error {
			delta := map[string]any{"content": chunk}
			if !sentRole {
				commitSSEHeaders()
				delta["role"] = "assistant"
				sentRole = true
			}
			line, _ := json.Marshal(map[string]any{
				"id":      cmplID,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   model,
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", line)
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		})
		if err != nil && !sentRole {
			status := writeMappedGatewayError(w, err)
			rt.logGatewayRequest(scope, "openai_chat_stream", model, meta.Account, firstNonZero(meta.UpstreamStatus, status), time.Since(started), pTok, cTok, err)
			return
		}
		if err != nil {
			rt.logGatewayRequest(scope, "openai_chat_stream", model, meta.Account, firstNonZero(meta.UpstreamStatus, http.StatusBadGateway), time.Since(started), pTok, cTok, err)
			errChunk, _ := json.Marshal(map[string]any{"error": map[string]any{"message": err.Error()}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", errChunk)
		} else {
			if !sentRole {
				commitSSEHeaders()
			}
			rt.logGatewayRequest(scope, "openai_chat_stream", model, meta.Account, http.StatusOK, time.Since(started), pTok, cTok, nil)
			doneChunk, _ := json.Marshal(map[string]any{
				"id":      cmplID,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   model,
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": pTok, "completion_tokens": cTok, "total_tokens": pTok + cTok},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", doneChunk)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return
	}

	text, pTok, cTok, meta, err := rt.runTextTurnWithMeta(r.Context(), scope, model, messages, effort, search, nil)
	if err != nil {
		status := writeMappedGatewayError(w, err)
		rt.logGatewayRequest(scope, "openai_chat", model, meta.Account, firstNonZero(meta.UpstreamStatus, status), time.Since(started), pTok, cTok, err)
		return
	}

	msg := map[string]any{"role": "assistant", "content": text}
	finishReason := "stop"
	if hasTools {
		if calls := ParseToolCalls(text); len(calls) > 0 {
			finishReason = "tool_calls"
			visible := VisibleToolText(text)
			if visible == "" {
				msg["content"] = nil
			} else {
				msg["content"] = visible
			}
			tcList := make([]any, 0, len(calls))
			for idx, c := range calls {
				argBytes, _ := json.Marshal(c.Arguments)
				tcList = append(tcList, map[string]any{
					"index": idx,
					"id":    fmt.Sprintf("call_%s_%d", strings.ReplaceAll(uuid.NewString(), "-", "")[:12], idx),
					"type":  "function",
					"function": map[string]any{
						"name":      c.Name,
						"arguments": string(argBytes),
					},
				})
			}
			msg["tool_calls"] = tcList
		}
	}

	if stream {
		flusher, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		c1, _ := json.Marshal(map[string]any{
			"id":      cmplID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{map[string]any{"index": 0, "delta": msg, "finish_reason": nil}},
		})
		c2, _ := json.Marshal(map[string]any{
			"id":      cmplID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finishReason}},
			"usage":   map[string]any{"prompt_tokens": pTok, "completion_tokens": cTok, "total_tokens": pTok + cTok},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", c1, c2)
		if flusher != nil {
			flusher.Flush()
		}
		rt.logGatewayRequest(scope, "openai_chat_stream", model, meta.Account, http.StatusOK, time.Since(started), pTok, cTok, nil)
		return
	}

	rt.logGatewayRequest(scope, "openai_chat", model, meta.Account, http.StatusOK, time.Since(started), pTok, cTok, nil)
	writeGatewayJSON(w, http.StatusOK, map[string]any{
		"id":      cmplID,
		"object":  "chat.completion",
		"created": created,
		"model":   model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finishReason}},
		"usage":   map[string]any{"prompt_tokens": pTok, "completion_tokens": cTok, "total_tokens": pTok + cTok},
	})
}

func (rt *Runtime) HandleResponses(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	started := time.Now()
	body, err := decodeGatewayJSON(r)
	if err != nil {
		rt.logGatewayRequest(scope, "openai_responses", "", "", http.StatusBadRequest, time.Since(started), 0, 0, err)
		writeGatewayError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	model := firstNonEmpty(strField(body, "model"), rt.ConfigSnapshot().DefaultModel)
	stream, _ := body["stream"].(bool)
	effort := ""
	if reasoning, ok := body["reasoning"].(map[string]any); ok {
		effort = strField(reasoning, "effort")
	}
	search := WebSearchRequested(body)
	messages := MessagesFromResponsesInput(body["input"], body["instructions"])
	hasTools := false
	if tools, ok := body["tools"].([]any); ok && len(tools) > 0 && !search {
		messages = WithToolPrompt(messages, tools, body["tool_choice"])
		hasTools = true
	}

	text, pTok, cTok, meta, err := rt.runTextTurnWithMeta(r.Context(), scope, model, messages, effort, search, nil)
	if err != nil {
		status := writeMappedGatewayError(w, err)
		rt.logGatewayRequest(scope, "openai_responses", model, meta.Account, firstNonZero(meta.UpstreamStatus, status), time.Since(started), pTok, cTok, err)
		return
	}

	respID := "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	msgID := "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	outputItems := []any{}
	visible := text
	if hasTools {
		if calls := ParseToolCalls(text); len(calls) > 0 {
			visible = VisibleToolText(text)
			for idx, c := range calls {
				argBytes, _ := json.Marshal(c.Arguments)
				outputItems = append(outputItems, map[string]any{
					"type":      "function_call",
					"id":        fmt.Sprintf("fc_%s_%d", strings.ReplaceAll(uuid.NewString(), "-", "")[:10], idx),
					"call_id":   fmt.Sprintf("call_%s_%d", strings.ReplaceAll(uuid.NewString(), "-", "")[:10], idx),
					"name":      c.Name,
					"arguments": string(argBytes),
					"status":    "completed",
				})
			}
		}
	}
	if visible != "" || len(outputItems) == 0 {
		annotations := []any{}
		if search {
			for _, a := range SearchAnnotations(visible) {
				annotations = append(annotations, a)
			}
		}
		outputItems = append([]any{
			map[string]any{
				"type":   "message",
				"id":     msgID,
				"role":   "assistant",
				"status": "completed",
				"content": []any{
					map[string]any{
						"type":        "output_text",
						"text":        visible,
						"annotations": annotations,
					},
				},
			},
		}, outputItems...)
	}

	respObj := map[string]any{
		"id":          respID,
		"object":      "response",
		"created_at":  time.Now().Unix(),
		"status":      "completed",
		"model":       model,
		"output":      outputItems,
		"output_text": visible,
		"usage": map[string]any{
			"input_tokens":  pTok,
			"output_tokens": cTok,
			"total_tokens":  pTok + cTok,
		},
	}

	if stream {
		flusher, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		writeSSE := func(event string, data any) {
			b, _ := json.Marshal(data)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		}
		writeSSE("response.created", map[string]any{"type": "response.created", "response": respObj})
		if visible != "" {
			writeSSE("response.output_text.delta", map[string]any{"type": "response.output_text.delta", "delta": visible})
		}
		writeSSE("response.completed", map[string]any{"type": "response.completed", "response": respObj})
		if flusher != nil {
			flusher.Flush()
		}
		rt.logGatewayRequest(scope, "openai_responses_stream", model, meta.Account, http.StatusOK, time.Since(started), pTok, cTok, nil)
		return
	}

	rt.logGatewayRequest(scope, "openai_responses", model, meta.Account, http.StatusOK, time.Since(started), pTok, cTok, nil)
	writeGatewayJSON(w, http.StatusOK, respObj)
}

func (rt *Runtime) HandleAnthropicMessages(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	started := time.Now()
	body, err := decodeGatewayJSON(r)
	if err != nil {
		rt.logGatewayRequest(scope, "anthropic_messages", "", "", http.StatusBadRequest, time.Since(started), 0, 0, err)
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	model := firstNonEmpty(strField(body, "model"), rt.ConfigSnapshot().DefaultModel)
	stream, _ := body["stream"].(bool)
	effort := ""
	if thinking, ok := body["thinking"].(map[string]any); ok {
		if strField(thinking, "type") == "enabled" {
			effort = "high"
		}
	}
	search := WebSearchRequested(body)
	messages := MessagesFromAnthropic(body["messages"], body["system"])
	hasTools := false
	if tools, ok := body["tools"].([]any); ok && len(tools) > 0 && !search {
		messages = WithToolPrompt(messages, tools, body["tool_choice"])
		hasTools = true
	}

	text, pTok, cTok, meta, err := rt.runTextTurnWithMeta(r.Context(), scope, model, messages, effort, search, nil)
	if err != nil {
		status := writeMappedAnthropicError(w, err)
		rt.logGatewayRequest(scope, "anthropic_messages", model, meta.Account, firstNonZero(meta.UpstreamStatus, status), time.Since(started), pTok, cTok, err)
		return
	}

	contentBlocks := []any{}
	stopReason := "end_turn"
	visible := text
	var calls []ToolCall
	if hasTools {
		calls = ParseToolCalls(text)
		if len(calls) > 0 {
			stopReason = "tool_use"
			visible = VisibleToolText(text)
		}
	}
	if visible != "" || len(calls) == 0 {
		contentBlocks = append(contentBlocks, map[string]any{"type": "text", "text": visible})
	}
	for idx, c := range calls {
		contentBlocks = append(contentBlocks, map[string]any{
			"type":  "tool_use",
			"id":    fmt.Sprintf("toolu_%s_%d", strings.ReplaceAll(uuid.NewString(), "-", "")[:12], idx),
			"name":  c.Name,
			"input": c.Arguments,
		})
	}

	msgID := "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	msgObj := map[string]any{
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       contentBlocks,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":  pTok,
			"output_tokens": cTok,
		},
	}

	if stream {
		flusher, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		writeEvt := func(evt string, data any) {
			b, _ := json.Marshal(data)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt, b)
		}
		writeEvt("message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":      msgID,
				"type":    "message",
				"role":    "assistant",
				"model":   model,
				"content": []any{},
				"usage":   map[string]any{"input_tokens": pTok, "output_tokens": 0},
			},
		})
		for idx, rawBlk := range contentBlocks {
			blk := rawBlk.(map[string]any)
			if blk["type"] == "text" {
				writeEvt("content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         idx,
					"content_block": map[string]any{"type": "text", "text": ""},
				})
				writeEvt("content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": idx,
					"delta": map[string]any{"type": "text_delta", "text": blk["text"]},
				})
			} else {
				writeEvt("content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         idx,
					"content_block": map[string]any{"type": "tool_use", "id": blk["id"], "name": blk["name"], "input": map[string]any{}},
				})
				inJSON, _ := json.Marshal(blk["input"])
				writeEvt("content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": idx,
					"delta": map[string]any{"type": "input_json_delta", "partial_json": string(inJSON)},
				})
			}
			writeEvt("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx})
		}
		writeEvt("message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
			"usage": map[string]any{"output_tokens": cTok},
		})
		writeEvt("message_stop", map[string]any{"type": "message_stop"})
		if flusher != nil {
			flusher.Flush()
		}
		rt.logGatewayRequest(scope, "anthropic_messages_stream", model, meta.Account, http.StatusOK, time.Since(started), pTok, cTok, nil)
		return
	}

	rt.logGatewayRequest(scope, "anthropic_messages", model, meta.Account, http.StatusOK, time.Since(started), pTok, cTok, nil)
	writeGatewayJSON(w, http.StatusOK, msgObj)
}

func sortModels(list []ModelInfo) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].ID == DefaultModelID {
			return true
		}
		if list[j].ID == DefaultModelID {
			return false
		}
		return list[i].ID < list[j].ID
	})
}
