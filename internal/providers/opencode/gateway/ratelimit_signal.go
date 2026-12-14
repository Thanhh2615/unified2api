package gateway

import (
	"encoding/json"
	"hash/fnv"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type rateLimitTier string

const (
	rateLimitTierCooldown rateLimitTier = "cooldown"
	rateLimitTierDaily    rateLimitTier = "daily"
)

const (
	maxUpstreamResetHorizon = 48 * time.Hour
	persistResetThreshold   = 30 * time.Minute
	short429Cooldown        = 15 * time.Minute
	escalationWindow        = 2 * time.Hour
	dailyResetJitterMin     = 1 * time.Minute
	dailyResetJitterMax     = 3 * time.Minute
	rateLimitSnippetMaxLen  = 240
)

var dailyRateLimitMarkers = []string{
	"freeusagelimit",
	"free usage limit",
	"daily limit",
	"daily quota",
	"per day",
	"per-day",
	"24 hour",
	"24-hour",
	"24h limit",
	"reset at midnight",
	"quota exceeded for the day",
	"try again tomorrow",
}

// rateLimitSignal summarizes upstream reset hints and daily-limit indicators
// extracted from a 429 response without consuming its body.
type rateLimitSignal struct {
	HasReset     bool
	ResetAt      time.Time
	ExplicitZero bool
	IsDaily      bool
	Source       string
	Snippet      string
}

// rateLimitDecision is the resolved exclusion horizon for one proxy 429.
type rateLimitDecision struct {
	Until   time.Time
	Tier    rateLimitTier
	Reason  string
	Persist bool
}

// parseRateLimitSignal inspects HTTP 429 headers and a bounded peek of its
// JSON body (preserving resp.Body for downstream forwarding) to determine the
// authoritative reset timestamp or daily-limit indicator.
func parseRateLimitSignal(resp *http.Response, now time.Time) rateLimitSignal {
	if resp == nil {
		return rateLimitSignal{}
	}
	nowUTC := now.UTC()
	var sig rateLimitSignal
	recordCandidate := func(when time.Time, source string) {
		if when.IsZero() || !when.After(nowUTC) {
			return
		}
		if capAt := nowUTC.Add(maxUpstreamResetHorizon); when.After(capAt) {
			when = capAt
		}
		if !sig.HasReset || when.After(sig.ResetAt) {
			sig.HasReset = true
			sig.ResetAt = when.UTC()
			sig.Source = source
		}
	}

	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if when, zero := parseRetryAfterTime(ra, nowUTC); !when.IsZero() {
			recordCandidate(when, "header:retry-after")
		} else if zero {
			sig.ExplicitZero = true
		}
	}
	if msRaw := strings.TrimSpace(resp.Header.Get("Retry-After-Ms")); msRaw != "" {
		if ms, err := strconv.ParseFloat(msRaw, 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) && ms > 0 {
			maxMs := float64(maxUpstreamResetHorizon.Milliseconds())
			if ms >= maxMs {
				recordCandidate(nowUTC.Add(maxUpstreamResetHorizon), "header:retry-after-ms")
			} else {
				recordCandidate(nowUTC.Add(time.Duration(math.Ceil(ms))*time.Millisecond), "header:retry-after-ms")
			}
		}
	}
	for _, headerName := range []string{
		"X-RateLimit-Reset",
		"RateLimit-Reset",
		"X-RateLimit-Reset-Requests",
		"X-RateLimit-Reset-Tokens",
	} {
		val := strings.TrimSpace(resp.Header.Get(headerName))
		if val == "" {
			continue
		}
		if when := parseFlexibleResetValue(val, nowUTC); !when.IsZero() {
			recordCandidate(when, "header:"+strings.ToLower(headerName))
		}
	}

	body := peekResponseBody(resp)
	if len(body) > 0 {
		sig.Snippet = compactRateLimitSnippet(body)
		parseRateLimitBody(body, nowUTC, &sig, recordCandidate)
	}
	return sig
}

// resolveRateLimitExpiry converts a parsed upstream 429 signal and consecutive
// 429 count into a concrete expiry timestamp and persistence tier.
func resolveRateLimitExpiry(now time.Time, signal rateLimitSignal, consecutive429 uint32, loc *time.Location, proxyID string) rateLimitDecision {
	nowUTC := now.UTC()
	if loc == nil {
		loc = time.UTC
	}
	if signal.HasReset && signal.ResetAt.After(nowUTC) {
		until := signal.ResetAt.UTC()
		if capAt := nowUTC.Add(maxUpstreamResetHorizon); until.After(capAt) {
			until = capAt
		}
		reason := signal.Source
		if reason == "" {
			reason = "header:reset"
		}
		if until.Sub(nowUTC) >= persistResetThreshold {
			return rateLimitDecision{Until: until, Tier: rateLimitTierDaily, Reason: reason, Persist: true}
		}
		return rateLimitDecision{Until: until, Tier: rateLimitTierCooldown, Reason: reason, Persist: false}
	}
	if signal.IsDaily {
		until := nextDayBoundary(nowUTC, loc).Add(deterministicDailyJitter(proxyID))
		return rateLimitDecision{Until: until, Tier: rateLimitTierDaily, Reason: "body:daily_limit", Persist: true}
	}
	if consecutive429 >= 2 {
		until := nextDayBoundary(nowUTC, loc).Add(deterministicDailyJitter(proxyID))
		return rateLimitDecision{Until: until, Tier: rateLimitTierDaily, Reason: "429_escalated_daily", Persist: true}
	}
	return rateLimitDecision{
		Until:   nowUTC.Add(short429Cooldown),
		Tier:    rateLimitTierCooldown,
		Reason:  "429_burst_stage1",
		Persist: false,
	}
}

// nextDayBoundary returns the next local 00:00:00 strictly after now in loc,
// converted to UTC so persisted expiry timestamps never depend on host TZ.
func nextDayBoundary(now time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	y, m, d := localNow.Date()
	nextMidnight := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	return nextMidnight.UTC()
}

// deterministicDailyJitter returns a stable jitter in [1m, 3m] derived from
// proxyID so blacklisted exits do not stampede at exact 00:00:00.
func deterministicDailyJitter(proxyID string) time.Duration {
	span := int64(dailyResetJitterMax - dailyResetJitterMin)
	if span <= 0 {
		return dailyResetJitterMin
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(proxyID))
	offset := int64(h.Sum64() % uint64(span+1))
	return dailyResetJitterMin + time.Duration(offset)
}

func parseRetryAfterTime(trimmed string, now time.Time) (when time.Time, explicitZero bool) {
	if trimmed == "" {
		return time.Time{}, false
	}
	if seconds, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(seconds) && !math.IsInf(seconds, 0) {
		if seconds <= 0 {
			return time.Time{}, true
		}
		maxSecs := maxUpstreamResetHorizon.Seconds()
		if seconds >= maxSecs {
			return now.Add(maxUpstreamResetHorizon).UTC(), false
		}
		return now.Add(time.Duration(math.Ceil(seconds)) * time.Second).UTC(), false
	}
	if parsed, err := http.ParseTime(trimmed); err == nil {
		if !parsed.After(now) {
			return time.Time{}, true
		}
		return parsed.UTC(), false
	}
	return time.Time{}, false
}

func parseFlexibleResetValue(trimmed string, now time.Time) time.Time {
	if trimmed == "" {
		return time.Time{}
	}
	if d, err := time.ParseDuration(trimmed); err == nil && d > 0 {
		if d >= maxUpstreamResetHorizon {
			return now.Add(maxUpstreamResetHorizon).UTC()
		}
		return now.Add(d).UTC()
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil && parsed.After(now) {
		return parsed.UTC()
	}
	if parsed, err := http.ParseTime(trimmed); err == nil && parsed.After(now) {
		return parsed.UTC()
	}
	if num, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(num) && !math.IsInf(num, 0) && num > 0 {
		switch {
		case num >= float64(math.MaxInt64/2):
			return now.Add(maxUpstreamResetHorizon).UTC()
		case num >= 1e12:
			return time.UnixMilli(int64(num)).UTC()
		case num >= 1e9:
			return time.Unix(int64(num), 0).UTC()
		default:
			maxSecs := maxUpstreamResetHorizon.Seconds()
			if num >= maxSecs {
				return now.Add(maxUpstreamResetHorizon).UTC()
			}
			return now.Add(time.Duration(math.Ceil(num)) * time.Second).UTC()
		}
	}
	return time.Time{}
}

func parseRateLimitBody(body []byte, now time.Time, sig *rateLimitSignal, record func(time.Time, string)) {
	lowerText := strings.ToLower(string(body))
	for _, marker := range dailyRateLimitMarkers {
		if strings.Contains(lowerText, marker) {
			sig.IsDaily = true
			break
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return
	}
	inspectResetFields(obj, now, record)
	if nested, ok := obj["error"].(map[string]any); ok {
		inspectResetFields(nested, now, record)
	}
	if nested, ok := obj["rateLimit"].(map[string]any); ok {
		inspectResetFields(nested, now, record)
	}
}

func inspectResetFields(obj map[string]any, now time.Time, record func(time.Time, string)) {
	for _, key := range []string{"retry_after", "retryAfter", "reset", "resets_at", "resetsAt", "reset_at", "resetAt"} {
		raw, ok := obj[key]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case string:
			if when := parseFlexibleResetValue(strings.TrimSpace(v), now); !when.IsZero() {
				record(when, "body:"+key)
			}
		case float64:
			if v > 0 {
				if when := parseFlexibleResetValue(strconv.FormatFloat(v, 'f', -1, 64), now); !when.IsZero() {
					record(when, "body:"+key)
				}
			}
		}
	}
}

func compactRateLimitSnippet(body []byte) string {
	text := strings.Join(strings.Fields(string(body)), " ")
	if len(text) > rateLimitSnippetMaxLen {
		return text[:rateLimitSnippetMaxLen]
	}
	return text
}
