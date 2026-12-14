package gateway

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func makeTest429Response(headers map[string]string, body string) *http.Response {
	h := make(http.Header, len(headers))
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestParseRateLimitSignal(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	t.Run("retry_after_integer_seconds", func(t *testing.T) {
		resp := makeTest429Response(map[string]string{"Retry-After": "90"}, `{"error":{"message":"slow down"}}`)
		sig := parseRateLimitSignal(resp, now)
		if !sig.HasReset {
			t.Fatal("expected HasReset = true")
		}
		if want := now.Add(90 * time.Second); !sig.ResetAt.Equal(want) {
			t.Fatalf("ResetAt = %v, want %v", sig.ResetAt, want)
		}
		if sig.Source != "header:retry-after" {
			t.Fatalf("Source = %q, want header:retry-after", sig.Source)
		}
		// Body must remain readable for downstream copyErrorResponse.
		raw, err := io.ReadAll(resp.Body)
		if err != nil || !strings.Contains(string(raw), "slow down") {
			t.Fatalf("body corrupted after peek: err=%v body=%q", err, string(raw))
		}
	})

	t.Run("retry_after_float_seconds_rounds_up", func(t *testing.T) {
		resp := makeTest429Response(map[string]string{"Retry-After": " 12.4 "}, "")
		sig := parseRateLimitSignal(resp, now)
		if !sig.HasReset || !sig.ResetAt.Equal(now.Add(13*time.Second)) {
			t.Fatalf("got HasReset=%v ResetAt=%v, want +13s", sig.HasReset, sig.ResetAt)
		}
	})

	t.Run("retry_after_http_date_with_whitespace", func(t *testing.T) {
		target := now.Add(2 * time.Hour)
		resp := makeTest429Response(map[string]string{"Retry-After": "  " + target.Format(http.TimeFormat) + "  "}, "")
		sig := parseRateLimitSignal(resp, now)
		if !sig.HasReset || !sig.ResetAt.Equal(target) {
			t.Fatalf("got HasReset=%v ResetAt=%v, want %v", sig.HasReset, sig.ResetAt, target)
		}
	})

	t.Run("retry_after_zero_and_past_http_date_mark_explicit_zero", func(t *testing.T) {
		for _, val := range []string{"0", " 0 ", now.Add(-10 * time.Minute).Format(http.TimeFormat)} {
			resp := makeTest429Response(map[string]string{"Retry-After": val}, "")
			sig := parseRateLimitSignal(resp, now)
			if sig.HasReset {
				t.Fatalf("val=%q: expected HasReset=false, got %v", val, sig.ResetAt)
			}
			if !sig.ExplicitZero {
				t.Fatalf("val=%q: expected ExplicitZero=true", val)
			}
		}
	})

	t.Run("x_ratelimit_headers_take_max_and_distinguish_unix_ms_sec_delta_duration", func(t *testing.T) {
		msTarget := now.Add(45 * time.Minute).UnixMilli()
		secTarget := now.Add(10 * time.Minute).Unix()
		resp := makeTest429Response(map[string]string{
			"X-RateLimit-Reset":          fmt.Sprintf("%d", msTarget),
			"RateLimit-Reset":            fmt.Sprintf("%d", secTarget),
			"X-RateLimit-Reset-Requests": "2m30s",
			"X-RateLimit-Reset-Tokens":   "300",
			"Retry-After-Ms":             "15000",
		}, "")
		sig := parseRateLimitSignal(resp, now)
		if !sig.HasReset {
			t.Fatal("expected HasReset = true")
		}
		want := time.UnixMilli(msTarget).UTC()
		if !sig.ResetAt.Equal(want) {
			t.Fatalf("ResetAt = %v, want max %v", sig.ResetAt, want)
		}
	})

	t.Run("delta_seconds_in_ratelimit_reset_and_cap_48h", func(t *testing.T) {
		respDelta := makeTest429Response(map[string]string{"RateLimit-Reset": "180"}, "")
		sigDelta := parseRateLimitSignal(respDelta, now)
		if !sigDelta.HasReset || !sigDelta.ResetAt.Equal(now.Add(180*time.Second)) {
			t.Fatalf("delta ResetAt = %v, want +180s", sigDelta.ResetAt)
		}

		farFuture := now.Add(365 * 24 * time.Hour).Unix()
		respCap := makeTest429Response(map[string]string{"X-RateLimit-Reset": fmt.Sprintf("%d", farFuture)}, "")
		sigCap := parseRateLimitSignal(respCap, now)
		if !sigCap.HasReset || !sigCap.ResetAt.Equal(now.Add(maxUpstreamResetHorizon)) {
			t.Fatalf("capped ResetAt = %v, want +48h (%v)", sigCap.ResetAt, now.Add(maxUpstreamResetHorizon))
		}
	})

	t.Run("json_body_daily_and_reset_ms", func(t *testing.T) {
		respDaily := makeTest429Response(nil, `{"error":{"type":"FreeUsageLimitError","message":"Free usage limit reached for today"}}`)
		sigDaily := parseRateLimitSignal(respDaily, now)
		if !sigDaily.IsDaily {
			t.Fatalf("expected IsDaily=true, got %+v", sigDaily)
		}
		if sigDaily.Snippet == "" {
			t.Fatal("expected non-empty Snippet")
		}

		resetMs := now.Add(3 * time.Hour).UnixMilli()
		respBodyReset := makeTest429Response(nil, fmt.Sprintf(`{"error":{"message":"limited","reset":%d}}`, resetMs))
		sigReset := parseRateLimitSignal(respBodyReset, now)
		if !sigReset.HasReset || !sigReset.ResetAt.Equal(time.UnixMilli(resetMs).UTC()) {
			t.Fatalf("body reset got HasReset=%v ResetAt=%v", sigReset.HasReset, sigReset.ResetAt)
		}
	})
}

func TestResolveRateLimitExpiry(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	t.Run("explicit_short_header_stays_in_ram_cooldown", func(t *testing.T) {
		sig := rateLimitSignal{HasReset: true, ResetAt: now.Add(90 * time.Second), Source: "header:retry-after"}
		dec := resolveRateLimitExpiry(now, sig, 1, time.UTC, "proxy-fp-1")
		if dec.Tier != rateLimitTierCooldown || dec.Persist {
			t.Fatalf("got tier=%q persist=%v, want cooldown/false", dec.Tier, dec.Persist)
		}
		if !dec.Until.Equal(now.Add(90 * time.Second)) {
			t.Fatalf("Until = %v, want +90s", dec.Until)
		}
	})

	t.Run("explicit_long_header_persists_as_daily", func(t *testing.T) {
		sig := rateLimitSignal{HasReset: true, ResetAt: now.Add(2 * time.Hour), Source: "header:x-ratelimit-reset"}
		dec := resolveRateLimitExpiry(now, sig, 1, time.UTC, "proxy-fp-1")
		if dec.Tier != rateLimitTierDaily || !dec.Persist {
			t.Fatalf("got tier=%q persist=%v, want daily/true", dec.Tier, dec.Persist)
		}
		if !dec.Until.Equal(now.Add(2 * time.Hour)) {
			t.Fatalf("Until = %v, want +2h", dec.Until)
		}
	})

	t.Run("daily_body_without_header_locks_to_next_midnight_plus_jitter", func(t *testing.T) {
		sig := rateLimitSignal{IsDaily: true}
		dec1 := resolveRateLimitExpiry(now, sig, 1, time.UTC, "proxy-fp-1")
		dec2 := resolveRateLimitExpiry(now, sig, 1, time.UTC, "proxy-fp-1")
		if dec1.Tier != rateLimitTierDaily || !dec1.Persist {
			t.Fatalf("got tier=%q persist=%v, want daily/true", dec1.Tier, dec1.Persist)
		}
		midnight := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
		if dec1.Until.Before(midnight.Add(dailyResetJitterMin)) || dec1.Until.After(midnight.Add(dailyResetJitterMax)) {
			t.Fatalf("Until = %v, want in [%v, %v]", dec1.Until, midnight.Add(dailyResetJitterMin), midnight.Add(dailyResetJitterMax))
		}
		if !dec1.Until.Equal(dec2.Until) {
			t.Fatalf("expected deterministic jitter for same proxyID: %v vs %v", dec1.Until, dec2.Until)
		}
	})

	t.Run("two_stage_escalation_without_header_or_daily_marker", func(t *testing.T) {
		sig := rateLimitSignal{}
		stage1 := resolveRateLimitExpiry(now, sig, 1, time.UTC, "proxy-fp-2")
		if stage1.Tier != rateLimitTierCooldown || stage1.Persist || !stage1.Until.Equal(now.Add(short429Cooldown)) {
			t.Fatalf("stage1 = %+v, want 15m RAM cooldown", stage1)
		}
		stage2 := resolveRateLimitExpiry(now, sig, 2, time.UTC, "proxy-fp-2")
		if stage2.Tier != rateLimitTierDaily || !stage2.Persist {
			t.Fatalf("stage2 = %+v, want persisted daily blacklist", stage2)
		}
		midnight := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
		if stage2.Until.Before(midnight.Add(dailyResetJitterMin)) {
			t.Fatalf("stage2.Until = %v, want after next UTC midnight + jitter", stage2.Until)
		}
	})

	t.Run("custom_iana_timezone_computes_exact_local_midnight_in_utc", func(t *testing.T) {
		vnLoc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
		if err != nil {
			t.Fatalf("LoadLocation Asia/Ho_Chi_Minh: %v", err)
		}
		// 2026-12-12 10:00 UTC is 17:00 ICT -> next ICT midnight is 2026-12-12 17:00 UTC.
		boundary := nextDayBoundary(now, vnLoc)
		want := time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC)
		if !boundary.Equal(want) {
			t.Fatalf("ICT boundary = %v, want %v", boundary, want)
		}

		laLoc, err := time.LoadLocation("America/Los_Angeles")
		if err != nil {
			t.Fatalf("LoadLocation America/Los_Angeles: %v", err)
		}
		// 2026-12-12 10:00 UTC is 02:00 PST (UTC-8) -> next PST midnight is 2026-12-13 08:00 UTC.
		laBoundary := nextDayBoundary(now, laLoc)
		wantLA := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
		if !laBoundary.Equal(wantLA) {
			t.Fatalf("LA boundary = %v, want %v", laBoundary, wantLA)
		}
	})
}

func TestParseRateLimitSignalHandlesHugeNumbersAndNaNWithoutOverflow(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	wantCap := now.Add(maxUpstreamResetHorizon)

	cases := []struct {
		name    string
		headers map[string]string
		wantHas bool
		wantAt  time.Time
	}{
		{
			name:    "retry_after_overflow_huge_seconds_caps_48h",
			headers: map[string]string{"Retry-After": "1765500000000"},
			wantHas: true,
			wantAt:  wantCap,
		},
		{
			name:    "retry_after_ms_overflow_huge_caps_48h",
			headers: map[string]string{"Retry-After-Ms": "9999999999999999"},
			wantHas: true,
			wantAt:  wantCap,
		},
		{
			name:    "retry_after_ms_nan_ignored",
			headers: map[string]string{"Retry-After-Ms": "NaN"},
			wantHas: false,
		},
		{
			name:    "x_ratelimit_reset_overflow_int64_caps_48h",
			headers: map[string]string{"X-RateLimit-Reset": "99999999999999999999"},
			wantHas: true,
			wantAt:  wantCap,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sig := parseRateLimitSignal(makeTest429Response(tc.headers, ""), now)
			if sig.HasReset != tc.wantHas {
				t.Fatalf("HasReset = %v, want %v (sig=%+v)", sig.HasReset, tc.wantHas, sig)
			}
			if tc.wantHas && !sig.ResetAt.Equal(tc.wantAt) {
				t.Fatalf("ResetAt = %v, want %v", sig.ResetAt, tc.wantAt)
			}
		})
	}
}
