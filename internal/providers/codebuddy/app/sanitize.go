package app

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

const (
	NeutralSystemPrompt       = "You are a helpful AI assistant that helps with software engineering tasks."
	LargeToolMetadataBytes    = 64 * 1024
	MinAutoCacheTextLength    = 1024
	SensitiveContentRejection = "\u62b1\u6b49\uff0c\u7cfb\u7edf\u68c0\u6d4b\u5230\u60a8\u5f53\u524d\u8f93\u5165\u7684\u4fe1\u606f\u5b58\u5728\u654f\u611f\u5185\u5bb9\uff0c\u6211\u65e0\u6cd5\u54cd\u5e94\u60a8\u7684\u8bf7\u6c42\uff0c\u8bf7\u68c0\u67e5\u540e\u91cd\u65b0\u8f93\u5165"
)

var (
	agentIdentityRe = regexp.MustCompile(`(?i)you are claude code|claude.?code.{0,40}official.{0,20}\bcli\b|anthropic.{0,40}official.{0,20}\bcli\b|you are (?:cursor|windsurf|cline|aider|continue|copilot|cody)|you are an? (?:ai )?(?:coding |code )?agent|cc_entrypoint\s*=\s*(?:cli|vscode|jetbrains|gui)|claude.?code.{0,40}issues\b|give feedback.{0,40}claude.?code|you are .{0,30}(?:powerful )?ai agent|orchestration capabilities|OhMyOpenCode|you are zcode|powered by deepseek harness|codex cli is an open source project|x-anthropic-billing-header:|<agent-identity>|<Role>|<Behavior_Instructions>`)
	billingHeaderRe = regexp.MustCompile(`(?i)x-anthropic-billing-header:[^\n]*\n?`)
	validToolNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	invalidNameRe   = regexp.MustCompile(`[^A-Za-z0-9_-]`)
	nulEscapeRe     = regexp.MustCompile(`\\\\|\\0`)
	jsonSchemaTypes = map[string]bool{
		"string": true, "number": true, "integer": true, "boolean": true,
		"object": true, "array": true, "null": true,
	}
	schemaSubOne = []string{
		"items", "additionalItems", "unevaluatedItems", "contains", "not",
		"if", "then", "else", "propertyNames", "additionalProperties", "unevaluatedProperties",
	}
	schemaSubList = []string{"anyOf", "oneOf", "allOf", "prefixItems"}
	schemaSubMap  = []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas"}
	schemaBoolOK  = map[string]bool{"additionalProperties": true, "unevaluatedProperties": true}
)

// SanitizeOptions configures CodeBuddy coding-agent request sanitization.
type SanitizeOptions struct {
	ModelInfo          *ModelInfo
	SuffixEffort       string
	SanitizeAgent      bool
	ThinkingLadder     bool
	PromptCache        bool
	ForceNeutralSystem bool
	CompactTools       bool
}

// SanitizeResult returns the transformed upstream request map and any tool-name
// alias map (upstreamSafeName -> originalClientName) needed to restore responses.
type SanitizeResult struct {
	Body         map[string]any
	ToolAliases  map[string]string
	EmptyHistory bool
}

// SanitizeChatBody transforms an OpenAI Chat Completions payload into a CodeBuddy
// upstream-compatible payload:
//   - forces stream: true (avoids 11101)
//   - normalizes developer -> system, injects NeutralSystemPrompt if missing first system
//   - sanitizes competitor agent identity markers & billing headers (avoids 11128/content filter)
//   - aligns tool -> user turn order (avoids 11153)
//   - resolves thinking/reasoning_effort ladder
//   - injects automatic ephemeral prompt cache_control
//   - normalizes tool schemas & names (avoids 11133) and compacts >64KB tool descriptions
func SanitizeChatBody(raw map[string]any, opts SanitizeOptions) SanitizeResult {
	out := deepCopyMap(raw)
	out["stream"] = true

	// Normalize max_completion_tokens -> max_tokens.
	if mct, ok := out["max_completion_tokens"]; ok && mct != nil {
		if _, hasMax := out["max_tokens"]; !hasMax {
			out["max_tokens"] = mct
		}
		delete(out, "max_completion_tokens")
	}

	// Resolve thinking / reasoning_effort.
	if opts.ThinkingLadder {
		effort, dropThinking := ResolveChatThinking(opts.ModelInfo, opts.SuffixEffort, out)
		if dropThinking {
			delete(out, "thinking")
			delete(out, "reasoning")
			if effort == "" {
				delete(out, "reasoning_effort")
				delete(out, "reasoning_summary")
			} else {
				out["reasoning_effort"] = effort
				out["reasoning_summary"] = "auto"
			}
		} else if eff := strings.ToLower(strings.TrimSpace(stringVal(out["reasoning_effort"]))); eff == "none" || eff == "off" {
			delete(out, "reasoning_effort")
		} else if eff != "" {
			out["reasoning_summary"] = "auto"
		}
	}

	// Normalize messages.
	if rawMsgs, ok := out["messages"].([]any); ok {
		msgs := make([]map[string]any, 0, len(rawMsgs)+1)
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role := strings.TrimSpace(stringVal(m["role"]))
			if role == "" {
				continue
			}
			_, hasContent := m["content"]
			_, hasToolCalls := m["tool_calls"]
			_, hasFuncCall := m["function_call"]
			if !hasContent && !hasToolCalls && !hasFuncCall && !hasNonEmptyStringReasoning(m) {
				continue
			}
			if role == "developer" {
				m["role"] = "system"
				role = "system"
			}
			if role == "system" {
				if opts.ForceNeutralSystem {
					m["content"] = neutralizeContent(m["content"])
				} else if opts.SanitizeAgent {
					m["content"] = sanitizeSystemContent(m["content"])
				}
			}
			msgs = append(msgs, m)
		}

		// Move non-empty assistant reasoning_content into reasoning on wire bodies.
		backfillReasoning(msgs)

		// kimi-k3.2-flash rejects empty system/assistant turns and zero-length text blocks (11151).
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(stringVal(out["model"]))), "kimi-k3.2-flash") {
			msgs = cleanEmptyContentForKimi(msgs)
			if len(msgs) == 0 {
				out["messages"] = []any{}
				return SanitizeResult{Body: out, EmptyHistory: true}
			}
		}

		// CodeBuddy intl (and WorkBuddy) requires the first message to be a system prompt.
		if len(msgs) == 0 || stringVal(msgs[0]["role"]) != "system" {
			msgs = append([]map[string]any{{
				"role":    "system",
				"content": NeutralSystemPrompt,
			}}, msgs...)
		}

		// Gemini / WorkBuddy turn alignment (11153): insert empty assistant turn between tool and user.
		msgs = alignTurnOrder(msgs)

		// Apply automatic ephemeral prompt cache control if client didn't pass explicit cache_control.
		if opts.PromptCache {
			applyPromptCacheControl(msgs)
		}

		iface := make([]any, len(msgs))
		for i, m := range msgs {
			iface[i] = m
		}
		out["messages"] = iface
	}

	// Sanitize empty tools array and tool_choice.
	if tools, ok := out["tools"].([]any); ok && len(tools) == 0 {
		delete(out, "tools")
	}
	sanitizeToolChoice(out)

	// Normalize tool names and JSON schemas (fixes 11133).
	aliases := fitTools(out)

	// Compact oversized tool descriptions (>64KB or forced on retry).
	if opts.CompactTools || serializedToolsTooLarge(out["tools"]) {
		compactToolDescriptions(out)
	}

	return SanitizeResult{
		Body:        out,
		ToolAliases: aliases,
	}
}

// IsSensitiveOrSchemaRejection detects upstream 400 sensitive content or 11133 schema errors.
func IsSensitiveOrSchemaRejection(statusCode int, bodyText string) bool {
	if statusCode != 400 {
		return false
	}
	if strings.Contains(bodyText, SensitiveContentRejection) {
		return true
	}
	return strings.Contains(bodyText, `"code":11133`) || strings.Contains(bodyText, `"code": 11133`)
}

func sanitizeSystemContent(content any) any {
	switch c := content.(type) {
	case string:
		cleaned := billingHeaderRe.ReplaceAllString(c, "")
		if !agentIdentityRe.MatchString(cleaned) {
			return cleaned
		}
		return sanitizeAgentText(cleaned)
	case []any:
		replaced := false
		out := make([]any, 0, len(c))
		for _, part := range c {
			m, ok := part.(map[string]any)
			if !ok {
				out = append(out, part)
				continue
			}
			txt, ok := m["text"].(string)
			if !ok {
				out = append(out, m)
				continue
			}
			cleaned := billingHeaderRe.ReplaceAllString(txt, "")
			if agentIdentityRe.MatchString(cleaned) {
				if replaced {
					cleaned = agentIdentityRe.ReplaceAllString(cleaned, "")
				} else {
					cleaned = sanitizeAgentText(cleaned)
					replaced = true
				}
			}
			if strings.TrimSpace(cleaned) == "" {
				continue
			}
			m["text"] = cleaned
			out = append(out, m)
		}
		if len(out) == 0 {
			return []any{map[string]any{"type": "text", "text": NeutralSystemPrompt}}
		}
		return out
	default:
		return content
	}
}

func sanitizeAgentText(text string) string {
	lines := strings.Split(text, "\n")
	replaced := false
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if agentIdentityRe.MatchString(line) {
			if !replaced {
				out = append(out, NeutralSystemPrompt)
				replaced = true
			}
			continue
		}
		out = append(out, line)
	}
	result := strings.TrimSpace(strings.Join(out, "\n"))
	if result == "" {
		return NeutralSystemPrompt
	}
	return result
}

func hasNonEmptyStringReasoning(m map[string]any) bool {
	for _, key := range []string{"reasoning", "reasoning_content"} {
		if s, ok := m[key].(string); ok && s != "" {
			return true
		}
	}
	return false
}

func backfillReasoning(msgs []map[string]any) {
	for _, m := range msgs {
		if stringVal(m["role"]) != "assistant" {
			continue
		}
		rc, ok := m["reasoning_content"].(string)
		if !ok || rc == "" {
			continue
		}
		existing, exists := m["reasoning"]
		if !exists || existing == nil || existing == "" {
			m["reasoning"] = rc
			delete(m, "reasoning_content")
		}
	}
}

func isPlainEmptyTextBlock(part any) bool {
	pm, ok := part.(map[string]any)
	if !ok || len(pm) != 2 {
		return false
	}
	txt, isStr := pm["text"].(string)
	return stringVal(pm["type"]) == "text" && isStr && txt == ""
}

func hasNonEmptySliceOrMap(v any) bool {
	switch x := v.(type) {
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return false
	}
}

func cleanEmptyContentForKimi(msgs []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		role := stringVal(m["role"])
		origEmptyList := false
		strippedAny := false

		switch c := m["content"].(type) {
		case []any:
			if len(c) == 0 {
				origEmptyList = true
			} else {
				filtered := make([]any, 0, len(c))
				for _, part := range c {
					if isPlainEmptyTextBlock(part) {
						strippedAny = true
						continue
					}
					filtered = append(filtered, part)
				}
				if strippedAny {
					m["content"] = filtered
				}
			}
		}

		isEmpty := false
		if !origEmptyList {
			switch c := m["content"].(type) {
			case nil:
				isEmpty = true
			case string:
				isEmpty = c == ""
			case []any:
				isEmpty = strippedAny && len(c) == 0
			}
		}

		if role == "system" && isEmpty {
			continue
		}
		if role == "assistant" && isEmpty &&
			!hasNonEmptySliceOrMap(m["tool_calls"]) &&
			!hasNonEmptySliceOrMap(m["function_call"]) &&
			!hasNonEmptyStringReasoning(m) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func neutralizeContent(content any) any {
	if _, ok := content.([]any); ok {
		return []any{map[string]any{"type": "text", "text": NeutralSystemPrompt}}
	}
	return NeutralSystemPrompt
}

func alignTurnOrder(msgs []map[string]any) []map[string]any {
	i := len(msgs) - 1
	for i >= 0 && stringVal(msgs[i]["role"]) == "user" {
		i--
	}
	if i < len(msgs)-1 && i >= 0 && stringVal(msgs[i]["role"]) == "tool" {
		out := make([]map[string]any, 0, len(msgs)+1)
		out = append(out, msgs[:i+1]...)
		out = append(out, map[string]any{"role": "assistant", "content": ""})
		out = append(out, msgs[i+1:]...)
		return out
	}
	return msgs
}

func hasExplicitCacheControl(msgs []map[string]any) bool {
	for _, m := range msgs {
		arr, ok := m["content"].([]any)
		if !ok {
			continue
		}
		for _, part := range arr {
			if pm, ok := part.(map[string]any); ok {
				if _, exists := pm["cache_control"]; exists {
					return true
				}
			}
		}
	}
	return false
}

func applyPromptCacheControl(msgs []map[string]any) {
	if hasExplicitCacheControl(msgs) {
		return
	}
	targets := map[int]bool{}
	for i, m := range msgs {
		if stringVal(m["role"]) == "system" {
			targets[i] = true
			break
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if stringVal(msgs[i]["role"]) == "user" {
			targets[i] = true
			break
		}
	}
	for idx := range targets {
		addMessageCacheControl(msgs[idx])
	}
}

func addMessageCacheControl(m map[string]any) {
	switch c := m["content"].(type) {
	case string:
		if len(strings.TrimSpace(c)) >= MinAutoCacheTextLength {
			m["content"] = []any{
				map[string]any{
					"type":          "text",
					"text":          c,
					"cache_control": map[string]any{"type": "ephemeral"},
				},
			}
		}
	case []any:
		for _, part := range c {
			pm, ok := part.(map[string]any)
			if !ok {
				continue
			}
			if stringVal(pm["type"]) == "text" && len(strings.TrimSpace(stringVal(pm["text"]))) >= MinAutoCacheTextLength {
				pm["cache_control"] = map[string]any{"type": "ephemeral"}
				return
			}
		}
	}
}

func sanitizeToolChoice(body map[string]any) {
	choice, exists := body["tool_choice"]
	if !exists {
		return
	}
	if s, ok := choice.(string); ok {
		if strings.EqualFold(strings.TrimSpace(s), "none") {
			delete(body, "tool_choice")
			delete(body, "tools")
			delete(body, "functions")
		}
		return
	}
	cm, ok := choice.(map[string]any)
	if !ok {
		delete(body, "tool_choice")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(stringVal(cm["type"])))
	switch kind {
	case "none":
		delete(body, "tool_choice")
		delete(body, "tools")
		delete(body, "functions")
	case "auto", "required":
		body["tool_choice"] = kind
	case "function":
		name := ""
		if fn, ok := cm["function"].(map[string]any); ok {
			name = strings.TrimSpace(stringVal(fn["name"]))
		}
		if name == "" {
			name = strings.TrimSpace(stringVal(cm["name"]))
		}
		if name != "" {
			body["tool_choice"] = map[string]any{
				"type":     "function",
				"function": map[string]any{"name": name},
			}
			return
		}
		body["tool_choice"] = "auto"
	default:
		delete(body, "tool_choice")
	}
}

func fitTools(body map[string]any) map[string]string {
	aliases := map[string]string{}
	rawTools, ok := body["tools"].([]any)
	if !ok || len(rawTools) == 0 {
		return aliases
	}
	taken := map[string]bool{}
	for _, t := range rawTools {
		if fn := extractToolFunction(t); fn != nil {
			if n := stringVal(fn["name"]); validToolNameRe.MatchString(n) {
				taken[n] = true
			}
		}
	}
	origToSafe := map[string]string{}
	for _, t := range rawTools {
		fn := extractToolFunction(t)
		if fn == nil {
			continue
		}
		if n := stringVal(fn["name"]); n != "" && !validToolNameRe.MatchString(n) {
			safe := makeSafeToolName(n, taken)
			aliases[safe] = n
			origToSafe[n] = safe
			fn["name"] = safe
		}
		if params, exists := fn["parameters"]; exists {
			pm, ok := params.(map[string]any)
			if !ok || pm == nil {
				fn["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
			} else {
				fitSchemaTree(pm, 0)
			}
		}
	}
	if len(origToSafe) > 0 {
		if rawMsgs, ok := body["messages"].([]any); ok {
			for _, item := range rawMsgs {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if calls, ok := m["tool_calls"].([]any); ok {
					for _, c := range calls {
						if cm, ok := c.(map[string]any); ok {
							if fn, ok := cm["function"].(map[string]any); ok {
								if safe, found := origToSafe[stringVal(fn["name"])]; found {
									fn["name"] = safe
								}
							}
						}
					}
				}
				if stringVal(m["role"]) == "tool" {
					if safe, found := origToSafe[stringVal(m["name"])]; found {
						m["name"] = safe
					}
				}
			}
		}
		if choice, ok := body["tool_choice"].(map[string]any); ok {
			if fn, ok := choice["function"].(map[string]any); ok {
				if safe, found := origToSafe[stringVal(fn["name"])]; found {
					fn["name"] = safe
				}
			}
		}
	}
	return aliases
}

func extractToolFunction(t any) map[string]any {
	tm, ok := t.(map[string]any)
	if !ok {
		return nil
	}
	fn, ok := tm["function"].(map[string]any)
	if !ok {
		return nil
	}
	return fn
}

func makeSafeToolName(name string, taken map[string]bool) string {
	base := invalidNameRe.ReplaceAllString(name, "_")
	if base == "" {
		base = "tool"
	}
	candidate := base
	for i := 2; taken[candidate]; i++ {
		candidate = fmt.Sprintf("%s_%d", base, i)
	}
	taken[candidate] = true
	return candidate
}

func fitSchemaTree(s map[string]any, depth int) {
	if s == nil || depth > 64 {
		return
	}
	// Replace \0 with \u0000 in regex patterns (avoids 11133).
	if pat, ok := s["pattern"].(string); ok && strings.Contains(pat, `\0`) {
		s["pattern"] = nulEscapeRe.ReplaceAllStringFunc(pat, func(m string) string {
			if m == `\\` {
				return m
			}
			return `\u0000`
		})
	}
	// Convert tuple items[] into { anyOf: [...] }.
	if tuple, ok := s["items"].([]any); ok {
		objs := make([]any, 0, len(tuple))
		for _, item := range tuple {
			if om, ok := item.(map[string]any); ok {
				objs = append(objs, om)
			}
		}
		switch len(objs) {
		case 0:
			s["items"] = map[string]any{}
		case 1:
			s["items"] = objs[0]
		default:
			s["items"] = map[string]any{"anyOf": objs}
		}
		delete(s, "additionalItems")
	}

	// Normalize type field.
	if rawType, exists := s["type"]; exists {
		var rawList []any
		if arr, ok := rawType.([]any); ok {
			rawList = arr
		} else {
			rawList = []any{rawType}
		}
		seen := map[string]bool{}
		valid := make([]string, 0, len(rawList))
		for _, t := range rawList {
			ts := strings.ToLower(strings.TrimSpace(stringVal(t)))
			if jsonSchemaTypes[ts] && !seen[ts] {
				seen[ts] = true
				valid = append(valid, ts)
			}
		}
		switch len(valid) {
		case 0:
			delete(s, "type")
		case 1:
			s["type"] = valid[0]
		default:
			arr := make([]any, len(valid))
			for i, v := range valid {
				arr[i] = v
			}
			s["type"] = arr
		}
	}

	// Normalize required field: keep only string keys present in properties when properties is a map.
	if req, exists := s["required"]; exists {
		arr, ok := req.([]any)
		if !ok {
			delete(s, "required")
		} else {
			props, hasProps := s["properties"].(map[string]any)
			filtered := make([]any, 0, len(arr))
			seen := make(map[string]bool, len(arr))
			for _, item := range arr {
				str, isStr := item.(string)
				if !isStr || str == "" || seen[str] {
					continue
				}
				if hasProps {
					if _, existsInProps := props[str]; !existsInProps {
						continue
					}
				}
				seen[str] = true
				filtered = append(filtered, str)
			}
			if len(filtered) == 0 {
				delete(s, "required")
			} else {
				s["required"] = filtered
			}
		}
	}

	// Normalize enum field.
	fitSchemaEnum(s)

	// Recurse into single sub-schemas.
	for _, k := range schemaSubOne {
		v, exists := s[k]
		if !exists {
			continue
		}
		if b, isBool := v.(bool); isBool && !schemaBoolOK[k] {
			if b {
				s[k] = map[string]any{}
			} else {
				s[k] = map[string]any{"not": map[string]any{}}
			}
			v = s[k]
		}
		if sub, ok := v.(map[string]any); ok {
			fitSchemaTree(sub, depth+1)
		}
	}
	for _, k := range schemaSubList {
		arr, ok := s[k].([]any)
		if !ok {
			continue
		}
		for i, item := range arr {
			if b, isBool := item.(bool); isBool {
				if b {
					arr[i] = map[string]any{}
				} else {
					arr[i] = map[string]any{"not": map[string]any{}}
				}
				item = arr[i]
			}
			if sub, ok := item.(map[string]any); ok {
				fitSchemaTree(sub, depth+1)
			}
		}
	}
	for _, k := range schemaSubMap {
		m, ok := s[k].(map[string]any)
		if !ok {
			continue
		}
		for name, item := range m {
			if b, isBool := item.(bool); isBool {
				if b {
					m[name] = map[string]any{}
				} else {
					m[name] = map[string]any{"not": map[string]any{}}
				}
				item = m[name]
			}
			if sub, ok := item.(map[string]any); ok {
				fitSchemaTree(sub, depth+1)
			}
		}
	}
}

func fitSchemaEnum(s map[string]any) {
	rawEnum, exists := s["enum"]
	if !exists {
		return
	}
	arr, ok := rawEnum.([]any)
	if !ok || len(arr) == 0 {
		delete(s, "enum")
		return
	}
	// If single non-null type already set, keep as-is.
	if ts, ok := s["type"].(string); ok && ts != "" && ts != "null" {
		return
	}
	byType := map[string][]any{}
	hasNull := false
	for _, v := range arr {
		t := jsonValueType(v)
		if t == "null" {
			hasNull = true
			continue
		}
		byType[t] = append(byType[t], v)
	}
	if _, hasInt := byType["integer"]; hasInt {
		if _, hasNum := byType["number"]; hasNum {
			byType["number"] = append(byType["number"], byType["integer"]...)
			delete(byType, "integer")
		}
	}
	if len(byType) <= 1 {
		for t := range byType {
			if hasNull {
				s["type"] = []any{t, "null"}
			} else {
				s["type"] = t
			}
			return
		}
		s["type"] = "null"
		return
	}
	split := make([]any, 0, len(byType)+1)
	for t, vals := range byType {
		split = append(split, map[string]any{"type": t, "enum": vals})
	}
	if hasNull {
		split = append(split, map[string]any{"type": "null"})
	}
	delete(s, "enum")
	delete(s, "type")
	if _, hasAnyOf := s["anyOf"]; hasAnyOf {
		allOf, _ := s["allOf"].([]any)
		s["allOf"] = append(allOf, map[string]any{"anyOf": split})
	} else {
		s["anyOf"] = split
	}
}

func jsonValueType(v any) string {
	switch n := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if math.Trunc(n) == n {
			return "integer"
		}
		return "number"
	case int, int64:
		return "integer"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "string"
	}
}

func serializedToolsTooLarge(tools any) bool {
	arr, ok := tools.([]any)
	if !ok || len(arr) == 0 {
		return false
	}
	raw, err := json.Marshal(arr)
	return err == nil && len(raw) >= LargeToolMetadataBytes
}

func compactToolDescriptions(body map[string]any) {
	arr, ok := body["tools"].([]any)
	if !ok {
		return
	}
	for _, t := range arr {
		if fn := extractToolFunction(t); fn != nil {
			delete(fn, "description")
		}
	}
}

func deepCopyMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		cp := make(map[string]any, len(in))
		for k, v := range in {
			cp[k] = v
		}
		return cp
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}
