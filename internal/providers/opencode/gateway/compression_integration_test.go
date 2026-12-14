package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/models"
	wire "unified2api/internal/providers/opencode/protocol"
)

func TestGatewayCompressionFilterRunsBeforeTranscodeAndRotationStreams(t *testing.T) {
	t.Run("transcode_anthropic_from_chat_upstream_strips_split_marker", func(t *testing.T) {
		g, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous: false,
			freeOnly:  false,
			zenKeys:   []string{"zen-key-1"},
			prefer:    config.TierZen,
		}, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			chunks := []string{
				"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"[\"}}]}\n\n",
				"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"COMPRESSED:aging\"}}]}\n\n",
				"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\":fullSummary]\\nHello transcoded\"}}]}\n\n",
				"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
				"data: [DONE]\n\n",
			}
			for _, c := range chunks {
				_, _ = io.WriteString(w, c)
			}
		})

		body := `{"model":"` + testDeepSeekFreeModel + `","max_tokens":128,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testGatewayServerKey)
		rec := httptest.NewRecorder()
		g.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		out := rec.Body.String()
		if strings.Contains(out, "[COMPRESSED:") {
			t.Fatalf("compression marker leaked into transcoded Anthropic SSE: %s", out)
		}
		if !strings.Contains(out, "Hello transcoded") {
			t.Fatalf("expected clean transcoded content in Anthropic SSE, got: %s", out)
		}
	})

	t.Run("rotation_stream_strips_split_marker_before_commit", func(t *testing.T) {
		var hits atomic.Int32
		g, _ := newRotationTestGateway(t, []string{"go-key-1"}, func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			chunks := []string{
				"data: {\"id\":\"r1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"[COMPRESSED:\"}}]}\n\n",
				"data: {\"id\":\"r1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"aging:fullSummary]\\nHello rotated\"}}]}\n\n",
				"data: {\"id\":\"r1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
				"data: [DONE]\n\n",
			}
			for _, c := range chunks {
				_, _ = io.WriteString(w, c)
			}
		})
		g.catalog.ReplaceWithCapabilities(
			nil,
			append([]string(nil), config.SOTAModels[:2]...),
			map[config.Tier]map[string]wire.Protocol{
				config.TierGo: {
					config.SOTAModels[0]: wire.Chat,
					config.SOTAModels[1]: wire.Chat,
				},
			},
			nil,
			map[config.Tier]map[string]models.Metadata{},
		)

		rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    "sota-alias",
			"stream":   true,
			"messages": []map[string]any{{"role": "user", "content": "hi"}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		out := rec.Body.String()
		if strings.Contains(out, "[COMPRESSED:") {
			t.Fatalf("compression marker leaked into RotationStream SSE: %s", out)
		}
		if !strings.Contains(out, "Hello rotated") {
			t.Fatalf("expected clean rotated text in SSE, got: %s", out)
		}
		if hits.Load() != 1 {
			t.Fatalf("hits = %d, want 1", hits.Load())
		}
	})
}
