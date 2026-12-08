package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
