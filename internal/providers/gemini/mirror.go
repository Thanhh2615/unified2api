package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/providers/gemini/engine"
	"unified2api/internal/proxyintel"
)

const (
	defaultMirrorListen   = "127.0.0.1:8790"
	geminiUpstreamHost    = "gemini.google.com"
	geminiAccountCookie   = "gemini_pool_acct"
	mirrorCompanionPrefix = "/__u2a_host/"
	maxMirrorRewrite      = 10 << 20
)

var (
	mirrorCompanionAuthHosts = map[string]bool{
		"geminiweb-pa.clients6.google.com": true,
		"push.clients6.google.com":         true,
		"waa-pa.clients6.google.com":       true,
		"ogads-pa.clients6.google.com":     true,
		"content-push.googleapis.com":      true,
	}
	mirrorForwardReqHdr = map[string]bool{
		"accept":           true,
		"accept-language":  true,
		"content-type":     true,
		"x-same-domain":    true,
		"x-requested-with": true,
		"x-server-token":   true,
		"x-client-data":    true,
		"sec-fetch-dest":   true,
		"sec-fetch-mode":   true,
	}
	mirrorStripRespHdr = map[string]bool{
		"content-encoding":                    true,
		"content-length":                      true,
		"transfer-encoding":                   true,
		"connection":                          true,
		"content-security-policy":             true,
		"content-security-policy-report-only": true,
		"x-frame-options":                     true,
		"strict-transport-security":           true,
		"report-to":                           true,
		"nel":                                 true,
		"alt-svc":                             true,
		"cross-origin-opener-policy":          true,
		"cross-origin-embedder-policy":        true,
		"cross-origin-resource-policy":        true,
	}
	mirrorRewriteCT = []string{
		"text/html",
		"application/javascript",
		"text/javascript",
		"application/json",
		"text/css",
	}
)

type geminiMirrorCtxKey struct{}

type geminiMirrorCtx struct {
	account      *engine.MirrorAccountSecret
	eng          *engine.Engine
	isIframe     bool
	webuiOrigins func() []string
	mirrorOrigin string
	upstreamHost string
	upstreamPath string
}

type geminiMirrorTransport struct {
	mu      sync.RWMutex
	direct  *http.Transport
	proxied map[string]*http.Transport
}

func newGeminiMirrorTransport() *geminiMirrorTransport {
	return &geminiMirrorTransport{
		direct: &http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 20,
			IdleConnTimeout:     90 * time.Second,
			ForceAttemptHTTP2:   true,
		},
		proxied: make(map[string]*http.Transport),
	}
}

func (t *geminiMirrorTransport) transportFor(proxyRaw string) http.RoundTripper {
	proxyRaw = strings.TrimSpace(proxyRaw)
	if proxyRaw == "" {
		return t.direct
	}
	t.mu.RLock()
	tr, ok := t.proxied[proxyRaw]
	t.mu.RUnlock()
	if ok {
		return tr
	}
	parsed, err := url.Parse(proxyRaw)
	if err != nil {
		return t.direct
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok = t.proxied[proxyRaw]; ok {
		return tr
	}
	tr = &http.Transport{
		Proxy:               http.ProxyURL(parsed),
		MaxIdleConns:        50,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   false,
	}
	proxyintel.AttachConnectDiagnostics(tr)
	t.proxied[proxyRaw] = tr
	return tr
}

func (t *geminiMirrorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	proxyURL := ""
	if mc, ok := req.Context().Value(geminiMirrorCtxKey{}).(*geminiMirrorCtx); ok && mc != nil && mc.account != nil {
		proxyURL = mc.account.ProxyURL
	}
	return t.transportFor(proxyURL).RoundTrip(req)
}

func (p *Provider) MirrorListenAddr() string {
	if p.store != nil {
		if entry, ok := p.store.ProviderEntry(providerID); ok && entry.Mirror != nil {
			if listen := strings.TrimSpace(entry.Mirror.Listen); listen != "" {
				return listen
			}
		}
	}
	return defaultMirrorListen
}

func (p *Provider) mirrorConfig() hub.MirrorConfig {
	cfg := hub.MirrorConfig{
		Enabled:          false,
		Listen:           defaultMirrorListen,
		LegacyAPIEnabled: false,
	}
	if p.store != nil {
		if entry, ok := p.store.ProviderEntry(providerID); ok && entry.Mirror != nil {
			cfg = *entry.Mirror
		}
	}
	if strings.TrimSpace(cfg.Listen) == "" {
		cfg.Listen = defaultMirrorListen
	}
	return cfg
}

// MirrorHandler returns the isolated Gemini Web Mirror reverse proxy protected by
// Hub single-use launch tickets and frame-ancestors CSP.
func (p *Provider) MirrorHandler(opts hub.MirrorOptions) (http.Handler, error) {
	rp := p.buildMirrorReverseProxy()

	mux := http.NewServeMux()
	mux.HandleFunc("/__hub_launch", p.mirrorLaunchHandler(opts))
	mux.HandleFunc("/pool/select", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "account selection requires a new mirror launch", http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p.serveMirrorProxy(w, r, rp, opts)
	})

	return hub.FrameAncestorsMiddleware(opts.WebUIOrigins)(mux), nil
}

func (p *Provider) mirrorLaunchHandler(opts hub.MirrorOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if opts.ConsumeTicket == nil {
			http.Error(w, "mirror launch unavailable", http.StatusServiceUnavailable)
			return
		}
		ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
		accountTarget, sessionToken, ok := opts.ConsumeTicket(ticket)
		if !ok || sessionToken == "" {
			if validateGeminiMirrorCredential(r, opts) {
				if targetPath, valid := p.existingMirrorTargetPath(r); valid {
					http.Redirect(w, r, targetPath, http.StatusFound)
				} else {
					writeGeminiMirrorAuthNeeded(w, r, "", opts.WebUIOrigins)
				}
				return
			}
			http.Error(w, "invalid or expired launch ticket", http.StatusUnauthorized)
			return
		}

		eng := p.activeEngine()
		if eng == nil {
			http.Error(w, "gemini engine unavailable", http.StatusServiceUnavailable)
			return
		}
		id, err := strconv.ParseInt(strings.TrimSpace(accountTarget), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "invalid account id", http.StatusBadRequest)
			return
		}
		acct := eng.MirrorAccountByID(id)
		if acct == nil {
			http.Error(w, "account not found or disabled", http.StatusNotFound)
			return
		}

		setGeminiMirrorSessionCookie(w, r, sessionToken)
		http.SetCookie(w, &http.Cookie{
			Name:     geminiAccountCookie,
			Value:    strconv.FormatInt(acct.ID, 10),
			Path:     "/",
			MaxAge:   31536000,
			SameSite: http.SameSiteLaxMode,
			Secure:   r.TLS != nil,
		})
		targetPath := "/app"
		if acct.AuthUser > 0 {
			targetPath = fmt.Sprintf("/u/%d/app", acct.AuthUser)
		}
		http.Redirect(w, r, targetPath, http.StatusFound)
	}
}

func selectedGeminiMirrorAccount(eng *engine.Engine, r *http.Request) *engine.MirrorAccountSecret {
	if eng == nil {
		return nil
	}
	c, err := r.Cookie(geminiAccountCookie)
	if err != nil {
		return eng.PickMirrorAccount()
	}
	id, err := strconv.ParseInt(strings.TrimSpace(c.Value), 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	return eng.MirrorAccountByID(id)
}

func (p *Provider) existingMirrorTargetPath(r *http.Request) (string, bool) {
	acct := selectedGeminiMirrorAccount(p.activeEngine(), r)
	if acct == nil {
		return "", false
	}
	if acct.AuthUser > 0 {
		return fmt.Sprintf("/u/%d/app", acct.AuthUser), true
	}
	return "/app", true
}

func resolveGeminiMirrorUpstream(reqPath string) (host, targetPath string, allowed bool) {
	if !strings.HasPrefix(reqPath, mirrorCompanionPrefix) {
		return geminiUpstreamHost, reqPath, true
	}
	rest := strings.TrimPrefix(reqPath, mirrorCompanionPrefix)
	rawHost, tail, hasSlash := strings.Cut(rest, "/")
	host = strings.ToLower(strings.TrimSpace(rawHost))
	if host == "" || strings.ContainsAny(host, " \t\r\n\\:@") {
		return "", "", false
	}
	if hasSlash {
		targetPath = "/" + tail
	} else {
		targetPath = "/"
	}
	if strings.Contains(targetPath, "..") {
		return "", "", false
	}
	if mirrorCompanionAuthHosts[host] {
		return host, targetPath, true
	}
	if host == "www.gstatic.com" && (strings.HasPrefix(targetPath, "/bg3/") || strings.HasPrefix(targetPath, "/gemini/")) {
		return host, targetPath, true
	}
	return "", "", false
}

func shouldForwardGeminiMirrorHeader(lowerKey string) bool {
	if mirrorForwardReqHdr[lowerKey] {
		return true
	}
	if lowerKey == "x-goog-authuser" {
		return false
	}
	return strings.HasPrefix(lowerKey, "x-goog-") ||
		strings.HasPrefix(lowerKey, "x-webchannel-") ||
		strings.HasPrefix(lowerKey, "x-upload-")
}

func injectWebChannelAuthHeaders(u *url.URL, auth string, authUser int, hasCookie bool) {
	if u == nil || u.RawQuery == "" {
		return
	}
	if !strings.Contains(u.RawQuery, "httpHeaders") {
		return
	}
	q := u.Query()
	raw := q.Get("$httpHeaders")
	if raw == "" {
		return
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines)+2)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "authorization:") || strings.HasPrefix(lower, "x-goog-authuser:") {
			continue
		}
		kept = append(kept, trimmed)
	}
	if hasCookie && auth != "" {
		kept = append(kept, "Authorization:"+auth)
		kept = append(kept, "X-Goog-AuthUser:"+strconv.Itoa(authUser))
	}
	q.Set("$httpHeaders", strings.Join(kept, "\r\n")+"\r\n")
	u.RawQuery = q.Encode()
}

func geminiMirrorRewritePairs(mirrorOrigin string) [][2]string {
	prefix := mirrorOrigin + mirrorCompanionPrefix
	escapedOrigin := strings.ReplaceAll(mirrorOrigin, "/", `\/`)
	escapedPrefix := strings.ReplaceAll(prefix, "/", `\/`)
	return [][2]string{
		{"https://" + geminiUpstreamHost, mirrorOrigin},
		{`https:\/\/` + geminiUpstreamHost, escapedOrigin},
		{"https://geminiweb-pa.clients6.google.com", prefix + "geminiweb-pa.clients6.google.com"},
		{`https:\/\/geminiweb-pa.clients6.google.com`, escapedPrefix + "geminiweb-pa.clients6.google.com"},
		{"https://push.clients6.google.com", prefix + "push.clients6.google.com"},
		{`https:\/\/push.clients6.google.com`, escapedPrefix + "push.clients6.google.com"},
		{"https://waa-pa.clients6.google.com", prefix + "waa-pa.clients6.google.com"},
		{`https:\/\/waa-pa.clients6.google.com`, escapedPrefix + "waa-pa.clients6.google.com"},
		{"https://ogads-pa.clients6.google.com", prefix + "ogads-pa.clients6.google.com"},
		{`https:\/\/ogads-pa.clients6.google.com`, escapedPrefix + "ogads-pa.clients6.google.com"},
		{"https://content-push.googleapis.com", prefix + "content-push.googleapis.com"},
		{`https:\/\/content-push.googleapis.com`, escapedPrefix + "content-push.googleapis.com"},
		{"https://www.gstatic.com/bg3/", prefix + "www.gstatic.com/bg3/"},
		{`https:\/\/www.gstatic.com\/bg3\/`, escapedPrefix + `www.gstatic.com\/bg3\/`},
		{"https://www.gstatic.com/gemini/", prefix + "www.gstatic.com/gemini/"},
		{`https:\/\/www.gstatic.com\/gemini\/`, escapedPrefix + `www.gstatic.com\/gemini\/`},
	}
}

func rewriteGeminiMirrorString(s, mirrorOrigin string) string {
	for _, pair := range geminiMirrorRewritePairs(mirrorOrigin) {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

func rewriteGeminiMirrorBytes(data []byte, mirrorOrigin string) []byte {
	out := data
	for _, pair := range geminiMirrorRewritePairs(mirrorOrigin) {
		out = bytes.ReplaceAll(out, []byte(pair[0]), []byte(pair[1]))
	}
	return out
}

func (p *Provider) serveMirrorProxy(w http.ResponseWriter, r *http.Request, rp *httputil.ReverseProxy, opts hub.MirrorOptions) {
	if !validateGeminiMirrorCredential(r, opts) {
		writeGeminiMirrorAuthNeeded(w, r, "", opts.WebUIOrigins)
		return
	}
	targetHost, targetPath, allowed := resolveGeminiMirrorUpstream(r.URL.Path)
	if !allowed {
		http.NotFound(w, r)
		return
	}
	if targetHost == "www.gstatic.com" && r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	eng := p.activeEngine()
	if eng == nil {
		http.Error(w, "gemini engine is not available", http.StatusServiceUnavailable)
		return
	}

	acct := selectedGeminiMirrorAccount(eng, r)
	if acct == nil {
		writeGeminiMirrorAuthNeeded(w, r, "", opts.WebUIOrigins)
		return
	}
	if targetHost == geminiUpstreamHost && !geminiMirrorSlotMatches(targetPath, acct.AuthUser) {
		http.Error(w, "selected Gemini account does not match the requested slot; reload the mirror", http.StatusConflict)
		return
	}
	if targetHost == geminiUpstreamHost && acct.AuthUser > 0 && r.Method != http.MethodGet && r.Method != http.MethodHead &&
		!strings.HasPrefix(targetPath, "/u/") {
		http.Error(w, "selected Gemini account requires an explicit request slot; reload the mirror", http.StatusConflict)
		return
	}

	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	mirrorOrigin := scheme + "://" + r.Host

	mc := &geminiMirrorCtx{
		account:      acct,
		eng:          eng,
		isIframe:     strings.EqualFold(r.Header.Get("Sec-Fetch-Dest"), "iframe"),
		webuiOrigins: opts.WebUIOrigins,
		mirrorOrigin: mirrorOrigin,
		upstreamHost: targetHost,
		upstreamPath: targetPath,
	}

	rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), geminiMirrorCtxKey{}, mc)))
}

func geminiMirrorSlotMatches(path string, selected int) bool {
	if !strings.HasPrefix(path, "/u/") {
		return true
	}
	part, _, _ := strings.Cut(strings.TrimPrefix(path, "/u/"), "/")
	slot, err := strconv.Atoi(part)
	return err == nil && slot == selected
}

func (p *Provider) buildMirrorReverseProxy() *httputil.ReverseProxy {
	transport := newGeminiMirrorTransport()
	return &httputil.ReverseProxy{
		Transport:      transport,
		FlushInterval:  -1,
		Director:       geminiMirrorDirector,
		ModifyResponse: geminiMirrorModifyResponse,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) || errors.Is(err, http.ErrAbortHandler) {
				return
			}
			slog.Error("[gemini-mirror] upstream request failed", "method", r.Method, "path", r.URL.Path, "error", err)
			http.Error(w, "upstream gateway error", http.StatusBadGateway)
		},
	}
}

func geminiMirrorDirector(req *http.Request) {
	mc, _ := req.Context().Value(geminiMirrorCtxKey{}).(*geminiMirrorCtx)
	if mc == nil || mc.account == nil {
		return
	}

	targetHost := mc.upstreamHost
	if targetHost == "" {
		targetHost = geminiUpstreamHost
	}

	orig := req.Header.Clone()
	req.URL.Scheme = "https"
	req.URL.Host = targetHost
	req.Host = targetHost
	if mc.upstreamPath != "" {
		req.URL.Path = mc.upstreamPath
		req.URL.RawPath = ""
	}
	if targetHost == geminiUpstreamHost && (req.URL.Path == "/" || req.URL.Path == "" || req.URL.Path == "/app") {
		if mc.account.AuthUser > 0 {
			req.URL.Path = fmt.Sprintf("/u/%d/app", mc.account.AuthUser)
		} else {
			req.URL.Path = "/app"
		}
	}

	req.Header = http.Header{}
	if mc.eng != nil {
		mc.eng.ApplyMirrorBrowserHeaders(req)
	}
	for k, vs := range orig {
		lk := strings.ToLower(k)
		if shouldForwardGeminiMirrorHeader(lk) {
			for _, v := range vs {
				req.Header.Set(k, v)
			}
		}
	}

	upstreamOrigin := "https://" + geminiUpstreamHost
	req.Header.Set("Origin", upstreamOrigin)
	req.Header.Set("Referer", upstreamOrigin+"/")

	if targetHost == "www.gstatic.com" {
		req.Header.Del("Cookie")
		req.Header.Del("Authorization")
		return
	}

	if mc.account.Cookie != "" {
		req.Header.Set("Cookie", mc.account.Cookie)
	}
	auth := ""
	if mc.eng != nil {
		auth = mc.eng.BuildMirrorSAPISIDHash(mc.account.Cookie)
	}
	hasAccountCookie := strings.TrimSpace(mc.account.Cookie) != ""
	isWebChannel := targetHost != geminiUpstreamHost && strings.Contains(req.URL.Path, "processSession")
	if isWebChannel {
		injectWebChannelAuthHeaders(req.URL, auth, mc.account.AuthUser, hasAccountCookie)
		req.Header.Del("Authorization")
		req.Header.Del("X-Goog-AuthUser")
		return
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Goog-AuthUser", strconv.Itoa(mc.account.AuthUser))
	} else if origAuthUser := strings.TrimSpace(orig.Get("X-Goog-AuthUser")); origAuthUser != "" {
		req.Header.Set("X-Goog-AuthUser", origAuthUser)
	}
	if targetHost != geminiUpstreamHost {
		injectWebChannelAuthHeaders(req.URL, auth, mc.account.AuthUser, hasAccountCookie)
	}
}

func geminiMirrorModifyResponse(resp *http.Response) error {
	mc, _ := resp.Request.Context().Value(geminiMirrorCtxKey{}).(*geminiMirrorCtx)
	if mc == nil {
		return nil
	}

	if mc.eng != nil && mc.account != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 &&
		strings.EqualFold(resp.Request.URL.Hostname(), geminiUpstreamHost) {
		mc.eng.ApplyMirrorCookieRefresh(mc.account, geminiMirrorRefreshCookies(resp))
	}
	// Never expose upstream account cookies to the shared mirror-origin cookie jar.
	resp.Header.Del("Set-Cookie")
	if mc.account != nil && mc.account.AuthUser > 0 && resp.StatusCode >= 300 && resp.StatusCode < 400 &&
		geminiMirrorRedirectsToDefault(resp.Header.Get("Location")) {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		payload := []byte("Gemini account slot is unavailable; verify the selected account and slot, then reload the mirror.")
		resp.StatusCode = http.StatusConflict
		resp.Status = "409 Conflict"
		resp.Header.Del("Location")
		resp.Header.Set("Content-Type", "text/plain; charset=utf-8")
		resp.Header.Set("Cache-Control", "no-store")
		resp.Header.Set("Content-Length", strconv.Itoa(len(payload)))
		resp.Body = io.NopCloser(bytes.NewReader(payload))
		resp.ContentLength = int64(len(payload))
		return nil
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	isStream := strings.Contains(ct, "text/event-stream") ||
		strings.Contains(resp.Request.URL.Path, "StreamGenerate") ||
		strings.Contains(resp.Request.URL.Path, "processSession")

	keys := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		keys = append(keys, k)
	}
	for _, k := range keys {
		lk := strings.ToLower(k)
		if mirrorStripRespHdr[lk] {
			resp.Header.Del(k)
			continue
		}
		if lk == "location" {
			loc := resp.Header.Get(k)
			if isGoogleLoginRedirect(loc) {
				slog.Warn("[gemini-mirror] google login redirect detected", "account_id", mc.account.ID, "label", mc.account.Label)
				if mc.isIframe {
					resp.Header.Del(k)
					payload := geminiMirrorAuthNeededHTML(mc.account.Label, allowedGeminiWebUIOrigins(mc.webuiOrigins))
					if resp.Body != nil {
						_ = resp.Body.Close()
					}
					resp.StatusCode = http.StatusUnauthorized
					resp.Status = http.StatusText(http.StatusUnauthorized)
					resp.Header.Set("Content-Type", "text/html; charset=utf-8")
					resp.Header.Set("Cache-Control", "no-store")
					resp.Body = io.NopCloser(bytes.NewReader(payload))
					resp.ContentLength = int64(len(payload))
					resp.Header.Set("Content-Length", strconv.Itoa(len(payload)))
					return nil
				}
			}
			resp.Header.Set(k, rewriteGeminiMirrorString(loc, mc.mirrorOrigin))
		} else if lk == "x-goog-upload-url" {
			resp.Header.Set(k, rewriteGeminiMirrorString(resp.Header.Get(k), mc.mirrorOrigin))
		}
	}

	if isStream {
		resp.Header.Set("Cache-Control", "no-cache")
		return nil
	}

	needRewrite := false
	for _, prefix := range mirrorRewriteCT {
		if strings.Contains(ct, prefix) {
			needRewrite = true
			break
		}
	}
	if !needRewrite || resp.Body == nil {
		return nil
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMirrorRewrite+1))
	if err != nil {
		_ = resp.Body.Close()
		return err
	}
	if len(data) > maxMirrorRewrite {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(data), resp.Body),
			Closer: resp.Body,
		}
		return nil
	}
	_ = resp.Body.Close()

	rewritten := rewriteGeminiMirrorBytes(data, mc.mirrorOrigin)
	resp.Body = io.NopCloser(bytes.NewReader(rewritten))
	resp.ContentLength = int64(len(rewritten))
	resp.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
	return nil
}

func geminiMirrorRefreshCookies(resp *http.Response) []string {
	var updates []string
	for _, cookie := range resp.Cookies() {
		domain := strings.TrimPrefix(strings.ToLower(cookie.Domain), ".")
		if domain != "google.com" || cookie.Path != "/" {
			continue
		}
		if cookie.MaxAge < 0 || (!cookie.Expires.IsZero() && cookie.Expires.Before(time.Now())) {
			continue
		}
		switch cookie.Name {
		case "SIDCC", "__Secure-1PSIDCC", "__Secure-3PSIDCC", "__Secure-1PSIDTS", "__Secure-3PSIDTS":
			if cookie.Value != "" {
				updates = append(updates, cookie.Name+"="+cookie.Value)
			}
		}
	}
	return updates
}

func geminiMirrorRedirectsToDefault(location string) bool {
	target, err := url.Parse(strings.TrimSpace(location))
	if err != nil || target.Path != "/app" {
		return false
	}
	return target.Host == "" || strings.EqualFold(target.Hostname(), geminiUpstreamHost)
}

func isGoogleLoginRedirect(location string) bool {
	lower := strings.ToLower(strings.TrimSpace(location))
	return strings.Contains(lower, "accounts.google.com/servicelogin") ||
		strings.Contains(lower, "accounts.google.com/v3/signin") ||
		strings.Contains(lower, "accounts.google.com/interactivelogin")
}

func validateGeminiMirrorCredential(r *http.Request, opts hub.MirrorOptions) bool {
	if opts.ValidateCredential == nil {
		return false
	}
	if c, err := r.Cookie(hub.MirrorCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return opts.ValidateCredential(strings.TrimSpace(c.Value))
	}
	return false
}

func setGeminiMirrorSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     hub.MirrorCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   86400,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
}

func allowedGeminiWebUIOrigins(originsFn func() []string) []string {
	if originsFn == nil {
		return nil
	}
	raw := originsFn()
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func geminiMirrorAuthNeededHTML(label string, origins []string) []byte {
	originsJSON, _ := json.Marshal(origins)
	labelJSON, _ := json.Marshal(label)
	safeLabel := html.EscapeString(label)
	if safeLabel == "" {
		safeLabel = "Gemini account"
	}
	return []byte(fmt.Sprintf(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Gemini Mirror Authentication Required</title></head>
<body style="font-family:system-ui,-apple-system,sans-serif;background:#f5f6f7;color:#141416;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:24px;">
  <div style="max-width:420px;background:#ffffff;border:1px solid rgba(20,20,22,0.12);border-radius:10px;padding:24px;">
    <h1 style="margin:0 0 8px;font-size:16px;font-weight:600;">Gemini session expired</h1>
    <p style="margin:0;font-size:13px;line-height:1.5;color:#4c525c;">%s requires a fresh cookie export from gemini.google.com, or pick another healthy account from the pool.</p>
  </div>
  <script>
    (function(){
      var origins = %s;
      var msg = { type: "unified2api:mirror-auth-needed", provider: "gemini", account: %s };
      if (window.parent && window.parent !== window) {
        if (Array.isArray(origins) && origins.length > 0) {
          for (var i = 0; i < origins.length; i++) {
            try { window.parent.postMessage(msg, origins[i]); } catch (_) {}
          }
        } else {
          try { window.parent.postMessage(msg, "*"); } catch (_) {}
        }
      }
    })();
  </script>
</body>
</html>`, safeLabel, string(originsJSON), string(labelJSON)))
}

func writeGeminiMirrorAuthNeeded(w http.ResponseWriter, r *http.Request, label string, originsFn func() []string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write(geminiMirrorAuthNeededHTML(label, allowedGeminiWebUIOrigins(originsFn)))
}

// --- Admin routes for Gemini Web Mirror (/mirror/pool, /mirror/launch, /config mirror merge) ---

func (p *Provider) handleAdminMirrorPool(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeGeminiAdminJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		eng := p.activeEngine()
		var accounts []engine.MirrorAccountView
		if eng != nil {
			accounts = eng.MirrorAccounts()
		}
		if accounts == nil {
			accounts = []engine.MirrorAccountView{}
		}
		cfg := p.mirrorConfig()
		mirrorListening := cfg.Enabled
		if deps.MirrorListening != nil {
			mirrorListening = deps.MirrorListening()
		}
		writeGeminiAdminJSON(w, http.StatusOK, map[string]any{
			"accounts":         accounts,
			"mirror_enabled":   cfg.Enabled,
			"mirror_listen":    cfg.Listen,
			"mirror_listening": mirrorListening,
			"restart_required": cfg.Enabled && !mirrorListening,
		})
	}
}

func (p *Provider) handleAdminMirrorLaunch(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeGeminiAdminJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		cfg := p.mirrorConfig()
		if !cfg.Enabled {
			writeGeminiAdminJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "gemini mirror is disabled; enable it in Gemini Configuration and restart the server",
			})
			return
		}
		if deps.MirrorListening != nil && !deps.MirrorListening() {
			writeGeminiAdminJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error":            "gemini mirror is enabled in config; restart Unified2API to start listening on " + cfg.Listen,
				"code":             "mirror_restart_required",
				"restart_required": true,
				"mirror_listen":    cfg.Listen,
			})
			return
		}
		if deps.IssueMirrorTicket == nil || deps.MirrorLaunchURLs == nil {
			writeGeminiAdminJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "mirror launch broker is unavailable",
			})
			return
		}

		var body struct {
			AccountID int64 `json:"account_id"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
		}

		eng := p.activeEngine()
		if eng == nil {
			writeGeminiAdminJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "gemini engine is not available",
			})
			return
		}

		var acct *engine.MirrorAccountSecret
		if body.AccountID > 0 {
			acct = eng.MirrorAccountByID(body.AccountID)
			if acct == nil {
				writeGeminiAdminJSON(w, http.StatusNotFound, map[string]string{
					"error": "selected gemini cookie account is unavailable or disabled",
				})
				return
			}
		} else {
			acct = eng.PickMirrorAccount()
			if acct == nil {
				writeGeminiAdminJSON(w, http.StatusBadRequest, map[string]string{
					"error": "no enabled gemini cookie account available in pool",
				})
				return
			}
		}

		ticket, err := deps.IssueMirrorTicket(strconv.FormatInt(acct.ID, 10))
		if err != nil {
			writeGeminiAdminJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to issue mirror ticket"})
			return
		}
		launchURL, directURL := deps.MirrorLaunchURLs(r, ticket)
		origin := ""
		if u, err := url.Parse(launchURL); err == nil && u.Scheme != "" && u.Host != "" {
			origin = u.Scheme + "://" + u.Host
		}

		writeGeminiAdminJSON(w, http.StatusOK, map[string]any{
			"ticket":        ticket,
			"launch_url":    launchURL,
			"direct_url":    directURL,
			"mirror_origin": origin,
			"account_id":    acct.ID,
			"label":         acct.Label,
			"authuser":      acct.AuthUser,
		})
	}
}

func (p *Provider) handleAdminConfigWithMirror(w http.ResponseWriter, r *http.Request, eng *engine.Engine) {
	if r.Method == http.MethodGet {
		rec := newResponseBuffer()
		eng.AdminHandler().ServeHTTP(rec, r)
		if rec.status != http.StatusOK {
			rec.flushTo(w)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.buf.Bytes(), &payload); err != nil || payload == nil {
			rec.flushTo(w)
			return
		}
		payload["mirror"] = p.mirrorConfig()
		writeGeminiAdminJSON(w, http.StatusOK, payload)
		return
	}

	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeGeminiAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read config payload"})
			return
		}
		var bodyMap map[string]json.RawMessage
		if err := json.Unmarshal(rawBody, &bodyMap); err != nil {
			writeGeminiAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json payload"})
			return
		}

		if rawMirror, hasMirror := bodyMap["mirror"]; hasMirror {
			var m hub.MirrorConfig
			if err := json.Unmarshal(rawMirror, &m); err != nil {
				writeGeminiAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mirror configuration"})
				return
			}
			m.Listen = strings.TrimSpace(m.Listen)
			if m.Enabled && m.Listen == "" {
				writeGeminiAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "mirror listen address is required"})
				return
			}
			if m.Listen != "" {
				if _, _, splitErr := net.SplitHostPort(m.Listen); splitErr != nil {
					writeGeminiAdminJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mirror listen address"})
					return
				}
			}
			if err := p.store.SaveProviderMirror(providerID, m); err != nil {
				writeGeminiAdminJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			delete(bodyMap, "mirror")
		}

		// If only mirror settings were sent, return updated config view immediately.
		if len(bodyMap) == 0 {
			getReq := r.Clone(r.Context())
			getReq.Method = http.MethodGet
			getReq.Body = http.NoBody
			p.handleAdminConfigWithMirror(w, getReq, eng)
			return
		}

		cleanBytes, _ := json.Marshal(bodyMap)
		fwdReq := r.Clone(r.Context())
		fwdReq.Body = io.NopCloser(bytes.NewReader(cleanBytes))
		fwdReq.ContentLength = int64(len(cleanBytes))
		rec := newResponseBuffer()
		eng.AdminHandler().ServeHTTP(rec, fwdReq)
		if rec.status != http.StatusOK {
			rec.flushTo(w)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.buf.Bytes(), &payload); err != nil || payload == nil {
			rec.flushTo(w)
			return
		}
		payload["mirror"] = p.mirrorConfig()
		writeGeminiAdminJSON(w, http.StatusOK, payload)
		return
	}

	eng.AdminHandler().ServeHTTP(w, r)
}

type responseBuffer struct {
	header http.Header
	buf    bytes.Buffer
	status int
}

func newResponseBuffer() *responseBuffer {
	return &responseBuffer{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (b *responseBuffer) Header() http.Header         { return b.header }
func (b *responseBuffer) WriteHeader(code int)        { b.status = code }
func (b *responseBuffer) Write(p []byte) (int, error) { return b.buf.Write(p) }
func (b *responseBuffer) flushTo(w http.ResponseWriter) {
	for k, vals := range b.header {
		if strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(b.status)
	_, _ = w.Write(b.buf.Bytes())
}

func writeGeminiAdminJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
