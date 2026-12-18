package app

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"
)

const (
	EndpointIntlCLI  = "https://www.codebuddy.ai"
	EndpointIntlWork = "https://www.workbuddy.ai"
	EndpointCNCLI    = "https://copilot.tencent.com"
	EndpointCNWeb    = "https://www.codebuddy.cn"
	EndpointCNWork   = "https://www.workbuddy.cn"
	BrowserBillingUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
)

// NormalizeRegion converts loose region names to canonical "intl" or "cn".
func NormalizeRegion(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cn", "china", "domestic", "codebuddy-cn":
		return RegionCN
	default:
		return RegionIntl
	}
}

// NormalizeDomain validates and extracts a known CodeBuddy/WorkBuddy host.
func NormalizeDomain(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "www.codebuddy.ai", "codebuddy.ai":
		return "www.codebuddy.ai"
	case "www.workbuddy.ai", "workbuddy.ai":
		return "www.workbuddy.ai"
	case "www.codebuddy.cn", "codebuddy.cn":
		return "www.codebuddy.cn"
	case "www.workbuddy.cn", "workbuddy.cn":
		return "www.workbuddy.cn"
	case "copilot.tencent.com":
		return "copilot.tencent.com"
	default:
		return ""
	}
}

// DecodeJWTClaims parses unverified JWT payload claims for routing/attribution only.
func DecodeJWTClaims(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[1] == "" {
		return nil
	}
	payload := parts[1]
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		padded := payload + strings.Repeat("=", (4-len(payload)%4)%4)
		raw, err = base64.URLEncoding.DecodeString(padded)
		if err != nil {
			return nil
		}
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil
	}
	return claims
}

// DetectRegion resolves canonical region from explicit domain, JWT issuer, or fallback.
func DetectRegion(domain, accessToken, fallback string) string {
	checkHost := func(h string) string {
		switch h {
		case "www.codebuddy.ai", "www.workbuddy.ai":
			return RegionIntl
		case "www.codebuddy.cn", "www.workbuddy.cn", "copilot.tencent.com":
			return RegionCN
		default:
			return ""
		}
	}
	if h := NormalizeDomain(domain); h != "" {
		if r := checkHost(h); r != "" {
			return r
		}
	}
	if claims := DecodeJWTClaims(accessToken); claims != nil {
		if iss, ok := claims["iss"].(string); ok {
			if h := NormalizeDomain(iss); h != "" {
				if r := checkHost(h); r != "" {
					return r
				}
			}
		}
	}
	return NormalizeRegion(fallback)
}

// ChatBaseURL returns the fixed upstream inference base URL for an account.
func ChatBaseURL(acct Account) string {
	domain := NormalizeDomain(acct.Domain)
	if domain == "www.workbuddy.ai" {
		return EndpointIntlWork
	}
	if domain == "www.workbuddy.cn" {
		return EndpointCNWork
	}
	if NormalizeRegion(acct.Region) == RegionCN {
		return EndpointCNCLI
	}
	return EndpointIntlCLI
}

// BillingBaseURL returns the fixed product website base URL used for billing/check-in.
func BillingBaseURL(acct Account) string {
	domain := NormalizeDomain(acct.Domain)
	switch domain {
	case "www.workbuddy.ai":
		return EndpointIntlWork
	case "www.workbuddy.cn":
		return EndpointCNWork
	case "www.codebuddy.cn":
		return EndpointCNWeb
	case "www.codebuddy.ai":
		return EndpointIntlCLI
	}
	if NormalizeRegion(acct.Region) == RegionCN {
		return EndpointCNWeb
	}
	return EndpointIntlCLI
}

// OAuthBaseURL returns the fixed OAuth endpoint base URL for a region.
func OAuthBaseURL(region string) string {
	if NormalizeRegion(region) == RegionCN {
		return EndpointCNWeb
	}
	return EndpointIntlCLI
}

// AccountDomain returns the canonical X-Domain header value for an account.
func AccountDomain(acct Account) string {
	if h := NormalizeDomain(acct.Domain); h != "" {
		return h
	}
	if NormalizeRegion(acct.Region) == RegionCN {
		return "www.codebuddy.cn"
	}
	return "www.codebuddy.ai"
}

func randomHex(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// StableUUIDFrom derives a deterministic RFC-4122 v5-shaped UUID from a session key.
func StableUUIDFrom(key string) string {
	sum := sha1.Sum([]byte(key))
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

var clientSessionHeaderNames = []string{
	"X-Conversation-ID",
	"X-Session-Id",
	"X-Claude-Code-Session-Id",
	"X-Opencode-Session",
	"Session-Id",
}

// ExtractClientSessionKey extracts a stable inbound session/conversation key from
// client headers or request body fields for sticky account routing and conversation IDs.
func ExtractClientSessionKey(clientHeaders http.Header, body map[string]any) string {
	if clientHeaders != nil {
		for _, name := range clientSessionHeaderNames {
			if val := strings.TrimSpace(clientHeaders.Get(name)); val != "" {
				return val
			}
		}
	}
	if body != nil {
		for _, key := range []string{"conversation_id", "session_id", "prompt_cache_key"} {
			if val, ok := body[key].(string); ok && strings.TrimSpace(val) != "" {
				return strings.TrimSpace(val)
			}
		}
		if meta, ok := body["metadata"].(map[string]any); ok {
			if val, ok := meta["session_id"].(string); ok && strings.TrimSpace(val) != "" {
				return strings.TrimSpace(val)
			}
		}
	}
	return ""
}

// ResolveConversationID derives a stable conversation ID from inbound client headers
// or request body session fields, scoped to the selected account ID.
func ResolveConversationID(clientHeaders http.Header, body map[string]any, accountID string) string {
	if clientHeaders != nil {
		if cid := strings.TrimSpace(clientHeaders.Get("X-Conversation-ID")); cid != "" {
			return cid
		}
	}
	if sessionKey := ExtractClientSessionKey(clientHeaders, body); sessionKey != "" {
		return StableUUIDFrom(accountID + ":" + sessionKey)
	}
	return randomUUID()
}

// BuildUpstreamHeaders constructs required CodeBuddy CLI / WorkBuddy API-key headers
// including X-Conversation-* channel verification headers.
func BuildUpstreamHeaders(acct Account, clientHeaders http.Header, body map[string]any) http.Header {
	h := make(http.Header)
	baseURL := ChatBaseURL(acct)
	convID := ResolveConversationID(clientHeaders, body, acct.ID)
	reqID := ""
	msgID := ""
	convReqID := ""
	if clientHeaders != nil {
		reqID = strings.TrimSpace(clientHeaders.Get("X-Request-ID"))
		msgID = strings.TrimSpace(clientHeaders.Get("X-Conversation-Message-ID"))
		convReqID = strings.TrimSpace(clientHeaders.Get("X-Conversation-Request-ID"))
	}
	if msgID == "" {
		msgID = randomHex(16)
	}
	if reqID == "" {
		reqID = msgID
	}
	if convReqID == "" {
		convReqID = randomHex(16)
	}

	h.Set("Accept", "application/json")
	h.Set("Content-Type", "application/json")
	h.Set("X-Conversation-ID", convID)
	h.Set("X-Conversation-Request-ID", convReqID)
	h.Set("X-Conversation-Message-ID", msgID)
	h.Set("X-Request-ID", reqID)
	h.Set("X-Product", "SaaS")
	h.Set("X-Agent-Intent", "craft")
	h.Set("X-Requested-With", "XMLHttpRequest")

	if acct.AuthKind == AuthKindAPIKey && strings.HasPrefix(strings.TrimSpace(acct.APIKey), "ck_") {
		key := strings.TrimSpace(acct.APIKey)
		product := "WorkBuddy"
		if NormalizeRegion(acct.Region) == RegionIntl {
			product = "workbuddy-ai"
		}
		tail := key
		if len(tail) > 8 {
			tail = tail[len(tail)-8:]
		}
		h.Set("Authorization", "Bearer "+key)
		h.Set("X-API-Key", key)
		h.Set("X-User-Id", "anonymous_"+tail)
		h.Set("User-Agent", fmt.Sprintf("WorkBuddy/%s %s/%s CLI/%s", WorkBuddyVersion, product, WorkBuddyVersion, CodeBuddyCLIVersion))
		h.Set("X-IDE-Type", "WorkBuddy")
		h.Set("X-IDE-Name", "WorkBuddy")
		h.Set("X-IDE-Version", WorkBuddyVersion)
		h.Set("X-Agent-Purpose", "conversation")
		h.Set("X-Agent-Type", "main")
		h.Set("X-Agent-Runtime", "local-agent")
		return h
	}

	token := strings.TrimSpace(acct.AccessToken)
	domain := AccountDomain(acct)
	origin := "https://" + domain
	if parsed, err := url.Parse(baseURL); err == nil && parsed.Host != "" && domain == "" {
		origin = parsed.Scheme + "://" + parsed.Host
	}

	h.Set("Authorization", "Bearer "+token)
	h.Set("User-Agent", CodeBuddyUserAgent)
	h.Set("Origin", origin)
	h.Set("Referer", origin+"/")
	h.Set("X-Domain", domain)
	h.Set("X-IDE-Name", "CLI")
	h.Set("X-IDE-Type", "CLI")
	h.Set("X-IDE-Version", CodeBuddyCLIVersion)
	h.Set("X-Product-Version", CodeBuddyCLIVersion)
	h.Set("X-Client-Platform", "web")
	h.Set("x-stainless-arch", runtime.GOARCH)
	h.Set("x-stainless-lang", "js")
	h.Set("x-stainless-os", runtime.GOOS)
	h.Set("x-stainless-package-version", CodeBuddyCLIVersion)
	h.Set("x-stainless-retry-count", "0")
	h.Set("x-stainless-runtime", "node")

	if acct.UserID != "" {
		h.Set("X-User-Id", acct.UserID)
	}
	if acct.EnterpriseID != "" {
		h.Set("X-Enterprise-Id", acct.EnterpriseID)
	}
	tenantID := acct.TenantID
	if tenantID == "" {
		tenantID = acct.EnterpriseID
	}
	if tenantID != "" {
		h.Set("X-Tenant-Id", tenantID)
	}
	return h
}

// BuildOAuthTraceHeaders builds unauthenticated trace headers for /v2/plugin/auth/*.
func BuildOAuthTraceHeaders(baseURL string) http.Header {
	h := make(http.Header)
	host := "www.codebuddy.ai"
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host = u.Host
	}
	reqID := randomHex(16)
	spanID := randomHex(8)
	h.Set("Accept", "application/json, text/plain, */*")
	h.Set("Cache-Control", "no-cache")
	h.Set("Pragma", "no-cache")
	h.Set("Content-Type", "application/json")
	h.Set("User-Agent", "CLI/1.0.8 CodeBuddy/1.0.8")
	h.Set("X-Domain", host)
	h.Set("X-No-Authorization", "true")
	h.Set("X-No-Department-Info", "true")
	h.Set("X-No-Enterprise-Id", "true")
	h.Set("X-No-User-Id", "true")
	h.Set("X-Product", "SaaS")
	h.Set("X-Request-ID", reqID)
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("X-B3-ParentSpanId", "")
	h.Set("X-B3-Sampled", "1")
	h.Set("X-B3-SpanId", spanID)
	h.Set("X-B3-TraceId", reqID)
	h.Set("b3", fmt.Sprintf("%s-%s-1-", reqID, spanID))
	return h
}

// BuildBillingHeaders builds headers for CodeBuddy website quota and check-in APIs.
func BuildBillingHeaders(acct Account) http.Header {
	h := make(http.Header)
	host := BillingBaseURL(acct)
	token := strings.TrimSpace(acct.AccessToken)
	if token == "" {
		token = strings.TrimSpace(acct.APIKey)
	}
	h.Set("Accept", "application/json, text/plain, */*")
	h.Set("Content-Type", "application/json")
	h.Set("Authorization", "Bearer "+token)
	h.Set("Origin", host)
	h.Set("Referer", host+"/profile/plans-usage")
	h.Set("User-Agent", BrowserBillingUA)
	h.Set("X-Client-Platform", "web")
	h.Set("X-Domain", AccountDomain(acct))
	if acct.UserID != "" {
		h.Set("X-User-Id", acct.UserID)
	}
	if acct.EnterpriseID != "" {
		h.Set("X-Enterprise-Id", acct.EnterpriseID)
	}
	tenantID := acct.TenantID
	if tenantID == "" {
		tenantID = acct.EnterpriseID
	}
	if tenantID != "" {
		h.Set("X-Tenant-Id", tenantID)
	}
	return h
}
