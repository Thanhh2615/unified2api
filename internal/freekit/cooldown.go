package freekit

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/tidwall/gjson"
)

// ErrorClass classifies upstream HTTP and transport failures for rotation and cooldowns.
type ErrorClass string

const (
	ErrClassAuth            ErrorClass = "auth"
	ErrClassForbidden       ErrorClass = "forbidden"
	ErrClassRateLimited     ErrorClass = "rate_limited"
	ErrClassQuotaExhausted  ErrorClass = "quota_exhausted"
	ErrClassModelCapacity   ErrorClass = "model_capacity"
	ErrClassPayloadTooLarge ErrorClass = "payload_too_large"
	ErrClassUnavailable     ErrorClass = "unavailable"
	ErrClassNetwork         ErrorClass = "network"
	ErrClassBadRequest      ErrorClass = "bad_request"
	ErrClassCanceled        ErrorClass = "canceled"
)

// ClassifiedError captures error disposition for KeyPool rotation and client reporting.
type ClassifiedError struct {
	Class       ErrorClass    `json:"class"`
	StatusCode  int           `json:"status_code,omitempty"`
	Retryable   bool          `json:"retryable"`
	PenalizeKey bool          `json:"penalize_key"`
	ModelScoped bool          `json:"model_scoped"`
	DailyQuota  bool          `json:"daily_quota"`
	RetryAfter  time.Duration `json:"retry_after,omitempty"`
	ResetsAt    time.Time     `json:"resets_at,omitempty"`
	Code        string        `json:"code,omitempty"`
	Message     string        `json:"message"`
}

// NextMidnightLA returns the next 00:00:00 in America/Los_Angeles strictly after now.
func NextMidnightLA(now time.Time) time.Time {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		loc = time.FixedZone("PST", -8*3600)
	}
	local := now.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, loc)
}

// NextMidnightUTC returns the next 00:00:00 UTC strictly after now.
func NextMidnightUTC(now time.Time) time.Time {
	u := now.UTC()
	return time.Date(u.Year(), u.Month(), u.Day()+1, 0, 0, 0, 0, time.UTC)
}

// NextMidnightIn returns the next midnight strictly after now in timezone ("America/Los_Angeles" or "UTC").
func NextMidnightIn(now time.Time, timezone string) time.Time {
	tz := strings.TrimSpace(timezone)
	if strings.EqualFold(tz, "America/Los_Angeles") {
		return NextMidnightLA(now)
	}
	if tz != "" && !strings.EqualFold(tz, "UTC") {
		if loc, err := time.LoadLocation(tz); err == nil {
			local := now.In(loc)
			return time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, loc)
		}
	}
	return NextMidnightUTC(now)
}

// ParseRetryAfter parses Retry-After header (integer/float seconds, HTTP-date,
// or duration) or JSON body (Google RetryInfo.retryDelay, retry_after), clamped to [0, maxCap].
func ParseRetryAfter(headerVal string, body []byte, now time.Time, maxCap time.Duration) (time.Duration, bool) {
	if d, ok := parseRetryDurationValue(headerVal, now); ok {
		return clampDuration(d, maxCap), true
	}
	if len(body) > 0 && gjson.ValidBytes(body) {
		if d, ok := parseGoogleRetryInfo(body); ok {
			return clampDuration(d, maxCap), true
		}
		for _, path := range []string{"error.retry_after", "retry_after", "retryAfter", "error.details.0.retryDelay"} {
			if val := gjson.GetBytes(body, path); val.Exists() {
				if d, ok := parseRetryDurationValue(val.String(), now); ok {
					return clampDuration(d, maxCap), true
				}
			}
		}
	}
	return 0, false
}

// ParseRateLimitReset extracts the largest reset duration across x-ratelimit-reset* and ratelimit-reset headers.
func ParseRateLimitReset(headers http.Header, now time.Time, maxCap time.Duration) (time.Duration, bool) {
	if headers == nil {
		return 0, false
	}
	var best time.Duration
	found := false
	for _, key := range []string{
		"x-ratelimit-reset-requests",
		"x-ratelimit-reset-tokens",
		"x-ratelimit-reset",
		"ratelimit-reset",
	} {
		raw := strings.TrimSpace(headers.Get(key))
		if raw == "" {
			continue
		}
		if d, ok := parseResetHeaderValue(raw, now); ok {
			clamped := clampDuration(d, maxCap)
			if !found || clamped > best {
				best = clamped
				found = true
			}
		}
	}
	return best, found
}

// ClassifyUpstreamError maps provider HTTP status, headers, and body into a ClassifiedError.
func ClassifyUpstreamError(providerID string, status int, headers http.Header, body []byte, now time.Time, maxCap time.Duration) ClassifiedError {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if maxCap <= 0 {
		maxCap = 5 * time.Minute
	}

	code, msg := extractVendorErrorSummary(status, body)
	lowerBody := strings.ToLower(string(body))

	retryHeader := ""
	if headers != nil {
		retryHeader = headers.Get("Retry-After")
	}
	parsedWait, hasParsedWait := ParseRetryAfter(retryHeader, body, now, maxCap)
	if !hasParsedWait {
		if resetWait, ok := ParseRateLimitReset(headers, now, maxCap); ok {
			parsedWait, hasParsedWait = resetWait, true
		}
	}

	switch status {
	case http.StatusRequestEntityTooLarge: // 413
		return ClassifiedError{
			Class:       ErrClassPayloadTooLarge,
			StatusCode:  status,
			Retryable:   false,
			PenalizeKey: false,
			Code:        code,
			Message:     msg,
		}

	case http.StatusUnauthorized: // 401
		return ClassifiedError{
			Class:       ErrClassAuth,
			StatusCode:  status,
			Retryable:   true,
			PenalizeKey: true,
			Code:        code,
			Message:     msg,
		}

	case http.StatusForbidden: // 403
		if providerID == ProviderCloudflare && isCloudflareDailyQuotaBody(lowerBody) {
			resets := NextMidnightUTC(now)
			return ClassifiedError{
				Class:       ErrClassQuotaExhausted,
				StatusCode:  status,
				Retryable:   true,
				PenalizeKey: true,
				DailyQuota:  true,
				ResetsAt:    resets,
				RetryAfter:  resets.Sub(now),
				Code:        code,
				Message:     msg,
			}
		}
		// Non-daily 403 cools the failing key down so subsequent calls skip it without burning an auth strike.
		wait := parsedWait
		if wait <= 0 {
			wait = 5 * time.Minute
		}
		return ClassifiedError{
			Class:       ErrClassForbidden,
			StatusCode:  status,
			Retryable:   true,
			PenalizeKey: true,
			RetryAfter:  wait,
			Code:        code,
			Message:     msg,
		}

	case http.StatusPaymentRequired: // 402
		wait := parsedWait
		if wait <= 0 {
			wait = 30 * time.Minute
		}
		return ClassifiedError{
			Class:       ErrClassQuotaExhausted,
			StatusCode:  status,
			Retryable:   true,
			PenalizeKey: true,
			RetryAfter:  wait,
			Code:        code,
			Message:     msg,
		}

	case http.StatusNotFound: // 404 (e.g. OpenRouter data policy / unknown model)
		if providerID == ProviderOpenRouter && strings.Contains(lowerBody, "data policy") {
			return ClassifiedError{
				Class:       ErrClassForbidden,
				StatusCode:  status,
				Retryable:   true,
				PenalizeKey: true,
				RetryAfter:  10 * time.Minute,
				Code:        code,
				Message:     msg,
			}
		}
		return ClassifiedError{
			Class:       ErrClassBadRequest,
			StatusCode:  status,
			Retryable:   false,
			PenalizeKey: false,
			Code:        code,
			Message:     msg,
		}

	case http.StatusBadRequest, http.StatusUnprocessableEntity: // 400, 422
		if isNvidiaDegraded(providerID, lowerBody) {
			return ClassifiedError{
				Class:       ErrClassModelCapacity,
				StatusCode:  status,
				Retryable:   true,
				PenalizeKey: true,
				ModelScoped: true,
				RetryAfter:  parsedWait,
				Code:        code,
				Message:     msg,
			}
		}
		return ClassifiedError{
			Class:       ErrClassBadRequest,
			StatusCode:  status,
			Retryable:   false,
			PenalizeKey: false,
			Code:        code,
			Message:     msg,
		}

	case http.StatusTooManyRequests: // 429
		switch providerID {
		case ProviderGemini:
			if isGeminiDailyQuota(lowerBody) {
				resets := NextMidnightLA(now)
				return ClassifiedError{
					Class:       ErrClassQuotaExhausted,
					StatusCode:  status,
					Retryable:   true,
					PenalizeKey: true,
					ModelScoped: false,
					DailyQuota:  true,
					ResetsAt:    resets,
					RetryAfter:  resets.Sub(now),
					Code:        code,
					Message:     msg,
				}
			}
			return ClassifiedError{
				Class:       ErrClassRateLimited,
				StatusCode:  status,
				Retryable:   true,
				PenalizeKey: true,
				ModelScoped: true,
				RetryAfter:  parsedWait,
				Code:        code,
				Message:     msg,
			}

		case ProviderCloudflare:
			if isCloudflareDailyQuotaBody(lowerBody) {
				resets := NextMidnightUTC(now)
				return ClassifiedError{
					Class:       ErrClassQuotaExhausted,
					StatusCode:  status,
					Retryable:   true,
					PenalizeKey: true,
					DailyQuota:  true,
					ResetsAt:    resets,
					RetryAfter:  resets.Sub(now),
					Code:        code,
					Message:     msg,
				}
			}
			return ClassifiedError{
				Class:       ErrClassRateLimited,
				StatusCode:  status,
				Retryable:   true,
				PenalizeKey: true,
				ModelScoped: false,
				RetryAfter:  parsedWait,
				Code:        code,
				Message:     msg,
			}

		case ProviderOpenRouter:
			if isOpenRouterDailyQuota(lowerBody) {
				resets := NextMidnightUTC(now)
				return ClassifiedError{
					Class:       ErrClassQuotaExhausted,
					StatusCode:  status,
					Retryable:   true,
					PenalizeKey: true,
					DailyQuota:  true,
					ResetsAt:    resets,
					RetryAfter:  resets.Sub(now),
					Code:        code,
					Message:     msg,
				}
			}
			return ClassifiedError{
				Class:       ErrClassRateLimited,
				StatusCode:  status,
				Retryable:   true,
				PenalizeKey: true,
				ModelScoped: true,
				RetryAfter:  parsedWait,
				Code:        code,
				Message:     msg,
			}
		}

		return ClassifiedError{
			Class:       ErrClassRateLimited,
			StatusCode:  status,
			Retryable:   true,
			PenalizeKey: true,
			ModelScoped: true,
			RetryAfter:  parsedWait,
			Code:        code,
			Message:     msg,
		}
	}

	if status >= 500 || status == 529 {
		return ClassifiedError{
			Class:       ErrClassUnavailable,
			StatusCode:  status,
			Retryable:   true,
			PenalizeKey: true,
			RetryAfter:  parsedWait,
			Code:        code,
			Message:     msg,
		}
	}

	return ClassifiedError{
		Class:       ErrClassBadRequest,
		StatusCode:  status,
		Retryable:   false,
		PenalizeKey: false,
		Code:        code,
		Message:     msg,
	}
}

// ClassifyTransportError classifies an upstream client/transport error.
// Client context cancellations never retry and never penalize keys.
func ClassifyTransportError(err error) ClassifiedError {
	if err == nil {
		return ClassifiedError{}
	}
	if errors.Is(err, context.Canceled) {
		return ClassifiedError{
			Class:       ErrClassCanceled,
			StatusCode:  499,
			Retryable:   false,
			PenalizeKey: false,
			Message:     "client canceled request",
		}
	}
	return ClassifiedError{
		Class:       ErrClassNetwork,
		StatusCode:  http.StatusBadGateway,
		Retryable:   true,
		PenalizeKey: true,
		Message:     truncateMessage(err.Error(), 240),
	}
}

func isGeminiDailyQuota(lowerBody string) bool {
	return strings.Contains(lowerBody, "_per_day") ||
		strings.Contains(lowerBody, "requests_per_day") ||
		strings.Contains(lowerBody, "requestsperday")
}

func isCloudflareDailyQuotaBody(lowerBody string) bool {
	return strings.Contains(lowerBody, "neuron") ||
		strings.Contains(lowerBody, "daily free allocation") ||
		strings.Contains(lowerBody, "daily limit") ||
		strings.Contains(lowerBody, "4006")
}

func isOpenRouterDailyQuota(lowerBody string) bool {
	return strings.Contains(lowerBody, "free-models-per-day") ||
		strings.Contains(lowerBody, "per-day") ||
		strings.Contains(lowerBody, "daily limit") ||
		strings.Contains(lowerBody, "add 10 credits")
}

func isNvidiaDegraded(providerID, lowerBody string) bool {
	// Only NVIDIA NIM reports "function ... degraded" as a model-capacity signal;
	// any other provider merely mentioning those words is a plain 400.
	if providerID != "" && providerID != ProviderNvidiaNIM {
		return false
	}
	return strings.Contains(lowerBody, "function") && strings.Contains(lowerBody, "degraded")
}

func extractVendorErrorSummary(status int, body []byte) (code string, msg string) {
	if len(body) > 0 && gjson.ValidBytes(body) {
		for _, p := range []string{"error.code", "error.status", "code", "errors.0.code", "status"} {
			if v := gjson.GetBytes(body, p); v.Exists() && strings.TrimSpace(v.String()) != "" {
				code = truncateMessage(v.String(), 64)
				break
			}
		}
		for _, p := range []string{"error.message", "message", "errors.0.message", "title", "detail", "0.error.message"} {
			if v := gjson.GetBytes(body, p); v.Exists() && strings.TrimSpace(v.String()) != "" {
				msg = truncateMessage(v.String(), 240)
				break
			}
		}
	}
	if msg == "" {
		if txt := http.StatusText(status); txt != "" {
			msg = txt
		} else {
			msg = "upstream error"
		}
	}
	return code, msg
}

func truncateMessage(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return strings.TrimSpace(s[:maxLen]) + "..."
}

func parseGoogleRetryInfo(body []byte) (time.Duration, bool) {
	details := gjson.GetBytes(body, "error.details")
	if !details.Exists() {
		details = gjson.GetBytes(body, "0.error.details")
	}
	if !details.IsArray() {
		return 0, false
	}
	for _, item := range details.Array() {
		atType := strings.ToLower(item.Get("@type").String())
		if strings.Contains(atType, "retryinfo") {
			delay := strings.TrimSpace(item.Get("retryDelay").String())
			if d, err := time.ParseDuration(delay); err == nil {
				return d, true
			}
		}
	}
	return 0, false
}

func parseRetryDurationValue(raw string, now time.Time) (time.Duration, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if secs, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
		return time.Duration(secs * float64(time.Second)), true
	}
	if d, err := time.ParseDuration(trimmed); err == nil {
		return d, true
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		return t.Sub(now), true
	}
	return 0, false
}

func parseResetHeaderValue(raw string, now time.Time) (time.Duration, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if d, err := time.ParseDuration(trimmed); err == nil {
		return d, true
	}
	if v, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
		// Values > 1e12 are Unix ms, > 1e9 are Unix seconds, otherwise relative seconds.
		const maxSafeUnix = float64(math.MaxInt64 / 2)
		const maxSafeSecs = float64(math.MaxInt64 / int64(time.Second) / 2)
		switch {
		case v > 1e12:
			if v >= maxSafeUnix {
				return time.Duration(math.MaxInt64), true
			}
			ts := time.UnixMilli(int64(v))
			return ts.Sub(now), true
		case v > 1e9:
			if v >= maxSafeUnix {
				return time.Duration(math.MaxInt64), true
			}
			ts := time.Unix(int64(v), 0)
			return ts.Sub(now), true
		default:
			if v >= maxSafeSecs {
				return time.Duration(math.MaxInt64), true
			}
			return time.Duration(v * float64(time.Second)), true
		}
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		return t.Sub(now), true
	}
	return 0, false
}

func clampDuration(d, maxCap time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	if maxCap > 0 && d > maxCap {
		return maxCap
	}
	return d
}
