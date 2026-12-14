package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"unified2api/internal/search"
	"unified2api/internal/webtools"
)

var errURLBlockedByPolicy = errors.New("URL is blocked by the web fetch domain policy")

const (
	InjectedSearchToolName = "WebSearch"
	InjectedFetchToolName  = "WebFetch"
	MaxServerToolRounds    = 6
)

var (
	anthropicSearchTypeRe = regexp.MustCompile(`^web_search(_\d{8})?$`)
	anthropicFetchTypeRe  = regexp.MustCompile(`^web_fetch(_\d{8})?$`)
	openaiSearchTypeRe    = regexp.MustCompile(`^web_search(_preview)?(_\d{4}_\d{2}_\d{2})?$`)
)

// ServerToolConfig stores normalized constraints for one gateway-executed web tool.
type ServerToolConfig struct {
	MaxUses        int
	MaxResults     int
	MaxLength      int
	AllowedDomains []string
	BlockedDomains []string
}

// ServerToolRecord records one executed gateway web_search or web_fetch call.
type ServerToolRecord struct {
	Kind      string          `json:"kind"` // "search" | "fetch"
	Name      string          `json:"name"` // "web_search" | "web_fetch"
	CallID    string          `json:"call_id"`
	PublicID  string          `json:"public_id"`
	Query     string          `json:"query,omitempty"`
	URL       string          `json:"url,omitempty"`
	Title     string          `json:"title,omitempty"`
	Text      string          `json:"text,omitempty"`
	Results   []search.Result `json:"results,omitempty"`
	Error     string          `json:"error,omitempty"`
	ErrorCode string          `json:"error_code,omitempty"`
}

func searchFunctionDef() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        InjectedSearchToolName,
			"description": "Search the web for current information.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "The search query to run.",
					},
					"allowed_domains": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Only include results from these domains.",
					},
					"blocked_domains": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Never include results from these domains.",
					},
					"freshness": map[string]any{
						"type":        "string",
						"description": "Optional time range filter: d[N], m[N], or y[N].",
					},
				},
				"required": []any{"query"},
			},
		},
	}
}

func fetchFunctionDef() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        InjectedFetchToolName,
			"description": "Fetch readable text content from a public HTTP(S) URL.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "The HTTP or HTTPS URL to fetch.",
					},
					"prompt": map[string]any{
						"type":        "string",
						"description": "Optional focus prompt for the fetched page.",
					},
				},
				"required": []any{"url"},
			},
		},
	}
}

// SplitServerTools separates client-owned function tools from Anthropic/OpenAI
// server-side web_search/web_fetch declarations. Client tool names always win.
func SplitServerTools(rawTools []any, openaiTypes bool) (plainTools []any, spec map[string]ServerToolConfig) {
	spec = map[string]ServerToolConfig{}
	if len(rawTools) == 0 {
		return nil, spec
	}
	plainTools = make([]any, 0, len(rawTools))
	for _, raw := range rawTools {
		tool, ok := raw.(map[string]any)
		if !ok {
			plainTools = append(plainTools, raw)
			continue
		}
		kind := strings.TrimSpace(stringVal(tool["type"]))
		if anthropicSearchTypeRe.MatchString(kind) || (openaiTypes && openaiSearchTypeRe.MatchString(kind)) {
			if _, exists := spec[InjectedSearchToolName]; !exists {
				spec[InjectedSearchToolName] = parseSearchToolConfig(tool)
			}
			continue
		}
		if anthropicFetchTypeRe.MatchString(kind) {
			if _, exists := spec[InjectedFetchToolName]; !exists {
				spec[InjectedFetchToolName] = parseFetchToolConfig(tool)
			}
			continue
		}
		plainTools = append(plainTools, tool)
	}
	taken := collectClientToolNames(plainTools)
	for name := range spec {
		if taken[name] {
			delete(spec, name)
		}
	}
	return plainTools, spec
}

// ParseWebSearchOptions parses OpenAI Chat `web_search_options` into a ServerToolConfig.
func ParseWebSearchOptions(raw any) ServerToolConfig {
	m, _ := raw.(map[string]any)
	return parseSearchToolConfig(m)
}

// MergeInjectedTools appends gateway-owned WebSearch/WebFetch function definitions
// to plainTools, returning the combined tool list and the actually injected spec.
func MergeInjectedTools(plainTools []any, spec map[string]ServerToolConfig) ([]any, map[string]ServerToolConfig) {
	if len(spec) == 0 {
		return plainTools, nil
	}
	taken := collectClientToolNames(plainTools)
	out := make([]any, 0, len(plainTools)+2)
	out = append(out, plainTools...)
	active := map[string]ServerToolConfig{}
	if cfg, ok := spec[InjectedSearchToolName]; ok && !taken[InjectedSearchToolName] {
		out = append(out, searchFunctionDef())
		active[InjectedSearchToolName] = cfg
	}
	if cfg, ok := spec[InjectedFetchToolName]; ok && !taken[InjectedFetchToolName] {
		out = append(out, fetchFunctionDef())
		active[InjectedFetchToolName] = cfg
	}
	return out, active
}

func collectClientToolNames(tools []any) map[string]bool {
	names := map[string]bool{}
	for _, raw := range tools {
		tm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if n := strings.TrimSpace(stringVal(tm["name"])); n != "" {
			names[n] = true
			continue
		}
		if fn, ok := tm["function"].(map[string]any); ok {
			if n := strings.TrimSpace(stringVal(fn["name"])); n != "" {
				names[n] = true
			}
		}
	}
	return names
}

func parseSearchToolConfig(tool map[string]any) ServerToolConfig {
	cfg := ServerToolConfig{MaxResults: 5}
	if tool == nil {
		return cfg
	}
	switch strings.ToLower(strings.TrimSpace(stringVal(tool["search_context_size"]))) {
	case "low":
		cfg.MaxResults = 3
	case "high":
		cfg.MaxResults = 8
	default:
		cfg.MaxResults = 5
	}
	if maxUses, ok := intVal(tool["max_uses"]); ok && maxUses > 0 {
		cfg.MaxUses = maxUses
	}
	filters, _ := tool["filters"].(map[string]any)
	cfg.AllowedDomains = normalizeDomains(tool["allowed_domains"])
	if len(cfg.AllowedDomains) == 0 && filters != nil {
		cfg.AllowedDomains = normalizeDomains(filters["allowed_domains"])
	}
	cfg.BlockedDomains = normalizeDomains(tool["blocked_domains"])
	if len(cfg.BlockedDomains) == 0 && filters != nil {
		cfg.BlockedDomains = normalizeDomains(filters["blocked_domains"])
	}
	if len(cfg.AllowedDomains) > 0 {
		cfg.BlockedDomains = nil
	}
	return cfg
}

func parseFetchToolConfig(tool map[string]any) ServerToolConfig {
	cfg := ServerToolConfig{MaxLength: 24000}
	if tool == nil {
		return cfg
	}
	if maxUses, ok := intVal(tool["max_uses"]); ok && maxUses > 0 {
		cfg.MaxUses = maxUses
	}
	if maxTokens, ok := intVal(tool["max_content_tokens"]); ok && maxTokens > 0 {
		length := maxTokens * 4
		if length > 100000 {
			length = 100000
		}
		cfg.MaxLength = length
	}
	cfg.AllowedDomains = normalizeDomains(tool["allowed_domains"])
	cfg.BlockedDomains = normalizeDomains(tool["blocked_domains"])
	if len(cfg.AllowedDomains) > 0 {
		cfg.BlockedDomains = nil
	}
	return cfg
}

func normalizeDomains(raw any) []string {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		d := strings.ToLower(strings.Trim(strings.TrimSpace(stringVal(item)), "."))
		if d != "" {
			out = append(out, d)
		}
	}
	return out
}

func domainAllowed(rawURL string, allowed, blocked []string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return domainAllowedURL(u, allowed, blocked)
}

func domainAllowedURL(u *url.URL, allowed, blocked []string) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	for _, b := range blocked {
		if host == b || strings.HasSuffix(host, "."+b) {
			return false
		}
	}
	if len(allowed) > 0 {
		for _, a := range allowed {
			if host == a || strings.HasSuffix(host, "."+a) {
				return true
			}
		}
		return false
	}
	return true
}

// ExecuteServerTool runs one injected WebSearch or WebFetch tool call using Hub's callbacks.
func ExecuteServerTool(ctx context.Context, toolName, callID, rawArgs string, cfg ServerToolConfig, usedCount int, cb WebToolsCallbacks) ServerToolRecord {
	kind := "search"
	pubName := "web_search"
	if toolName == InjectedFetchToolName {
		kind = "fetch"
		pubName = "web_fetch"
	}
	rec := ServerToolRecord{
		Kind:     kind,
		Name:     pubName,
		CallID:   callID,
		PublicID: "srvtoolu_" + randomHex(8),
	}
	if cfg.MaxUses > 0 && usedCount >= cfg.MaxUses {
		rec.Error = "max_uses_exceeded"
		rec.ErrorCode = "max_uses_exceeded"
		return rec
	}

	var args map[string]any
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil || args == nil {
		args = map[string]any{}
	}

	if toolName == InjectedSearchToolName {
		query := strings.TrimSpace(stringVal(args["query"]))
		rec.Query = query
		if query == "" {
			rec.Error = "query is required"
			rec.ErrorCode = "invalid_tool_input"
			return rec
		}
		if cb.Search == nil || (cb.SearchEnabled != nil && !cb.SearchEnabled()) {
			rec.Error = "hosted web search is disabled or unconfigured in Hub"
			rec.ErrorCode = "unavailable"
			return rec
		}
		allowed := cfg.AllowedDomains
		if len(allowed) == 0 {
			allowed = normalizeDomains(args["allowed_domains"])
		}
		blocked := cfg.BlockedDomains
		if len(blocked) == 0 {
			blocked = normalizeDomains(args["blocked_domains"])
		}
		results, err := cb.Search(ctx, search.Request{
			Query:          query,
			MaxResults:     cfg.MaxResults,
			AllowedDomains: allowed,
			BlockedDomains: blocked,
			Freshness:      strings.TrimSpace(stringVal(args["freshness"])),
		})
		if err != nil {
			rec.Error = err.Error()
			rec.ErrorCode = "unavailable"
			return rec
		}
		if len(cfg.AllowedDomains) > 0 || len(cfg.BlockedDomains) > 0 {
			filtered := make([]search.Result, 0, len(results))
			for _, r := range results {
				if domainAllowed(r.URL, cfg.AllowedDomains, cfg.BlockedDomains) {
					filtered = append(filtered, r)
				}
			}
			results = filtered
		}
		rec.Results = results
		return rec
	}

	// WebFetch
	targetURL := strings.TrimSpace(stringVal(args["url"]))
	rec.URL = targetURL
	if targetURL == "" {
		rec.Error = "url is required"
		rec.ErrorCode = "invalid_tool_input"
		return rec
	}
	if !domainAllowed(targetURL, cfg.AllowedDomains, cfg.BlockedDomains) {
		rec.Error = errURLBlockedByPolicy.Error()
		rec.ErrorCode = "invalid_tool_input"
		return rec
	}
	var checkURL func(*url.URL) error
	if len(cfg.AllowedDomains) > 0 || len(cfg.BlockedDomains) > 0 {
		checkURL = func(u *url.URL) error {
			if !domainAllowedURL(u, cfg.AllowedDomains, cfg.BlockedDomains) {
				return errURLBlockedByPolicy
			}
			return nil
		}
	}
	var page webtools.FetchedPage
	var err error
	switch {
	case cb.FetchWithURLCheck != nil:
		page, err = cb.FetchWithURLCheck(ctx, targetURL, checkURL)
	case cb.Fetch != nil:
		page, err = cb.Fetch(ctx, targetURL)
	default:
		rec.Error = "hosted web fetch is unavailable"
		rec.ErrorCode = "unavailable"
		return rec
	}
	if err != nil {
		if errors.Is(err, errURLBlockedByPolicy) {
			rec.Error = errURLBlockedByPolicy.Error()
			rec.ErrorCode = "invalid_tool_input"
			return rec
		}
		rec.Error = err.Error()
		rec.ErrorCode = "unavailable"
		return rec
	}
	if page.URL != "" && !domainAllowed(page.URL, cfg.AllowedDomains, cfg.BlockedDomains) {
		rec.Error = errURLBlockedByPolicy.Error()
		rec.ErrorCode = "invalid_tool_input"
		return rec
	}
	text := page.Text
	if cfg.MaxLength > 0 && len(text) > cfg.MaxLength {
		text = text[:cfg.MaxLength] + "\n...[truncated]"
	}
	rec.URL = firstNonEmpty(page.URL, targetURL)
	rec.Title = page.Title
	rec.Text = text
	return rec
}

func formatServerToolOutput(rec ServerToolRecord) string {
	if rec.Error != "" {
		return fmt.Sprintf("%s failed: %s", rec.Name, rec.Error)
	}
	if rec.Kind == "fetch" {
		var sb strings.Builder
		if rec.Title != "" {
			sb.WriteString("Title: ")
			sb.WriteString(rec.Title)
			sb.WriteString("\n")
		}
		if rec.URL != "" {
			sb.WriteString("URL: ")
			sb.WriteString(rec.URL)
			sb.WriteString("\n\n")
		}
		sb.WriteString(rec.Text)
		if sb.Len() == 0 {
			return "(empty page)"
		}
		return sb.String()
	}
	if len(rec.Results) == 0 {
		return "No search results found."
	}
	var sb strings.Builder
	for i, r := range rec.Results {
		fmt.Fprintf(&sb, "[%d] %s\nURL: %s\n", i+1, r.Title, r.URL)
		if r.Snippet != "" {
			sb.WriteString(r.Snippet)
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// RunServerToolLoop executes multi-round upstream chat completions when the model invokes
// injected WebSearch/WebFetch tools, stopping when the model finishes or asks for client tools.
func RunServerToolLoop(
	ctx context.Context,
	body map[string]any,
	activeSpec map[string]ServerToolConfig,
	cb WebToolsCallbacks,
	callUpstream func(ctx context.Context, roundBody map[string]any) (*CollectedCompletion, error),
) (*CollectedCompletion, []ServerToolRecord, error) {
	working := deepCopyMap(body)
	var records []ServerToolRecord
	used := map[string]int{}
	var totalPrompt, totalCompletion int64

	result, err := callUpstream(ctx, working)
	if err != nil {
		return nil, nil, err
	}

	for round := 0; round < MaxServerToolRounds; round++ {
		if result.FinishReason != "tool_calls" || len(result.ToolCalls) == 0 {
			result.PromptTokens += totalPrompt
			result.CompletionTokens += totalCompletion
			return result, records, nil
		}

		var gatewayCalls, clientCalls []CollectedToolCall
		for _, tc := range result.ToolCalls {
			if _, isGateway := activeSpec[tc.Name]; isGateway {
				gatewayCalls = append(gatewayCalls, tc)
			} else {
				clientCalls = append(clientCalls, tc)
			}
		}
		if len(gatewayCalls) == 0 {
			result.PromptTokens += totalPrompt
			result.CompletionTokens += totalCompletion
			return result, records, nil
		}

		msgs, _ := working["messages"].([]any)
		// Append assistant turn with tool_calls.
		tcPayload := make([]any, 0, len(result.ToolCalls))
		for _, tc := range result.ToolCalls {
			args := tc.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			tcPayload = append(tcPayload, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": args,
				},
			})
		}
		assistantMsg := map[string]any{
			"role":       "assistant",
			"content":    result.Content,
			"tool_calls": tcPayload,
		}
		if result.Reasoning != "" {
			assistantMsg["reasoning_content"] = result.Reasoning
		}
		msgs = append(msgs, assistantMsg)

		// Execute gateway tool calls and append tool messages.
		for _, tc := range gatewayCalls {
			cfg := activeSpec[tc.Name]
			rec := ExecuteServerTool(ctx, tc.Name, tc.ID, tc.Arguments, cfg, used[tc.Name], cb)
			if rec.ErrorCode != "max_uses_exceeded" {
				used[tc.Name]++
			}
			records = append(records, rec)
			msgs = append(msgs, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"name":         tc.Name,
				"content":      formatServerToolOutput(rec),
			})
		}

		if len(clientCalls) > 0 {
			result.ToolCalls = clientCalls
			result.PromptTokens += totalPrompt
			result.CompletionTokens += totalCompletion
			return result, records, nil
		}

		working["messages"] = msgs
		working["tool_choice"] = "auto"
		if round == MaxServerToolRounds-1 {
			dropInjectedToolsFromBody(working, activeSpec)
		}

		totalPrompt += result.PromptTokens
		totalCompletion += result.CompletionTokens
		result, err = callUpstream(ctx, working)
		if err != nil {
			return nil, records, err
		}
	}

	result.PromptTokens += totalPrompt
	result.CompletionTokens += totalCompletion
	return result, records, nil
}

func dropInjectedToolsFromBody(body map[string]any, activeSpec map[string]ServerToolConfig) {
	rawTools, ok := body["tools"].([]any)
	if !ok {
		return
	}
	remaining := make([]any, 0, len(rawTools))
	for _, t := range rawTools {
		fn := extractToolFunction(t)
		if fn != nil {
			if _, isInjected := activeSpec[stringVal(fn["name"])]; isInjected {
				continue
			}
		}
		remaining = append(remaining, t)
	}
	if len(remaining) == 0 {
		delete(body, "tools")
		delete(body, "tool_choice")
	} else {
		body["tools"] = remaining
	}
}
