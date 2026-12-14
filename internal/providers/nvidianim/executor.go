// Package nvidianim integrates NVIDIA NIM's OpenAI-compatible API into unified2api
// with strict payload hygiene, deterministic 9-char tool_call IDs, and max_tokens clamping.
package nvidianim

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/tidwall/gjson"

	"unified2api/internal/freekit"
	"unified2api/internal/security"
)

const (
	DocsURL             = "https://docs.api.nvidia.com/nim/reference/llm-apis"
	GetKeyURL           = "https://build.nvidia.com/settings/api-keys"
	defaultMaxOutputCap = 16384
	base62Alphabet      = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// Executor implements freekit.UpstreamExecutor for NVIDIA NIM.
type Executor struct {
	redactor *security.Redactor

	mu           sync.RWMutex
	maxOutLookup func(model string) int
}

// NewExecutor constructs an NVIDIA NIM upstream executor.
func NewExecutor(redactor *security.Redactor) *Executor {
	return &Executor{redactor: redactor}
}

func (e *Executor) setMaxOutLookup(fn func(model string) int) {
	e.mu.Lock()
	e.maxOutLookup = fn
	e.mu.Unlock()
}

func (e *Executor) ProviderID() string {
	return freekit.ProviderNvidiaNIM
}

// Send strips unsupported fields, normalizes tool_call IDs to 9 alphanumeric chars,
// clamps max_tokens to the model ceiling, and dispatches to /chat/completions.
func (e *Executor) Send(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig, req *freekit.ChatRequest) (*freekit.SendResult, error) {
	payload, err := freekit.BuildOpenAIChatPayload(req)
	if err != nil {
		return nil, err
	}

	e.sanitizePayload(payload, req.Model)

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/chat/completions"
	headers := http.Header{
		"Authorization": []string{"Bearer " + strings.TrimSpace(key.APIKey)},
	}
	return freekit.SendOpenAIChat(ctx, client, endpoint, headers, body, freekit.ProviderNvidiaNIM, req.Model, req.Stream, e.redactor)
}

// FetchModels fetches available NVIDIA NIM models from GET /models, keeping only
// chat models. The endpoint also publishes embeddings, rerankers, OCR/parsing and
// diffusion models; an explicit exposed_models override still resolves through
// CatalogStore.ResolveModel even when the model is absent from the catalog.
func (e *Executor) FetchModels(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig) ([]freekit.ModelEntry, error) {
	modelsURL := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/models"
	headers := http.Header{
		"Authorization": []string{"Bearer " + strings.TrimSpace(key.APIKey)},
	}
	return freekit.FetchOpenAIModelsFiltered(ctx, client, modelsURL, headers, freekit.ProviderNvidiaNIM, e.redactor, nil, keepNvidiaChatModel)
}

// nvidiaNonChatMarkers lists the substrings that identify non-chat NIM models.
// Safety classifiers (Nemoguard, content-safety) and PII extractors are included
// because they return verdicts or entities, not assistant turns.
var nvidiaNonChatMarkers = []string{
	"embed", "rerank", "clip", "detector", "ocr", "ocdr", "parse", "deplot",
	"stable-diffusion", "sdxl", "flux", "corrdiff", "fourcastnet",
	"alphafold", "boltz", "evo2", "esm", "guard", "safety", "pii",
}

func keepNvidiaChatModel(item gjson.Result) bool {
	id := strings.ToLower(strings.TrimSpace(item.Get("id").String()))
	for _, marker := range nvidiaNonChatMarkers {
		if strings.Contains(id, marker) {
			return false
		}
	}
	return true
}

func (e *Executor) maxTokensCeiling(model string) int {
	e.mu.RLock()
	fn := e.maxOutLookup
	e.mu.RUnlock()
	if fn != nil {
		if capVal := fn(model); capVal > 0 {
			return capVal
		}
	}
	lower := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(lower, "llama-3.3-70b") {
		return 8192
	}
	return defaultMaxOutputCap
}

func (e *Executor) sanitizePayload(payload map[string]any, model string) {
	delete(payload, "client_metadata")
	delete(payload, "prompt_cache_key")

	ceiling := e.maxTokensCeiling(model)
	clampJSONIntField(payload, "max_tokens", ceiling)
	clampJSONIntField(payload, "max_completion_tokens", ceiling)

	msgs, ok := payload["messages"].([]any)
	if !ok {
		return
	}
	for _, rawMsg := range msgs {
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		if tcID, ok := msg["tool_call_id"].(string); ok && strings.TrimSpace(tcID) != "" {
			msg["tool_call_id"] = normalizeToolCallID(tcID)
		}
		if tcs, ok := msg["tool_calls"].([]any); ok {
			for _, rawTC := range tcs {
				tc, ok := rawTC.(map[string]any)
				if !ok {
					continue
				}
				if id, ok := tc["id"].(string); ok && strings.TrimSpace(id) != "" {
					tc["id"] = normalizeToolCallID(id)
				}
			}
		}
	}
}

func clampJSONIntField(m map[string]any, key string, ceiling int) {
	if ceiling <= 0 {
		return
	}
	raw, exists := m[key]
	if !exists || raw == nil {
		return
	}
	val, ok := raw.(float64)
	if !ok {
		return
	}
	if int(val) > ceiling {
		m[key] = ceiling
	} else if val <= 0 {
		delete(m, key)
	}
}

func isAlnum9(s string) bool {
	if len(s) != 9 {
		return false
	}
	for i := 0; i < 9; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

// normalizeToolCallID converts any non-conforming tool call ID deterministically
// to a 9-character ASCII alphanumeric ID required by NVIDIA NIM Mistral/Llama templates.
func normalizeToolCallID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isAlnum9(trimmed) {
		return trimmed
	}
	sum := sha256.Sum256([]byte(trimmed))
	var out [9]byte
	for i := 0; i < 9; i++ {
		out[i] = base62Alphabet[int(sum[i])%len(base62Alphabet)]
	}
	return string(out[:])
}
