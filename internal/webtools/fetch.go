// Package webtools implements hosted web utilities (fetch with SSRF guards)
// that the Hub exposes to models and clients.
package webtools

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxFetchBytes = 2 << 20
	defaultFetchTimeout  = 15 * time.Second
	maxFetchRedirects    = 5
)

// FetchedPage is one retrieved document with tags stripped.
type FetchedPage struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
	Bytes int    `json:"bytes"`
}

// Fetcher retrieves public web pages with SSRF guards on every connection and
// redirect hop.
type Fetcher struct {
	// Client overrides the guarded client entirely when set. Tests only: a
	// caller-supplied client skips the transport SSRF guards below.
	Client *http.Client
	// MaxBytes caps the number of body bytes read; defaults to 2 MiB.
	MaxBytes int64
	// AllowPrivate disables the private-range guard (tests and local tooling).
	AllowPrivate bool
	// CheckURL optionally validates the initial URL and every redirect target
	// before a request is issued.
	CheckURL func(*url.URL) error

	once   sync.Once
	client *http.Client
	// allowHost is an unexported test hook that whitelists a single host:port.
	allowHost func(hostPort string) bool
}

type urlCheckContextKey struct{}

// Fetch retrieves rawURL and returns normalized text.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (FetchedPage, error) {
	parsed, err := parseFetchURL(rawURL)
	if err != nil {
		return FetchedPage{}, err
	}
	if err := f.checkURL(ctx, parsed); err != nil {
		return FetchedPage{}, err
	}
	if err := f.guardURL(ctx, parsed); err != nil {
		return FetchedPage{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return FetchedPage{}, err
	}
	req.Header.Set("User-Agent", "unified2api-webtools/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5")

	resp, err := f.httpClient().Do(req)
	if err != nil {
		return FetchedPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return FetchedPage{}, fmt.Errorf("upstream status %d", resp.StatusCode)
	}

	limit := f.MaxBytes
	if limit <= 0 {
		limit = defaultMaxFetchBytes
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return FetchedPage{}, err
	}

	finalURL := parsed.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	page := FetchedPage{URL: finalURL, Bytes: len(body)}
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "html") || (contentType == "" && looksLikeHTML(body)) {
		page.Title, page.Text = extractHTML(body)
		return page, nil
	}
	page.Text = strings.TrimSpace(string(body))
	return page, nil
}

// FetchWithCheck retrieves rawURL while running checkURL on the initial URL and
// every redirect hop without mutating f.CheckURL across concurrent calls.
func (f *Fetcher) FetchWithCheck(ctx context.Context, rawURL string, checkURL func(*url.URL) error) (FetchedPage, error) {
	if checkURL != nil {
		ctx = context.WithValue(ctx, urlCheckContextKey{}, checkURL)
	}
	return f.Fetch(ctx, rawURL)
}

func (f *Fetcher) checkURL(ctx context.Context, target *url.URL) error {
	if target == nil {
		return fmt.Errorf("url is required")
	}
	if f.CheckURL != nil {
		if err := f.CheckURL(target); err != nil {
			return err
		}
	}
	if ctx != nil {
		if fn, ok := ctx.Value(urlCheckContextKey{}).(func(*url.URL) error); ok && fn != nil {
			if err := fn(target); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseFetchURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("url is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported url scheme %q", parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return nil, fmt.Errorf("url host is required")
	}
	return parsed, nil
}

func (f *Fetcher) httpClient() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	f.once.Do(func() {
		f.client = &http.Client{
			Timeout:   defaultFetchTimeout,
			Transport: f.transport(),
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxFetchRedirects {
					return fmt.Errorf("stopped after %d redirects", maxFetchRedirects)
				}
				if err := f.checkURL(req.Context(), req.URL); err != nil {
					return err
				}
				return f.guardURL(req.Context(), req.URL)
			},
		}
	})
	return f.client
}

// transport dials only resolved public addresses, so a hostname that resolves
// to a private IP cannot be reached even if DNS answers change between the
// pre-flight check and the connection (DNS rebinding).
func (f *Fetcher) transport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	// Proxy stays nil on purpose: an HTTP proxy resolves the target host itself,
	// so honouring HTTP_PROXY would bypass the DialContext public-address guard
	// below and let a DNS-rebinding or private host slip through.
	return &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        8,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if f.AllowPrivate || f.hostAllowlisted(addr) {
				return dialer.DialContext(ctx, network, addr)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if isBlockedIP(ip.IP) {
					continue
				}
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if dialErr == nil {
					return conn, nil
				}
			}
			return nil, fmt.Errorf("refusing to connect to %q: no public address", host)
		},
	}
}

func (f *Fetcher) guardURL(ctx context.Context, target *url.URL) error {
	if target == nil {
		return fmt.Errorf("url is required")
	}
	if f.AllowPrivate {
		return nil
	}
	host := target.Hostname()
	port := target.Port()
	if port == "" {
		port = "80"
		if strings.EqualFold(target.Scheme, "https") {
			port = "443"
		}
	}
	if f.hostAllowlisted(net.JoinHostPort(host, port)) {
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("cannot resolve %q: %w", host, err)
	}
	for _, ip := range ips {
		if !isBlockedIP(ip.IP) {
			return nil
		}
	}
	return fmt.Errorf("refusing to fetch private or reserved address %q", host)
}

func (f *Fetcher) hostAllowlisted(hostPort string) bool {
	return f.allowHost != nil && f.allowHost(hostPort)
}

// nonPublicIPPrefixes lists IANA special-purpose IPv4/IPv6 ranges that must
// never be fetched (aligned with upstream SSRF hardening).
var nonPublicIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:10::/28"),
	netip.MustParsePrefix("2001:20::/28"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fc00::/7"),
}

// isBlockedIP reports whether ip belongs to a range that must never be fetched.
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() ||
		addr.IsLoopback() || addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsInterfaceLocalMulticast() {
		return true
	}
	for _, prefix := range nonPublicIPPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
