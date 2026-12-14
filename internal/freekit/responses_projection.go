package freekit

import (
	"encoding/json"

	"github.com/tidwall/gjson"
)

// defaultResponsesToolItemWindow bounds how many historical tool exchanges are
// kept when a /v1/responses conversation grows without bound. Codex-style
// clients resend the whole transcript on every turn, so the oldest tool output
// is what turns a working session into a payload-too-large error.
const defaultResponsesToolItemWindow = 20

// ProjectResponsesInput drops the oldest function_call/function_call_output
// pairs once the transcript holds more than maxToolItems exchanges. Message
// items are never dropped, and a pair is dropped as a unit so the surviving
// transcript never contains a call without its output.
func ProjectResponsesInput(items []json.RawMessage, maxToolItems int) []json.RawMessage {
	if maxToolItems <= 0 {
		maxToolItems = defaultResponsesToolItemWindow
	}
	outputs := 0
	for _, item := range items {
		if responsesItemType(item) == "function_call_output" {
			outputs++
		}
	}
	if outputs <= maxToolItems {
		return items
	}
	remaining := outputs - maxToolItems
	dropIDs := make(map[string]struct{}, remaining)
	for _, item := range items {
		if remaining == 0 {
			break
		}
		if responsesItemType(item) != "function_call_output" {
			continue
		}
		callID := gjson.GetBytes(item, "call_id").String()
		if callID == "" {
			continue
		}
		dropIDs[callID] = struct{}{}
		remaining--
	}
	if len(dropIDs) == 0 {
		return items
	}
	kept := make([]json.RawMessage, 0, len(items)-len(dropIDs)*2)
	for _, item := range items {
		kind := responsesItemType(item)
		if kind == "function_call" || kind == "function_call_output" {
			if _, drop := dropIDs[gjson.GetBytes(item, "call_id").String()]; drop {
				continue
			}
		}
		kept = append(kept, item)
	}
	return kept
}

func responsesItemType(raw json.RawMessage) string {
	return gjson.GetBytes(raw, "type").String()
}
