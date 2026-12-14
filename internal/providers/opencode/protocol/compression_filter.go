package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"unified2api/internal/providers/opencode/jsonutil"
)

const maxCompressionMarkerBytes = 64

type compressionTextFilter struct {
	buf       string
	eatPostWS bool
	sawPostCR bool
}

func (f *compressionTextFilter) HasPending() bool {
	return f.buf != "" || f.sawPostCR
}

func (f *compressionTextFilter) NeedsCheck() bool {
	return f.buf != "" || f.eatPostWS || f.sawPostCR
}

func (f *compressionTextFilter) ResetPostWS() {
	if !f.sawPostCR {
		f.eatPostWS = false
	}
}

func (f *compressionTextFilter) Feed(chunk string) string {
	if chunk == "" {
		return ""
	}
	if f.buf == "" && !f.eatPostWS && strings.IndexByte(chunk, '[') == -1 {
		return chunk
	}
	var out strings.Builder
	out.Grow(len(chunk))
	for i := 0; i < len(chunk); i++ {
		c := chunk[i]
		if f.eatPostWS {
			if f.sawPostCR {
				f.sawPostCR = false
				f.eatPostWS = false
				if c == '\n' {
					continue
				}
				out.WriteByte('\r')
			} else if c == ' ' || c == '\t' {
				continue
			} else if c == '\r' {
				f.sawPostCR = true
				continue
			} else if c == '\n' {
				f.eatPostWS = false
				continue
			} else {
				f.eatPostWS = false
			}
		}
		if f.buf == "" {
			if c == '[' {
				f.buf = "["
			} else {
				out.WriteByte(c)
			}
			continue
		}
		if c == ']' {
			cand := f.buf + "]"
			f.buf = ""
			if compressionMarkerExactRe.MatchString(cand) {
				f.eatPostWS = true
				f.sawPostCR = false
			} else {
				out.WriteString(cand)
			}
			continue
		}
		next := f.buf + string(c)
		if isCompressionMarkerPrefix(next) {
			f.buf = next
			continue
		}
		out.WriteString(f.buf)
		f.buf = ""
		if c == '[' {
			f.buf = "["
		} else {
			out.WriteByte(c)
		}
	}
	return out.String()
}

func (f *compressionTextFilter) Flush() string {
	flushed := f.buf
	if f.sawPostCR {
		flushed = "\r" + flushed
	}
	f.buf = ""
	f.eatPostWS = false
	f.sawPostCR = false
	return flushed
}

func isCompressionMarkerPrefix(s string) bool {
	if len(s) == 0 || len(s) >= maxCompressionMarkerBytes {
		return false
	}
	if len(s) <= len(compressionMarkerPrefix) {
		return strings.HasPrefix(compressionMarkerPrefix, s)
	}
	if !strings.HasPrefix(s, compressionMarkerPrefix) {
		return false
	}
	rest := s[len(compressionMarkerPrefix):]
	if rest[0] == ':' {
		return false
	}
	prevColon := false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c == ':' {
			if prevColon {
				return false
			}
			prevColon = true
			continue
		}
		prevColon = false
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// FilterStreamCompressionMarkers wraps an upstream SSE stream to strip
// synthetic compression markers such as "[COMPRESSED:aging:fullSummary]" from
// text deltas with zero delay on chunks that cannot start a marker.
func FilterStreamCompressionMarkers(reader io.Reader, proto Protocol) io.Reader {
	if reader == nil {
		return nil
	}
	return &compressionStreamReader{
		reader:   bufio.NewReaderSize(reader, 64<<10),
		protocol: proto,
	}
}

type chatFrameMeta struct {
	id      any
	object  any
	created any
	model   any
	index   any
}

type responsesFrameMeta struct {
	itemID       any
	outputIndex  any
	contentIndex any
}

type compressionStreamReader struct {
	reader             *bufio.Reader
	protocol           Protocol
	filter             compressionTextFilter
	pending            []byte
	err                error
	emittedAny         bool
	hasChatMeta        bool
	lastChatMeta       chatFrameMeta
	hasAnthropicIndex  bool
	lastAnthropicIndex any
	hasResponsesMeta   bool
	lastResponsesMeta  responsesFrameMeta
}

func (r *compressionStreamReader) Read(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		var frame []byte
		lineStart := 0
		for {
			part, err := r.reader.ReadSlice('\n')
			if len(frame)+len(part) > maxSSEFrameBytes {
				r.err = errSSEFrameTooLarge
				return 0, r.err
			}
			frame = append(frame, part...)
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil {
				r.err = err
				var tail []byte
				if len(frame) > 0 {
					tail = r.rewrite(frame)
				}
				if r.filter.HasPending() {
					tail = append(tail, r.buildFlushFrame()...)
				}
				r.pending = tail
				break
			}
			line := bytes.TrimSuffix(bytes.TrimSuffix(frame[lineStart:], []byte("\n")), []byte("\r"))
			if len(line) == 0 {
				r.pending = r.rewrite(frame)
				break
			}
			lineStart = len(frame)
		}
	}
	count := copy(data, r.pending)
	r.pending = r.pending[count:]
	return count, nil
}

func (r *compressionStreamReader) rewrite(frame []byte) []byte {
	lines := bytes.SplitAfter(frame, []byte("\n"))
	var payload bytes.Buffer
	var sseEventName string
	for _, line := range lines {
		if bytes.HasPrefix(line, []byte("event:")) {
			sseEventName = string(bytes.TrimSpace(bytes.TrimPrefix(line, []byte("event:"))))
			continue
		}
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		if payload.Len() > 0 {
			payload.WriteByte('\n')
		}
		payload.Write(bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:"))))
	}
	if payload.Len() == 0 {
		return frame
	}
	payloadBytes := payload.Bytes()
	if bytes.Equal(payloadBytes, []byte("[DONE]")) {
		r.emittedAny = true
		if r.filter.HasPending() {
			return append(r.buildFlushFrame(), frame...)
		}
		r.filter.ResetPostWS()
		return frame
	}
	if !r.filter.NeedsCheck() && r.canBypassJSONDecode(payloadBytes) {
		r.emittedAny = true
		return frame
	}

	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(payloadBytes))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil || doc == nil {
		r.emittedAny = true
		if r.filter.HasPending() {
			return append(r.buildFlushFrame(), frame...)
		}
		return frame
	}

	switch r.protocol {
	case Chat:
		return r.rewriteChat(frame, lines, doc)
	case Anthropic:
		return r.rewriteAnthropic(frame, lines, sseEventName, doc)
	case Responses:
		return r.rewriteResponses(frame, lines, sseEventName, doc)
	default:
		r.emittedAny = true
		return frame
	}
}

func (r *compressionStreamReader) canBypassJSONDecode(payloadBytes []byte) bool {
	if bytes.Contains(payloadBytes, []byte(`\u005b`)) || bytes.Contains(payloadBytes, []byte(`\u005B`)) {
		return false
	}
	for i := 0; i < len(payloadBytes); {
		rel := bytes.IndexByte(payloadBytes[i:], '[')
		if rel < 0 {
			return true
		}
		rem := payloadBytes[i+rel:]
		if len(rem) >= len(compressionMarkerPrefix) {
			if bytes.HasPrefix(rem, []byte(compressionMarkerPrefix)) {
				return false
			}
		} else if bytes.HasPrefix([]byte(compressionMarkerPrefix), rem) {
			return false
		}
		matched := 1 // '[' matched
		for matched < len(compressionMarkerPrefix) && matched < len(rem) && rem[matched] == compressionMarkerPrefix[matched] {
			matched++
		}
		// Only decode when '[' starts "[COMPRESSED:" or ends a JSON string / precedes an escape with a split prefix.
		if matched == len(rem) || rem[matched] == '"' || rem[matched] == '\\' {
			return false
		}
		i += rel + 1
	}
	return true
}

func (r *compressionStreamReader) rewriteChat(frame []byte, lines [][]byte, doc map[string]any) []byte {
	choices, _ := doc["choices"].([]any)
	if len(choices) == 0 {
		r.emittedAny = true
		if r.filter.HasPending() {
			return append(r.buildFlushFrame(), frame...)
		}
		r.filter.ResetPostWS()
		return frame
	}
	choice0, _ := choices[0].(map[string]any)
	delta, _ := choice0["delta"].(map[string]any)
	finishReason := jsonutil.StringAt(choice0, "finish_reason")
	hasTools := len(jsonutil.SliceAt(delta, "tool_calls")) > 0 || delta["function_call"] != nil
	hasReasoning := jsonutil.StringAt(delta, "reasoning_content") != "" || jsonutil.StringAt(delta, "reasoning") != ""
	isBoundary := hasTools || finishReason != "" || doc["usage"] != nil || doc["error"] != nil

	if content, ok := delta["content"].(string); ok && content != "" {
		r.rememberChatMeta(doc, choice0)
		filtered := r.filter.Feed(content)
		if isBoundary {
			if r.filter.HasPending() {
				filtered += r.filter.Flush()
			} else {
				r.filter.ResetPostWS()
			}
		}
		if filtered == content {
			r.emittedAny = true
			return frame
		}
		if filtered == "" && !isBoundary && r.emittedAny && !chatDeltaHasOtherFields(delta) && len(choices) == 1 {
			return nil
		}
		delta["content"] = filtered
		r.emittedAny = true
		return rebuildSSEFrame(lines, doc, frame)
	}

	var prefix []byte
	if isBoundary || hasReasoning {
		if r.filter.HasPending() {
			prefix = r.buildFlushFrame()
		} else {
			r.filter.ResetPostWS()
		}
	}
	r.emittedAny = true
	if len(prefix) > 0 {
		return append(prefix, frame...)
	}
	return frame
}

func (r *compressionStreamReader) rewriteAnthropic(frame []byte, lines [][]byte, sseEventName string, doc map[string]any) []byte {
	eventType := jsonutil.StringAt(doc, "type")
	if eventType == "" {
		eventType = sseEventName
	}
	switch eventType {
	case "content_block_start":
		block := jsonutil.MapAt(doc, "content_block")
		if jsonutil.StringAt(block, "type") == "text" {
			var prefix []byte
			if r.filter.HasPending() {
				prefix = r.buildFlushFrame()
			} else {
				r.filter.ResetPostWS()
			}
			r.hasAnthropicIndex = true
			r.lastAnthropicIndex = doc["index"]
			if text, ok := block["text"].(string); ok && text != "" {
				if filtered := r.filter.Feed(text); filtered != text {
					block["text"] = filtered
					r.emittedAny = true
					return append(prefix, rebuildSSEFrame(lines, doc, frame)...)
				}
			}
			r.emittedAny = true
			return append(prefix, frame...)
		}
	case "content_block_delta":
		delta := jsonutil.MapAt(doc, "delta")
		if jsonutil.StringAt(delta, "type") == "text_delta" {
			r.hasAnthropicIndex = true
			r.lastAnthropicIndex = doc["index"]
			text, _ := delta["text"].(string)
			filtered := r.filter.Feed(text)
			if filtered == text {
				r.emittedAny = true
				return frame
			}
			if filtered == "" && r.emittedAny {
				return nil
			}
			delta["text"] = filtered
			r.emittedAny = true
			return rebuildSSEFrame(lines, doc, frame)
		}
	}

	var prefix []byte
	if r.filter.HasPending() {
		prefix = r.buildFlushFrame()
	} else {
		r.filter.ResetPostWS()
	}
	r.emittedAny = true
	return append(prefix, frame...)
}

func (r *compressionStreamReader) rewriteResponses(frame []byte, lines [][]byte, sseEventName string, doc map[string]any) []byte {
	eventType := jsonutil.StringAt(doc, "type")
	if eventType == "" {
		eventType = sseEventName
	}
	switch eventType {
	case "response.output_text.delta":
		r.hasResponsesMeta = true
		r.lastResponsesMeta = responsesFrameMeta{
			itemID:       doc["item_id"],
			outputIndex:  doc["output_index"],
			contentIndex: doc["content_index"],
		}
		text, _ := doc["delta"].(string)
		filtered := r.filter.Feed(text)
		if filtered == text {
			r.emittedAny = true
			return frame
		}
		if filtered == "" && r.emittedAny {
			return nil
		}
		doc["delta"] = filtered
		r.emittedAny = true
		return rebuildSSEFrame(lines, doc, frame)
	case "response.output_text.done":
		var prefix []byte
		if r.filter.HasPending() {
			prefix = r.buildFlushFrame()
		} else {
			r.filter.ResetPostWS()
		}
		r.emittedAny = true
		if text, ok := doc["text"].(string); ok {
			if cleaned := StripCompressionMarkers(text); cleaned != text {
				doc["text"] = cleaned
				return append(prefix, rebuildSSEFrame(lines, doc, frame)...)
			}
		}
		return append(prefix, frame...)
	case "response.output_item.done":
		var prefix []byte
		if r.filter.HasPending() {
			prefix = r.buildFlushFrame()
		} else {
			r.filter.ResetPostWS()
		}
		r.emittedAny = true
		if item, ok := doc["item"].(map[string]any); ok && jsonutil.StringAt(item, "type") == "message" {
			if stripResponsesMessageItem(item) {
				return append(prefix, rebuildSSEFrame(lines, doc, frame)...)
			}
		}
		return append(prefix, frame...)
	case "response.completed", "response.incomplete", "response.done":
		var prefix []byte
		if r.filter.HasPending() {
			prefix = r.buildFlushFrame()
		} else {
			r.filter.ResetPostWS()
		}
		r.emittedAny = true
		if respObj, ok := doc["response"].(map[string]any); ok {
			if stripResponsesOutputSlice(respObj) {
				return append(prefix, rebuildSSEFrame(lines, doc, frame)...)
			}
		}
		return append(prefix, frame...)
	}

	var prefix []byte
	if r.filter.HasPending() {
		prefix = r.buildFlushFrame()
	} else {
		r.filter.ResetPostWS()
	}
	r.emittedAny = true
	return append(prefix, frame...)
}

func (r *compressionStreamReader) rememberChatMeta(doc, choice map[string]any) {
	r.hasChatMeta = true
	r.lastChatMeta = chatFrameMeta{
		id:      doc["id"],
		object:  doc["object"],
		created: doc["created"],
		model:   doc["model"],
		index:   choice["index"],
	}
}

func (r *compressionStreamReader) buildFlushFrame() []byte {
	flushed := r.filter.Flush()
	if flushed == "" {
		return nil
	}
	switch r.protocol {
	case Chat:
		idx := any(0)
		chunk := map[string]any{
			"object": "chat.completion.chunk",
			"choices": []any{
				map[string]any{
					"index":         idx,
					"delta":         map[string]any{"content": flushed},
					"finish_reason": nil,
				},
			},
		}
		if r.hasChatMeta {
			if r.lastChatMeta.id != nil {
				chunk["id"] = r.lastChatMeta.id
			}
			if r.lastChatMeta.object != nil {
				chunk["object"] = r.lastChatMeta.object
			}
			if r.lastChatMeta.created != nil {
				chunk["created"] = r.lastChatMeta.created
			}
			if r.lastChatMeta.model != nil {
				chunk["model"] = r.lastChatMeta.model
			}
			if r.lastChatMeta.index != nil {
				chunk["choices"].([]any)[0].(map[string]any)["index"] = r.lastChatMeta.index
			}
		}
		encoded, err := json.Marshal(chunk)
		if err != nil {
			return nil
		}
		r.emittedAny = true
		return append(append([]byte("data: "), encoded...), []byte("\n\n")...)
	case Anthropic:
		idx := any(0)
		if r.hasAnthropicIndex && r.lastAnthropicIndex != nil {
			idx = r.lastAnthropicIndex
		}
		payload := map[string]any{
			"type":  "content_block_delta",
			"index": idx,
			"delta": map[string]any{
				"type": "text_delta",
				"text": flushed,
			},
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil
		}
		r.emittedAny = true
		return append(append([]byte("event: content_block_delta\ndata: "), encoded...), []byte("\n\n")...)
	case Responses:
		payload := map[string]any{
			"type":  "response.output_text.delta",
			"delta": flushed,
		}
		if r.hasResponsesMeta {
			if r.lastResponsesMeta.itemID != nil {
				payload["item_id"] = r.lastResponsesMeta.itemID
			}
			if r.lastResponsesMeta.outputIndex != nil {
				payload["output_index"] = r.lastResponsesMeta.outputIndex
			}
			if r.lastResponsesMeta.contentIndex != nil {
				payload["content_index"] = r.lastResponsesMeta.contentIndex
			}
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil
		}
		r.emittedAny = true
		return append(append([]byte("event: response.output_text.delta\ndata: "), encoded...), []byte("\n\n")...)
	default:
		return nil
	}
}

func chatDeltaHasOtherFields(delta map[string]any) bool {
	for k, v := range delta {
		if k == "content" || v == nil {
			continue
		}
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		return true
	}
	return false
}

func rebuildSSEFrame(lines [][]byte, doc map[string]any, original []byte) []byte {
	encoded, err := json.Marshal(doc)
	if err != nil {
		return original
	}
	var out bytes.Buffer
	written := false
	for _, line := range lines {
		if !bytes.HasPrefix(line, []byte("data:")) {
			out.Write(line)
			continue
		}
		if written {
			continue
		}
		out.WriteString("data: ")
		out.Write(encoded)
		if bytes.HasSuffix(line, []byte("\r\n")) {
			out.WriteString("\r\n")
		} else if bytes.HasSuffix(line, []byte("\n")) {
			out.WriteByte('\n')
		}
		written = true
	}
	return out.Bytes()
}

// FilterResponseCompressionMarkers removes synthetic compression markers from
// non-streaming assistant text outputs while leaving reasoning, tool calls,
// and usage untouched.
func FilterResponseCompressionMarkers(body []byte, proto Protocol) []byte {
	if len(body) == 0 || !bytes.Contains(body, []byte(compressionMarkerPrefix)) {
		return body
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil || doc == nil {
		return body
	}
	changed := false
	switch proto {
	case Chat:
		for _, raw := range jsonutil.SliceAt(doc, "choices") {
			choice, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			msg, ok := choice["message"].(map[string]any)
			if !ok {
				continue
			}
			switch typed := msg["content"].(type) {
			case string:
				if cleaned := StripCompressionMarkers(typed); cleaned != typed {
					msg["content"] = cleaned
					changed = true
				}
			case []any:
				hasTools := len(jsonutil.SliceAt(msg, "tool_calls")) > 0
				if cleaned, did := sanitizeTextPartSlice(typed, StripCompressionMarkers, hasTools); did {
					if hasTools && len(cleaned) == 0 {
						msg["content"] = ""
					} else {
						msg["content"] = cleaned
					}
					changed = true
				}
			}
		}
	case Anthropic:
		if content, ok := doc["content"].([]any); ok {
			kept := make([]any, 0, len(content))
			var firstEmptied any
			for _, raw := range content {
				block, ok := raw.(map[string]any)
				if !ok || jsonutil.StringAt(block, "type") != "text" {
					kept = append(kept, raw)
					continue
				}
				orig, ok := block["text"].(string)
				if !ok {
					kept = append(kept, block)
					continue
				}
				cleaned := StripCompressionMarkers(orig)
				if cleaned != orig {
					changed = true
					block["text"] = cleaned
					if cleaned == "" {
						if firstEmptied == nil {
							firstEmptied = block
						}
						continue
					}
				}
				kept = append(kept, block)
			}
			if changed {
				if len(kept) == 0 && firstEmptied != nil {
					kept = append(kept, firstEmptied)
				}
				doc["content"] = kept
			}
		}
	case Responses:
		changed = stripResponsesOutputSlice(doc)
	}
	if !changed {
		return body
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return encoded
}

func stripResponsesOutputSlice(doc map[string]any) bool {
	output, ok := doc["output"].([]any)
	if !ok {
		return false
	}
	kept := make([]any, 0, len(output))
	changed := false
	for _, raw := range output {
		item, ok := raw.(map[string]any)
		if !ok || jsonutil.StringAt(item, "type") != "message" {
			kept = append(kept, raw)
			continue
		}
		if stripResponsesMessageItem(item) {
			changed = true
			if parts, ok := item["content"].([]any); ok && len(parts) == 0 && len(output) > 1 {
				continue
			}
		}
		kept = append(kept, item)
	}
	if changed {
		if len(kept) > 0 {
			doc["output"] = kept
		}
	}
	return changed
}

func stripResponsesMessageItem(item map[string]any) bool {
	switch typed := item["content"].(type) {
	case string:
		if cleaned := StripCompressionMarkers(typed); cleaned != typed {
			item["content"] = cleaned
			return true
		}
	case []any:
		cleaned, changed := sanitizeTextPartSlice(typed, StripCompressionMarkers, true)
		if changed {
			item["content"] = cleaned
			return true
		}
	}
	return false
}
