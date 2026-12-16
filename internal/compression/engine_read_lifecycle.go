package compression

import (
	"context"
	"fmt"
	"path"
	"strings"

	"unified2api/internal/hub/tokencount"
)

var readLifecycleReadNames = map[string]struct{}{
	"read":      {},
	"read_file": {},
	"readfile":  {},
	"view":      {},
	"view_file": {},
	"cat":       {},
}

var readLifecycleWriteNames = map[string]struct{}{
	"write":                       {},
	"write_file":                  {},
	"writefile":                   {},
	"edit":                        {},
	"edit_file":                   {},
	"multiedit":                   {},
	"str_replace":                 {},
	"str_replace_editor":          {},
	"str_replace_based_edit_tool": {},
	"apply_patch":                 {},
	"create_file":                 {},
	"update_file":                 {},
	"replace_file_content":        {},
	"multi_replace_file_content":  {},
}

var readLifecyclePathKeys = []string{
	"file_path",
	"path",
	"filePath",
	"filename",
	"file",
	"target_file",
	"TargetFile",
}

// ReadLifecycleEngine tracks file Read and Write/Edit tool invocations across OpenAI Chat,
// Anthropic Messages, and OpenAI Responses payloads, replacing superseded earlier Read results
// with a compact marker when strictly shorter.
type ReadLifecycleEngine struct{}

// NewReadLifecycleEngine creates a Read Lifecycle compression engine instance.
func NewReadLifecycleEngine() *ReadLifecycleEngine {
	return &ReadLifecycleEngine{}
}

// ID returns the canonical engine identifier for Read Lifecycle.
func (e *ReadLifecycleEngine) ID() EngineID {
	return EngineReadLifecycle
}

// Meta returns static registry metadata for Read Lifecycle.
func (e *ReadLifecycleEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineReadLifecycle,
		Label:         "Read Lifecycle",
		StackPriority: 4,
		Lossy:         false,
		CacheImpact:   CacheImpactLow,
		Description:   "Collapses superseded file-read tool results across OpenAI Chat, Anthropic, and Responses payloads when the same path is re-read or modified later.",
	}
}

type readLifecycleInvocation struct {
	callID   string
	kind     string // "read" or "write"
	normPath string
	order    int
}

// Apply collapses eligible superseded Read tool results strictly before currentTurnStart
// and at or after LiveStartIndex, never mutating cached slots, error tool results, or slots
// where the replacement stub is not strictly shorter.
func (e *ReadLifecycleEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
	if ctx != nil && ctx.Err() != nil {
		return StepStats{}, ctx.Err()
	}
	if p == nil {
		return StepStats{}, nil
	}

	origTokens := p.EstimateTokens()
	stats := StepStats{
		OriginalTokens:   origTokens,
		CompressedTokens: origTokens,
	}

	invocations := extractReadLifecycleInvocations(p)
	if len(invocations) < 2 {
		return stats, nil
	}

	errorCallIDs := collectToolErrorCallIDs(p)

	latestOrderByPath := make(map[string]int, len(invocations))
	for _, inv := range invocations {
		if inv.callID != "" {
			if _, failed := errorCallIDs[inv.callID]; failed {
				continue
			}
		}
		if inv.order > latestOrderByPath[inv.normPath] {
			latestOrderByPath[inv.normPath] = inv.order
		}
	}

	supersededPathByCallID := make(map[string]string)
	for _, inv := range invocations {
		if inv.kind != "read" || inv.callID == "" {
			continue
		}
		if latestOrderByPath[inv.normPath] > inv.order {
			supersededPathByCallID[inv.callID] = inv.normPath
		}
	}
	if len(supersededPathByCallID) == 0 {
		return stats, nil
	}

	currentTurnStart := computeCurrentTurnStart(p)
	collapsedCount := 0

	for i := range p.Messages {
		if ctx != nil && ctx.Err() != nil {
			return stats, ctx.Err()
		}
		msg := &p.Messages[i]
		if msg.Dropped || msg.HasCacheControl || msg.Index < opts.LiveStartIndex || msg.Index >= currentTurnStart {
			continue
		}
		for _, slot := range msg.Slots {
			if slot == nil || !slot.IsToolResult || slot.HasCacheControl || slot.IsToolError || slot.CallID == "" {
				continue
			}
			if containsOpaqueSentinel(slot.Text) {
				continue
			}
			targetPath, ok := supersededPathByCallID[slot.CallID]
			if !ok || targetPath == "" {
				continue
			}
			stub := fmt.Sprintf("[read superseded: \"%s\" was re-read or modified later]", targetPath)
			if len(stub) >= len(slot.Text) {
				continue
			}
			if tokencount.Estimate(stub) >= tokencount.Estimate(slot.Text) {
				continue
			}
			slot.Text = stub
			collapsedCount++
		}
	}

	stats.CompressedTokens = p.EstimateTokens()
	if collapsedCount > 0 {
		stats.TechniquesUsed = []string{"read-lifecycle"}
		stats.RulesApplied = []string{fmt.Sprintf("read-lifecycle-collapsed-%d", collapsedCount)}
	}
	return stats, nil
}

func collectToolErrorCallIDs(p *AdaptedPayload) map[string]struct{} {
	var errIDs map[string]struct{}
	for i := range p.Messages {
		if p.Messages[i].Dropped {
			continue
		}
		for _, slot := range p.Messages[i].Slots {
			if slot != nil && slot.IsToolResult && slot.IsToolError && slot.CallID != "" {
				if errIDs == nil {
					errIDs = make(map[string]struct{})
				}
				errIDs[slot.CallID] = struct{}{}
			}
		}
	}
	return errIDs
}

func classifyReadLifecycleTool(name string) string {
	lc := strings.ToLower(strings.TrimSpace(name))
	if lc == "" {
		return ""
	}
	if _, ok := readLifecycleReadNames[lc]; ok {
		return "read"
	}
	if _, ok := readLifecycleWriteNames[lc]; ok {
		return "write"
	}
	return ""
}

func extractReadLifecycleInvocations(p *AdaptedPayload) []readLifecycleInvocation {
	var out []readLifecycleInvocation
	order := 0

	addPaths := func(callID, kind string, paths []string) {
		for _, raw := range paths {
			norm := normalizeReadLifecyclePath(raw)
			if norm == "" {
				continue
			}
			order++
			out = append(out, readLifecycleInvocation{
				callID:   callID,
				kind:     kind,
				normPath: norm,
				order:    order,
			})
		}
	}

	switch p.Protocol {
	case ProtocolOpenAIResponses:
		items, ok := p.Raw["input"].([]any)
		if !ok {
			return nil
		}
		droppedIdx := make(map[int]struct{})
		for i := range p.Messages {
			if p.Messages[i].Dropped && p.Messages[i].responsesIdx >= 0 {
				droppedIdx[p.Messages[i].responsesIdx] = struct{}{}
			}
		}
		for idx, rawItem := range items {
			if _, dropped := droppedIdx[idx]; dropped {
				continue
			}
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			itemType := stringField(item, "type")
			callID := stringField(item, "call_id")
			switch itemType {
			case "function_call":
				name := stringField(item, "name")
				kind := classifyReadLifecycleTool(name)
				if kind != "" {
					addPaths(callID, kind, extractTargetPathsFromToolArgs(name, item["arguments"]))
				}
			case "custom_tool_call":
				name := stringField(item, "name")
				kind := classifyReadLifecycleTool(name)
				if kind != "" {
					addPaths(callID, kind, extractTargetPathsFromToolArgs(name, item["input"]))
				}
			case "apply_patch_call":
				var paths []string
				if op, ok := item["operation"].(map[string]any); ok {
					paths = append(paths, extractTargetPathsFromToolArgs("apply_patch", op)...)
				}
				for _, field := range []string{"patch", "input", "arguments", "diff"} {
					if v, exists := item[field]; exists && v != nil {
						paths = append(paths, extractTargetPathsFromToolArgs("apply_patch", v)...)
					}
				}
				addPaths(callID, "write", uniqueStrings(paths))
			}
		}

	case ProtocolAnthropic:
		for i := range p.Messages {
			msg := &p.Messages[i]
			if msg.Dropped || msg.rawMsg == nil {
				continue
			}
			blocks, ok := msg.rawMsg["content"].([]any)
			if !ok {
				continue
			}
			for _, rawBlk := range blocks {
				blk, ok := rawBlk.(map[string]any)
				if !ok || stringField(blk, "type") != "tool_use" {
					continue
				}
				name := stringField(blk, "name")
				kind := classifyReadLifecycleTool(name)
				if kind == "" {
					continue
				}
				callID := stringField(blk, "id")
				addPaths(callID, kind, extractTargetPathsFromToolArgs(name, blk["input"]))
			}
		}

	default: // ProtocolOpenAIChat
		for i := range p.Messages {
			msg := &p.Messages[i]
			if msg.Dropped || msg.rawMsg == nil {
				continue
			}
			toolCalls, ok := msg.rawMsg["tool_calls"].([]any)
			if !ok {
				continue
			}
			for _, rawTC := range toolCalls {
				tc, ok := rawTC.(map[string]any)
				if !ok {
					continue
				}
				fnMap, _ := tc["function"].(map[string]any)
				name := stringField(fnMap, "name")
				if name == "" {
					name = stringField(tc, "name")
				}
				kind := classifyReadLifecycleTool(name)
				if kind == "" {
					continue
				}
				callID := stringField(tc, "id")
				args := fnMap["arguments"]
				if args == nil {
					args = tc["arguments"]
				}
				addPaths(callID, kind, extractTargetPathsFromToolArgs(name, args))
			}
		}
	}

	return out
}

func extractTargetPathsFromToolArgs(toolName string, rawArgs any) []string {
	isApplyPatch := strings.EqualFold(strings.TrimSpace(toolName), "apply_patch")

	switch v := rawArgs.(type) {
	case map[string]any:
		return extractTargetPathsFromMap(v, isApplyPatch)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil
		}
		if trimmed[0] == '{' {
			if obj, err := decodeJSONObjectUseNumber([]byte(trimmed)); err == nil {
				if paths := extractTargetPathsFromMap(obj, isApplyPatch); len(paths) > 0 {
					return paths
				}
			}
		}
		if isApplyPatch {
			return extractApplyPatchPaths(trimmed)
		}
	}
	return nil
}

func extractTargetPathsFromMap(m map[string]any, isApplyPatch bool) []string {
	if m == nil {
		return nil
	}
	for _, key := range readLifecyclePathKeys {
		if s := strings.TrimSpace(stringField(m, key)); s != "" {
			return []string{s}
		}
	}
	if op, ok := m["operation"].(map[string]any); ok {
		if paths := extractTargetPathsFromMap(op, isApplyPatch); len(paths) > 0 {
			return paths
		}
	}
	if isApplyPatch {
		for _, field := range []string{"patch", "input", "diff", "content"} {
			if raw := stringField(m, field); raw != "" {
				if paths := extractApplyPatchPaths(raw); len(paths) > 0 {
					return paths
				}
			}
		}
	}
	return nil
}

func extractApplyPatchPaths(patchText string) []string {
	const (
		updatePrefix = "*** Update File:"
		deletePrefix = "*** Delete File:"
		addPrefix    = "*** Add File:"
	)
	var updatePaths []string
	var otherPaths []string
	for _, line := range strings.Split(patchText, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, updatePrefix):
			if p := strings.TrimSpace(strings.TrimPrefix(trimmed, updatePrefix)); p != "" {
				updatePaths = append(updatePaths, p)
			}
		case strings.HasPrefix(trimmed, deletePrefix):
			if p := strings.TrimSpace(strings.TrimPrefix(trimmed, deletePrefix)); p != "" {
				otherPaths = append(otherPaths, p)
			}
		case strings.HasPrefix(trimmed, addPrefix):
			if p := strings.TrimSpace(strings.TrimPrefix(trimmed, addPrefix)); p != "" {
				otherPaths = append(otherPaths, p)
			}
		}
	}
	return uniqueStrings(append(updatePaths, otherPaths...))
}

func normalizeReadLifecyclePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == "" {
		return ""
	}
	return cleaned
}
