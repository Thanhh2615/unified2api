package tokencount

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"

	"github.com/tiktoken-go/tokenizer"
)

const (
	// binaryPayloadTokenEstimate is a bounded fixed token estimate applied to
	// base64 image/document payloads instead of running BPE over raw binary data.
	binaryPayloadTokenEstimate = 256
)

var (
	codec tokenizer.Codec
	once  sync.Once
	ok    bool
)

func initCodec() {
	once.Do(func() {
		enc, err := tokenizer.Get(tokenizer.Cl100kBase)
		if err != nil {
			return
		}
		codec = enc
		ok = true
	})
}

// Estimate returns an approximate token count for text. It uses cl100k_base
// when the codec loads and falls back to a chars/4 heuristic otherwise.
func Estimate(text string) int {
	if text == "" {
		return 0
	}
	initCodec()
	if !ok || codec == nil {
		return len(text) / 4
	}
	ids, _, err := codec.Encode(text)
	if err != nil {
		return len(text) / 4
	}
	return len(ids)
}

// EstimateMessages counts tokens across an Anthropic, OpenAI chat, or Responses
// payload. It is an estimate: callers must not present it as an exact upstream
// count. Binary/base64 image payloads are counted with a bounded overhead without
// copying or BPE-encoding megabytes of base64 text.
func EstimateMessages(body []byte, protocol string) (int, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return 0, errors.New("invalid JSON payload")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return 0, nil
	}
	if trimmed[0] != '{' {
		return 0, errors.New("JSON payload must be an object")
	}

	s := &jsonTokenScanner{data: trimmed}
	total, messageCount := s.scanRootObject()
	if protocol == "anthropic_messages" || protocol == "" {
		// Per-message framing overhead charged by Anthropic-compatible APIs.
		total += 4 * messageCount
	}
	return total, nil
}

type jsonTokenScanner struct {
	data []byte
	pos  int
}

func (s *jsonTokenScanner) skipWhitespace() {
	for s.pos < len(s.data) {
		switch s.data[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		default:
			return
		}
	}
}

func (s *jsonTokenScanner) readRawString() ([]byte, bool) {
	start := s.pos
	end, hasEscape := scanJSONStringEnd(s.data, start)
	s.pos = end
	if end <= start+1 {
		return nil, false
	}
	return s.data[start+1 : end-1], hasEscape
}

func (s *jsonTokenScanner) decodeString(raw []byte, hasEscape bool) string {
	if len(raw) == 0 {
		return ""
	}
	if !hasEscape {
		return string(raw)
	}
	// Re-include surrounding quotes for json.Unmarshal.
	quoted := s.data[s.pos-len(raw)-2 : s.pos]
	var out string
	if err := json.Unmarshal(quoted, &out); err != nil {
		return string(raw)
	}
	return out
}

func (s *jsonTokenScanner) skipValue() {
	s.skipWhitespace()
	if s.pos >= len(s.data) {
		return
	}
	switch s.data[s.pos] {
	case '"':
		end, _ := scanJSONStringEnd(s.data, s.pos)
		s.pos = end
	case '{':
		s.pos++
		for s.pos < len(s.data) {
			s.skipWhitespace()
			if s.pos >= len(s.data) || s.data[s.pos] == '}' {
				if s.pos < len(s.data) {
					s.pos++
				}
				return
			}
			if s.data[s.pos] == ',' {
				s.pos++
				continue
			}
			_, _ = s.readRawString()
			s.skipWhitespace()
			if s.pos < len(s.data) && s.data[s.pos] == ':' {
				s.pos++
			}
			s.skipValue()
		}
	case '[':
		s.pos++
		for s.pos < len(s.data) {
			s.skipWhitespace()
			if s.pos >= len(s.data) || s.data[s.pos] == ']' {
				if s.pos < len(s.data) {
					s.pos++
				}
				return
			}
			if s.data[s.pos] == ',' {
				s.pos++
				continue
			}
			s.skipValue()
		}
	default:
		for s.pos < len(s.data) {
			switch s.data[s.pos] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				return
			default:
				s.pos++
			}
		}
	}
}

func (s *jsonTokenScanner) scanRootObject() (total int, messageCount int) {
	s.pos++ // skip '{'
	for s.pos < len(s.data) {
		s.skipWhitespace()
		if s.pos >= len(s.data) || s.data[s.pos] == '}' {
			if s.pos < len(s.data) {
				s.pos++
			}
			return total, messageCount
		}
		if s.data[s.pos] == ',' {
			s.pos++
			continue
		}
		keyRaw, keyEsc := s.readRawString()
		s.skipWhitespace()
		if s.pos < len(s.data) && s.data[s.pos] == ':' {
			s.pos++
		}
		s.skipWhitespace()

		switch {
		case !keyEsc && bytes.Equal(keyRaw, []byte("messages")):
			if s.pos < len(s.data) && s.data[s.pos] == '[' {
				sum, count := s.scanArray(false, false)
				total += sum
				messageCount = count
			} else {
				s.skipValue()
			}
		case !keyEsc && (bytes.Equal(keyRaw, []byte("system")) ||
			bytes.Equal(keyRaw, []byte("input")) ||
			bytes.Equal(keyRaw, []byte("instructions")) ||
			bytes.Equal(keyRaw, []byte("tools"))):
			total += s.scanValue(nil, false, false)
		default:
			s.skipValue()
		}
	}
	return total, messageCount
}

func (s *jsonTokenScanner) scanArray(inSource, inImageURL bool) (int, int) {
	s.pos++ // skip '['
	total := 0
	count := 0
	for s.pos < len(s.data) {
		s.skipWhitespace()
		if s.pos >= len(s.data) || s.data[s.pos] == ']' {
			if s.pos < len(s.data) {
				s.pos++
			}
			return total, count
		}
		if s.data[s.pos] == ',' {
			s.pos++
			continue
		}
		total += s.scanValue(nil, inSource, inImageURL)
		count++
	}
	return total, count
}

func (s *jsonTokenScanner) scanObject(inSource, inImageURL bool) int {
	s.pos++ // skip '{'
	total := 0
	for s.pos < len(s.data) {
		s.skipWhitespace()
		if s.pos >= len(s.data) || s.data[s.pos] == '}' {
			if s.pos < len(s.data) {
				s.pos++
			}
			return total
		}
		if s.data[s.pos] == ',' {
			s.pos++
			continue
		}
		keyRaw, keyEsc := s.readRawString()
		s.skipWhitespace()
		if s.pos < len(s.data) && s.data[s.pos] == ':' {
			s.pos++
		}
		s.skipWhitespace()

		var key []byte
		if !keyEsc {
			key = keyRaw
		}
		childInSource := inSource || bytes.Equal(key, []byte("source"))
		childInImageURL := inImageURL || bytes.Equal(key, []byte("image_url"))
		total += s.scanValue(key, childInSource, childInImageURL)
	}
	return total
}

func (s *jsonTokenScanner) scanValue(key []byte, inSource, inImageURL bool) int {
	s.skipWhitespace()
	if s.pos >= len(s.data) {
		return 0
	}
	switch s.data[s.pos] {
	case '"':
		raw, hasEscape := s.readRawString()
		if shouldSkipBinaryString(key, raw, inSource, inImageURL) {
			return binaryPayloadTokenEstimate
		}
		return Estimate(s.decodeString(raw, hasEscape))
	case '{':
		return s.scanObject(inSource, inImageURL)
	case '[':
		sum, _ := s.scanArray(inSource, inImageURL)
		return sum
	default:
		s.skipValue()
		return 0
	}
}

func shouldSkipBinaryString(key, raw []byte, inSource, inImageURL bool) bool {
	if len(raw) == 0 {
		return false
	}
	if isBase64DataURIBytes(raw) {
		return true
	}
	if inSource && bytes.Equal(key, []byte("data")) {
		return true
	}
	if inImageURL && (bytes.Equal(key, []byte("url")) || bytes.Equal(key, []byte("image_url"))) {
		return true
	}
	if bytes.Equal(key, []byte("file_data")) {
		return true
	}
	if bytes.Equal(key, []byte("data")) && len(raw) >= 256 && looksLikeBase64Sample(raw[:256]) {
		return true
	}
	return false
}

func isBase64DataURIBytes(raw []byte) bool {
	if len(raw) < 16 || !hasASCIIPrefixFoldBytes(raw, "data:") {
		return false
	}
	limit := min(len(raw), 128)
	comma := bytes.IndexByte(raw[:limit], ',')
	if comma <= len("data:") {
		return false
	}
	header := raw[len("data:"):comma]
	return containsASCIIFoldBytes(header, ";base64")
}

func looksLikeBase64Sample(sample []byte) bool {
	for _, b := range sample {
		switch {
		case b >= 'A' && b <= 'Z':
		case b >= 'a' && b <= 'z':
		case b >= '0' && b <= '9':
		case b == '+' || b == '/' || b == '=' || b == '-' || b == '_':
		default:
			return false
		}
	}
	return true
}

func hasASCIIPrefixFoldBytes(b []byte, prefix string) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := range len(prefix) {
		a := b[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if a != prefix[i] {
			return false
		}
	}
	return true
}

func containsASCIIFoldBytes(haystack []byte, needle string) bool {
	n := len(needle)
	if n == 0 || len(haystack) < n {
		return false
	}
	for i := 0; i <= len(haystack)-n; i++ {
		if hasASCIIPrefixFoldBytes(haystack[i:], needle) {
			return true
		}
	}
	return false
}

func scanJSONStringEnd(data []byte, start int) (int, bool) {
	i := start + 1
	hasEscape := false
	for i < len(data) {
		rest := data[i:]
		q := bytes.IndexByte(rest, '"')
		if q < 0 {
			return len(data), hasEscape
		}
		bs := bytes.IndexByte(rest[:q], '\\')
		if bs < 0 {
			return i + q + 1, hasEscape
		}
		hasEscape = true
		i += bs + 2
	}
	return len(data), hasEscape
}
