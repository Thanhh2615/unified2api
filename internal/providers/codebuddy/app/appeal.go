package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"unified2api/internal/security"
)

const (
	codeBuddyRestrictedErrorCode = 11140
	restrictedAccountCooldown    = 6 * time.Hour
	codeBuddyRateLimitResetMin   = 1 * time.Second
	codeBuddyRateLimitResetMax   = 24 * time.Hour

	feedbackAPIPath         = "/v2/feedback"
	feedbackPortalPath      = "/portal/feedback"
	appealAuthCodePath      = "/billing/saas/generate-authcode"
	tencentOnlineServiceURL = "https://cloud.tencent.com/online-service?from=connect-us&Is=sdk-floatbar"
	tencentSSOJumpURL       = "https://cloud.tencent.com/login/saas/jumpLoginByCode"
	intlSupportTicketURL    = "https://console.tencentcloud.com/workorder/category"
	intlSupportDocsURL      = "https://www.codebuddy.ai/docs/ide/Support/Contact"
	cnSupportDocsURL        = "https://www.codebuddy.cn/docs/ide/Support/Contact"
	intlSupportEmail        = "workbuddycode_ai@tencent.com"
	intlSupportCCEmail      = "codebuddy_ai@tencent.com"
	cnSupportEmail          = "codebuddy@tencent.com"
)

// AppealResult describes the outcome of a quick-appeal submission along with
// official SSO/ticket/email fallback channels so operators always have a path forward.
type AppealResult struct {
	OK           bool   `json:"ok"`
	AccountID    string `json:"account_id"`
	AccountName  string `json:"account_name"`
	Submitted    bool   `json:"submitted"`
	FeedbackID   string `json:"feedback_id,omitempty"`
	RedirectURL  string `json:"redirect_url,omitempty"`
	SSOAppealURL string `json:"sso_appeal_url,omitempty"`
	SupportURL   string `json:"support_url"`
	DocsURL      string `json:"docs_url"`
	SupportEmail string `json:"support_email"`
	MailtoURL    string `json:"mailto_url"`
	RequestID    string `json:"request_id,omitempty"`
	AppealText   string `json:"appeal_text"`
	EndpointUsed string `json:"endpoint_used,omitempty"`
	SubmitError  string `json:"submit_error,omitempty"`
}

// ExtractUpstreamErrorCode parses a numeric "code" field from a CodeBuddy JSON error body.
func ExtractUpstreamErrorCode(body string) (int, bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return 0, false
	}
	if strings.HasPrefix(trimmed, "{") {
		var payload map[string]any
		if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
			if code, ok := intVal(payload["code"]); ok {
				return code, true
			}
			if errObj, ok := payload["error"].(map[string]any); ok {
				if code, ok := intVal(errObj["code"]); ok {
					return code, true
				}
			}
		}
	}
	if idx := strings.Index(trimmed, `"code"`); idx >= 0 {
		rest := trimmed[idx+len(`"code"`):]
		rest = strings.TrimLeft(rest, " \t\r\n:")
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > 0 {
			if n, err := strconv.Atoi(rest[:end]); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}

// ExtractUpstreamRequestID parses "requestId" / "request_id" from a CodeBuddy error body.
func ExtractUpstreamRequestID(body string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var payload map[string]any
		if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
			if rid := firstNonEmpty(stringVal(payload["requestId"]), stringVal(payload["request_id"])); rid != "" {
				return rid
			}
		}
	}
	for _, key := range []string{`"requestId"`, `"request_id"`} {
		if idx := strings.Index(trimmed, key); idx >= 0 {
			rest := strings.TrimLeft(trimmed[idx+len(key):], " \t\r\n:")
			if strings.HasPrefix(rest, `"`) {
				rest = rest[1:]
				if end := strings.IndexByte(rest, '"'); end > 0 {
					return strings.TrimSpace(rest[:end])
				}
			}
		}
	}
	return ""
}

// IsAccountRestrictedError reports whether an upstream status/body indicates a
// CodeBuddy 11140 account-level risk-control restriction.
func IsAccountRestrictedError(status int, body string) bool {
	if code, ok := ExtractUpstreamErrorCode(body); ok && code == codeBuddyRestrictedErrorCode {
		return true
	}
	lower := strings.ToLower(body)
	if strings.Contains(lower, "restricted due to unusual activity") ||
		strings.Contains(body, "账号存在异常行为，已被限制使用") ||
		strings.Contains(body, "帳號存在異常行為，已被限制使用") {
		return true
	}
	return status == http.StatusForbidden && strings.Contains(lower, "request illegal")
}

// ParseRateLimitReset extracts a remaining cooldown duration from CodeBuddy's
// 429/6004 JSON payload (resetAt or extra.resetAt), clamped to a safe bound.
func ParseRateLimitReset(body string, now time.Time) time.Duration {
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(trimmed, "{") {
		return 0
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return 0
	}
	var ts int64
	if raw, ok := extractUnixTimestamp(payload["resetAt"]); ok {
		ts = raw
	} else if extra, ok := payload["extra"].(map[string]any); ok {
		if raw, ok := extractUnixTimestamp(extra["resetAt"]); ok {
			ts = raw
		}
	}
	if ts <= 0 {
		return 0
	}
	delta := time.Unix(ts, 0).UTC().Sub(now.UTC())
	if delta < codeBuddyRateLimitResetMin {
		return 0
	}
	if delta > codeBuddyRateLimitResetMax {
		return codeBuddyRateLimitResetMax
	}
	return delta
}

func extractUnixTimestamp(raw any) (int64, bool) {
	if raw == nil {
		return 0, false
	}
	if f, ok := floatVal(raw); ok && f > 0 {
		if f >= 1e12 {
			return int64(f / 1000), true
		}
		return int64(f), true
	}
	if s, ok := raw.(string); ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && f > 0 {
			if f >= 1e12 {
				return int64(f / 1000), true
			}
			return int64(f), true
		}
	}
	return 0, false
}

// BuildDefaultAppealMessage creates a concise, structured appeal message containing
// all identifiers requested by Tencent CodeBuddy support for code 11140 review.
func BuildDefaultAppealMessage(acct Account, requestID string) string {
	var lines []string
	lines = append(lines, "Hello CodeBuddy / WorkBuddy Support Team,")
	lines = append(lines, "")
	lines = append(lines, "My account was restricted with error code 11140 (\"Your account has been restricted due to unusual activity\"). I kindly request a manual review to restore normal development access.")
	lines = append(lines, "")
	if email := strings.TrimSpace(acct.Email); email != "" {
		lines = append(lines, "Account Email: "+email)
	} else if name := strings.TrimSpace(acct.Name); name != "" {
		lines = append(lines, "Account Name: "+name)
	}
	if uid := strings.TrimSpace(acct.UserID); uid != "" {
		lines = append(lines, "User ID: "+uid)
	}
	if region := NormalizeRegion(acct.Region); region != "" {
		lines = append(lines, "Region: "+strings.ToUpper(region))
	}
	if rid := strings.TrimSpace(requestID); rid != "" {
		lines = append(lines, "Request ID: "+rid)
	}
	lines = append(lines, "Error Code: 11140 (request illegal)")
	lines = append(lines, "Timestamp (UTC): "+time.Now().UTC().Format(time.RFC3339))
	lines = append(lines, "")
	lines = append(lines, "Thank you for your help.")
	return strings.Join(lines, "\n")
}

// BuildAppealMailtoURL builds the official support email target and pre-filled mailto URI.
func BuildAppealMailtoURL(acct Account, requestID, appealText string) (string, string) {
	isCN := NormalizeRegion(acct.Region) == RegionCN
	to := intlSupportEmail
	cc := intlSupportCCEmail
	if isCN {
		to = cnSupportEmail
		cc = ""
	}
	subject := "Account Restriction Appeal (Error 11140)"
	if rid := strings.TrimSpace(requestID); rid != "" {
		subject += " - RequestID " + rid
	}
	q := url.Values{}
	if cc != "" {
		q.Set("cc", cc)
	}
	q.Set("subject", subject)
	q.Set("body", appealText)
	// Encode spaces as %20 instead of '+' so desktop/web mail clients render cleanly.
	encoded := strings.ReplaceAll(q.Encode(), "+", "%20")
	return to, fmt.Sprintf("mailto:%s?%s", to, encoded)
}

func appealSupportURLs(acct Account) (supportURL, docsURL string) {
	if NormalizeRegion(acct.Region) == RegionCN {
		return tencentOnlineServiceURL, cnSupportDocsURL
	}
	return intlSupportTicketURL, intlSupportDocsURL
}

func appealPlatformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	default:
		return "web"
	}
}

func encodeURIComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func buildSSOAppealJumpURL(authCode string) string {
	return fmt.Sprintf("%s?code=%s&platform=%s&clientUA=%s&s_url=%s",
		tencentSSOJumpURL,
		encodeURIComponent(strings.TrimSpace(authCode)),
		encodeURIComponent("codebuddy"),
		encodeURIComponent(BrowserBillingUA),
		encodeURIComponent(tencentOnlineServiceURL),
	)
}

var errAccountNotFound = errors.New("account not found")

func sanitizeHTTPURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	return parsed.String()
}

// SubmitQuickAppeal submits a direct appeal/feedback ticket via CodeBuddy's official
// feedback endpoint (/v2/feedback with /portal/feedback fallback) and generates the
// official Tencent Cloud SSO appeal link (/billing/saas/generate-authcode) while always
// returning reliable fallback channels (support portal + prefilled mailto + appeal text).
func (rt *Runtime) SubmitQuickAppeal(ctx context.Context, id, customContent string, linkOnly bool) (AppealResult, error) {
	acct, ok := rt.pool.Get(strings.TrimSpace(id))
	if !ok {
		return AppealResult{}, errAccountNotFound
	}

	if NeedsRefresh(acct, time.Now().UTC()) {
		if refreshed, err := rt.oauth.RefreshAccount(ctx, acct); err == nil {
			if applied, ok := rt.pool.ApplyRefreshedAccount(acct, refreshed); ok {
				acct = applied
				_ = rt.PersistConfig()
				rt.notifySecretsChanged()
			}
		}
	}

	reqID := ExtractUpstreamRequestID(acct.LastError)
	appealText := strings.TrimSpace(customContent)
	if appealText == "" {
		appealText = BuildDefaultAppealMessage(acct, reqID)
	}
	supportURL, docsURL := appealSupportURLs(acct)
	supportEmail, mailtoURL := BuildAppealMailtoURL(acct, reqID, appealText)

	res := AppealResult{
		OK:           true,
		AccountID:    acct.ID,
		AccountName:  codeBuddyAccountLabel(acct),
		SupportURL:   supportURL,
		DocsURL:      docsURL,
		SupportEmail: supportEmail,
		MailtoURL:    mailtoURL,
		RequestID:    reqID,
		AppealText:   appealText,
	}

	if !linkOnly {
		feedbackID, redirectURL, usedPath, err := rt.postCodeBuddyFeedback(ctx, acct, appealText)
		if err == nil {
			res.Submitted = true
			res.FeedbackID = feedbackID
			res.RedirectURL = redirectURL
			res.EndpointUsed = usedPath
			rt.logf("[CodeBuddy] Quick appeal submitted | Account = %s | Endpoint = %s | FeedbackID = %s",
				res.AccountName, usedPath, firstNonEmpty(feedbackID, "-"))
		} else {
			res.SubmitError = security.ScrubURLCredentials(err.Error())
			rt.logWarnf("[CodeBuddy] Quick appeal API submission fell back to manual channels | Account = %s | Error = %s",
				res.AccountName, truncateStr(res.SubmitError, 180))
		}
	}

	if ssoURL := rt.fetchAppealSSOURL(ctx, acct); ssoURL != "" {
		res.SSOAppealURL = ssoURL
	}
	return res, nil
}

func (rt *Runtime) postCodeBuddyFeedback(ctx context.Context, acct Account, content string) (string, string, string, error) {
	token := strings.TrimSpace(acct.AccessToken)
	if acct.AuthKind == AuthKindAPIKey {
		token = strings.TrimSpace(acct.APIKey)
	}
	if token == "" {
		return "", "", "", errors.New("account has no usable credential for feedback submission")
	}

	type attemptTarget struct {
		baseURL    string
		path       string
		clientType string
	}
	targets := []attemptTarget{
		{baseURL: ChatBaseURL(acct), path: feedbackAPIPath, clientType: "workbuddy"},
		{baseURL: BillingBaseURL(acct), path: feedbackPortalPath, clientType: "web"},
	}

	var lastErr error
	for i, tgt := range targets {
		fbID, redir, status, err := rt.sendFeedbackMultipart(ctx, acct, token, tgt.baseURL+tgt.path, tgt.clientType, content)
		if err == nil {
			return fbID, redir, tgt.path, nil
		}
		lastErr = err
		// Fall back to /portal/feedback only when /v2/feedback is unavailable (404/405/501).
		if i == 0 && status != http.StatusNotFound && status != http.StatusMethodNotAllowed && status != http.StatusNotImplemented {
			break
		}
	}
	return "", "", "", lastErr
}

func (rt *Runtime) sendFeedbackMultipart(
	ctx context.Context,
	acct Account,
	token, endpoint, clientType, content string,
) (string, string, int, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	machineID := StableUUIDFrom("machine:" + acct.ID)
	_ = mw.WriteField("content", content)
	_ = mw.WriteField("client_type", clientType)
	_ = mw.WriteField("platform", appealPlatformName())
	_ = mw.WriteField("client_version", CodeBuddyCLIVersion)
	_ = mw.WriteField("machine_id", machineID)
	if acct.UserID != "" {
		_ = mw.WriteField("user_id", acct.UserID)
	}
	if err := mw.Close(); err != nil {
		return "", "", 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return "", "", 0, err
	}
	domain := AccountDomain(acct)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", CodeBuddyUserAgent)
	req.Header.Set("X-Domain", domain)
	req.Header.Set("X-Product", "SaaS")
	req.Header.Set("X-Machine-Id", machineID)
	if acct.UserID != "" {
		req.Header.Set("X-User-Id", acct.UserID)
	}
	if acct.EnterpriseID != "" {
		req.Header.Set("X-Enterprise-Id", acct.EnterpriseID)
	}
	if tenantID := firstNonEmpty(acct.TenantID, acct.EnterpriseID); tenantID != "" {
		req.Header.Set("X-Tenant-Id", tenantID)
	}

	resp, err := rt.httpClientForAccount(acct, 15*time.Second).Do(req)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", resp.StatusCode, err
	}

	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := firstNonEmpty(stringVal(parsed["msg"]), stringVal(parsed["message"]), stringVal(parsed["error"]), strings.TrimSpace(string(raw)))
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return "", "", resp.StatusCode, fmt.Errorf("feedback endpoint returned HTTP %d: %s", resp.StatusCode, truncateStr(msg, 180))
	}

	if parsed == nil {
		return "", "", resp.StatusCode, nil
	}
	if success, hasSuccess := parsed["success"].(bool); hasSuccess {
		fbID := firstNonEmpty(stringVal(parsed["feedbackId"]), stringVal(parsed["feedback_id"]))
		redir := sanitizeHTTPURL(firstNonEmpty(stringVal(parsed["redirectUrl"]), stringVal(parsed["redirect_url"])))
		if !success {
			msg := firstNonEmpty(stringVal(parsed["error"]), stringVal(parsed["msg"]), "feedback rejected")
			return fbID, redir, resp.StatusCode, errors.New(msg)
		}
		return fbID, redir, resp.StatusCode, nil
	}

	if code, hasCode := intVal(parsed["code"]); hasCode && code != 0 {
		msg := firstNonEmpty(stringVal(parsed["msg"]), stringVal(parsed["message"]), fmt.Sprintf("code %d", code))
		return "", "", resp.StatusCode, errors.New(msg)
	}
	data, _ := parsed["data"].(map[string]any)
	fbID := firstNonEmpty(
		stringVal(data["feedback_id"]),
		stringVal(data["feedbackId"]),
		stringVal(data["id"]),
		stringVal(parsed["feedback_id"]),
		stringVal(parsed["feedbackId"]),
	)
	redir := sanitizeHTTPURL(firstNonEmpty(
		stringVal(data["redirect_url"]),
		stringVal(data["redirectUrl"]),
		stringVal(parsed["redirect_url"]),
		stringVal(parsed["redirectUrl"]),
	))
	return fbID, redir, resp.StatusCode, nil
}

func (rt *Runtime) fetchAppealSSOURL(ctx context.Context, acct Account) string {
	if acct.AuthKind != AuthKindOAuth || strings.TrimSpace(acct.AccessToken) == "" {
		return ""
	}
	ssoCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	endpoint := BillingBaseURL(acct) + appealAuthCodePath
	req, err := http.NewRequestWithContext(ssoCtx, http.MethodPost, endpoint, bytes.NewReader([]byte("{}")))
	if err != nil {
		return ""
	}
	req.Header = BuildBillingHeaders(acct)
	resp, err := rt.httpClientForAccount(acct, 8*time.Second).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			AuthCode string `json:"auth_code"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&payload); err != nil {
		return ""
	}
	if payload.Code != 0 || strings.TrimSpace(payload.Data.AuthCode) == "" {
		return ""
	}
	return buildSSOAppealJumpURL(payload.Data.AuthCode)
}

func jitteredDuration(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	minMs := int64(base/time.Millisecond) * 7 / 10
	maxMs := int64(base/time.Millisecond) * 13 / 10
	if maxMs <= minMs {
		return base
	}
	n, err := rand.Int(rand.Reader, big.NewInt(maxMs-minMs+1))
	if err != nil {
		return base
	}
	return time.Duration(minMs+n.Int64()) * time.Millisecond
}
