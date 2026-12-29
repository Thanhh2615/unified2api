package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ctxKey int

const (
	ctxKeyClientKeyID ctxKey = iota
	ctxKeyCmdZdr
	ctxKeyCmdMoatCredits
	ctxKeySessionID
)

func WithClientKeyID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyClientKeyID, id)
}

func clientKeyIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(ctxKeyClientKeyID).(string)
	return id
}

func withCmdZdr(ctx context.Context, val string) context.Context {
	return context.WithValue(ctx, ctxKeyCmdZdr, val)
}

func cmdZdrFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val, _ := ctx.Value(ctxKeyCmdZdr).(string)
	return val
}

func withCmdMoatCredits(ctx context.Context, val string) context.Context {
	return context.WithValue(ctx, ctxKeyCmdMoatCredits, val)
}

func cmdMoatCreditsFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val, _ := ctx.Value(ctxKeyCmdMoatCredits).(string)
	return val
}

func withSessionID(ctx context.Context, val string) context.Context {
	return context.WithValue(ctx, ctxKeySessionID, val)
}

func sessionIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val, _ := ctx.Value(ctxKeySessionID).(string)
	return val
}

// CCClient sends requests to the Command Code upstream for one Runtime instance.
type CCClient struct {
	APIKey  string
	Pool    *AccountPool
	Quota   *QuotaService
	Catalog *CatalogStore
	BaseURL string
	Client  *http.Client
	Logf    func(format string, args ...any)

	baseURLMu        sync.RWMutex
	zdr              string
	moatCredits      string
	disableSessionID bool
}

func NewCCClient(apiKey, baseURL string) *CCClient {
	return NewCCClientWithPool(NewAccountPool([]AccountConfig{{Name: "default", APIKey: apiKey}}), baseURL)
}

func NewCCClientWithPool(pool *AccountPool, baseURL string) *CCClient {
	return &CCClient{
		Pool:    pool,
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Client:  &http.Client{Timeout: 600 * time.Second},
	}
}

func (c *CCClient) logf(format string, args ...any) {
	if c != nil && c.Logf != nil {
		c.Logf(format, args...)
	}
}

func (c *CCClient) BaseURLValue() string {
	c.baseURLMu.RLock()
	defer c.baseURLMu.RUnlock()
	if c.BaseURL == "" {
		return DefaultBaseURL
	}
	return c.BaseURL
}

func (c *CCClient) SetBaseURL(raw string) {
	c.baseURLMu.Lock()
	defer c.baseURLMu.Unlock()
	c.BaseURL = strings.TrimRight(strings.TrimSpace(raw), "/")
}

func (c *CCClient) ZDRMode() string {
	c.baseURLMu.RLock()
	defer c.baseURLMu.RUnlock()
	if mode, ok := normalizeGlobalZDRMode(c.zdr); ok {
		return mode
	}
	return ZDROff
}

func (c *CCClient) SetZDRMode(mode string) {
	norm, ok := normalizeGlobalZDRMode(mode)
	if !ok {
		norm = ZDROff
	}
	c.baseURLMu.Lock()
	defer c.baseURLMu.Unlock()
	c.zdr = norm
}

func (c *CCClient) MoatCreditsMode() string {
	c.baseURLMu.RLock()
	defer c.baseURLMu.RUnlock()
	if mode, ok := normalizeGlobalMoatCreditsMode(c.moatCredits); ok {
		return mode
	}
	return MoatCreditsPassthrough
}

func (c *CCClient) SetMoatCreditsMode(mode string) {
	norm, ok := normalizeGlobalMoatCreditsMode(mode)
	if !ok {
		norm = MoatCreditsPassthrough
	}
	c.baseURLMu.Lock()
	defer c.baseURLMu.Unlock()
	c.moatCredits = norm
}

func (c *CCClient) SessionIDDisabled() bool {
	c.baseURLMu.RLock()
	defer c.baseURLMu.RUnlock()
	return c.disableSessionID
}

func (c *CCClient) SetSessionIDDisabled(disabled bool) {
	c.baseURLMu.Lock()
	defer c.baseURLMu.Unlock()
	c.disableSessionID = disabled
}

const defaultCmdZdrValue = "1"

func (c *CCClient) effectiveZDR(ctx context.Context, acct *Account) string {
	if acct != nil {
		switch acct.ZDRMode() {
		case ZDROn:
			return defaultCmdZdrValue
		case ZDROff:
			return ""
		}
	}
	switch c.ZDRMode() {
	case ZDROn:
		return defaultCmdZdrValue
	case ZDRPassthrough:
		return normalizeClientZDRValue(cmdZdrFrom(ctx))
	default:
		return ""
	}
}

func normalizeClientZDRValue(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || v == "0" || strings.EqualFold(v, "false") {
		return ""
	}
	return defaultCmdZdrValue
}

const defaultCmdMoatCreditsValue = "1"

func (c *CCClient) effectiveMoatCredits(ctx context.Context, acct *Account) string {
	if acct != nil {
		switch acct.MoatCreditsMode() {
		case MoatCreditsOn:
			return defaultCmdMoatCreditsValue
		case MoatCreditsOff:
			return ""
		}
	}
	switch c.MoatCreditsMode() {
	case MoatCreditsOn:
		return defaultCmdMoatCreditsValue
	case MoatCreditsPassthrough:
		return normalizeClientMoatCreditsValue(cmdMoatCreditsFrom(ctx))
	default:
		return ""
	}
}

func normalizeClientMoatCreditsValue(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || v == "0" || strings.EqualFold(v, "false") {
		return ""
	}
	return defaultCmdMoatCreditsValue
}

func (c *CCClient) pool() *AccountPool {
	if c.Pool == nil {
		return NewAccountPool([]AccountConfig{{Name: "default", APIKey: c.APIKey}})
	}
	return c.Pool
}

func (c *CCClient) quotaLookup() func(string) *QuotaSnapshot {
	if c.Quota == nil {
		return nil
	}
	return c.Quota.Get
}

type invalidRequestError struct {
	message string
}

func (e *invalidRequestError) Error() string {
	return e.message
}

type upstreamAPIError struct {
	Status     int
	Message    string
	Type       string
	Code       string
	MinVersion string
	RetryAfter string
	RequestID  string
}

func (e *upstreamAPIError) Error() string {
	if e.MinVersion != "" {
		return fmt.Sprintf("cc api error %d: %s (min_version=%s)", e.Status, e.Message, e.MinVersion)
	}
	return fmt.Sprintf("cc api error %d: %s", e.Status, e.Message)
}

func formatUpstreamErrorForLog(e *upstreamAPIError) string {
	if e == nil {
		return ""
	}
	if e.MinVersion != "" {
		return fmt.Sprintf("cc api error %d: %s (min_version=%s)", e.Status, sanitizeLogField(e.Message), sanitizeLogField(e.MinVersion))
	}
	return fmt.Sprintf("cc api error %d: %s", e.Status, sanitizeLogField(e.Message))
}

func normalizeUpstreamError(status int, body []byte, header http.Header) *upstreamAPIError {
	type rateLimitInfo struct {
		Reset float64 `json:"reset"`
	}
	var payload struct {
		Message    string        `json:"message"`
		Type       string        `json:"type"`
		Code       string        `json:"code"`
		MinVersion string        `json:"minVersion"`
		RateLimit  rateLimitInfo `json:"rateLimit"`
		Error      struct {
			Message    string        `json:"message"`
			Type       string        `json:"type"`
			Code       string        `json:"code"`
			MinVersion string        `json:"minVersion"`
			RateLimit  rateLimitInfo `json:"rateLimit"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &payload)

	message, code, minVersion := payload.Message, payload.Code, payload.MinVersion
	reset := payload.RateLimit.Reset
	if payload.Error.Message != "" {
		message = payload.Error.Message
	}
	if payload.Error.Code != "" {
		code = payload.Error.Code
	}
	if payload.Error.MinVersion != "" {
		minVersion = payload.Error.MinVersion
	}
	if payload.Error.RateLimit.Reset > 0 {
		reset = payload.Error.RateLimit.Reset
	}
	if message == "" {
		message = strings.TrimSpace(string(body))
	}
	if message == "" {
		message = http.StatusText(status)
	}

	typ, defaultCode := normalizedErrorTypeAndCode(status)
	if code == "" {
		code = defaultCode
	}
	minVersion = strings.TrimSpace(minVersion)

	retryAfter := header.Get("Retry-After")
	needsRetryAfter := status == http.StatusTooManyRequests ||
		strings.EqualFold(code, "RATE_LIMITED") ||
		status == http.StatusPaymentRequired ||
		status == http.StatusForbidden ||
		(status == http.StatusBadRequest && isAccountCreditOrPlanError(&upstreamAPIError{Code: code, Message: message}))
	if needsRetryAfter {
		if resolved := resolveUpstreamRetryAfter(header, reset, message, time.Now()); resolved != "" {
			retryAfter = resolved
		}
	}
	requestID := header.Get("x-request-id")
	if requestID == "" {
		requestID = header.Get("lb-request-id")
	}
	return &upstreamAPIError{
		Status:     status,
		Message:    message,
		Type:       typ,
		Code:       code,
		MinVersion: minVersion,
		RetryAfter: retryAfter,
		RequestID:  requestID,
	}
}

func normalizedErrorTypeAndCode(status int) (string, string) {
	switch status {
	case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
		return "invalid_request_error", "invalid_request"
	case http.StatusPaymentRequired:
		return "quota_error", "payment_required"
	case http.StatusUnauthorized:
		return "authentication_error", "invalid_api_key"
	case http.StatusForbidden:
		return "permission_error", "permission_denied"
	case http.StatusNotFound:
		return "not_found_error", "not_found"
	case http.StatusUpgradeRequired:
		return "api_error", "upgrade_required"
	case http.StatusTooManyRequests:
		return "rate_limit_error", "rate_limit_exceeded"
	default:
		if status >= http.StatusInternalServerError {
			return "server_error", "upstream_server_error"
		}
		return "api_error", "upstream_api_error"
	}
}

func parseRateLimitResetHeader(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if val, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(val) && !math.IsInf(val, 0) && val > 0 {
		if val >= 1e9 {
			if s := retryAfterFromRateLimit(val, "", now); s != "" {
				if d, ok := parseRetryAfterDuration(s, now); ok {
					return d
				}
			}
			return 0
		}
		if d, ok := parseRetryAfterDuration(raw, now); ok {
			return d
		}
		return 0
	}
	if d, ok := parseRetryAfterDuration(raw, now); ok {
		return d
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil && t.After(now) {
		if t.After(now.Add(maxRateLimitCooldown)) {
			return maxRateLimitCooldown
		}
		d := t.Sub(now)
		if d < time.Second {
			d = time.Second
		}
		return d
	}
	return 0
}

func resolveUpstreamRetryAfter(header http.Header, reset float64, message string, now time.Time) string {
	var best time.Duration
	consider := func(d time.Duration) {
		if d > maxRateLimitCooldown {
			d = maxRateLimitCooldown
		}
		if d > best {
			best = d
		}
	}
	if header != nil {
		if d, ok := parseRetryAfterDuration(header.Get("Retry-After"), now); ok {
			consider(d)
		}
		consider(parseRateLimitResetHeader(header.Get("X-RateLimit-Reset"), now))
		consider(parseRateLimitResetHeader(header.Get("RateLimit-Reset"), now))
	}
	if fromBody := retryAfterFromRateLimit(reset, message, now); fromBody != "" {
		if d, ok := parseRetryAfterDuration(fromBody, now); ok {
			consider(d)
		}
	}
	if best <= 0 {
		return ""
	}
	return strconv.FormatInt(ceilRateLimitSeconds(best), 10)
}

func retryAfterFromRateLimit(reset float64, message string, now time.Time) string {
	maxSecs := int64(maxRateLimitCooldown / time.Second)
	var resetAt time.Time
	if !math.IsNaN(reset) && !math.IsInf(reset, 0) && reset > 0 {
		if reset >= 1e12 {
			// Upstream returned Unix milliseconds; guard before int64 conversion and Sub overflow.
			if reset >= float64(now.Add(maxRateLimitCooldown).UnixMilli()) {
				return strconv.FormatInt(maxSecs, 10)
			}
			resetAt = time.UnixMilli(int64(reset))
		} else {
			// Upstream returned Unix seconds; guard before time.Duration (292y) overflow.
			if reset >= float64(now.Add(maxRateLimitCooldown).Unix()) {
				return strconv.FormatInt(maxSecs, 10)
			}
			seconds, fraction := math.Modf(reset)
			resetAt = time.Unix(int64(seconds), int64(fraction*float64(time.Second)))
		}
	} else {
		lower := strings.ToLower(message)
		const marker = "resets at "
		if index := strings.Index(lower, marker); index >= 0 {
			fields := strings.Fields(message[index+len(marker):])
			if len(fields) > 0 {
				value := strings.Trim(fields[0], ".,;)]}")
				resetAt, _ = time.Parse(time.RFC3339Nano, value)
			}
		}
	}
	if resetAt.IsZero() || !resetAt.After(now) {
		return ""
	}
	if resetAt.After(now.Add(maxRateLimitCooldown)) {
		return strconv.FormatInt(maxSecs, 10)
	}
	seconds := ceilRateLimitSeconds(resetAt.Sub(now))
	if seconds < 1 {
		seconds = 1
	}
	if seconds > maxSecs {
		seconds = maxSecs
	}
	return strconv.FormatInt(seconds, 10)
}

// Send dispatches req to /v1/generate rotating across accounts permitted by scope.
func (c *CCClient) Send(ctx context.Context, req *ChatRequest, scope AccountScope) (*http.Response, *Account, error) {
	ccReq, err := openAIToCCWithCatalog(req, c.Catalog)
	if err != nil {
		return nil, nil, err
	}

	sessionID := deriveSessionID(ctx, req, ccReq.Params.Model, ccReq.Params.System)
	acquireSessionID := sessionID
	upstreamSessionID := sessionID
	if c.SessionIDDisabled() {
		acquireSessionID = ""
		upstreamSessionID = ""
	}
	ccReq.ThreadID = upstreamSessionID

	body, err := json.Marshal(ccReq)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal cc request: %w", err)
	}

	c.logf("[CmdCode] Generate model=%s reasoning_effort=%s",
		sanitizeLogField(ccReq.Params.Model),
		sanitizeLogField(reasoningEffortLogValue(req.ReasoningEffort, ccReq.Params.ReasoningEffort)),
	)

	pool := c.pool()
	qLookup := c.quotaLookup()
	if pool.EnabledCountScoped(scope, qLookup) == 0 {
		return nil, nil, &upstreamAPIError{
			Status:  http.StatusServiceUnavailable,
			Type:    "server_error",
			Code:    "no_accounts",
			Message: "no enabled Command Code accounts",
		}
	}

	candidates := pool.AcquireOrderScoped(acquireSessionID, scope, qLookup)
	modelInfo, hasModel := c.Catalog.Lookup(ccReq.Params.Model)
	if len(candidates) > 0 && hasModel && modelInfo.ZDR != nil && !*modelInfo.ZDR {
		zdrAllowed := make([]*Account, 0, len(candidates))
		for _, acct := range candidates {
			if c.effectiveZDR(ctx, acct) != defaultCmdZdrValue {
				zdrAllowed = append(zdrAllowed, acct)
			}
		}
		if len(zdrAllowed) == 0 {
			return nil, nil, &invalidRequestError{message: fmt.Sprintf("model %q does not support zero data retention (ZDR)", ccReq.Params.Model)}
		}
		candidates = zdrAllowed
	}
	if c.Quota != nil && hasModel && len(candidates) > 0 {
		quotaAllowed := make([]*Account, 0, len(candidates))
		for _, acct := range candidates {
			if AccountEligibleForModelRouting(modelInfo, c.Quota.Get(acct.IDValue())) {
				quotaAllowed = append(quotaAllowed, acct)
			}
		}
		if len(quotaAllowed) == 0 {
			return nil, nil, &upstreamAPIError{
				Status:  http.StatusForbidden,
				Type:    "permission_error",
				Code:    "model_not_in_plan",
				Message: fmt.Sprintf("no eligible Command Code account plan allows model %q", ccReq.Params.Model),
			}
		}
		candidates = quotaAllowed
	}

	if len(candidates) > 0 {
		nowCheck := time.Now()
		uncooled := make([]*Account, 0, len(candidates))
		for _, acct := range candidates {
			if !acct.IsModelCooling(ccReq.Params.Model, nowCheck) {
				uncooled = append(uncooled, acct)
			}
		}
		if len(uncooled) == 0 {
			return nil, nil, &upstreamAPIError{
				Status:  http.StatusForbidden,
				Type:    "permission_error",
				Code:    "model_not_in_plan",
				Message: fmt.Sprintf("all eligible Command Code accounts are cooling for model %q", ccReq.Params.Model),
			}
		}
		candidates = uncooled
	}

	var lastErr error
	var lastAcct *Account
	var minRetryWait time.Duration
	allRateLimitOrQuota := true
	for attemptIdx, acct := range candidates {
		lastAcct = acct
		attemptBody := body
		attemptSessionID := upstreamSessionID
		if attemptIdx > 0 && upstreamSessionID != "" {
			attemptSessionID = fmt.Sprintf("%s-fo-%d", upstreamSessionID, attemptIdx)
			ccReqCopy := ccReq
			ccReqCopy.ThreadID = attemptSessionID
			if remarshaled, mErr := json.Marshal(&ccReqCopy); mErr == nil {
				attemptBody = remarshaled
			}
		}
		resp, err := c.doSend(ctx, attemptBody, acct.KeyValue(), c.effectiveZDR(ctx, acct), c.effectiveMoatCredits(ctx, acct), attemptSessionID)
		if err == nil {
			if peekErr := peekCmdCodeInitialSSEError(resp); peekErr != nil {
				_ = resp.Body.Close()
				err = peekErr
			} else {
				acct.RecordSuccess()
				return resp, acct, nil
			}
		}
		if !shouldFailover(err) {
			logUpgradeRequired(c.logf, err)
			return nil, acct, err
		}
		if isModelNotInPlanError(err) {
			acct.RecordModelCooldown(ccReq.Params.Model, creditCooldownMin)
		} else {
			acct.RecordFailure(err)
		}
		lastErr = err
		if wait, ok := rateLimitOrQuotaWait(err, time.Now()); ok {
			if wait > 0 && (minRetryWait == 0 || wait < minRetryWait) {
				minRetryWait = wait
			}
		} else {
			allRateLimitOrQuota = false
		}
		c.logf("[CmdCode] Account %s request failed, failing over: %v", sanitizeLogField(acct.NameValue()), err)
	}
	if lastErr != nil {
		return nil, lastAcct, c.collapseExhaustedErrors(lastErr, allRateLimitOrQuota, minRetryWait, scope, qLookup)
	}

	return nil, nil, c.exhaustedPoolError(scope, qLookup)
}

func rateLimitOrQuotaWait(err error, now time.Time) (time.Duration, bool) {
	var upstreamErr *upstreamAPIError
	if !errors.As(err, &upstreamErr) {
		return 0, false
	}
	switch {
	case upstreamErr.Status == http.StatusTooManyRequests:
		return parseRetryAfterCooldown(upstreamErr.RetryAfter, now), true
	case isModelNotInPlanError(upstreamErr):
		return 0, false
	case upstreamErr.Status == http.StatusPaymentRequired || (upstreamErr.Status == http.StatusBadRequest && isAccountCreditOrPlanError(upstreamErr)):
		d := creditCooldownMin
		if parsed, ok := parseRetryAfterDuration(upstreamErr.RetryAfter, now); ok && parsed > d {
			d = parsed
		}
		if d > maxRateLimitCooldown {
			d = maxRateLimitCooldown
		}
		return d, true
	default:
		return 0, false
	}
}

func (c *CCClient) collapseExhaustedErrors(lastErr error, allRateLimitOrQuota bool, minRetryWait time.Duration, scope AccountScope, qLookup func(string) *QuotaSnapshot) error {
	if !allRateLimitOrQuota {
		return lastErr
	}
	poolWait := c.pool().EarliestRateLimitWaitScoped(time.Now(), scope, qLookup)
	best := minRetryWait
	if poolWait > 0 && (best == 0 || poolWait < best) {
		best = poolWait
	}
	waitSecs := ceilRateLimitSeconds(best)
	if waitSecs <= 0 {
		return lastErr
	}
	return &upstreamAPIError{
		Status:     http.StatusTooManyRequests,
		Type:       "rate_limit_error",
		Code:       "rate_limit_exceeded",
		Message:    fmt.Sprintf("all Command Code accounts are rate limited; next account available in %s", time.Duration(waitSecs)*time.Second),
		RetryAfter: strconv.FormatInt(waitSecs, 10),
	}
}

func (c *CCClient) exhaustedPoolError(scope AccountScope, qLookup func(string) *QuotaSnapshot) error {
	pool := c.pool()
	now := time.Now()
	if paused := pool.PausedCountScoped(scope, qLookup); paused > 0 {
		message := fmt.Sprintf("%d Command Code account(s) paused below the remaining-credit threshold", paused)
		if waitSecs := ceilRateLimitSeconds(pool.EarliestRateLimitWaitScoped(now, scope, qLookup)); waitSecs > 0 {
			message += fmt.Sprintf("; next rate-limited account available in %s", time.Duration(waitSecs)*time.Second)
		}
		return &upstreamAPIError{
			Status:  http.StatusServiceUnavailable,
			Type:    "server_error",
			Code:    "quota_paused",
			Message: message,
		}
	}

	wait := pool.EarliestRateLimitWaitScoped(now, scope, qLookup)
	authErrs := pool.AuthErrorCountScoped(scope, qLookup)
	enabled := pool.EnabledCountScoped(scope, qLookup)
	if wait <= 0 && authErrs > 0 && authErrs >= enabled {
		return &upstreamAPIError{
			Status:  http.StatusServiceUnavailable,
			Type:    "server_error",
			Code:    "accounts_auth_error",
			Message: fmt.Sprintf("all %d Command Code account(s) have authentication errors", authErrs),
		}
	}

	waitSecs := ceilRateLimitSeconds(wait)
	retryAfter := ""
	message := "all Command Code accounts are rate limited"
	if waitSecs > 0 {
		retryAfter = strconv.FormatInt(waitSecs, 10)
		message += fmt.Sprintf("; next account available in %s", time.Duration(waitSecs)*time.Second)
	}
	return &upstreamAPIError{
		Status:     http.StatusTooManyRequests,
		Type:       "rate_limit_error",
		Code:       "rate_limit_exceeded",
		Message:    message,
		RetryAfter: retryAfter,
	}
}

func ceilRateLimitSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64((d + time.Second - 1) / time.Second)
}

// isUpgradeRequiredError reports whether upstream rejected the request because
// the reported CLI version is below its minimum supported version.
func isUpgradeRequiredError(err error) bool {
	var upstreamErr *upstreamAPIError
	if !errors.As(err, &upstreamErr) {
		return false
	}
	return upstreamErr.Status == http.StatusUpgradeRequired || strings.EqualFold(upstreamErr.Code, "upgrade_required")
}

func logUpgradeRequired(logf func(string, ...any), err error) {
	if logf == nil {
		return
	}
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) || !isUpgradeRequiredError(upErr) {
		return
	}
	if upErr.MinVersion != "" {
		logf("[CmdCode] [WARN] upstream requires command-code CLI upgrade (current=%s min_version=%s): %s",
			ccCLIVersion, sanitizeLogField(upErr.MinVersion), sanitizeLogField(upErr.Message))
		return
	}
	logf("[CmdCode] [WARN] upstream requires command-code CLI upgrade (current=%s): %s",
		ccCLIVersion, sanitizeLogField(upErr.Message))
}

func shouldFailover(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || isUpgradeRequiredError(err) {
		return false
	}
	var invalid *invalidRequestError
	if errors.As(err, &invalid) {
		return false
	}
	var upstreamErr *upstreamAPIError
	if errors.As(err, &upstreamErr) {
		switch upstreamErr.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired, http.StatusRequestTimeout, http.StatusTooManyRequests:
			return true
		case http.StatusBadRequest:
			return isAccountCreditOrPlanError(upstreamErr)
		}
		return upstreamErr.Status >= http.StatusInternalServerError
	}
	return true
}

func isModelNotInPlanError(err error) bool {
	var upstreamErr *upstreamAPIError
	if !errors.As(err, &upstreamErr) {
		return false
	}
	haystack := strings.ToLower(upstreamErr.Code + " " + upstreamErr.Message)
	return strings.Contains(haystack, "model_not_in_plan") ||
		strings.Contains(haystack, "not in your plan") ||
		strings.Contains(haystack, "not included in your plan")
}

type cmdPeekReadCloser struct {
	io.Reader
	closer io.Closer
}

func (p *cmdPeekReadCloser) Close() error {
	if p.closer != nil {
		return p.closer.Close()
	}
	return nil
}

// peekCmdCodeInitialSSEError inspects the first non-empty SSE data line on HTTP 200
// before calling RecordSuccess so early error/abort events or empty EOF fail over cleanly.
func peekCmdCodeInitialSSEError(resp *http.Response) error {
	if resp == nil || resp.Body == nil {
		return &upstreamAPIError{
			Status:  http.StatusBadGateway,
			Type:    "server_error",
			Code:    "empty_stream",
			Message: "upstream returned empty response body",
		}
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return nil
	}
	br := bufio.NewReaderSize(resp.Body, 32*1024)
	var peeked bytes.Buffer
	const (
		maxPeekBytes  = 16 * 1024
		maxPeekEvents = 32
	)
	var line []byte
	var dataLines []string
	events := 0
	replay := func() error {
		resp.Body = &cmdPeekReadCloser{
			Reader: io.MultiReader(bytes.NewReader(peeked.Bytes()), br),
			closer: resp.Body,
		}
		return nil
	}
	dispatch := func() (bool, error) {
		if len(dataLines) == 0 {
			return false, nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = nil
		trimmed := strings.TrimSpace(payload)
		if trimmed == "" || trimmed == "[DONE]" {
			return false, nil
		}
		events++
		var ev struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Error   any    `json:"error"`
		}
		if json.Unmarshal([]byte(trimmed), &ev) != nil {
			return false, nil
		}
		tLower := strings.ToLower(strings.TrimSpace(ev.Type))
		if tLower == "error" || tLower == "abort" {
			msg := strings.TrimSpace(ev.Message)
			if msg == "" {
				msg = truncateCmdPeek(trimmed, 200)
			}
			return false, &upstreamAPIError{
				Status:  http.StatusBadGateway,
				Type:    "server_error",
				Code:    "stream_" + tLower,
				Message: msg,
			}
		}
		switch tLower {
		case "text-delta", "reasoning-delta", "tool-call",
			"tool-input-start", "tool-input-delta", "tool-input-end", "tool-input-available",
			"text-end", "reasoning-end", "finish", "finish-step":
			return true, nil
		}
		return false, nil
	}
	for events < maxPeekEvents && peeked.Len() < maxPeekBytes {
		frag, err := br.ReadSlice('\n')
		if len(frag) > 0 {
			peeked.Write(frag)
			line = append(line, frag...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return replay()
		}
		trimmedLine := strings.TrimSpace(string(line))
		line = line[:0]
		if trimmedLine == "" {
			done, derr := dispatch()
			if derr != nil {
				return derr
			}
			if done {
				return replay()
			}
		} else if strings.HasPrefix(trimmedLine, "data:") {
			value := strings.TrimPrefix(trimmedLine, "data:")
			if strings.HasPrefix(value, " ") {
				value = value[1:]
			}
			dataLines = append(dataLines, value)
		}
		if errors.Is(err, io.EOF) {
			done, derr := dispatch()
			if derr != nil {
				return derr
			}
			if done {
				return replay()
			}
			break
		}
	}
	if peeked.Len() == 0 {
		return &upstreamAPIError{
			Status:  http.StatusBadGateway,
			Type:    "server_error",
			Code:    "empty_stream",
			Message: "upstream closed SSE stream before first event",
		}
	}
	return replay()
}

func truncateCmdPeek(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func isAccountCreditOrPlanError(err *upstreamAPIError) bool {
	if err == nil {
		return false
	}
	haystack := strings.ToLower(err.Code + " " + err.Message)
	for _, marker := range []string{
		"insufficient credits",
		"premium_credits_exhausted",
		"model_not_in_plan",
		"usage_exceeded",
		"quota_exceeded",
		"quota exceeded",
		"rate_limit",
	} {
		if strings.Contains(haystack, marker) {
			return true
		}
	}
	return false
}

const (
	ccCLIVersion     = "1.100.1"
	ccCLIEnvironment = "production"
	ccUserAgent      = "cli"
	ccProjectSlug    = "workspace"
	ccTasteLearning  = "false"
)

func setCCHeaders(h http.Header, apiKey string) {
	h.Set("Authorization", "Bearer "+apiKey)
	h.Set("User-Agent", ccUserAgent)
	h.Set("x-command-code-version", ccCLIVersion)
	h.Set("x-cli-environment", ccCLIEnvironment)
}

func setCCGenerateHeaders(h http.Header, apiKey, sessionID string) {
	setCCHeaders(h, apiKey)
	h.Set("x-project-slug", ccProjectSlug)
	h.Set("x-taste-learning", ccTasteLearning)
	if sessionID != "" {
		h.Set("x-session-id", sessionID)
	}
}

func (c *CCClient) doSend(ctx context.Context, body []byte, apiKey, zdr, moatCredits, sessionID string) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURLValue()+"/v1/generate", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	setCCGenerateHeaders(httpReq.Header, apiKey, sessionID)
	if zdr != "" {
		httpReq.Header.Set("X-Cmd-Zdr", zdr)
	}
	if moatCredits != "" {
		httpReq.Header.Set("X-Cmd-Moat-Credits", moatCredits)
	}

	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		return nil, normalizeUpstreamError(resp.StatusCode, errBody, resp.Header)
	}
	return resp, nil
}

const maxSSELineBytes = 32 * 1024 * 1024

func readSSELine(r *bufio.Reader) (string, error) {
	var line strings.Builder
	for {
		chunk, isPrefix, err := r.ReadLine()
		if line.Len()+len(chunk) > maxSSELineBytes {
			return "", fmt.Errorf("sse line exceeds %d bytes", maxSSELineBytes)
		}
		line.Write(chunk)
		if err != nil {
			return line.String(), err
		}
		if !isPrefix {
			return line.String(), nil
		}
	}
}

func decodeSSEEvent(payload string) (CCStreamEvent, error) {
	var ev CCStreamEvent
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.UseNumber()
	if err := decoder.Decode(&ev); err != nil {
		return ev, fmt.Errorf("parse sse data: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("multiple JSON values")
		}
		return ev, fmt.Errorf("parse sse data: trailing content: %w", err)
	}
	return ev, nil
}

func deriveSessionID(ctx context.Context, req *ChatRequest, resolvedModel, system string) string {
	if explicit := strings.TrimSpace(sessionIDFrom(ctx)); explicit != "" {
		if isUUID(explicit) {
			return strings.ToLower(explicit)
		}
		return deterministicUUID("header", explicit)
	}
	if key := strings.TrimSpace(req.PromptCacheKey); key != "" {
		if isUUID(key) {
			return strings.ToLower(key)
		}
		return deterministicUUID("cache_key", key)
	}
	return deterministicUUID("conv", resolvedModel, system, firstConversationSeed(req.Messages))
}

func firstConversationSeed(msgs []Message) string {
	var fallback string
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			continue
		}
		seed := messageSeed(m)
		if m.Role == "user" {
			return seed
		}
		if fallback == "" {
			fallback = seed
		}
	}
	return fallback
}

func messageSeed(m Message) string {
	if text, ok := m.Content.TextValue(); ok {
		return text
	}
	var b strings.Builder
	for _, p := range m.Content.PartsValue() {
		switch p.Type {
		case "text":
			b.WriteString("t:")
			b.WriteString(p.Text)
			b.WriteByte('\n')
		case "image_url":
			b.WriteString("img:")
			if p.ImageURL != nil {
				b.WriteString(p.ImageURL.URL)
			}
			b.WriteByte('\n')
		default:
			b.WriteString(p.Type)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func ccPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

type streamEndKind uint8

const (
	streamEndEOF streamEndKind = iota + 1
	streamEndDone
)

func ParseStreamEvents(resp *http.Response, onEvent func(CCStreamEvent) error) error {
	_, err := parseStreamEvents(resp, onEvent)
	return err
}

func parseStreamEvents(resp *http.Response, onEvent func(CCStreamEvent) error) (streamEndKind, error) {
	defer resp.Body.Close()
	reader := bufio.NewReaderSize(resp.Body, 64*1024)
	var dataLines []string
	dataBytes := 0

	dispatch := func() (bool, error) {
		if len(dataLines) == 0 {
			return false, nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = nil
		dataBytes = 0
		if strings.TrimSpace(payload) == "" {
			return false, nil
		}
		if strings.TrimSpace(payload) == "[DONE]" {
			return true, nil
		}
		ev, err := decodeSSEEvent(payload)
		if err != nil {
			return false, err
		}
		if err := onEvent(ev); err != nil {
			return false, err
		}
		return false, nil
	}

	for {
		raw, readErr := readSSELine(reader)
		line := strings.TrimSuffix(raw, "\r")

		switch {
		case line == "":
			done, err := dispatch()
			if err != nil {
				return 0, err
			}
			if done {
				return streamEndDone, nil
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "data:"):
			value := strings.TrimPrefix(line, "data:")
			if strings.HasPrefix(value, " ") {
				value = value[1:]
			}
			dataBytes += len(value)
			if dataBytes > maxSSELineBytes {
				return 0, fmt.Errorf("sse event exceeds %d bytes", maxSSELineBytes)
			}
			dataLines = append(dataLines, value)
		case isSSEFieldLine(line):
		default:
			if len(dataLines) > 0 {
				done, err := dispatch()
				if err != nil {
					return 0, err
				}
				if done {
					return streamEndDone, nil
				}
			}
			dataLines = append(dataLines, strings.TrimSpace(line))
			done, err := dispatch()
			if err != nil {
				return 0, err
			}
			if done {
				return streamEndDone, nil
			}
		}

		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return 0, readErr
			}
			done, err := dispatch()
			if err != nil {
				return 0, err
			}
			if done {
				return streamEndDone, nil
			}
			return streamEndEOF, nil
		}
	}
}

func isSSEFieldLine(line string) bool {
	for _, field := range []string{"event:", "id:", "retry:"} {
		if strings.HasPrefix(line, field) {
			return true
		}
	}
	return false
}

const (
	defaultCCMaxTokens = 64_000
	maximumCCMaxTokens = 200_000
)

func normalizeReasoningEffort(value string) (string, error) {
	effort := strings.ToLower(strings.TrimSpace(value))
	switch effort {
	case "":
		return "", nil
	case "none":
		return "off", nil
	case "minimal":
		return "low", nil
	case "off", "low", "medium", "high", "xhigh", "max":
		return effort, nil
	default:
		return "", &invalidRequestError{message: fmt.Sprintf(
			"unsupported reasoning_effort %q (use one of: off, low, medium, high, xhigh, max)",
			value,
		)}
	}
}

func resolveCatalogReasoningEffort(effort string, supported []string) string {
	if effort == "" || len(supported) == 0 {
		return effort
	}
	cleaned := make([]string, 0, len(supported))
	for _, allowed := range supported {
		trimmed := strings.ToLower(strings.TrimSpace(allowed))
		if trimmed == "" {
			continue
		}
		if trimmed == effort {
			return effort
		}
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) == 0 {
		return effort
	}
	rank := map[string]int{"off": 0, "low": 1, "medium": 2, "high": 3, "xhigh": 4, "max": 5}
	desired, hasDesired := rank[effort]
	if hasDesired {
		bestLower := ""
		bestLowerRank := -1
		for _, allowed := range cleaned {
			allowedRank, ok := rank[allowed]
			if !ok {
				continue
			}
			if allowedRank < desired && allowedRank > bestLowerRank {
				bestLower, bestLowerRank = allowed, allowedRank
			}
		}
		if bestLower != "" {
			return bestLower
		}
	}
	for _, preferred := range []string{"high", "medium", "low", "xhigh", "max"} {
		for _, allowed := range cleaned {
			if allowed == preferred {
				return allowed
			}
		}
	}
	for _, allowed := range cleaned {
		if allowed != "off" {
			return allowed
		}
	}
	return cleaned[0]
}

func validateTemperature(temp *float64) error {
	if temp == nil {
		return nil
	}
	v := *temp
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 2 {
		return &invalidRequestError{message: fmt.Sprintf("temperature must be between 0 and 2, got %v", v)}
	}
	return nil
}

func applyToolChoice(tools []CCTool, raw json.RawMessage) ([]CCTool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return tools, nil
	}

	var mode string
	if err := json.Unmarshal(trimmed, &mode); err == nil {
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "auto", "required":
			return tools, nil
		case "none":
			return []CCTool{}, nil
		default:
			return nil, &invalidRequestError{message: fmt.Sprintf("unsupported tool_choice %q (use one of: auto, none, required, or a function object)", mode)}
		}
	}

	var obj struct {
		Type     string `json:"type"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, &invalidRequestError{message: "tool_choice must be a string or object"}
	}
	if obj.Type != "function" {
		return nil, &invalidRequestError{message: fmt.Sprintf("unsupported tool_choice type %q", obj.Type)}
	}
	target := strings.TrimSpace(obj.Name)
	if obj.Function != nil && strings.TrimSpace(obj.Function.Name) != "" {
		target = strings.TrimSpace(obj.Function.Name)
	}
	if target == "" {
		return nil, &invalidRequestError{message: "tool_choice function requires a non-empty name"}
	}
	for _, t := range tools {
		if t.Name == target {
			return []CCTool{t}, nil
		}
	}
	return nil, &invalidRequestError{message: fmt.Sprintf("tool_choice references unknown tool %q", target)}
}

func openAIToCCWithCatalog(req *ChatRequest, catalog *CatalogStore) (CCRequest, error) {
	tools, err := applyToolChoice(toolsToCC(req.Tools), req.ToolChoice)
	if err != nil {
		return CCRequest{}, err
	}
	msgs, err := messagesToCC(req.Messages)
	if err != nil {
		return CCRequest{}, err
	}
	system := extractSystem(req.Messages)
	if err := validateTemperature(req.Temperature); err != nil {
		return CCRequest{}, err
	}
	if req.N != nil && *req.N != 1 {
		return CCRequest{}, &invalidRequestError{message: fmt.Sprintf("unsupported n=%d (only n=1 is supported)", *req.N)}
	}
	effort, err := normalizeReasoningEffort(req.ReasoningEffort)
	if err != nil {
		return CCRequest{}, err
	}
	resolvedModel := catalog.ResolveCanonical(req.Model)
	modelInfo, hasModel := catalog.Lookup(resolvedModel)
	if hasModel && len(modelInfo.ReasoningEfforts) > 0 && effort != "" {
		effort = resolveCatalogReasoningEffort(effort, modelInfo.ReasoningEfforts)
	}

	cc := CCRequest{
		Config: CCConfig{
			WorkingDir:    "/",
			Date:          time.Now().Format("2006-01-02"),
			Environment:   ccPlatform(),
			Structure:     []string{},
			RecentCommits: []any{},
		},
		Memory:         nil,
		Taste:          nil,
		Skills:         nil,
		PermissionMode: "standard",
		Params: CCParams{
			Model:           resolvedModel,
			Messages:        msgs,
			Tools:           tools,
			System:          system,
			MaxTokens:       req.OutputTokenBudget(),
			Stream:          true,
			Temperature:     req.Temperature,
			ReasoningEffort: effort,
		},
	}
	if cc.Params.MaxTokens <= 0 {
		cc.Params.MaxTokens = defaultCCMaxTokens
	}
	if hasModel && modelInfo.MaxOutputTokens > 0 {
		if cc.Params.MaxTokens > modelInfo.MaxOutputTokens {
			cc.Params.MaxTokens = modelInfo.MaxOutputTokens
		}
	} else if cc.Params.MaxTokens > maximumCCMaxTokens {
		cc.Params.MaxTokens = maximumCCMaxTokens
	}
	return cc, nil
}

func extractSystem(msgs []Message) string {
	var parts []string
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			if text := m.Content.PlainText(); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func messagesToCC(msgs []Message) ([]CCMsg, error) {
	var out []CCMsg
	var pendingToolImages []CCPart
	flushToolImages := func() {
		if len(pendingToolImages) > 0 {
			out = append(out, CCMsg{Role: "user", Content: pendingToolImages})
			pendingToolImages = nil
		}
	}
	toolNames := make(map[string]string)
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			continue
		}
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls {
				if tc.ID != "" && tc.Function.Name != "" {
					toolNames[tc.ID] = tc.Function.Name
				}
			}
		}
		if m.Role == "tool" {
			if m.Name == "" {
				m.Name = toolNames[m.ToolCallID]
			}
			content, hoisted, err := toolContentToCC(m, len(pendingToolImages))
			if err != nil {
				return nil, err
			}
			out = append(out, CCMsg{Role: "tool", Content: content})
			pendingToolImages = append(pendingToolImages, hoisted...)
			continue
		}
		flushToolImages()
		content, err := contentToCC(m)
		if err != nil {
			return nil, err
		}
		out = append(out, CCMsg{Role: roleToCC(m.Role), Content: content})
	}
	flushToolImages()
	return out, nil
}

func roleToCC(role string) string {
	switch role {
	case "assistant", "tool":
		return role
	default:
		return "user"
	}
}

func imagePartToCC(part ContentPart) (CCPart, error) {
	if part.ImageURL == nil || part.ImageURL.URL == "" {
		return CCPart{}, &invalidRequestError{message: "image_url content requires a non-empty url"}
	}
	mediaType, data, err := parseDataURL(part.ImageURL.URL)
	if err != nil {
		return CCPart{}, &invalidRequestError{message: err.Error()}
	}
	return CCPart{
		Type:     "image",
		Image:    "data:" + mediaType + ";base64," + data,
		MimeType: mediaType,
	}, nil
}

func toolContentToCC(m Message, imageOffset int) ([]CCPart, []CCPart, error) {
	if m.ToolCallID == "" {
		return nil, nil, &invalidRequestError{message: "tool message requires tool_call_id"}
	}
	if m.Name == "" {
		return nil, nil, &invalidRequestError{message: fmt.Sprintf("cannot resolve tool name for tool_call_id %q", m.ToolCallID)}
	}
	parts := m.Content.PartsValue()
	var hoistedImages []CCPart
	var textBuf strings.Builder
	wrotePlaceholder := false
	for _, part := range parts {
		switch part.Type {
		case "text":
			if wrotePlaceholder && part.Text != "" && !strings.HasPrefix(part.Text, "\n") {
				textBuf.WriteByte('\n')
			}
			textBuf.WriteString(part.Text)
			wrotePlaceholder = false
		case "image_url":
			imgPart, err := imagePartToCC(part)
			if err != nil {
				return nil, nil, err
			}
			hoistedImages = append(hoistedImages, imgPart)
			if textBuf.Len() > 0 && !strings.HasSuffix(textBuf.String(), "\n") {
				textBuf.WriteByte('\n')
			}
			fmt.Fprintf(&textBuf, "[image %d attached below]", imageOffset+len(hoistedImages))
			wrotePlaceholder = true
		default:
			return nil, nil, &invalidRequestError{message: fmt.Sprintf("unsupported tool result content type %q", part.Type)}
		}
	}
	outputValue := m.Content.PlainText()
	if len(hoistedImages) > 0 {
		outputValue = textBuf.String()
	}
	return []CCPart{{
		Type:       "tool-result",
		ToolCallID: m.ToolCallID,
		ToolName:   m.Name,
		Output: &CCOutput{
			Type:  "text",
			Value: outputValue,
		},
	}}, hoistedImages, nil
}

func contentToCC(m Message) ([]CCPart, error) {
	if m.Role == "tool" {
		parts, _, err := toolContentToCC(m, 0)
		return parts, err
	}

	parts := []CCPart{}
	if m.Role == "assistant" && m.ReasoningContent != "" {
		parts = append(parts, CCPart{Type: "reasoning", Text: m.ReasoningContent})
	}
	if text, ok := m.Content.TextValue(); ok && text != "" {
		parts = append(parts, CCPart{Type: "text", Text: text})
	}
	for _, part := range m.Content.PartsValue() {
		switch part.Type {
		case "text":
			if part.Text != "" {
				parts = append(parts, CCPart{Type: "text", Text: part.Text})
			}
		case "image_url":
			imgPart, err := imagePartToCC(part)
			if err != nil {
				return nil, err
			}
			parts = append(parts, imgPart)
		default:
			return nil, &invalidRequestError{message: fmt.Sprintf("unsupported message content type %q", part.Type)}
		}
	}

	for _, tc := range m.ToolCalls {
		if tc.ID == "" {
			return nil, &invalidRequestError{message: "assistant tool call requires a non-empty id"}
		}
		if tc.Function.Name == "" {
			return nil, &invalidRequestError{message: fmt.Sprintf("assistant tool call %q requires a non-empty function name", tc.ID)}
		}
		input, err := validateToolInputObject(tc.Function.Arguments)
		if err != nil {
			return nil, &invalidRequestError{message: fmt.Sprintf("assistant tool call %q has invalid arguments: %v", tc.ID, err)}
		}
		parts = append(parts, CCPart{
			Type:       "tool-call",
			ToolCallID: tc.ID,
			ToolName:   tc.Function.Name,
			Input:      input,
		})
	}

	return parts, nil
}

func validateToolInputObject(arguments string) (json.RawMessage, error) {
	arguments = strings.TrimSpace(arguments)
	if arguments == "" {
		arguments = "{}"
	}
	decoder := json.NewDecoder(strings.NewReader(arguments))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("arguments must be a JSON object")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("multiple JSON values")
		}
		return nil, fmt.Errorf("trailing content: %w", err)
	}
	return json.RawMessage(arguments), nil
}

func toolsToCC(tools []Tool) []CCTool {
	if tools == nil {
		return []CCTool{}
	}
	out := make([]CCTool, 0, len(tools))
	for _, t := range tools {
		schema := t.Function.Parameters
		if len(schema) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, CCTool{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			InputSchema: schema,
		})
	}
	return out
}

func parseDataURL(rawURL string) (string, string, error) {
	if !strings.HasPrefix(rawURL, "data:") {
		return "", "", fmt.Errorf("image_url must be a base64 data URL")
	}
	after := strings.TrimPrefix(rawURL, "data:")
	parts := strings.SplitN(after, ",", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("image_url contains an invalid data URL")
	}
	if !strings.HasSuffix(parts[0], ";base64") {
		return "", "", fmt.Errorf("image_url data URL must use base64 encoding")
	}
	mediaType := strings.TrimSuffix(parts[0], ";base64")
	if !strings.HasPrefix(mediaType, "image/") {
		return "", "", fmt.Errorf("image_url data URL must contain an image media type")
	}
	if _, err := base64.StdEncoding.DecodeString(parts[1]); err != nil {
		if _, rawErr := base64.RawStdEncoding.DecodeString(parts[1]); rawErr != nil {
			return "", "", fmt.Errorf("image_url contains invalid base64 data: %w", err)
		}
	}
	return mediaType, parts[1], nil
}
