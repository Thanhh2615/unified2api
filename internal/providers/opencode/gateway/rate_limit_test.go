package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/models"
	wire "unified2api/internal/providers/opencode/protocol"
	"unified2api/internal/providers/opencode/telemetry"
)

const testDeepSeekFreeModel = "deepseek-v4.1-flash-free"
const testGatewayServerKey = "sk-test-local-gateway"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type rateLimitTestOpts struct {
	anonymous     bool
	freeOnly      bool
	zenKeys       []string
	goKeys        []string
	prefer        config.Tier
	proxies       []string
	backoff       *config.AnonymousBackoffConfig
	blacklistPath string
}

func newRateLimitTestGateway(t *testing.T, opts rateLimitTestOpts, handler http.HandlerFunc) (*Gateway, *proxyBlacklistStore) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)

	cfg := config.DefaultConfig()
	cfg.Anonymous = opts.anonymous
	cfg.KeysDirect = false
	cfg.Models.FreeOnly = opts.freeOnly
	cfg.Models.AnonymousBackoff = opts.backoff
	cfg.Prefer = opts.prefer
	if cfg.Prefer == "" {
		cfg.Prefer = config.TierGo
	}
	cfg.ServerKeys = []string{testGatewayServerKey}
	cfg.ZenKeys = opts.zenKeys
	cfg.GoKeys = opts.goKeys
	cfg.Proxies = opts.proxies
	if len(cfg.Proxies) == 0 {
		cfg.Proxies = []string{"http://127.0.0.1:18081", "http://127.0.0.2:18082"}
	}
	cfg.Upstream = config.UpstreamConfig{
		Zen:       upstream.URL + "/zen",
		Go:        upstream.URL + "/zen/go",
		Anonymous: upstream.URL + "/inference",
	}
	cfg.Retry.MaxAttempts = 4
	cfg.Retry.TimeoutSeconds = 5
	cfg.Performance.FirstEventTimeoutSeconds = 2
	cfg.Performance.FailureCooldownSeconds = 1

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	g, err := New(cfg, logger, telemetry.Monitor(), nil)
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	store := newProxyBlacklistStore(opts.blacklistPath, time.UTC, logger)
	g.anonymous.AttachBlacklist(store, time.UTC)

	g.catalog.ReplaceWithCapabilities(
		[]string{testDeepSeekFreeModel},
		[]string{testDeepSeekFreeModel},
		map[config.Tier]map[string]wire.Protocol{
			config.TierZen: {testDeepSeekFreeModel: wire.Chat},
			config.TierGo:  {testDeepSeekFreeModel: wire.Chat},
		},
		nil,
		map[config.Tier]map[string]models.Metadata{},
	)

	loopback := upstream.Client().Transport
	for _, p := range g.transports.items {
		proxyName := p.name
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.Header.Set("X-Test-Proxy", proxyName)
			return loopback.RoundTrip(cloned)
		})
		p.client.Transport = rt
		p.bun.Transport = rt
	}
	return g, store
}

func doChatGatewayRequest(t *testing.T, handler http.Handler, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testGatewayServerKey)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func writeTestSSEOK(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-ok\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\""+content+"\"}}]}\n\n"+
		"data: {\"id\":\"chatcmpl-ok\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
		"data: [DONE]\n\n")
}

func TestAnonymousRateLimitFailoverDailyBlacklistAndFailFast(t *testing.T) {
	t.Run("proxy1_429_fails_over_to_clean_proxy2_and_persists_daily_blacklist", func(t *testing.T) {
		blPath := filepath.Join(t.TempDir(), "bl.json")
		var anonHits atomic.Int32
		var firstProxy atomic.Value
		g, store := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous:     true,
			freeOnly:      true,
			blacklistPath: blPath,
		}, func(w http.ResponseWriter, r *http.Request) {
			anonHits.Add(1)
			p := r.Header.Get("X-Test-Proxy")
			firstProxy.CompareAndSwap(nil, p)
			if p == firstProxy.Load().(string) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"type":"FreeUsageLimitError","message":"Free usage limit reached for today"}}`)
				return
			}
			writeTestSSEOK(w, "from-clean-proxy")
		})

		// Request 1: hits proxy1 (429 daily) -> fails over to proxy2 (200).
		rec1 := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"stream":   true,
			"messages": []map[string]any{{"role": "user", "content": "turn 1"}},
		})
		if rec1.Code != http.StatusOK {
			t.Fatalf("req1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
		}
		if anonHits.Load() != 2 {
			t.Fatalf("req1 anonHits = %d, want 2 (failover from 429 proxy to clean proxy)", anonHits.Load())
		}
		if entries := store.Entries(time.Now().UTC()); len(entries) != 1 {
			t.Fatalf("persisted blacklist entries = %d, want 1", len(entries))
		}

		// Request 2: proxy1 is daily-blacklisted, so only 1 upstream call goes straight to proxy2.
		rec2 := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"stream":   true,
			"messages": []map[string]any{{"role": "user", "content": "turn 2"}},
		})
		if rec2.Code != http.StatusOK {
			t.Fatalf("req2 status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
		}
		if anonHits.Load() != 3 {
			t.Fatalf("after req2 anonHits = %d, want 3 (proxy1 must never be retried today)", anonHits.Load())
		}
	})

	t.Run("all_proxies_blacklisted_fails_fast_with_zero_upstream_calls_and_falls_through_to_keys", func(t *testing.T) {
		var anonHits, goHits, zenHits atomic.Int32
		g, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous: true,
			freeOnly:  true,
			goKeys:    []string{"go-test-key"},
			zenKeys:   []string{"zen-test-key"},
			prefer:    config.TierGo,
			backoff:   &config.AnonymousBackoffConfig{Threshold: 2, BaseHours: 1, MaxHours: 24},
		}, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasPrefix(r.URL.Path, "/inference"):
				anonHits.Add(1)
				w.Header().Set("Retry-After", "3600")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"message":"all exits limited"}}`)
			case strings.HasPrefix(r.URL.Path, "/zen/go"):
				goHits.Add(1)
				writeTestSSEOK(w, "ok-from-go-fallback")
			default:
				zenHits.Add(1)
				writeTestSSEOK(w, "should-not-hit-zen")
			}
		})

		// Request 1 tries both anonymous proxies (2 attempts), both return 429 -> falls through to healthy Go tier.
		rec1 := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "exhaust"}},
		})
		if rec1.Code != http.StatusOK {
			t.Fatalf("req1 status = %d, want 200 via Go fallback; body=%s", rec1.Code, rec1.Body.String())
		}
		if anonHits.Load() != 2 || goHits.Load() != 1 || zenHits.Load() != 0 {
			t.Fatalf("req1 hits anon=%d go=%d zen=%d, want 2/1/0", anonHits.Load(), goHits.Load(), zenHits.Load())
		}
		if g.anonymous.Open() {
			t.Fatal("429 must not open lane circuit breaker")
		}

		// Request 2 skips blacklisted anonymous proxies (0 anonHits) and goes straight to healthy Go tier.
		rec2 := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "fail-fast"}},
		})
		if rec2.Code != http.StatusOK {
			t.Fatalf("req2 status = %d, want 200 via Go fallback; body=%s", rec2.Code, rec2.Body.String())
		}
		if anonHits.Load() != 2 || goHits.Load() != 2 || zenHits.Load() != 0 {
			t.Fatalf("req2 must make 0 anonymous calls and use Go; got anon=%d go=%d zen=%d", anonHits.Load(), goHits.Load(), zenHits.Load())
		}

		// Anonymous-only route with no key tiers still fails fast with 429 and positive Retry-After.
		anonOnly, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous: true,
			freeOnly:  true,
			backoff:   &config.AnonymousBackoffConfig{Threshold: 2, BaseHours: 1, MaxHours: 24},
		}, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "3600")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"all exits limited"}}`)
		})
		_ = doChatGatewayRequest(t, anonOnly.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "exhaust-anon"}},
		})
		recAnon := doChatGatewayRequest(t, anonOnly.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "fail-fast-anon"}},
		})
		if recAnon.Code != http.StatusTooManyRequests {
			t.Fatalf("anonOnly req2 status = %d, want 429; body=%s", recAnon.Code, recAnon.Body.String())
		}
		ra, err := strconv.Atoi(recAnon.Header().Get("Retry-After"))
		if err != nil || ra <= 0 {
			t.Fatalf("anonOnly Retry-After = %q, want >0", recAnon.Header().Get("Retry-After"))
		}
	})

	t.Run("short_429_does_not_persist_daily_and_429_does_not_trip_breaker", func(t *testing.T) {
		blPath := filepath.Join(t.TempDir(), "short.json")
		var anonHits atomic.Int32
		g, store := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous:     true,
			freeOnly:      true,
			proxies:       []string{"http://127.0.0.1:18081", "http://127.0.0.2:18082", "http://127.0.0.3:18083"},
			backoff:       &config.AnonymousBackoffConfig{Threshold: 2, BaseHours: 1, MaxHours: 24},
			blacklistPath: blPath,
		}, func(w http.ResponseWriter, r *http.Request) {
			n := anonHits.Add(1)
			if n <= 2 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"message":"brief burst"}}`)
				return
			}
			writeTestSSEOK(w, "proxy3-ok")
		})

		rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"stream":   true,
			"messages": []map[string]any{{"role": "user", "content": "burst"}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 on 3rd proxy; body=%s", rec.Code, rec.Body.String())
		}
		if anonHits.Load() != 3 {
			t.Fatalf("anonHits = %d, want 3", anonHits.Load())
		}
		if g.anonymous.Open() {
			t.Fatal("2 upstream 429s must not trip lane circuit breaker")
		}
		if got := len(store.Entries(time.Now().UTC())); got != 0 {
			t.Fatalf("stage-1 short 429 must not persist to daily blacklist; got %d entries", got)
		}
	})

	t.Run("pool_exhaustion_replaces_zero_retry_after_with_positive_header", func(t *testing.T) {
		g, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous: true,
			freeOnly:  true,
		}, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "0")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"exhausted with zero header"}}`)
		})

		rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "zero header"}},
		})
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429; body=%s", rec.Code, rec.Body.String())
		}
		ra, err := strconv.Atoi(rec.Header().Get("Retry-After"))
		if err != nil || ra <= 0 {
			t.Fatalf("Retry-After = %q, want positive integer seconds when pool exhausted", rec.Header().Get("Retry-After"))
		}
	})
}

func TestAnonymousRateLimitNon429FallbackKeyedRotationAndTitleRemainIntact(t *testing.T) {
	t.Run("anonymous_503_still_falls_back_to_keys", func(t *testing.T) {
		var anonHits, goHits atomic.Int32
		g, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous: true,
			freeOnly:  true,
			goKeys:    []string{"go-test-key"},
			prefer:    config.TierGo,
		}, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/inference") {
				anonHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":{"message":"temporary 503"}}`)
				return
			}
			goHits.Add(1)
			writeTestSSEOK(w, "go-ok")
		})

		rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "ping"}},
		})
		if rec.Code != http.StatusOK || anonHits.Load() != 2 || goHits.Load() != 1 {
			t.Fatalf("status=%d hits anon=%d go=%d, want 200 with 2/1", rec.Code, anonHits.Load(), goHits.Load())
		}
	})

	t.Run("keyed_only_429_rotates_and_fails_fast_when_all_keys_limited", func(t *testing.T) {
		var goHits atomic.Int32
		g, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous: false,
			freeOnly:  false,
			goKeys:    []string{"go-key-1", "go-key-2"},
			prefer:    config.TierGo,
		}, func(w http.ResponseWriter, r *http.Request) {
			goHits.Add(1)
			w.Header().Set("Retry-After", "120")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"key limited"}}`)
		})

		rec1 := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "k1"}},
		})
		if rec1.Code != http.StatusTooManyRequests || goHits.Load() != 2 {
			t.Fatalf("req1 status=%d goHits=%d, want 429/2", rec1.Code, goHits.Load())
		}
		// Second request: both keys are 429 -> 0 upstream calls, HTTP 429 + Retry-After.
		rec2 := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":    testDeepSeekFreeModel,
			"messages": []map[string]any{{"role": "user", "content": "k2"}},
		})
		if rec2.Code != http.StatusTooManyRequests || goHits.Load() != 2 {
			t.Fatalf("req2 status=%d goHits=%d, want 429 with 0 extra calls", rec2.Code, goHits.Load())
		}
		if rec2.Header().Get("Retry-After") == "" {
			t.Fatal("expected positive Retry-After on all-keys-limited 429")
		}
	})

	t.Run("title_request_synthesizes_even_when_all_proxies_blacklisted", func(t *testing.T) {
		var anonHits atomic.Int32
		g, _ := newRateLimitTestGateway(t, rateLimitTestOpts{
			anonymous: true,
			freeOnly:  true,
		}, func(w http.ResponseWriter, r *http.Request) {
			anonHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"type":"FreeUsageLimitError","message":"daily limit"}}`)
		})
		now := time.Now().UTC()
		for _, node := range g.anonymous.nodes {
			g.anonymous.MarkRateLimited(node, rateLimitSignal{IsDaily: true}, testDeepSeekFreeModel, now)
		}

		rec := doChatGatewayRequest(t, g.Handler(), map[string]any{
			"model":  testDeepSeekFreeModel,
			"stream": true,
			"messages": []map[string]any{
				{"role": "system", "content": "You generate a descriptive title for this conversation."},
				{"role": "user", "content": "fix deepseek rate limit bug"},
			},
		})
		if rec.Code != http.StatusOK || anonHits.Load() != 0 {
			t.Fatalf("status=%d anonHits=%d, want 200 with 0 calls; body=%s", rec.Code, anonHits.Load(), rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "fix deepseek rate limit bug") {
			t.Fatalf("unexpected synthesized title: %s", rec.Body.String())
		}
	})
}

func TestShouldFallbackWARPChecksProxyAvailabilityOnRateLimit(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name              string
		ctx               context.Context
		resp              *http.Response
		err               error
		hasAvailableProxy bool
		want              bool
	}{
		{
			name:              "429_with_clean_proxy_allows_fallback",
			ctx:               context.Background(),
			resp:              &http.Response{StatusCode: http.StatusTooManyRequests},
			hasAvailableProxy: true,
			want:              true,
		},
		{
			name:              "429_with_no_clean_proxy_stops",
			ctx:               context.Background(),
			resp:              &http.Response{StatusCode: http.StatusTooManyRequests},
			hasAvailableProxy: false,
			want:              false,
		},
		{
			name:              "err_warp_unavailable_allows_fallback",
			ctx:               context.Background(),
			err:               errWARPUnavailable,
			hasAvailableProxy: true,
			want:              true,
		},
		{
			name:              "err_free_tier_ip_blocked_allows_fallback",
			ctx:               context.Background(),
			resp:              &http.Response{StatusCode: http.StatusForbidden},
			err:               errFreeTierIPBlocked,
			hasAvailableProxy: true,
			want:              true,
		},
		{
			name:              "canceled_ctx_never_falls_back",
			ctx:               canceledCtx,
			resp:              &http.Response{StatusCode: http.StatusTooManyRequests},
			hasAvailableProxy: true,
			want:              false,
		},
		{
			name:              "paused_lane_never_falls_back",
			ctx:               context.Background(),
			err:               errAnonymousLanePaused,
			hasAvailableProxy: true,
			want:              false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldFallbackWARP(tc.ctx, tc.resp, tc.err, tc.hasAvailableProxy); got != tc.want {
				t.Fatalf("shouldFallbackWARP = %v, want %v", got, tc.want)
			}
		})
	}
}
