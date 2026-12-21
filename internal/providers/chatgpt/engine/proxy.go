package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	netproxy "golang.org/x/net/proxy"

	"unified2api/internal/proxyintel"
)

type failClosedProxyTransport struct {
	err error
}

func (f failClosedProxyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, f.err
}

func validateAndNormalizeProxyURL(raw string) (string, *url.URL, error) {
	if IsMaskedProxyPlaceholder(raw) {
		return "", nil, errors.New("masked proxy cannot be saved as credentials")
	}
	norm := NormalizeProxyURL(raw)
	if norm == "" {
		return "", nil, nil
	}
	parsed, err := url.Parse(norm)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return "", nil, fmt.Errorf("invalid proxy URL %q", RedactProxyCredentials(norm))
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", nil, fmt.Errorf("unsupported proxy scheme %q", parsed.Scheme)
	}
	return norm, parsed, nil
}

type Clearance struct {
	Cookies   map[string]string
	UserAgent string
	ExpiresAt time.Time
}

// FHTTPDoer abstracts bogdanfinn/tls-client so unit tests can inject deterministic mocks.
type FHTTPDoer interface {
	Do(req *fhttp.Request) (*fhttp.Response, error)
}

type ProxyManager struct {
	getCfg     func() PersistedConfig
	customHTTP *http.Client
	customTLS  FHTTPDoer

	mu        sync.RWMutex
	clearance map[string]Clearance

	clientMu   sync.Mutex
	clients    map[string]*http.Client
	tlsClients map[string]tls_client.HttpClient
}

func NewProxyManager(getCfg func() PersistedConfig, customHTTP *http.Client, customTLS FHTTPDoer) *ProxyManager {
	return &ProxyManager{
		getCfg:     getCfg,
		customHTTP: customHTTP,
		customTLS:  customTLS,
		clearance:  map[string]Clearance{},
		clients:    map[string]*http.Client{},
		tlsClients: map[string]tls_client.HttpClient{},
	}
}

func (m *ProxyManager) ResolveProxy(accountProxy string) string {
	if trimmed := strings.TrimSpace(accountProxy); trimmed != "" {
		return NormalizeProxyURL(trimmed)
	}
	cfg := m.getCfg()
	if trimmed := strings.TrimSpace(cfg.ProxyURL); trimmed != "" {
		return NormalizeProxyURL(trimmed)
	}
	return ""
}

func (m *ProxyManager) HTTPClient(accountProxy string) *http.Client {
	if m.customHTTP != nil {
		return m.customHTTP
	}
	proxyURL := m.ResolveProxy(accountProxy)
	m.clientMu.Lock()
	defer m.clientMu.Unlock()
	if c := m.clients[proxyURL]; c != nil {
		return c
	}
	timeout := time.Duration(m.getCfg().TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 180 * time.Second
	}
	var rt http.RoundTripper
	if proxyURL != "" {
		norm, parsed, err := validateAndNormalizeProxyURL(proxyURL)
		if err != nil {
			rt = failClosedProxyTransport{err: err}
		} else {
			proxyURL = norm
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.ForceAttemptHTTP2 = false
			if parsed.Scheme == "socks5" || parsed.Scheme == "socks5h" {
				var auth *netproxy.Auth
				if parsed.User != nil {
					pass, _ := parsed.User.Password()
					auth = &netproxy.Auth{User: parsed.User.Username(), Password: pass}
				}
				baseDialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
				dialer, serr := netproxy.SOCKS5("tcp", parsed.Host, auth, baseDialer)
				if serr != nil {
					rt = failClosedProxyTransport{err: fmt.Errorf("configure socks5 proxy: %w", serr)}
				} else {
					transport.Proxy = nil
					transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
						if cd, ok := dialer.(netproxy.ContextDialer); ok {
							return cd.DialContext(ctx, network, addr)
						}
						type result struct {
							conn net.Conn
							err  error
						}
						ch := make(chan result, 1)
						go func() {
							conn, derr := dialer.Dial(network, addr)
							ch <- result{conn: conn, err: derr}
						}()
						select {
						case <-ctx.Done():
							return nil, ctx.Err()
						case res := <-ch:
							return res.conn, res.err
						}
					}
					rt = transport
				}
			} else {
				transport.Proxy = http.ProxyURL(parsed)
				proxyintel.AttachConnectDiagnostics(transport)
				rt = transport
			}
		}
	} else {
		rt = http.DefaultTransport.(*http.Transport).Clone()
	}
	c := &http.Client{Transport: rt, Timeout: timeout}
	m.clients[proxyURL] = c
	return c
}

func (m *ProxyManager) TLSClient(accountProxy string) (FHTTPDoer, error) {
	if m.customTLS != nil {
		return m.customTLS, nil
	}
	proxyURL := m.ResolveProxy(accountProxy)
	if proxyURL != "" {
		norm, _, err := validateAndNormalizeProxyURL(proxyURL)
		if err != nil {
			return nil, err
		}
		proxyURL = norm
	}
	timeoutSec := m.getCfg().TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 180
	}
	key := proxyURL + "|" + strconv.Itoa(timeoutSec)
	m.clientMu.Lock()
	defer m.clientMu.Unlock()
	if c := m.tlsClients[key]; c != nil {
		return c, nil
	}
	opts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(timeoutSec),
		tls_client.WithClientProfile(profiles.Chrome_146),
		tls_client.WithRandomTLSExtensionOrder(),
	}
	if proxyURL != "" {
		opts = append(opts, tls_client.WithProxyUrl(proxyURL))
	}
	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return nil, err
	}
	if proxyURL != "" && client.GetProxy() != proxyURL {
		client.CloseIdleConnections()
		return nil, fmt.Errorf("configured proxy %q was not applied", RedactProxyCredentials(proxyURL))
	}
	m.tlsClients[key] = client
	return client, nil
}

func clearanceCacheKey(targetURL, effectiveProxy string) string {
	host := "chatgpt.com"
	if parsed, err := url.Parse(targetURL); err == nil && parsed.Hostname() != "" {
		host = parsed.Hostname()
	}
	if strings.TrimSpace(effectiveProxy) == "" {
		return host + "|direct"
	}
	return host + "|" + NormalizeProxyURL(effectiveProxy)
}

func (m *ProxyManager) UpstreamClearance(ctx context.Context, targetURL string) (string, map[string]string) {
	return m.UpstreamClearanceForProxy(ctx, targetURL, "")
}

func (m *ProxyManager) UpstreamClearanceForProxy(ctx context.Context, targetURL, proxyURL string) (string, map[string]string) {
	cfg := m.getCfg()
	if cfg.ClearanceMode == ClearanceModeNone {
		return "", nil
	}
	effectiveProxy := strings.TrimSpace(proxyURL)
	if effectiveProxy == "" {
		effectiveProxy = cfg.ProxyURL
	}
	key := clearanceCacheKey(targetURL, effectiveProxy)
	m.mu.RLock()
	bundle := m.clearance[key]
	m.mu.RUnlock()
	if time.Now().After(bundle.ExpiresAt) {
		refreshed, err := m.RefreshClearanceForProxy(ctx, targetURL, effectiveProxy)
		if err == nil {
			bundle = refreshed
		}
	}
	return bundle.UserAgent, bundle.Cookies
}

func (m *ProxyManager) RefreshClearance(ctx context.Context, targetURL string) (Clearance, error) {
	return m.RefreshClearanceForProxy(ctx, targetURL, "")
}

func (m *ProxyManager) RefreshClearanceForProxy(ctx context.Context, targetURL, proxyURL string) (Clearance, error) {
	cfg := m.getCfg()
	if cfg.ClearanceMode == ClearanceModeNone {
		return Clearance{}, errors.New("clearance is disabled")
	}
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return Clearance{}, err
	}
	effectiveProxy := strings.TrimSpace(proxyURL)
	if effectiveProxy == "" {
		effectiveProxy = cfg.ProxyURL
	}
	key := clearanceCacheKey(targetURL, effectiveProxy)
	if cfg.ClearanceMode == ClearanceModeManual {
		cookies := parseCookieHeader(cfg.CFCookies)
		if strings.TrimSpace(cfg.CFClearance) != "" {
			cookies["cf_clearance"] = strings.TrimSpace(cfg.CFClearance)
		}
		bundle := Clearance{
			Cookies:   cookies,
			UserAgent: strings.TrimSpace(cfg.ClearanceUserAgent),
			ExpiresAt: time.Now().Add(30 * time.Minute),
		}
		m.mu.Lock()
		m.clearance[key] = bundle
		m.mu.Unlock()
		return bundle, nil
	}
	if cfg.FlareSolverrURL == "" {
		return Clearance{}, errors.New("flaresolverr_url is not configured")
	}
	reqBody := map[string]any{
		"cmd":        "request.get",
		"url":        targetURL,
		"maxTimeout": 60000,
	}
	if effectiveProxy != "" {
		reqBody["proxy"] = map[string]string{"url": NormalizeProxyURL(effectiveProxy)}
	}
	raw, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.FlareSolverrURL+"/v1", strings.NewReader(string(raw)))
	if err != nil {
		return Clearance{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.HTTPClient("").Do(req)
	if err != nil {
		return Clearance{}, err
	}
	defer resp.Body.Close()
	var result struct {
		Status   string `json:"status"`
		Solution struct {
			UserAgent string `json:"userAgent"`
			Cookies   []struct {
				Name   string `json:"name"`
				Value  string `json:"value"`
				Domain string `json:"domain"`
			} `json:"cookies"`
		} `json:"solution"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return Clearance{}, err
	}
	if result.Status != "ok" {
		return Clearance{}, errors.New("flaresolverr returned non-ok status")
	}
	cookies := map[string]string{}
	for _, c := range result.Solution.Cookies {
		if c.Domain == "" || parsed.Hostname() == strings.TrimPrefix(c.Domain, ".") || strings.HasSuffix(parsed.Hostname(), c.Domain) {
			cookies[c.Name] = c.Value
		}
	}
	bundle := Clearance{
		Cookies:   cookies,
		UserAgent: result.Solution.UserAgent,
		ExpiresAt: time.Now().Add(30 * time.Minute),
	}
	m.mu.Lock()
	m.clearance[key] = bundle
	m.mu.Unlock()
	return bundle, nil
}

func (m *ProxyManager) TestProxy(ctx context.Context, proxyURL string) map[string]any {
	started := time.Now()
	if IsMaskedProxyPlaceholder(proxyURL) && m.getCfg != nil {
		proxyURL = m.getCfg().ProxyURL
	}
	client, err := m.TLSClient(proxyURL)
	if err != nil {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      RedactProxyCredentials(err.Error()),
		}
	}
	req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, "https://chatgpt.com/api/auth/csrf", nil)
	if err != nil {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      RedactProxyCredentials(err.Error()),
		}
	}
	resp, err := client.Do(req)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": latency,
			"error":      RedactProxyCredentials(err.Error()),
		}
	}
	defer resp.Body.Close()
	return map[string]any{
		"ok":         resp.StatusCode < 500,
		"status":     resp.StatusCode,
		"latency_ms": latency,
	}
}

func (m *ProxyManager) ResetClients() {
	m.clientMu.Lock()
	oldClients := m.clients
	oldTLS := m.tlsClients
	m.clients = map[string]*http.Client{}
	m.tlsClients = map[string]tls_client.HttpClient{}
	m.clientMu.Unlock()

	for _, c := range oldClients {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
	for _, tc := range oldTLS {
		if tc != nil {
			tc.CloseIdleConnections()
		}
	}

	m.mu.Lock()
	m.clearance = map[string]Clearance{}
	m.mu.Unlock()
}

// ExtractProxySecrets extracts password and userinfo fragments from proxy URLs for redaction.
func ExtractProxySecrets(proxyURL string) []string {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(NormalizeProxyURL(trimmed))
	if err != nil || parsed.User == nil {
		return nil
	}
	var out []string
	if pass, ok := parsed.User.Password(); ok && pass != "" {
		out = append(out, pass)
	}
	if userinfo := parsed.User.String(); userinfo != "" {
		out = append(out, userinfo)
	}
	return out
}

var proxyCredentialsRe = regexp.MustCompile(`(?i)((?:https?|socks5h?|socks)://)[^\s/@]+@`)

// RedactProxyCredentials masks embedded proxy userinfo using the canonical ***@ token.
func RedactProxyCredentials(value string) string {
	return proxyCredentialsRe.ReplaceAllString(value, "${1}***@")
}

// IsMaskedProxyPlaceholder reports whether value still holds an already-redacted credential marker.
func IsMaskedProxyPlaceholder(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "://***@") ||
		strings.Contains(lower, "://***:") ||
		strings.Contains(lower, "://%2a%2a%2a@") ||
		strings.Contains(lower, "://%2a%2a%2a:") ||
		strings.Contains(lower, "[redacted]@") ||
		strings.Contains(lower, "[redacted]:")
}

func NormalizeProxyURL(value string) string {
	v := strings.TrimSpace(value)
	if v == "" {
		return ""
	}
	if len(v) >= 5 && strings.EqualFold(v[:5], "pool+") {
		v = strings.TrimSpace(v[5:])
	}
	if len(v) >= 5 && strings.EqualFold(v[len(v)-5:], "#pool") {
		v = strings.TrimSpace(v[:len(v)-5])
	}
	if v == "" {
		return ""
	}
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	lower := strings.ToLower(v)
	if strings.HasPrefix(lower, "socks://") {
		return "socks5h://" + v[len("socks://"):]
	}
	if strings.HasPrefix(lower, "socks5://") {
		return "socks5h://" + v[len("socks5://"):]
	}
	return v
}

func parseCookieHeader(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.TrimSpace(k) != "" {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}
