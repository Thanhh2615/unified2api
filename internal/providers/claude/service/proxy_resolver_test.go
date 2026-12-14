package service

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	fhttp "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
)

func TestClaudeProxyResolver_PerAccountOverrideFailClosed(t *testing.T) {
	t.Cleanup(func() { SetAccountProxyResolver(nil) })

	// 1. Account without ProxyID falls back cleanly to global config proxy.
	unpinned := &repository.Account{Email: "free@example.com", ProxyID: ""}
	got, err := ResolveAccountProxy(unpinned, "http://127.0.0.1:7890")
	if err != nil {
		t.Fatalf("unexpected error for unpinned account: %v", err)
	}
	if got != "http://127.0.0.1:7890" {
		t.Errorf("got %q, want fallback proxy", got)
	}

	// 2. Account with ProxyID MUST fail closed when resolver is nil (never fall back to global proxy).
	pinned := &repository.Account{Email: "vip@example.com", ProxyID: "px-missing"}
	SetAccountProxyResolver(nil)
	if url, err := ResolveAccountProxy(pinned, "http://127.0.0.1:7890"); err == nil || url != "" {
		t.Fatalf("expected fail-closed error when resolver is nil, got url=%q err=%v", url, err)
	} else if !errors.Is(err, ErrProxyUnavailable) {
		t.Errorf("expected ErrProxyUnavailable, got %v", err)
	}

	// 3. Account with ProxyID resolves to exact proxy URL when healthy, and fails closed when resolver rejects.
	SetAccountProxyResolver(func(proxyID string) (string, error) {
		if proxyID == "px-ok" {
			return "socks5://10.0.0.2:1080", nil
		}
		return "", errors.New("proxy paused")
	})

	okAcct := &repository.Account{Email: "ok@example.com", ProxyID: "px-ok"}
	got, err = ResolveAccountProxy(okAcct, "http://127.0.0.1:7890")
	if err != nil {
		t.Fatalf("unexpected error for healthy pinned proxy: %v", err)
	}
	if got != "socks5://10.0.0.2:1080" {
		t.Errorf("got %q, want socks5://10.0.0.2:1080", got)
	}

	pausedAcct := &repository.Account{Email: "paused@example.com", ProxyID: "px-paused"}
	if url, err := ResolveAccountProxy(pausedAcct, "http://127.0.0.1:7890"); err == nil || url != "" {
		t.Fatalf("expected fail-closed error for paused proxy, got url=%q err=%v", url, err)
	} else if !errors.Is(err, ErrProxyUnavailable) {
		t.Errorf("expected ErrProxyUnavailable, got %v", err)
	}
}

func TestProxyRoundTripperFailClosedOnSetProxyErrorAndBoundedEviction(t *testing.T) {
	t.Cleanup(func() { SetAccountProxyResolver(nil) })

	// 1. G1: invalid proxy URL rejected by SetProxy must fail closed and never egress directly.
	var directHits atomic.Int32
	directTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer directTarget.Close()

	SetAccountProxyResolver(func(id string) (string, error) {
		if id == "px-bad-scheme" {
			return "ftp://127.0.0.1:21", nil
		}
		return "", errors.New("missing")
	})

	rt := NewProxyRoundTripper()
	defer rt.Close()

	req := httptest.NewRequest(http.MethodGet, directTarget.URL, nil)
	req = req.WithContext(WithAccountProxyID(req.Context(), "px-bad-scheme"))
	if _, err := rt.RoundTrip(req); err == nil {
		t.Fatal("expected RoundTrip to fail closed on invalid SetProxy URL, succeeded instead")
	}
	if got := directHits.Load(); got != 0 {
		t.Fatalf("direct target received %d request(s) after SetProxy failure, want 0", got)
	}

	// 2. G6: bounded LRU eviction calls CloseIdleConnections on evicted clients.
	var closedCount atomic.Int32
	rt2 := newProxyRoundTripperWithOptions(2, func(proxyURL string) (tlsclient.HttpClient, error) {
		return &trackingMockTLSClient{
			proxy:   proxyURL,
			onClose: func() { closedCount.Add(1) },
		}, nil
	})
	defer rt2.Close()

	for _, u := range []string{"http://p1:8080", "http://p2:8080", "http://p3:8080"} {
		if _, err := rt2.clientForProxyURL(u); err != nil {
			t.Fatalf("clientForProxyURL(%q): %v", u, err)
		}
	}
	if got := closedCount.Load(); got != 1 {
		t.Fatalf("eviction CloseIdleConnections count = %d, want 1", got)
	}
}

func TestProxyRoundTripperConcurrentGlobalProxySwitchNoMutationRace(t *testing.T) {
	t.Cleanup(func() {
		config.Update(map[string]any{"proxy": ""})
	})

	rt := newProxyRoundTripperWithOptions(8, func(proxyURL string) (tlsclient.HttpClient, error) {
		return &trackingMockTLSClient{proxy: proxyURL}, nil
	})
	defer rt.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if id%2 == 0 {
					config.Update(map[string]any{"proxy": []string{"", "http://127.0.0.1:8081", "http://127.0.0.1:8082"}[i%3]})
				}
				req := httptest.NewRequest(http.MethodGet, "https://claude.ai/test", nil)
				resp, err := rt.RoundTrip(req)
				if err != nil {
					errs <- err
					return
				}
				resp.Body.Close()
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent RoundTrip error: %v", err)
	}
}

type trackingMockTLSClient struct {
	tlsclient.HttpClient
	proxy   string
	inUse   atomic.Int32
	onClose func()
}

func (c *trackingMockTLSClient) SetProxy(proxyUrl string) error {
	if c.inUse.Load() > 0 {
		return errors.New("concurrent SetProxy during Do")
	}
	c.proxy = proxyUrl
	return nil
}

func (c *trackingMockTLSClient) CloseIdleConnections() {
	if c.onClose != nil {
		c.onClose()
	}
}

func (c *trackingMockTLSClient) Do(req *fhttp.Request) (*fhttp.Response, error) {
	c.inUse.Add(1)
	defer c.inUse.Add(-1)
	return &fhttp.Response{
		StatusCode: http.StatusOK,
		Header:     fhttp.Header{},
		Body:       io.NopCloser(strings.NewReader("ok")),
	}, nil
}
