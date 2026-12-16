package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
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
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/middleware"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/service"
	"unified2api/internal/providers/claude/utils"

	"github.com/gin-gonic/gin"
)

const (
	upstreamHost = "claude.ai"
	assetsHost   = "assets-proxy.anthropic.com"
	ucHost       = "www.claudeusercontent.com"
	authPrefix   = "/__auth/"
	authAcctPath = "__acct/"
)

// 转发到上游的请求头白名单。
var forwardReqHeaders = map[string]bool{
	"accept": true, "accept-language": true, "content-type": true, "user-agent": true,
	"anthropic-client-platform": true, "anthropic-client-version": true,
	"anthropic-client-sha": true, "anthropic-anonymous-id": true, "anthropic-device-id": true,
	"x-requested-with": true, "sec-fetch-dest": true, "sec-fetch-mode": true, "sec-fetch-site": true,
}

// 上游响应头黑名单。
var stripRespHeaders = map[string]bool{
	"content-encoding": true, "content-length": true, "transfer-encoding": true,
	"connection": true, "content-security-policy": true,
	"content-security-policy-report-only": true, "x-frame-options": true,
	"strict-transport-security": true, "report-to": true, "nel": true, "alt-svc": true,
}

// 需要改写 body 的内容类型。
var rewriteCT = []string{"text/html", "application/javascript", "text/javascript",
	"application/json", "text/css"}

// proxyCtx 供 Director 和 ModifyResponse 共享。
type proxyCtx struct {
	record         *repository.Account
	email          string
	browserCookies string
	onMain         bool
	isIframe       bool
	webuiOrigins   func() []string
	mainOrig       string
	ucOrig         string
	usage          *repository.UsageRecord
	inputTokens    int
}

type ctxKey struct{}

var newProxy = buildReverseProxy()

// buildReverseProxy 构造共享反代。
func buildReverseProxy() *httputil.ReverseProxy {
	rp := &httputil.ReverseProxy{
		Transport:      service.NewProxyRoundTripper(),
		FlushInterval:  -1,
		Director:       proxyDirector,
		ModifyResponse: proxyModifyResponse,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if pc, ok := r.Context().Value(ctxKey{}).(*proxyCtx); ok && pc.usage != nil {
				pc.usage.DurationMs = time.Since(pc.usage.CreatedAt).Milliseconds()
				if saveErr := repository.InsertUsage(*pc.usage); saveErr != nil {
					slog.Error("[claude-usage] failed saving failed request usage", "err", saveErr)
				}
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, http.ErrAbortHandler) {
				return
			}
			slog.Error("[claude-proxy] upstream request failed", "method", r.Method, "url", r.URL.String(), "err", err)
			http.Error(w, fmt.Sprintf("upstream error: %s", utils.Truncate(err.Error(), 100)), http.StatusBadGateway)
		},
	}
	return rp
}

// proxyDirector 改写上游请求。
func proxyDirector(req *http.Request) {
	pc, _ := req.Context().Value(ctxKey{}).(*proxyCtx)
	if pc == nil {
		return
	}
	path := req.URL.RequestURI()

	orig := req.Header.Clone()

	var targetHost, scheme string
	switch {
	case !pc.onMain:
		targetHost, scheme = ucHost, "https"
	case strings.HasPrefix(path, "/claude-ai/") || strings.HasPrefix(path, "/api/assets/"):
		targetHost, scheme = assetsHost, "https"
	default:
		targetHost, scheme = upstreamHost, "https"
	}

	req.URL.Scheme = scheme
	req.URL.Host = targetHost
	req.Host = targetHost

	req.Header = http.Header{}
	for k, v := range service.BuildHeaders(pc.email) {
		req.Header.Set(k, v)
	}
	for k, vs := range orig {
		if forwardReqHeaders[strings.ToLower(k)] {
			for _, v := range vs {
				req.Header.Set(k, v)
			}
		}
	}
	originURL := scheme + "://" + targetHost
	req.Header.Set("origin", originURL)
	req.Header.Set("referer", originURL+"/")
	req.Header.Set("cookie", mergeProxyCookies(pc.browserCookies, cookieHeader(pc.record)))
}

// maxRewriteBody 是 body 改写上限。
const maxRewriteBody = 10 << 20

type readCloserPair struct {
	io.Reader
	io.Closer
}

// proxyModifyResponse 改写上游响应。
func proxyModifyResponse(resp *http.Response) error {
	pc, _ := resp.Request.Context().Value(ctxKey{}).(*proxyCtx)
	if pc == nil {
		return nil
	}
	ct := resp.Header.Get("content-type")
	isStream := strings.Contains(ct, "text/event-stream")

	keys := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		keys = append(keys, k)
	}
	for _, k := range keys {
		lk := strings.ToLower(k)
		if stripRespHeaders[lk] {
			resp.Header.Del(k)
			continue
		}
		if lk == "location" {
			v := resp.Header.Get(k)
			// /login 重定向短窗口内二次确认后才标失效。
			if pc.onMain && isLoginRedirect(v) {
				if confirmLoginExpired(pc.email) {
					repository.UpdateAccount(pc.email, func(a *repository.Account) { a.Status = "expired" })
					slog.Warn("[claude-mirror] account session expired after confirmation", "email", pc.email)
				} else {
					slog.Info("[claude-mirror] suspected session expiry on /login redirect", "email", pc.email)
				}
				resp.Header.Add("Set-Cookie", "pool_acct=; Path=/; Max-Age=0")
				if pc.isIframe {
					resp.Header.Del(k)
					payload := mirrorAuthNeededHTML(pc.email, allowedWebUIOrigins(pc.webuiOrigins))
					if resp.Body != nil {
						_ = resp.Body.Close()
					}
					resp.StatusCode = http.StatusUnauthorized
					resp.Status = http.StatusText(http.StatusUnauthorized)
					resp.Header.Set("Content-Type", "text/html; charset=utf-8")
					resp.Header.Set("Cache-Control", "no-store")
					resp.Body = io.NopCloser(bytes.NewReader(payload))
					resp.ContentLength = int64(len(payload))
					resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(payload)))
					return nil
				}
				resp.Header.Set(k, "/")
				continue
			}
			v = strings.ReplaceAll(v, "https://"+ucHost+"?", pc.ucOrig+"/?")
			v = strings.ReplaceAll(v, "https://"+ucHost, pc.ucOrig)
			v = strings.ReplaceAll(v, "https://"+upstreamHost, pc.mainOrig)
			resp.Header.Set(k, v)
		} else if lk == "set-cookie" {
			vals := resp.Header.Values(k)
			resp.Header.Del(k)
			for _, v := range vals {
				v = domainStripRe.ReplaceAllString(v, "")
				v = strings.ReplaceAll(v, "; Secure", "")
				v = strings.ReplaceAll(v, "; secure", "")
				resp.Header.Add(k, v)
			}
		}
	}

	if isStream {
		resp.Header.Set("Cache-Control", "no-cache")
		if pc.usage != nil {
			resp.Body = service.CaptureAccountUsage(resp.Body, pc.usage, pc.inputTokens)
		}
		return nil
	}
	if pc.usage != nil {
		pc.usage.DurationMs = time.Since(pc.usage.CreatedAt).Milliseconds()
		if err := repository.InsertUsage(*pc.usage); err != nil {
			slog.Error("[claude-usage] failed saving non-stream response usage", "err", err)
		}
		pc.usage = nil
	}

	needRewrite := false
	for _, t := range rewriteCT {
		if strings.Contains(ct, t) {
			needRewrite = true
			break
		}
	}
	injectBar := pc.onMain && strings.Contains(ct, "text/html")
	if !needRewrite && !injectBar {
		return nil
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRewriteBody+1))
	if err != nil {
		resp.Body.Close()
		return err
	}
	if len(data) > maxRewriteBody {
		// 超限时拼回已读内容并透传。
		slog.Info("[claude-proxy] response exceeds rewrite limit; streaming raw body", "limit_mb", maxRewriteBody>>20, "content_type", ct)
		resp.Body = readCloserPair{io.MultiReader(bytes.NewReader(data), resp.Body), resp.Body}
		return nil
	}
	resp.Body.Close()
	if needRewrite {
		data = rewriteBody(data, pc.mainOrig, pc.ucOrig)
	}
	if injectBar {
		data = injectPoolBar(data, pc.email)
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(data)))
	resp.ContentLength = int64(len(data))
	return nil
}

var domainStripRe = regexp.MustCompile(`;\s*[Dd]omain=[^;]+`)

var (
	loginSuspectLock sync.Mutex
	loginSuspect     = map[string]time.Time{}
)

const loginSuspectWindow = 10 * time.Minute

type artifactTicket struct {
	credential string
	email      string
	expires    time.Time
}

var artifactTickets = struct {
	sync.Mutex
	items map[string]artifactTicket
}{items: map[string]artifactTicket{}}

func issueArtifactTicket(credential, email string) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	now := time.Now()
	token := base64.RawURLEncoding.EncodeToString(b)
	artifactTickets.Lock()
	for key, ticket := range artifactTickets.items {
		if now.After(ticket.expires) {
			delete(artifactTickets.items, key)
		}
	}
	artifactTickets.items[token] = artifactTicket{credential, email, now.Add(10 * time.Minute)}
	artifactTickets.Unlock()
	return token, nil
}

// confirmLoginExpired 二次确认 /login 重定向。
func confirmLoginExpired(email string) bool {
	now := time.Now()
	loginSuspectLock.Lock()
	defer loginSuspectLock.Unlock()
	if t, ok := loginSuspect[email]; ok && now.Sub(t) <= loginSuspectWindow {
		delete(loginSuspect, email)
		return true
	}
	loginSuspect[email] = now
	return false
}

// isLoginRedirect 只识别 /login。
func isLoginRedirect(loc string) bool {
	if loc == "" {
		return false
	}
	low := strings.ToLower(loc)
	return strings.HasPrefix(low, "/login") ||
		strings.Contains(low, "claude.ai/login")
}

// ServeMainProxy 处理主站反代。
func ServeMainProxy(c *gin.Context) {
	ServeReverseProxy(c.Writer, c.Request, true)
}

// ServeUCProxy 处理 artifact 反代。
func ServeUCProxy(c *gin.Context) {
	ServeReverseProxy(c.Writer, c.Request, false)
}

// ServeReverseProxy 是反代入口。
func ServeReverseProxy(w http.ResponseWriter, r *http.Request, onMain bool) {
	ServeMirrorReverseProxy(w, r, onMain, hub.MirrorOptions{})
}

// ResolveMirrorCredential verifies a mirror credential via Hub's session broker
// or scoped API key resolver, falling back to legacy DB keys only in standalone mode.
func ResolveMirrorCredential(credential string, opts hub.MirrorOptions) (*repository.APIKey, bool) {
	if opts.ValidateCredential != nil && opts.ValidateCredential(credential) {
		return nil, true
	}
	if opts.ResolveAPIKey != nil {
		if rec, ok := opts.ResolveAPIKey(credential); ok {
			return middleware.APIKeyFromHubRecord(rec), true
		}
		if opts.ValidateCredential != nil {
			return nil, false
		}
	}
	if opts.ValidateCredential != nil {
		return nil, false
	}
	return middleware.PoolCredentialAPIKey(credential)
}

// ServeMirrorReverseProxy proxies mirror and artifact requests using Hub MirrorOptions.
func ServeMirrorReverseProxy(w http.ResponseWriter, r *http.Request, onMain bool, opts hub.MirrorOptions) {
	credential := middleware.RequestMirrorCredential(r)
	var apiKey *repository.APIKey
	if onMain {
		var valid bool
		apiKey, valid = ResolveMirrorCredential(credential, opts)
		if !valid {
			WriteMirrorAuthNeeded(w, r, "", opts.WebUIOrigins)
			return
		}
	}
	artifactEmail := ""
	if !onMain {
		if pathCredential, pathAccount, path, ok := artifactAuth(r.URL.Path); ok {
			var valid bool
			apiKey, valid = ResolveMirrorCredential(pathCredential, opts)
			if !valid {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			credential = pathCredential
			artifactEmail = pathAccount
			if opts.ValidateCredential != nil || opts.ResolveAPIKey != nil {
				middleware.SetMirrorSessionCookie(w, r, credential)
			} else {
				middleware.SetAuthResponseCookie(w, r, credential)
			}
			r.URL.Path = path
			r.URL.RawPath = ""
		} else {
			var valid bool
			apiKey, valid = ResolveMirrorCredential(credential, opts)
			if !valid {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
	}

	browserCookies := parseCookieHeader(r.Header.Get("Cookie"))
	selected := browserCookies["pool_acct"]
	if artifactEmail != "" {
		selected = artifactEmail
		http.SetCookie(w, &http.Cookie{Name: "pool_acct", Value: artifactEmail, Path: "/", MaxAge: 31536000})
	}
	record := service.AccountByEmail(selected)
	if record != nil && !apiKey.AllowsAccount(record) {
		record = nil
	}

	if onMain && record == nil {
		if selected != "" {
			http.SetCookie(w, &http.Cookie{Name: "pool_acct", Value: "", Path: "/", MaxAge: -1})
			if isMirrorIframeRequest(r) {
				WriteMirrorAuthNeeded(w, r, selected, opts.WebUIOrigins)
				return
			}
		}
		if opts.WebUIOrigins != nil {
			http.Redirect(w, r, "/pool", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if record == nil {
		http.Error(w, "no selected account", http.StatusUnauthorized)
		return
	}
	email := record.Email
	mainOrig := requestOrigin(r)
	ucOrig := artifactOrigin(r)
	if onMain {
		ticket, err := issueArtifactTicket(credential, email)
		if err != nil {
			http.Error(w, "artifact authorization unavailable", http.StatusInternalServerError)
			return
		}
		ucOrig += authPrefix + ticket
	}
	if !onMain {
		ucOrig = requestOrigin(r)
		if parentOrigin := strings.TrimSpace(r.URL.Query().Get("parentOrigin")); parentOrigin != "" {
			mainOrig = parentOrigin
		}
	}
	pc := &proxyCtx{
		record:         record,
		email:          email,
		browserCookies: r.Header.Get("Cookie"),
		onMain:         onMain,
		isIframe:       isMirrorIframeRequest(r),
		webuiOrigins:   opts.WebUIOrigins,
		mainOrig:       mainOrig,
		ucOrig:         ucOrig,
	}
	if onMain && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/organizations/") && strings.HasSuffix(r.URL.Path, "/completion") {
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			http.Error(w, "failed reading completion request body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var message struct {
			Prompt      string `json:"prompt"`
			Model       string `json:"model"`
			Attachments []struct {
				Text string `json:"extracted_content"`
			} `json:"attachments"`
			Styles []struct {
				Prompt string `json:"prompt"`
			} `json:"personalized_styles"`
		}
		if err := json.Unmarshal(body, &message); err != nil {
			http.Error(w, "invalid completion JSON payload", http.StatusBadRequest)
			return
		}
		pc.inputTokens = utils.EstimateTokens(message.Prompt)
		for _, attachment := range message.Attachments {
			pc.inputTokens += utils.EstimateTokens(attachment.Text)
		}
		for _, style := range message.Styles {
			pc.inputTokens += utils.EstimateTokens(style.Prompt)
		}
		pc.usage = &repository.UsageRecord{Account: email, Model: message.Model, Endpoint: "mirror", CreatedAt: time.Now().UTC()}
	}
	ctx := context.WithValue(r.Context(), ctxKey{}, pc)
	ctx = service.WithAccountProxyID(ctx, record.ProxyID)
	defer func() {
		if v := recover(); v != nil {
			if v == http.ErrAbortHandler {
				return
			}
			panic(v)
		}
	}()
	newProxy.ServeHTTP(w, r.WithContext(ctx))
}

func artifactAuth(path string) (string, string, string, bool) {
	if !strings.HasPrefix(path, authPrefix) {
		return "", "", "", false
	}
	rest := strings.TrimPrefix(path, authPrefix)
	token, path, _ := strings.Cut(rest, "/")
	if token == "" {
		return "", "", "", false
	}
	artifactTickets.Lock()
	ticket, found := artifactTickets.items[token]
	if found && time.Now().After(ticket.expires) {
		delete(artifactTickets.items, token)
		found = false
	}
	artifactTickets.Unlock()
	if !found {
		return "", "", "", false
	}
	return ticket.credential, ticket.email, "/" + path, true
}

// IsUCHost 判断 artifact Host。
func IsUCHost(hostport string) bool {
	host := hostname(hostport)
	if strings.HasPrefix(strings.ToLower(host), "uc.") {
		return true
	}
	if configured := hostname(config.Get().WebUCHost); configured != "" {
		return strings.EqualFold(host, configured)
	}
	return false
}

func artifactOrigin(r *http.Request) string {
	scheme := requestScheme(r)
	mainHost := hostname(r.Host)
	ucHostName := hostname(config.Get().WebUCHost)
	if ucHostName == "" {
		if mainHost == "127.0.0.1" || mainHost == "::1" || strings.EqualFold(mainHost, "localhost") {
			ucHostName = "uc.localhost"
		} else {
			ucHostName = "uc." + mainHost
		}
	}
	if port := requestPort(r.Host); port != "" {
		ucHostName = net.JoinHostPort(ucHostName, port)
	}
	return scheme + "://" + ucHostName
}

func requestOrigin(r *http.Request) string {
	return requestScheme(r) + "://" + r.Host
}

func requestScheme(r *http.Request) string {
	scheme := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	if scheme == "" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	return scheme
}

func hostname(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	return strings.Trim(hostport, "[]")
}

func requestPort(hostport string) string {
	_, port, _ := net.SplitHostPort(hostport)
	return port
}

var skipAccountCookies = map[string]bool{
	"cf_clearance": true,
	"__cf_bm":      true,
}

func cookieHeader(record *repository.Account) string {
	ck := record.Cookies
	parts := make([]string, 0, len(ck))
	for k, v := range ck {
		if skipAccountCookies[k] {
			continue
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

func shouldStripProxyCookie(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return true
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "unified2api_") {
		return true
	}
	switch trimmed {
	case middleware.AuthCookieName, middleware.MirrorCookieName, "unified2api_session", "csrf_token", "pool_acct", "pool_cid", "mirror":
		return true
	default:
		return false
	}
}

func mergeProxyCookies(browser, account string) string {
	merged := map[string]string{}
	for _, header := range []string{browser, account} {
		for _, part := range strings.Split(header, ";") {
			name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok {
				continue
			}
			name = strings.TrimSpace(name)
			if shouldStripProxyCookie(name) {
				continue
			}
			merged[name] = value
		}
	}
	keys := make([]string, 0, len(merged))
	for name := range merged {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, name := range keys {
		parts = append(parts, name+"="+merged[name])
	}
	return strings.Join(parts, "; ")
}

// parseCookieHeader 解析 Cookie，并还原 URL 编码值。
func parseCookieHeader(header string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(header, ";") {
		if i := strings.IndexByte(part, '='); i >= 0 {
			key := strings.TrimSpace(part[:i])
			val := strings.TrimSpace(part[i+1:])
			if dec, err := url.QueryUnescape(val); err == nil {
				val = dec
			}
			out[key] = val
		}
	}
	return out
}

// rewriteBody 改写官网域名。
func rewriteBody(data []byte, mainOrigin, ucOrigin string) []byte {
	text := string(data)
	ucNetloc := strings.SplitN(ucOrigin, "//", 2)
	ucNet := ucOrigin
	if len(ucNetloc) == 2 {
		ucNet = ucNetloc[1]
	}
	text = strings.ReplaceAll(text, "https://"+ucHost, ucOrigin)
	text = strings.ReplaceAll(text, "https://claudeusercontent.com", ucOrigin)
	text = strings.ReplaceAll(text, ucHost, ucNet)
	text = strings.ReplaceAll(text, "claudeusercontent.com", ucNet)
	mainNet := mainOrigin
	if p := strings.SplitN(mainOrigin, "//", 2); len(p) == 2 {
		mainNet = p[1]
	}
	text = strings.ReplaceAll(text, "https://"+assetsHost, mainOrigin)
	text = strings.ReplaceAll(text, "https://"+upstreamHost, mainOrigin)
	text = strings.ReplaceAll(text, "//"+upstreamHost, "//"+mainNet)
	return []byte(text)
}

// injectPoolBar 注入账号浮条。
func injectPoolBar(data []byte, email string) []byte {
	text := string(data)
	if !strings.Contains(text, "</body>") {
		return data
	}
	safeEmail := html.EscapeString(email)
	if safeEmail == "" {
		safeEmail = "—"
	}

	bar := `<div id="__pool_bar__" class="pb-card">` +
		`<span class="pb-acct" title="` + safeEmail + `">` +
		`<span class="pb-label">Account</span>` +
		`<b class="pb-email">` + safeEmail + `</b></span>` +
		`<a class="pb-switch" href="/">Switch account</a>` +
		`</div>`

	css := `<style>` +
		`#__pool_bar__.pb-card{position:fixed;right:14px;top:120px;z-index:2147483647;` +
		`display:flex;align-items:center;gap:9px;max-width:360px;box-sizing:border-box;` +
		`padding:9px 11px;` +
		`font:12px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;` +
		`color:#3d3a34;background:rgba(252,251,248,.92);` +
		`-webkit-backdrop-filter:saturate(1.4) blur(10px);backdrop-filter:saturate(1.4) blur(10px);` +
		`border:1px solid #e7e3da;border-radius:12px;` +
		`box-shadow:0 6px 24px -6px rgba(60,50,30,.18),0 1px 3px rgba(60,50,30,.08);` +
		`animation:pbin .28s cubic-bezier(.2,.8,.3,1)}` +
		`@keyframes pbin{from{opacity:0;transform:translateY(-8px)}to{opacity:1;transform:none}}` +
		`#__pool_bar__ .pb-acct{display:flex;align-items:baseline;gap:5px;min-width:0}` +
		`#__pool_bar__ .pb-label{color:#9a968c;flex:none}` +
		`#__pool_bar__ .pb-email{font-weight:600;color:#1f1e1c;white-space:nowrap;overflow:hidden;` +
		`text-overflow:ellipsis;min-width:0}` +
		`#__pool_bar__ .pb-switch{flex:none;color:#c96442;font-weight:600;text-decoration:none;` +
		`padding:3px 9px;border-radius:7px;transition:background .15s}` +
		`#__pool_bar__ .pb-switch:hover{background:rgba(201,100,66,.1)}` +
		`</style>`

	script := `<script>(function(){try{if(window.self !== window.top){var el=document.getElementById('__pool_bar__');if(el){el.style.display='none';}}}catch(e){var el=document.getElementById('__pool_bar__');if(el){el.style.display='none';}}})();</script>`
	text = strings.Replace(text, "</body>", css+bar+script+"</body>", 1)
	return []byte(text)
}

// PrimaryWebUIOrigin returns the primary configured WebUI origin, or "" when unknown.
func PrimaryWebUIOrigin(webuiOrigins func() []string) string {
	if webuiOrigins == nil {
		return ""
	}
	for _, raw := range webuiOrigins() {
		trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
		if trimmed == "" {
			continue
		}
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		return strings.ToLower(u.Scheme) + "://" + u.Host
	}
	return ""
}

func allowedWebUIOrigins(webuiOrigins func() []string) []string {
	if webuiOrigins == nil {
		return nil
	}
	out := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, raw := range webuiOrigins() {
		trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
		if trimmed == "" {
			continue
		}
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		norm := strings.ToLower(u.Scheme) + "://" + u.Host
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func isMirrorIframeRequest(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Dest"), "iframe") {
		return true
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/html")
}

// WriteMirrorAuthNeeded responds with HTTP 401 and emits a parent postMessage
// when rendered inside an HTML/iframe navigation context.
func WriteMirrorAuthNeeded(w http.ResponseWriter, r *http.Request, email string, webuiOrigins func() []string) {
	w.Header().Set("Cache-Control", "no-store")
	if isMirrorIframeRequest(r) {
		payload := mirrorAuthNeededHTML(email, allowedWebUIOrigins(webuiOrigins))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write(payload)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
}

func mirrorAuthNeededHTML(email string, origins []string) []byte {
	msgJSON, _ := json.Marshal(struct {
		Type  string `json:"type"`
		Email string `json:"email"`
	}{
		Type:  "unified2api:mirror-auth-needed",
		Email: email,
	})
	targets := origins
	if targets == nil {
		// Fail closed: without a known WebUI origin the page renders dark and
		// posts nowhere, so a signed-in email is never broadcast to an unknown
		// parent frame via a wildcard targetOrigin.
		targets = []string{}
	}
	targetsJSON, _ := json.Marshal(targets)
	return []byte(fmt.Sprintf(`<!doctype html><html><head><meta charset="utf-8"><style>html,body{margin:0;height:100%%;background:#0b0e14;color:#e5e7eb;font-family:system-ui,-apple-system,sans-serif;display:flex;align-items:center;justify-content:center;text-align:center}p{max-width:360px;font-size:13px;line-height:1.5;color:#9ca3af;margin:0;padding:16px}</style></head><body><p>Mirror session expired or blocked. Reload the mirror stage or open in a new tab.</p><script>(function(){var msg=%s;var targets=%s;if(window.parent&&window.parent!==window){for(var i=0;i<targets.length;i++){try{window.parent.postMessage(msg,targets[i]);}catch(e){}}}else if(targets.length>0&&targets[0].indexOf("http")===0){window.location.replace(targets[0]+"/#claude/pool");}})();</script></body></html>`, msgJSON, targetsJSON))
}
