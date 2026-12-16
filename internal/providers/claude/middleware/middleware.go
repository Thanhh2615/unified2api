package middleware

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"unified2api/internal/hub"
	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"

	"github.com/gin-gonic/gin"
)

const (
	AuthCookieName   = "claude2api_auth"
	MirrorCookieName = "unified2api_mirror_session"
	ContextAPIKey    = "api_key"
)

// APIKeyFromHubRecord converts a Hub APIKeyRecord into a Claude repository.APIKey scope model.
func APIKeyFromHubRecord(rec hub.APIKeyRecord) *repository.APIKey {
	if rec.ID == "" && len(rec.ProviderScopes) == 0 {
		return nil
	}
	key := &repository.APIKey{
		KeyRef:    rec.ID,
		Name:      rec.Name,
		Enabled:   rec.Enabled,
		ScopeType: repository.ScopeAll,
	}
	if scope, ok := rec.ProviderScopes["claude"]; ok {
		mode := strings.ToLower(strings.TrimSpace(scope.Mode))
		switch mode {
		case "", repository.ScopeAll:
			key.ScopeType = repository.ScopeAll
		case repository.ScopeAccounts:
			key.ScopeType = repository.ScopeAccounts
			key.ScopeAccounts = slices.Clone(scope.Accounts)
		case repository.ScopePlans:
			key.ScopeType = repository.ScopePlans
			key.ScopePlans = slices.Clone(scope.Plans)
		default:
			key.ScopeType = repository.ScopeAccounts
			key.ScopeAccounts = nil
		}
	}
	return key
}

// APIKeyFromHubContext resolves the Claude APIKey scope model from a Hub gateway context.
func APIKeyFromHubContext(ctx context.Context) *repository.APIKey {
	rec, ok := hub.GatewayAPIKeyFromContext(ctx)
	if !ok {
		return nil
	}
	return APIKeyFromHubRecord(rec)
}

// CurrentAPIKey returns the API key attached to the request via Gin context or Hub gateway context.
func CurrentAPIKey(c *gin.Context) *repository.APIKey {
	if c == nil {
		return nil
	}
	if v, ok := c.Get(ContextAPIKey); ok {
		if k, valid := v.(*repository.APIKey); valid && k != nil {
			return k
		}
	}
	if c.Request != nil {
		return APIKeyFromHubContext(c.Request.Context())
	}
	return nil
}

// AdminAuth 保护管理 API。
func AdminAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if p == "/api/login" || p == "/api/logout" {
			c.Next()
			return
		}
		credential := bearerToken(c.GetHeader("Authorization"))
		if AdminCredentialValid(credential) {
			c.Next()
			return
		}
		if !strings.Contains(p, "/api/") {
			c.Redirect(http.StatusFound, "/")
			c.Abort()
			return
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized or invalid password"})
	}
}

// PoolAuth 保护号池页面和接口。
func PoolAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		credential := RequestCredential(c.Request)
		if apiKey, ok := PoolCredentialAPIKey(credential); ok {
			if apiKey != nil {
				c.Set(ContextAPIKey, apiKey)
			}
			if bearerToken(c.GetHeader("Authorization")) != "" {
				SetAuthCookie(c, credential)
			}
			c.Next()
			return
		}
		if !strings.Contains(c.Request.URL.Path, "/api/") {
			c.Redirect(http.StatusFound, "/")
			c.Abort()
			return
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or missing pool key"})
	}
}

// SetAuthCookie 保存登录凭据。
func SetAuthCookie(c *gin.Context, credential string) {
	secure := c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https"
	c.SetCookie(AuthCookieName, credential, 86400, "/", "", secure, true)
}

func ClearAuthCookie(c *gin.Context) {
	secure := c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https"
	c.SetCookie(AuthCookieName, "", -1, "/", "", secure, true)
}

// SetAuthResponseCookie 同步 artifact 登录凭据。
func SetAuthResponseCookie(w http.ResponseWriter, r *http.Request, credential string) {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name: AuthCookieName, Value: credential, Path: "/", MaxAge: 86400,
		Secure: secure, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

// SetMirrorSessionCookie sets the HTTP-only mirror session cookie without
// forcing Secure over plain HTTP localhost so embedded iframes work across ports.
func SetMirrorSessionCookie(w http.ResponseWriter, r *http.Request, sessionToken string) {
	secure := r != nil && r.TLS != nil
	http.SetCookie(w, &http.Cookie{
		Name:     MirrorCookieName,
		Value:    sessionToken,
		Path:     "/",
		MaxAge:   86400,
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearMirrorSessionCookie expires the mirror session cookie.
func ClearMirrorSessionCookie(w http.ResponseWriter, r *http.Request) {
	secure := r != nil && r.TLS != nil
	http.SetCookie(w, &http.Cookie{
		Name:     MirrorCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// RequestMirrorCredential extracts a mirror credential from the mirror session
// cookie, Authorization Bearer header, or legacy auth cookie.
func RequestMirrorCredential(r *http.Request) string {
	if cookie, err := r.Cookie(MirrorCookieName); err == nil && cookie.Value != "" {
		return cookie.Value
	}
	if credential := bearerToken(r.Header.Get("Authorization")); credential != "" {
		return credential
	}
	if cookie, err := r.Cookie(AuthCookieName); err == nil && cookie.Value != "" {
		return cookie.Value
	}
	return ""
}

// MirrorAuth enforces Hub mirror credential validation when configured.
func MirrorAuth(validate func(string) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		cred := RequestMirrorCredential(c.Request)
		ok := false
		if validate != nil {
			ok = validate(cred)
		} else {
			ok = PoolCredentialValid(cred)
		}
		if ok {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
	}
}

// RequestCredential 读取 Bearer 或 Cookie。
func RequestCredential(r *http.Request) string {
	if credential := bearerToken(r.Header.Get("Authorization")); credential != "" {
		return credential
	}
	cookie, err := r.Cookie(AuthCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func AdminCredentialValid(credential string) bool {
	pw := config.Get().AdminPassword
	return pw != "" && credential == pw
}

// PoolCredentialAPIKey verifies credential as admin or enabled API key, returning nil key for admin access.
func PoolCredentialAPIKey(credential string) (*repository.APIKey, bool) {
	if AdminCredentialValid(credential) {
		return nil, true
	}
	if apiKey := repository.APIKeyByValue(credential); apiKey != nil {
		return apiKey, true
	}
	return nil, false
}

func PoolCredentialValid(credential string) bool {
	_, ok := PoolCredentialAPIKey(credential)
	return ok
}

// APIKey 保护 2api。
func APIKey() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := bearerToken(c.GetHeader("Authorization"))
		if token == "" {
			token = strings.TrimSpace(c.GetHeader("x-api-key"))
		}
		// 后台在线测试可复用管理密码。
		if pw := config.Get().AdminPassword; pw != "" && token == pw {
			c.Next()
			return
		}
		if apiKey := repository.APIKeyByValue(token); apiKey != nil {
			c.Set(ContextAPIKey, apiKey)
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{"message": "invalid API key", "type": "invalid_request_error"},
		})
	}
}

// bearerToken 解析 Bearer token。
func bearerToken(h string) string {
	h = strings.TrimSpace(h)
	if len(h) >= 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return h
}
