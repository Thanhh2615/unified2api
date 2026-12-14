package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/search"
	"unified2api/internal/security"
)

type flushingRecorder struct {
	*httptest.ResponseRecorder
	flushes int
}

func newFlushingRecorder() *flushingRecorder {
	return &flushingRecorder{ResponseRecorder: httptest.NewRecorder()}
}

func (f *flushingRecorder) Flush() {
	f.flushes++
	f.ResponseRecorder.Flush()
}

func TestPlaygroundPromptBackwardCompatible(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("X-Unified2API-Provider", "opencode")
		w.Header().Set("X-Request-Id", "req-prompt-1")
		writeAuthJSON(w, http.StatusOK, map[string]any{
			"id":      "chatcmpl-1",
			"choices": []map[string]any{{"message": map[string]string{"content": "hello"}}},
		})
	})

	h := NewPlaygroundHandler(nil, gw)

	// Missing both prompt and messages -> 400
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{"model":"gpt-5"}`))
	badReq.RemoteAddr = "127.0.0.1:50001"
	h.HandleInference(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("empty prompt and messages = %d, want 400", badRec.Code)
	}

	// Standard prompt-only request still works
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
		"provider":"auto",
		"endpoint":"chat",
		"model":"gpt-5",
		"system":"be concise",
		"prompt":"say hi",
		"temperature":0.4,
		"max_tokens":64
	}`))
	req.RemoteAddr = "127.0.0.1:50002"
	h.HandleInference(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("prompt request = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("upstream path = %q, want /v1/chat/completions", gotPath)
	}
	if gotBody["stream"] != false {
		t.Fatalf("stream = %v, want false", gotBody["stream"])
	}
	var resp PlaygroundResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode PlaygroundResponse: %v", err)
	}
	if !resp.OK || resp.HTTPStatus != http.StatusOK || resp.RoutedProvider != "opencode" || resp.RequestID != "req-prompt-1" {
		t.Fatalf("unexpected PlaygroundResponse: %+v", resp)
	}
}

func TestPlaygroundMultiTurnMessagesAndImageURLConversion(t *testing.T) {
	multiTurn := []any{
		map[string]any{"role": "system", "content": "inline system"},
		map[string]any{"role": "user", "content": "turn 1"},
		map[string]any{"role": "assistant", "content": "reply 1"},
		map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "describe these"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,iVBORw0KGgo="}},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/pic.jpg"}},
			},
		},
	}

	t.Run("chat", func(t *testing.T) {
		var gotPath string
		var gotBody map[string]any
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("X-Unified2API-Provider", "opencode")
			writeAuthJSON(w, http.StatusOK, map[string]any{"id": "chat-1"})
		})
		h := NewPlaygroundHandler(nil, gw)
		payload, _ := json.Marshal(map[string]any{
			"endpoint": "chat",
			"model":    "gpt-5",
			"system":   "top system",
			"messages": multiTurn,
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", bytes.NewReader(payload))
		req.RemoteAddr = "127.0.0.1:50101"
		h.HandleInference(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("chat multi-turn = %d: %s", rec.Code, rec.Body.String())
		}
		if gotPath != "/v1/chat/completions" {
			t.Fatalf("path = %q, want /v1/chat/completions", gotPath)
		}
		msgs, ok := gotBody["messages"].([]any)
		if !ok || len(msgs) != 5 {
			t.Fatalf("expected 5 chat messages (top system + 4), got %#v", gotBody["messages"])
		}
	})

	t.Run("messages_anthropic_image_conversion", func(t *testing.T) {
		var gotPath string
		var gotBody map[string]any
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("X-Unified2API-Provider", "claude")
			writeAuthJSON(w, http.StatusOK, map[string]any{"id": "msg-1"})
		})
		h := NewPlaygroundHandler(nil, gw)
		payload, _ := json.Marshal(map[string]any{
			"endpoint": "messages",
			"model":    "claude-sonnet-4-5",
			"system":   "top system",
			"messages": multiTurn,
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", bytes.NewReader(payload))
		req.RemoteAddr = "127.0.0.1:50102"
		h.HandleInference(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("messages multi-turn = %d: %s", rec.Code, rec.Body.String())
		}
		if gotPath != "/v1/messages" {
			t.Fatalf("path = %q, want /v1/messages", gotPath)
		}
		sys, _ := gotBody["system"].(string)
		if !strings.Contains(sys, "top system") || !strings.Contains(sys, "inline system") {
			t.Fatalf("expected hoisted system text, got %q", sys)
		}
		msgs, ok := gotBody["messages"].([]any)
		if !ok || len(msgs) != 3 {
			t.Fatalf("expected 3 non-system anthropic messages, got %#v", gotBody["messages"])
		}
		lastMsg, _ := msgs[2].(map[string]any)
		blocks, ok := lastMsg["content"].([]any)
		if !ok || len(blocks) != 3 {
			t.Fatalf("expected 3 content blocks in last message, got %#v", lastMsg["content"])
		}
		imgBase64, _ := blocks[1].(map[string]any)
		srcBase64, _ := imgBase64["source"].(map[string]any)
		if imgBase64["type"] != "image" || srcBase64["type"] != "base64" || srcBase64["media_type"] != "image/png" || srcBase64["data"] != "iVBORw0KGgo=" {
			t.Fatalf("unexpected converted base64 image block: %#v", imgBase64)
		}
		imgURL, _ := blocks[2].(map[string]any)
		srcURL, _ := imgURL["source"].(map[string]any)
		if imgURL["type"] != "image" || srcURL["type"] != "url" || srcURL["url"] != "https://example.com/pic.jpg" {
			t.Fatalf("unexpected converted url image block: %#v", imgURL)
		}
	})

	t.Run("responses", func(t *testing.T) {
		var gotPath string
		var gotBody map[string]any
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("X-Unified2API-Provider", "opencode")
			writeAuthJSON(w, http.StatusOK, map[string]any{"id": "resp-1"})
		})
		h := NewPlaygroundHandler(nil, gw)
		payload, _ := json.Marshal(map[string]any{
			"endpoint": "responses",
			"model":    "gpt-5",
			"system":   "top system",
			"messages": multiTurn,
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", bytes.NewReader(payload))
		req.RemoteAddr = "127.0.0.1:50103"
		h.HandleInference(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("responses multi-turn = %d: %s", rec.Code, rec.Body.String())
		}
		if gotPath != "/v1/responses" {
			t.Fatalf("path = %q, want /v1/responses", gotPath)
		}
		inst, _ := gotBody["instructions"].(string)
		if !strings.Contains(inst, "top system") || !strings.Contains(inst, "inline system") {
			t.Fatalf("expected instructions to include system prompts, got %q", inst)
		}
		inputItems, ok := gotBody["input"].([]any)
		if !ok || len(inputItems) != 3 {
			t.Fatalf("expected 3 responses input items, got %#v", gotBody["input"])
		}
		lastItem, _ := inputItems[2].(map[string]any)
		content, ok := lastItem["content"].([]any)
		if !ok || len(content) != 3 {
			t.Fatalf("expected 3 content parts in responses last item, got %#v", lastItem["content"])
		}
		imgPart, _ := content[1].(map[string]any)
		if imgPart["type"] != "input_image" || imgPart["image_url"] != "data:image/png;base64,iVBORw0KGgo=" {
			t.Fatalf("unexpected responses image part: %#v", imgPart)
		}
	})
}

func TestPlaygroundSSEStreamingLiveFlush(t *testing.T) {
	var gotStream any
	var gotAccept string
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		gotStream = body["stream"]

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Unified2API-Provider", "opencode")
		w.Header().Set("X-Request-Id", "req-sse-42")
		w.WriteHeader(http.StatusOK)

		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("expected http.Flusher on streaming writer")
			return
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		flusher.Flush()
	})

	h := NewPlaygroundHandler(nil, gw)
	rec := newFlushingRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
		"endpoint":"chat",
		"model":"gpt-5",
		"messages":[{"role":"user","content":"hi"}],
		"stream":true
	}`))
	req.RemoteAddr = "127.0.0.1:50201"
	h.HandleInference(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if gotStream != true {
		t.Fatalf("upstream stream = %v, want true", gotStream)
	}
	if gotAccept != "text/event-stream" {
		t.Fatalf("upstream Accept = %q, want text/event-stream", gotAccept)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("X-Unified2API-Provider") != "opencode" {
		t.Fatalf("X-Unified2API-Provider = %q, want opencode", rec.Header().Get("X-Unified2API-Provider"))
	}
	if rec.Header().Get("X-Request-Id") != "req-sse-42" {
		t.Fatalf("X-Request-Id = %q, want req-sse-42", rec.Header().Get("X-Request-Id"))
	}
	if rec.flushes < 3 {
		t.Fatalf("flushes = %d, want >= 3", rec.flushes)
	}
	if !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("unexpected SSE body: %s", rec.Body.String())
	}
}

func TestPlaygroundStreamNon2xxErrorEnvelope(t *testing.T) {
	t.Run("upstream_json_error", func(t *testing.T) {
		gw := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Unified2API-Provider", "claude")
			w.Header().Set("X-Request-Id", "req-err-1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"code":"upstream_down","message":"provider unreachable"}}`)
		})
		h := NewPlaygroundHandler(nil, gw)
		rec := newFlushingRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
			"endpoint":"chat",
			"model":"claude-sonnet-4-5",
			"prompt":"hello",
			"stream":true
		}`))
		req.RemoteAddr = "127.0.0.1:50301"
		h.HandleInference(rec, req)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("Content-Type = %q, want application/json", rec.Header().Get("Content-Type"))
		}
		if rec.flushes != 0 {
			t.Fatalf("expected 0 flushes on non-2xx error, got %d", rec.flushes)
		}
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode error envelope: %v (%s)", err, rec.Body.String())
		}
		if env.Error.Code != "upstream_down" || env.Error.Message != "provider unreachable" {
			t.Fatalf("unexpected error envelope: %+v", env)
		}
	})

	t.Run("upstream_plain_text_error", func(t *testing.T) {
		gw := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "service unavailable right now", http.StatusServiceUnavailable)
		})
		h := NewPlaygroundHandler(nil, gw)
		rec := newFlushingRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
			"endpoint":"chat",
			"model":"gpt-5",
			"prompt":"hello",
			"stream":true
		}`))
		req.RemoteAddr = "127.0.0.1:50302"
		h.HandleInference(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode error envelope: %v (%s)", err, rec.Body.String())
		}
		if env.Error.Code == "" || !strings.Contains(env.Error.Message, "service unavailable right now") {
			t.Fatalf("unexpected plain-text wrapped error envelope: %+v", env)
		}
	})
}

func TestPlaygroundBodyLimit12MiB(t *testing.T) {
	gw := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeAuthJSON(w, http.StatusOK, map[string]any{"id": "ok-big"})
	})
	h := NewPlaygroundHandler(nil, gw)

	// 2 MiB payload (> old 1 MiB limit, < new 12 MiB limit) must succeed.
	mediumPayload := `{"model":"gpt-5","prompt":"` + strings.Repeat("a", 2<<20) + `"}`
	okRec := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(mediumPayload))
	okReq.RemoteAddr = "127.0.0.1:50401"
	h.HandleInference(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("2 MiB payload status = %d, want 200: %s", okRec.Code, okRec.Body.String())
	}

	// >12 MiB payload must return 413 with "Playground payload exceeds 12 MiB."
	oversized := `{"model":"gpt-5","prompt":"` + strings.Repeat("a", (12<<20)+1024) + `"}`
	bigRec := httptest.NewRecorder()
	bigReq := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(oversized))
	bigReq.RemoteAddr = "127.0.0.1:50402"
	h.HandleInference(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf(">12 MiB payload status = %d, want 413: %s", bigRec.Code, bigRec.Body.String())
	}
	if !strings.Contains(bigRec.Body.String(), "Playground payload exceeds 12 MiB.") {
		t.Fatalf("expected 12 MiB error message, got: %s", bigRec.Body.String())
	}
}

func TestPlaygroundToolCallResolutionStreamAndNonStream(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	rootCfg := RootConfig{
		Hub: HubConfig{
			Search: SearchConfig{
				Enabled:    true,
				Order:      []string{"gemini"},
				TimeoutSec: 5,
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"gemini": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	if _, err := SaveInitialConfig(cfgPath, rootCfg, nil); err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	store, err := NewConfigStore(cfgPath, security.NewRedactor())
	if err != nil {
		t.Fatalf("NewConfigStore: %v", err)
	}
	reg := NewRegistry()
	if err := reg.Register(&mockSearchProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "gemini", name: "gemini", enabled: true, maxBodyBytes: 4096},
		results: []search.Result{
			{
				Title:   "Official PM Result",
				URL:     "https://example.com/pm",
				Snippet: "Current verified leader snippet.",
			},
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	searchSvc := NewSearchService(store, reg)

	t.Run("non_stream_executes_websearch_and_continues_to_final_answer", func(t *testing.T) {
		round := 0
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			round++
			w.Header().Set("X-Unified2API-Provider", "opencode")
			raw, _ := io.ReadAll(r.Body)
			if round == 1 {
				writeAuthJSON(w, http.StatusOK, map[string]any{
					"id": "chat-r1",
					"choices": []map[string]any{{
						"index":         0,
						"finish_reason": "tool_calls",
						"message": map[string]any{
							"role":              "assistant",
							"reasoning_content": "[redacted thinking]",
							"content":           "Let me look that up.",
							"tool_calls": []map[string]any{{
								"id":   "call_ws_1",
								"type": "function",
								"function": map[string]any{
									"name":      "websearch",
									"arguments": `{"query":"current leader"}`,
								},
							}},
						},
					}},
				})
				return
			}
			bodyText := string(raw)
			if !strings.Contains(bodyText, "Official PM Result") {
				t.Fatalf("expected round 2 request to carry search result, got: %s", bodyText)
			}
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"id": "chat-r2",
				"choices": []map[string]any{{
					"index":         0,
					"finish_reason": "stop",
					"message": map[string]any{
						"role":    "assistant",
						"content": "Verified answer from search.",
					},
				}},
			})
		})

		h := NewPlaygroundHandlerWithExtras(reg, gw, GatewayExtras{Search: searchSvc})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
			"provider":"auto",
			"endpoint":"chat",
			"model":"muse-ember-1.1-free",
			"prompt":"who is pm",
			"stream":false
		}`))
		req.RemoteAddr = "127.0.0.1:50501"
		h.HandleInference(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var out PlaygroundResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if round != 2 {
			t.Fatalf("expected 2 gateway rounds (tool call + answer), got %d", round)
		}
		if len(out.ToolCalls) != 1 || out.ToolCalls[0].Name != "websearch" || out.ToolCalls[0].Status != "ok" {
			t.Fatalf("unexpected tool_calls trace: %+v", out.ToolCalls)
		}
		respBytes, _ := json.Marshal(out.Response)
		if !strings.Contains(string(respBytes), "Verified answer from search.") {
			t.Fatalf("expected final resolved answer, got %s", string(respBytes))
		}
	})

	t.Run("stream_resolves_tool_call_when_search_unavailable_without_premature_done", func(t *testing.T) {
		round := 0
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			round++
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Unified2API-Provider", "opencode")
			raw, _ := io.ReadAll(r.Body)
			if round == 1 {
				_, _ = io.WriteString(w, "data: {\"id\":\"chat-s1\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"[redacted thinking]\"}}]}\n\n")
				_, _ = io.WriteString(w, "data: {\"id\":\"chat-s1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Checking sources.\"}}]}\n\n")
				_, _ = io.WriteString(w, "data: {\"id\":\"chat-s1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"websearch\",\"arguments\":\"{\\\"query\\\":\\\"pm\\\"}\"}}]}}]}\n\n")
				_, _ = io.WriteString(w, "data: {\"id\":\"chat-s1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			if !strings.Contains(string(raw), "unavailable") {
				t.Fatalf("expected unavailable notice in round 2 tool message, got %s", string(raw))
			}
			_, _ = io.WriteString(w, "data: {\"id\":\"chat-s2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Direct answer.\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		})

		h := NewPlaygroundHandler(nil, gw)
		rec := newFlushingRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
			"provider":"opencode",
			"endpoint":"chat",
			"model":"muse-ember-1.1-free",
			"prompt":"who is pm",
			"stream":true
		}`))
		req.RemoteAddr = "127.0.0.1:50502"
		h.HandleInference(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("stream status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if round != 2 {
			t.Fatalf("expected 2 SSE rounds, got %d", round)
		}
		sse := rec.Body.String()
		if strings.Count(sse, "data: [DONE]") != 1 {
			t.Fatalf("expected exactly 1 final [DONE], got %q", sse)
		}
		if !strings.Contains(sse, "event: playground_tool") || !strings.Contains(sse, "Direct answer.") {
			t.Fatalf("expected playground_tool event and final answer in SSE, got %q", sse)
		}
	})
}

func TestPlaygroundAccountPinIsContextOnly(t *testing.T) {
	var gotPin string
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPin = GatewayAccountPinFromContext(r.Context())
		writeAuthJSON(w, http.StatusOK, map[string]any{"choices": []any{}})
	})
	h := NewPlaygroundHandler(nil, gw)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{"provider":"chatgpt","endpoint":"chat","model":"gpt","prompt":"hello","account_id":"account-one"}`))
	h.HandleInference(rec, req)
	if rec.Code != http.StatusOK || gotPin != "account-one" {
		t.Fatalf("status=%d pin=%q body=%s", rec.Code, gotPin, rec.Body.String())
	}
}

func TestAccountPinDoesNotPermitAutoOrUnsupportedProvider(t *testing.T) {
	calls := 0
	h := NewPlaygroundHandler(nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	for _, provider := range []string{"auto", "gemini", "openrouter"} {
		rec := httptest.NewRecorder()
		body := `{"provider":"` + provider + `","endpoint":"chat","model":"gpt","prompt":"hello","account_id":"one"}`
		h.HandleInference(rec, httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("provider %s: status=%d", provider, rec.Code)
		}
	}
	if calls != 0 {
		t.Fatal("unsupported pin reached gateway")
	}
}

func TestPlaygroundSingleTurnMessagesToolContinuationPreservesUserPrompt(t *testing.T) {
	var roundBodies []map[string]any
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("decode gateway body: %v", err)
		}
		roundBodies = append(roundBodies, body)
		w.Header().Set("X-Unified2API-Provider", "claude")
		if len(roundBodies) == 1 {
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"id": "msg_1",
				"content": []map[string]any{
					{"type": "text", "text": "Looking up weather."},
					{"type": "tool_use", "id": "toolu_1", "name": "web_search", "input": map[string]any{"query": "hanoi weather"}},
				},
			})
			return
		}
		writeAuthJSON(w, http.StatusOK, map[string]any{
			"id":      "msg_2",
			"content": []map[string]any{{"type": "text", "text": "Sunny 28C."}},
		})
	})

	h := NewPlaygroundHandler(nil, gw)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
		"provider":"claude",
		"endpoint":"messages",
		"model":"claude-sonnet-4-5",
		"prompt":"what is the weather in hanoi?",
		"stream":false
	}`))
	req.RemoteAddr = "127.0.0.1:50601"
	h.HandleInference(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(roundBodies) != 2 {
		t.Fatalf("rounds = %d, want 2", len(roundBodies))
	}
	msgs, ok := roundBodies[1]["messages"].([]any)
	if !ok || len(msgs) != 3 {
		t.Fatalf("round 2 messages = %#v, want 3 messages [user, assistant, user]", roundBodies[1]["messages"])
	}
	firstMsg, _ := msgs[0].(map[string]any)
	if firstMsg["role"] != "user" || firstMsg["content"] != "what is the weather in hanoi?" {
		t.Fatalf("round 2 messages[0] = %#v, want original user prompt", firstMsg)
	}
	secondMsg, _ := msgs[1].(map[string]any)
	if secondMsg["role"] != "assistant" {
		t.Fatalf("round 2 messages[1].role = %v, want assistant", secondMsg["role"])
	}
	thirdMsg, _ := msgs[2].(map[string]any)
	if thirdMsg["role"] != "user" {
		t.Fatalf("round 2 messages[2].role = %v, want user (tool_result)", thirdMsg["role"])
	}
}

func TestAppendToolTurnHandlesTypedMessageSlices(t *testing.T) {
	payload := map[string]any{
		"messages": []map[string]any{{"role": "user", "content": "initial"}},
	}
	appendToolTurn("messages", payload, "calling tool", []playgroundToolCall{{ID: "t1", Name: "web_search", Arguments: `{"query":"go"}`}}, []playgroundToolExecResult{{Output: `{"ok":true}`}})
	msgs, ok := payload["messages"].([]any)
	if !ok || len(msgs) != 3 {
		t.Fatalf("messages = %#v, want 3 entries", payload["messages"])
	}
	first, _ := msgs[0].(map[string]any)
	if first["role"] != "user" || first["content"] != "initial" {
		t.Fatalf("first message lost: %#v", first)
	}
}

func TestPlaygroundSSERelaySplitCRLFAndBufferCap(t *testing.T) {
	t.Run("split_cr_lf_flushes_immediately_before_eof", func(t *testing.T) {
		rec := newFlushingRecorder()
		relay := newPlaygroundSSERelay(rec, "chat", "opencode", false)
		// Split \r\n\r\n across chunk boundaries: "\r" then "\n\r" then "\n"
		if _, err := relay.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\r")); err != nil {
			t.Fatalf("write 1: %v", err)
		}
		if _, err := relay.Write([]byte("\n\r")); err != nil {
			t.Fatalf("write 2: %v", err)
		}
		if _, err := relay.Write([]byte("\n")); err != nil {
			t.Fatalf("write 3: %v", err)
		}
		// Must have already flushed the SSE frame live BEFORE FinalizeInput!
		if !strings.Contains(rec.Body.String(), `"content":"hi"`) || rec.flushes == 0 {
			t.Fatalf("expected live flush on split CRLF boundary, flushes=%d body=%q", rec.flushes, rec.Body.String())
		}
	})

	t.Run("sse_buffer_cap_rejects_unbounded_frame", func(t *testing.T) {
		rec := newFlushingRecorder()
		relay := newPlaygroundSSERelay(rec, "chat", "opencode", false)
		relay.maxSSEBufBytes = 256
		chunk := bytes.Repeat([]byte("a"), 100)
		var gotErr error
		for i := 0; i < 5; i++ {
			if _, err := relay.Write(chunk); err != nil {
				gotErr = err
				break
			}
		}
		if gotErr == nil {
			t.Fatal("expected error when SSE frame exceeds maxSSEBufBytes")
		}
	})

	t.Run("memory_writer_cap_bounds_response", func(t *testing.T) {
		mw := newMemoryWriterWithLimit(64)
		if _, err := mw.Write(bytes.Repeat([]byte("x"), 40)); err != nil {
			t.Fatalf("first write unexpected error: %v", err)
		}
		if _, err := mw.Write(bytes.Repeat([]byte("y"), 40)); err == nil {
			t.Fatal("expected error when memoryWriter exceeds limit")
		}
		if mw.buf.Len() > 64 {
			t.Fatalf("memoryWriter buffered %d bytes, want <= 64", mw.buf.Len())
		}
	})
}

func TestPlaygroundStreamEmptyContinuationEmitsErrorEvent(t *testing.T) {
	round := 0
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round++
		if round == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"websearch\",\"arguments\":\"{\\\"query\\\":\\\"test\\\"}\"}}]}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		// Round 2 returns without writing headers or body.
	})

	h := NewPlaygroundHandler(nil, gw)
	rec := newFlushingRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", strings.NewReader(`{
		"provider":"opencode",
		"endpoint":"chat",
		"model":"gpt-5",
		"prompt":"hello",
		"stream":true
	}`))
	req.RemoteAddr = "127.0.0.1:50602"
	h.HandleInference(rec, req)
	if round != 2 {
		t.Fatalf("rounds = %d, want 2", round)
	}
	if !strings.Contains(rec.Body.String(), "event: error") || !strings.Contains(rec.Body.String(), "Empty response from gateway.") {
		t.Fatalf("expected SSE error event on empty round>0 continuation, got %q", rec.Body.String())
	}
}

func TestPendingToolCallsSortsChatIndexNumerically(t *testing.T) {
	rec := newFlushingRecorder()
	relay := newPlaygroundSSERelay(rec, "chat", "opencode", false)
	for _, idx := range []int{10, 2, 0, 11, 1} {
		frame, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index": idx,
						"id":    "call_" + string(rune('a'+idx)),
						"type":  "function",
						"function": map[string]any{
							"name":      "web_search",
							"arguments": `{"query":"q"}`,
						},
					}},
				},
			}},
		})
		if _, err := relay.Write([]byte("data: " + string(frame) + "\n\n")); err != nil {
			t.Fatalf("write idx %d: %v", idx, err)
		}
	}
	if _, err := relay.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")); err != nil {
		t.Fatal(err)
	}
	calls := relay.PendingToolCalls()
	if len(calls) != 5 {
		t.Fatalf("len(calls) = %d, want 5", len(calls))
	}
	wantIDs := []string{"call_a", "call_b", "call_c", "call_k", "call_l"}
	for i, want := range wantIDs {
		if calls[i].ID != want {
			t.Fatalf("calls[%d].ID = %q, want %q (full order: %+v)", i, calls[i].ID, want, calls)
		}
	}
}
