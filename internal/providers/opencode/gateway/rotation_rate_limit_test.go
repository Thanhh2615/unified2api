package gateway

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/models"
	wire "unified2api/internal/providers/opencode/protocol"
	"unified2api/internal/providers/opencode/rotation"
)

func findRotationGroup(snap rotation.Snapshot, id string) *rotation.Group {
	for _, grp := range snap.Groups {
		if grp != nil && grp.ID == id {
			return grp
		}
	}
	return nil
}

func newRotationTestGateway(t *testing.T, goKeys []string, handler http.HandlerFunc) (*Gateway, string) {
	t.Helper()
	g, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
		anonymous: false,
		freeOnly:  false,
		goKeys:    goKeys,
		prefer:    config.TierGo,
	}, handler)

	order := append([]string(nil), config.SOTAModels[:2]...)
	g.cfg.Rotation.SOTA.Alias = "sota-alias"
	g.cfg.Rotation.SOTA.Order = order
	g.cfg.Rotation.FirstOutputSeconds = 5
	g.rotation.Configure(g.cfg.Rotation)

	protoMap := make(map[string]wire.Protocol, len(order))
	for _, m := range order {
		protoMap[m] = wire.Chat
	}
	g.catalog.ReplaceWithCapabilities(
		nil,
		order,
		map[config.Tier]map[string]wire.Protocol{config.TierGo: protoMap},
		nil,
		map[config.Tier]map[string]models.Metadata{},
	)
	g.syncRotation()
	return g, order[0]
}

func TestRotationTriesNextGoKeyBeforePausingModel(t *testing.T) {
	var hits atomic.Int32
	g, primaryModel := newRotationTestGateway(t, []string{"go-key-1", "go-key-2"}, func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "90")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"key 1 rate limited"}}`)
			return
		}
		writeTestSSEOK(w, "key2-success")
	})

	rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
		"model":    "sota-alias",
		"stream":   true,
		"messages": []map[string]any{{"role": "user", "content": "hello rotation"}},
	})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 after failing over to 2nd Go key; body=%s", rec.Code, rec.Body.String())
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}
	grp := findRotationGroup(g.rotation.Snapshot(), "sota")
	if grp == nil {
		t.Fatal("missing sota group in snapshot")
	}
	if until, paused := grp.Paused[primaryModel]; paused && until.After(time.Now()) {
		t.Fatalf("%s must NOT be paused when 2nd Go key succeeded; paused until %v", primaryModel, until)
	}
}

func TestRotationZeroOrPastRetryAfterUsesSafePauseFloor(t *testing.T) {
	cases := []struct {
		name       string
		retryAfter string
	}{
		{name: "zero_seconds", retryAfter: "0"},
		{name: "past_http_date", retryAfter: time.Now().UTC().Add(-5 * time.Minute).Format(http.TimeFormat)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, primaryModel := newRotationTestGateway(t, []string{"go-key-only"}, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", tc.retryAfter)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"message":"quota reached"}}`)
			})

			rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
				"model":    "sota-alias",
				"stream":   true,
				"messages": []map[string]any{{"role": "user", "content": "hello"}},
			})
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 rotation_unavailable; body=%s", rec.Code, rec.Body.String())
			}
			grp := findRotationGroup(g.rotation.Snapshot(), "sota")
			if grp == nil {
				t.Fatal("missing sota group in snapshot")
			}
			until, paused := grp.Paused[primaryModel]
			if !paused || time.Until(until) < 10*time.Second {
				t.Fatalf("%s pause = (paused=%v, remaining=%s), want >= 10s floor (not 0)", primaryModel, paused, time.Until(until))
			}
			if !strings.Contains(rec.Body.String(), "rotation_unavailable") {
				t.Fatalf("unexpected body: %s", rec.Body.String())
			}
		})
	}
}

func TestRotationDoesNotBuffer200SSEStreamBeforeFirstOutput(t *testing.T) {
	g, _ := newRotationTestGateway(t, []string{"go-key-1"}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-stream\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"first\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Hold the stream open past FirstOutputSeconds (1s) before emitting DONE.
		select {
		case <-time.After(1300 * time.Millisecond):
			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-stream\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"-done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		case <-r.Context().Done():
		}
	})
	g.cfg.Rotation.FirstOutputSeconds = 1
	g.rotation.Configure(g.cfg.Rotation)

	rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
		"model":    "sota-alias",
		"stream":   true,
		"messages": []map[string]any{{"role": "user", "content": "slow stream"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (200 SSE must not be buffered by 429 peek); body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "first") || !strings.Contains(rec.Body.String(), "-done") {
		t.Fatalf("unexpected SSE body: %s", rec.Body.String())
	}
}

func TestRotationCapsOrdinaryErrorsAtThreeAndDoesNotRepeatSingleKeyOnNon429Quota(t *testing.T) {
	t.Run("ordinary_500_capped_at_3_even_with_5_go_keys", func(t *testing.T) {
		var modelAHits atomic.Int32
		primaryModel := config.SOTAModels[0]
		g, _ := newRotationTestGateway(t, []string{"gk1", "gk2", "gk3", "gk4", "gk5"}, func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), primaryModel) {
				modelAHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"server error"}}`)
				return
			}
			writeTestSSEOK(w, "model-b-ok")
		})
		g.cfg.Retry.MaxAttempts = 5

		rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    "sota-alias",
			"stream":   true,
			"messages": []map[string]any{{"role": "user", "content": "500 cap"}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 on fallback model; body=%s", rec.Code, rec.Body.String())
		}
		if got := modelAHits.Load(); got != 3 {
			t.Fatalf("primary model ordinary 500 hits = %d, want 3", got)
		}
	})

	t.Run("non_429_quota_error_does_not_repeat_single_key_three_times", func(t *testing.T) {
		var modelAHits atomic.Int32
		primaryModel := config.SOTAModels[0]
		g, _ := newRotationTestGateway(t, []string{"gk-only"}, func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), primaryModel) {
				modelAHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"error":{"message":"insufficient_quota"}}`)
				return
			}
			writeTestSSEOK(w, "model-b-ok")
		})

		rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    "sota-alias",
			"stream":   true,
			"messages": []map[string]any{{"role": "user", "content": "403 quota"}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 on fallback model; body=%s", rec.Code, rec.Body.String())
		}
		if got := modelAHits.Load(); got != 1 {
			t.Fatalf("single-key 403 quota hits = %d, want 1", got)
		}
	})
}
