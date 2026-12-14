// Package openrouter integrates OpenRouter's free-tier gateway, key/credits probe,
// and OAuth PKCE onboarding into unified2api.
package openrouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"unified2api/internal/freekit"
	"unified2api/internal/security"
)

const (
	DocsURL        = "https://openrouter.ai/docs/api/reference/limits"
	GetKeyURL      = "https://openrouter.ai/settings/keys"
	defaultReferer = "https://github.com/unified2api"
	defaultTitle   = "unified2api"
)

// Executor implements freekit.UpstreamExecutor for OpenRouter.
type Executor struct {
	redactor *security.Redactor

	mu     sync.RWMutex
	attrFn func() (referer, title string)
}

// NewExecutor constructs an OpenRouter upstream executor.
func NewExecutor(redactor *security.Redactor) *Executor {
	return &Executor{redactor: redactor}
}

func (e *Executor) setAttributionFunc(fn func() (string, string)) {
	e.mu.Lock()
	e.attrFn = fn
	e.mu.Unlock()
}

func (e *Executor) ProviderID() string {
	return freekit.ProviderOpenRouter
}

func (e *Executor) attributionHeaders(apiKey string) http.Header {
	e.mu.RLock()
	fn := e.attrFn
	e.mu.RUnlock()

	referer, title := defaultReferer, defaultTitle
	if fn != nil {
		r, t := fn()
		if strings.TrimSpace(r) != "" {
			referer = strings.TrimSpace(r)
		}
		if strings.TrimSpace(t) != "" {
			title = strings.TrimSpace(t)
		}
	}

	h := http.Header{}
	h.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	h.Set("HTTP-Referer", referer)
	h.Set("X-Title", title)
	return h
}

// Send injects OpenRouter attribution headers, strips invalid regex patterns in tool schemas,
// and dispatches to /chat/completions.
func (e *Executor) Send(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig, req *freekit.ChatRequest) (*freekit.SendResult, error) {
	payload, err := freekit.BuildOpenAIChatPayload(req)
	if err != nil {
		return nil, err
	}
	sanitizeToolPatterns(payload)

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/chat/completions"
	headers := e.attributionHeaders(key.APIKey)
	return freekit.SendOpenAIChat(ctx, client, endpoint, headers, body, freekit.ProviderOpenRouter, req.Model, req.Stream, e.redactor)
}

// FetchModels retrieves OpenRouter models and flags :free / zero-priced models.
// FetchModels fetches the catalog and keeps only chat entries. The free filter is
// a pricing predicate, not a keep predicate: paid models stay in the catalog with
// Free=false so explicit routing still resolves, while FreeOnly hides them in the
// default view. Non-text output models (music, speech, images) are dropped.
func (e *Executor) FetchModels(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig) ([]freekit.ModelEntry, error) {
	modelsURL := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/models"
	headers := e.attributionHeaders(key.APIKey)
	return freekit.FetchOpenAIModelsFiltered(ctx, client, modelsURL, headers, freekit.ProviderOpenRouter, e.redactor, isOpenRouterModelFree, keepOpenRouterChatModel)
}

// ValidateKey probes GET /key and GET /credits to verify key validity and compute RPD tier.
func (e *Executor) ValidateKey(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig) freekit.KeyTestResult {
	start := time.Now()
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	headers := e.attributionHeaders(key.APIKey)

	keyReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/key", nil)
	if err != nil {
		return freekit.KeyTestResult{OK: false, LatencyMS: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	for k, vals := range headers {
		for _, v := range vals {
			keyReq.Header.Set(k, v)
		}
	}

	keyResp, err := freekit.DoRequestAndPeek(ctx, client, keyReq, freekit.ProviderOpenRouter, false, e.redactor, time.Minute)
	if err != nil {
		status := 0
		var uce *freekit.UpstreamCallError
		if errors.As(err, &uce) && uce.Sanitized != nil {
			status = uce.Sanitized.StatusCode
		}
		return freekit.KeyTestResult{
			OK:        false,
			Status:    status,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     freekit.SanitizeLogText(strings.ReplaceAll(err.Error(), key.APIKey, "***"), e.redactor),
		}
	}
	keyBody, _ := io.ReadAll(io.LimitReader(keyResp.Body, 1<<20))
	keyResp.Body.Close()

	isFreeTier := gjson.GetBytes(keyBody, "data.is_free_tier").Bool()
	dailyCap := 50
	var creditsPtr *float64

	creditsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/credits", nil)
	if err == nil {
		for k, vals := range headers {
			for _, v := range vals {
				creditsReq.Header.Set(k, v)
			}
		}
		creditsResp, credErr := freekit.DoRequestAndPeek(ctx, client, creditsReq, freekit.ProviderOpenRouter, false, e.redactor, time.Minute)
		if credErr == nil {
			credBody, _ := io.ReadAll(io.LimitReader(creditsResp.Body, 1<<20))
			creditsResp.Body.Close()
			totalCredits := gjson.GetBytes(credBody, "data.total_credits").Float()
			totalUsage := gjson.GetBytes(credBody, "data.total_usage").Float()
			remaining := totalCredits - totalUsage
			if remaining < 0 {
				remaining = 0
			}
			creditsPtr = &remaining
			if totalCredits >= 10.0 {
				dailyCap = 1000
			}
		}
	}

	if dailyCap == 50 && !isFreeTier && creditsPtr == nil {
		// /key reported non-free tier when /credits wasn't readable; keep conservative 50 unless confirmed >= $10.
	}
	tierInfo := fmt.Sprintf("free-tier (%d RPD)", dailyCap)
	if dailyCap >= 1000 {
		tierInfo = fmt.Sprintf("paid-credits (%d RPD)", dailyCap)
	}

	return freekit.KeyTestResult{
		OK:        true,
		Status:    http.StatusOK,
		LatencyMS: time.Since(start).Milliseconds(),
		TierInfo:  tierInfo,
		Credits:   creditsPtr,
		DailyCap:  dailyCap,
	}
}

func isOpenRouterModelFree(item gjson.Result) bool {
	id := strings.TrimSpace(item.Get("id").String())
	if id == "openrouter/free" || strings.HasSuffix(id, ":free") {
		return true
	}
	promptStr := strings.TrimSpace(item.Get("pricing.prompt").String())
	compStr := strings.TrimSpace(item.Get("pricing.completion").String())
	if promptStr == "" || compStr == "" {
		return false
	}
	p, errP := strconv.ParseFloat(promptStr, 64)
	c, errC := strconv.ParseFloat(compStr, 64)
	return errP == nil && errC == nil && p == 0 && c == 0
}

// keepOpenRouterChatModel drops models whose output is not plain text (music,
// image, video, embeddings). Missing architecture metadata is kept so a sparse
// upstream payload never hides a usable chat model.
func keepOpenRouterChatModel(item gjson.Result) bool {
	if outputs := item.Get("architecture.output_modalities"); outputs.Exists() {
		for _, modality := range outputs.Array() {
			switch strings.ToLower(strings.TrimSpace(modality.String())) {
			case "", "text":
				continue
			default:
				return false
			}
		}
		return true
	}
	modality := strings.ToLower(strings.TrimSpace(item.Get("architecture.modality").String()))
	if idx := strings.Index(modality, "->"); idx >= 0 {
		for _, part := range strings.Split(modality[idx+2:], "+") {
			switch strings.TrimSpace(part) {
			case "", "text":
				continue
			default:
				return false
			}
		}
	}
	return true
}

func sanitizeToolPatterns(payload map[string]any) {
	tools, ok := payload["tools"].([]any)
	if !ok {
		return
	}
	for _, item := range tools {
		toolMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fn, ok := toolMap["function"].(map[string]any)
		if ok {
			if params, exists := fn["parameters"]; exists {
				stripInvalidRegexRecursive(params)
			}
		}
		if params, exists := toolMap["parameters"]; exists {
			stripInvalidRegexRecursive(params)
		}
	}
}

func stripInvalidRegexRecursive(node any) {
	switch typed := node.(type) {
	case map[string]any:
		if pat, ok := typed["pattern"].(string); ok {
			if _, err := regexp.Compile(pat); err != nil {
				delete(typed, "pattern")
			}
		}
		for _, v := range typed {
			stripInvalidRegexRecursive(v)
		}
	case []any:
		for _, item := range typed {
			stripInvalidRegexRecursive(item)
		}
	}
}
