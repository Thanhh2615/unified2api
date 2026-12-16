package service

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/security"

	fhttp "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

const maxMirrorTLSClients = 64

// ErrProxyUnavailable indicates an account's pinned proxy cannot be resolved or is unhealthy.
var ErrProxyUnavailable = errors.New("claude bound proxy unavailable")

// ProxyURLResolver resolves a shared proxy ID into a usable raw proxy URL.
// Implementations MUST fail closed (return an error) if the proxy does not exist,
// is disabled, or is paused/unhealthy.
type ProxyURLResolver func(proxyID string) (string, error)

var (
	accountProxyResolverMu sync.RWMutex
	accountProxyResolver   ProxyURLResolver
)

type accountProxyCtxKey struct{}

// WithAccountProxyID attaches a per-account proxy ID onto ctx for reverse-proxy transport routing.
func WithAccountProxyID(ctx context.Context, proxyID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(proxyID)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, accountProxyCtxKey{}, trimmed)
}

func accountProxyIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(accountProxyCtxKey{}).(string)
	return strings.TrimSpace(id)
}

// SetAccountProxyResolver registers the Hub shared-proxy resolver for Claude accounts.
func SetAccountProxyResolver(resolver ProxyURLResolver) {
	accountProxyResolverMu.Lock()
	accountProxyResolver = resolver
	accountProxyResolverMu.Unlock()
}

// NormalizeProxyURL strips SharedPool markers ("pool+" prefix or "#pool" fragment),
// adds a default http:// scheme if missing, and normalizes socks:// to socks5h://.
func NormalizeProxyURL(raw string) string {
	v := strings.TrimSpace(raw)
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
	if strings.HasPrefix(strings.ToLower(v), "socks://") {
		return "socks5h://" + v[len("socks://"):]
	}
	return v
}

// ResolveProxyID resolves a specific shared proxy ID fail-closed.
func ResolveProxyID(proxyID string) (string, error) {
	id := strings.TrimSpace(proxyID)
	if id == "" {
		return "", nil
	}
	accountProxyResolverMu.RLock()
	resolver := accountProxyResolver
	accountProxyResolverMu.RUnlock()
	if resolver == nil {
		return "", fmt.Errorf("%w: proxy %q configured but shared proxy resolver is not initialized", ErrProxyUnavailable, id)
	}
	rawURL, err := resolver(id)
	if err != nil {
		return "", fmt.Errorf("%w: proxy %q: %v", ErrProxyUnavailable, id, err)
	}
	normURL := NormalizeProxyURL(rawURL)
	if normURL == "" {
		return "", fmt.Errorf("%w: proxy %q resolved to empty URL", ErrProxyUnavailable, id)
	}
	return normURL, nil
}

// ResolveAccountProxy returns the effective proxy URL for acct.
// When acct.ProxyID is non-empty, resolution is strictly fail-closed and NEVER falls back
// to fallbackProxy or direct IP. When acct.ProxyID is empty, fallbackProxy is returned.
func ResolveAccountProxy(acct *repository.Account, fallbackProxy string) (string, error) {
	if acct != nil && strings.TrimSpace(acct.ProxyID) != "" {
		return ResolveProxyID(acct.ProxyID)
	}
	return NormalizeProxyURL(fallbackProxy), nil
}

type mirrorTLSClientEntry struct {
	proxyURL string
	hc       tlsclient.HttpClient
}

type ProxyRoundTripper struct {
	mu         sync.Mutex
	maxClients int
	factory    func(proxy string) (tlsclient.HttpClient, error)
	clients    map[string]*list.Element
	lru        *list.List
}

func newMirrorTLSClient(proxy string) (tlsclient.HttpClient, error) {
	proxy = NormalizeProxyURL(proxy)
	opts := []tlsclient.HttpClientOption{
		tlsclient.WithClientProfile(profiles.Chrome_146),
		// 长超时避免镜像 SSE 被代理 CONNECT 截断。
		tlsclient.WithTimeoutSeconds(3600),
		tlsclient.WithInsecureSkipVerify(),
		tlsclient.WithNotFollowRedirects(),
	}
	if proxy != "" {
		opts = append(opts, tlsclient.WithProxyUrl(proxy))
	}
	hc, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(), opts...)
	if err != nil {
		return nil, fmt.Errorf("%w: configure mirror proxy %q: %v", ErrProxyUnavailable, security.RedactURL(proxy), err)
	}
	hc.SetCookieJar(nil)
	if proxy != "" && hc.GetProxy() != proxy {
		hc.CloseIdleConnections()
		return nil, fmt.Errorf("%w: mirror proxy %q did not stick", ErrProxyUnavailable, security.RedactURL(proxy))
	}
	return hc, nil
}

func NewProxyRoundTripper() *ProxyRoundTripper {
	return newProxyRoundTripperWithOptions(maxMirrorTLSClients, newMirrorTLSClient)
}

func newProxyRoundTripperWithOptions(maxClients int, factory func(proxy string) (tlsclient.HttpClient, error)) *ProxyRoundTripper {
	if maxClients <= 0 {
		maxClients = maxMirrorTLSClients
	}
	if factory == nil {
		factory = newMirrorTLSClient
	}
	return &ProxyRoundTripper{
		maxClients: maxClients,
		factory:    factory,
		clients:    make(map[string]*list.Element),
		lru:        list.New(),
	}
}

func (p *ProxyRoundTripper) clientForProxyURL(proxyURL string) (tlsclient.HttpClient, error) {
	p.mu.Lock()
	if p.clients == nil {
		p.clients = make(map[string]*list.Element)
	}
	if p.lru == nil {
		p.lru = list.New()
	}
	if p.maxClients <= 0 {
		p.maxClients = maxMirrorTLSClients
	}
	if p.factory == nil {
		p.factory = newMirrorTLSClient
	}
	if elem, ok := p.clients[proxyURL]; ok {
		p.lru.MoveToFront(elem)
		hc := elem.Value.(*mirrorTLSClientEntry).hc
		p.mu.Unlock()
		return hc, nil
	}
	factory := p.factory
	p.mu.Unlock()

	created, err := factory(proxyURL)
	if err != nil {
		return nil, err
	}

	var duplicate tlsclient.HttpClient
	var evicted []tlsclient.HttpClient
	p.mu.Lock()
	if elem, ok := p.clients[proxyURL]; ok {
		p.lru.MoveToFront(elem)
		duplicate = created
		created = elem.Value.(*mirrorTLSClientEntry).hc
	} else {
		elem := p.lru.PushFront(&mirrorTLSClientEntry{proxyURL: proxyURL, hc: created})
		p.clients[proxyURL] = elem
		for p.lru.Len() > p.maxClients {
			back := p.lru.Back()
			if back == nil {
				break
			}
			p.lru.Remove(back)
			entry := back.Value.(*mirrorTLSClientEntry)
			delete(p.clients, entry.proxyURL)
			if entry.hc != nil {
				evicted = append(evicted, entry.hc)
			}
		}
	}
	p.mu.Unlock()

	if duplicate != nil {
		duplicate.CloseIdleConnections()
	}
	for _, old := range evicted {
		old.CloseIdleConnections()
	}
	return created, nil
}

// Close closes idle connections on all cached TLS clients and empties the cache.
func (p *ProxyRoundTripper) Close() {
	p.mu.Lock()
	var toClose []tlsclient.HttpClient
	if p.lru != nil {
		for e := p.lru.Front(); e != nil; e = e.Next() {
			if entry, ok := e.Value.(*mirrorTLSClientEntry); ok && entry.hc != nil {
				toClose = append(toClose, entry.hc)
			}
		}
		p.lru.Init()
	}
	p.clients = make(map[string]*list.Element)
	p.mu.Unlock()
	for _, hc := range toClose {
		hc.CloseIdleConnections()
	}
}

func (p *ProxyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	var proxyURL string
	if pinnedProxyID := accountProxyIDFromContext(req.Context()); pinnedProxyID != "" {
		resolved, err := ResolveProxyID(pinnedProxyID)
		if err != nil {
			return nil, err
		}
		proxyURL = resolved
	} else {
		proxyURL = NormalizeProxyURL(config.Get().Proxy)
	}
	hc, err := p.clientForProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	fr, err := fhttp.NewRequestWithContext(req.Context(), req.Method, req.URL.String(), req.Body)
	if err != nil {
		return nil, err
	}
	for k, values := range req.Header {
		for _, value := range values {
			fr.Header.Add(k, value)
		}
	}
	fr.Host, fr.ContentLength = req.Host, req.ContentLength
	resp, err := hc.Do(fr)
	if err != nil {
		return nil, err
	}
	h := http.Header{}
	for k, values := range resp.Header {
		for _, value := range values {
			h.Add(k, value)
		}
	}
	return &http.Response{Status: resp.Status, StatusCode: resp.StatusCode, Proto: resp.Proto,
		ProtoMajor: resp.ProtoMajor, ProtoMinor: resp.ProtoMinor, Header: h, Body: resp.Body,
		ContentLength: resp.ContentLength, Request: req}, nil
}
