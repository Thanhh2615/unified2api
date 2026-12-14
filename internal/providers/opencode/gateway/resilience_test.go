package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"unified2api/internal/providers/opencode/config"
	wire "unified2api/internal/providers/opencode/protocol"
)

func TestAnonymousCursorPrefersDistinctHostsAfterFailure(t *testing.T) {
	proxies := []string{
		"http://user:pass@10.0.0.1:1001",
		"http://user:pass@10.0.0.1:1002",
		"http://user:pass@10.0.0.2:2001",
	}
	transports, err := transportPool(proxies, config.PerformanceConfig{
		MaxIdleConns:           10,
		MaxIdleConnsPerHost:    10,
		IdleConnTimeoutSeconds: 30,
		ConnectTimeoutSeconds:  2,
		FailureCooldownSeconds: 15,
	}, 10*time.Second)
	if err != nil {
		t.Fatalf("transportPool failed: %v", err)
	}
	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})
	cursor := anonymousCursor{pool: pool, start: 0}

	first := cursor.Next()
	if first == nil || first.proxy.name != proxies[0] {
		t.Fatalf("first node = %v, want %s", first, proxies[0])
	}
	cursor.MarkHostFailed(first)

	second := cursor.Next()
	if second == nil || second.proxy.name != proxies[2] {
		t.Fatalf("second node = %v, want distinct host %s", second, proxies[2])
	}

	third := cursor.Next()
	if third == nil || third.proxy.name != proxies[1] {
		t.Fatalf("third node = %v, want fallback %s", third, proxies[1])
	}

	if fourth := cursor.Next(); fourth != nil {
		t.Fatalf("fourth node = %v, want nil", fourth)
	}
}

func TestAnonymousMarkFailureAppliesLongerCooldownOn429(t *testing.T) {
	transports, err := transportPool([]string{"http://127.0.0.1:1001"}, config.PerformanceConfig{
		MaxIdleConns:           10,
		MaxIdleConnsPerHost:    10,
		IdleConnTimeoutSeconds: 30,
		ConnectTimeoutSeconds:  2,
		FailureCooldownSeconds: 15,
	}, 10*time.Second)
	if err != nil {
		t.Fatalf("transportPool failed: %v", err)
	}
	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})
	node := pool.nodes[0]

	pool.MarkFailure(node, &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}}, nil)
	remaining := time.Until(time.Unix(0, node.cooldownUntil.Load()))
	if remaining < 55*time.Second {
		t.Fatalf("429 cooldown = %s, want >= 55s", remaining)
	}
}

func TestPrepareAnonymousBodyNormalizesNumericClientToolSchemas(t *testing.T) {
	body := []byte(`{
		"model":"deepseek-v4.1-flash-free",
		"messages":[{"role":"user","content":"hi"}],
		"tools":[{
			"type":"function",
			"function":{
				"name":"run_command",
				"description":"Run command",
				"parameters":{"type":6,"properties":{"WaitMsBeforeAsync":{"type":3},"CommandLine":{"type":1}}}
			}
		}]
	}`)
	encoded, renames := prepareAnonymousBody(body, wire.Chat, false, &config.PromptEnvironmentConfig{Platform: "windows"})
	if renames.Empty() {
		t.Fatal("expected tool renames for run_command")
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	wireName, ok := renames.Wire("run_command")
	if !ok {
		t.Fatal("missing wire name for run_command")
	}
	tools := out["tools"].([]any)
	var clientParams map[string]any
	for _, raw := range tools {
		fn := raw.(map[string]any)["function"].(map[string]any)
		if fn["name"] == wireName {
			clientParams = fn["parameters"].(map[string]any)
			break
		}
	}
	if clientParams == nil {
		t.Fatalf("renamed tool %s not found in output tools", wireName)
	}
	if clientParams["type"] != "object" {
		t.Fatalf("clientParams.type = %#v, want \"object\"", clientParams["type"])
	}
	props := clientParams["properties"].(map[string]any)
	if props["WaitMsBeforeAsync"].(map[string]any)["type"] != "integer" {
		t.Fatalf("WaitMsBeforeAsync.type = %#v, want \"integer\"", props["WaitMsBeforeAsync"].(map[string]any)["type"])
	}
}

func TestStreamIdleTimeoutWrapperAbortsAndCoolsNode(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	go func() {
		_, _ = pw.Write([]byte("data: chunk1\n\n"))
		// Never write more data and never close to simulate a half-open stalled SSE socket.
	}()

	wrapped := wrapIdleReader(context.Background(), pr, 80*time.Millisecond)
	defer wrapped.Close()

	buf := make([]byte, 64)
	n, err := wrapped.Read(buf)
	if err != nil || n == 0 {
		t.Fatalf("first Read = (%d, %v), want chunk before idle timeout", n, err)
	}

	_, err = wrapped.Read(buf)
	if !errors.Is(err, errStreamIdleTimeout) {
		t.Fatalf("second Read err = %v, want errStreamIdleTimeout", err)
	}
	if wire.ClientCanceled(context.Background(), err) {
		t.Fatal("errStreamIdleTimeout must not classify as client canceled")
	}
}

func TestStreamFailureCoolsAnonymousProxyWithoutResume(t *testing.T) {
	// Verify that a proxy failing mid-stream triggers MarkFailure even when
	// stream_resume_enabled is false, and wraps resp.Body when idle timeout > 0.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Hang without emitting DONE until client/idle closes.
		<-r.Context().Done()
	}))
	defer server.Close()

	client := server.Client()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL, strings.NewReader(`{}`))
	resp, err := doInferenceAttemptWithIdle(client, req, 2*time.Second, 2*time.Second, 80*time.Millisecond)
	if err != nil {
		t.Fatalf("doInferenceAttemptWithIdle failed: %v", err)
	}
	defer resp.Body.Close()
	_, readErr := io.ReadAll(resp.Body)
	if !errors.Is(readErr, errStreamIdleTimeout) {
		t.Fatalf("stream read err = %v, want errStreamIdleTimeout", readErr)
	}
}

type stubStreamResumer struct {
	resumed io.Reader
	called  bool
}

func (s *stubStreamResumer) ResumeSegment(partial, reasoning string) (io.Reader, error) {
	s.called = true
	return s.resumed, nil
}

func TestForwardStreamResumableWithIdleTimeoutResumesSecondUpstream(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	go func() {
		_, _ = pw.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello \"}}]}\n\n"))
		// Hang to trigger idle timeout instead of closing cleanly.
	}()

	idleReader := wrapIdleReader(context.Background(), pr, 80*time.Millisecond)
	resumer := &stubStreamResumer{
		resumed: strings.NewReader(
			"data: {\"id\":\"chatcmpl-1\",\"created\":1,\"model\":\"deepseek-v4.1-flash-free\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"world\"},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n",
		),
	}
	rec := httptest.NewRecorder()
	_, _, err := wire.ForwardStreamResumable(context.Background(), rec, idleReader, wire.Chat, "deepseek-v4.1-flash-free", resumer, 1)
	if err != nil {
		t.Fatalf("ForwardStreamResumable failed: %v", err)
	}
	if !resumer.called {
		t.Fatal("expected ResumeSegment to be called after idle timeout")
	}
	out := rec.Body.String()
	if !strings.Contains(out, "hello ") || !strings.Contains(out, "world") || !strings.Contains(out, "[DONE]") {
		t.Fatalf("unexpected resumed stream output: %s", out)
	}
}

func TestAnonymousBreakerProbeOwnershipTokenPreventsStaleReleaseAndPreTripNote(t *testing.T) {
	transports, err := transportPool([]string{"http://127.0.0.1:1001"}, config.PerformanceConfig{
		MaxIdleConns:           4,
		MaxIdleConnsPerHost:    4,
		IdleConnTimeoutSeconds: 30,
		ConnectTimeoutSeconds:  2,
		FailureCooldownSeconds: 5,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("transportPool: %v", err)
	}
	pool := anonymousPool(true, transports, 5*time.Second, anonymousBackoff{
		threshold: 1,
		base:      40 * time.Millisecond,
		max:       200 * time.Millisecond,
	})

	// Pre-trip request acquires token=0 while breaker is closed.
	preTripToken, ok := pool.AllowAttempt()
	if !ok || preTripToken != 0 {
		t.Fatalf("pre-trip AllowAttempt = (%d, %v), want (0, true)", preTripToken, ok)
	}

	// Another failure trips the breaker while pre-trip request is still in flight.
	if _, tripped := pool.NoteFailure(0); !tripped {
		t.Fatal("expected NoteFailure to trip breaker")
	}
	if _, ok := pool.AllowAttempt(); ok {
		t.Fatal("expected AllowAttempt to reject while breaker is open")
	}

	// Wait until breaker window expires -> half-open probe opens.
	time.Sleep(55 * time.Millisecond)

	probeToken, ok := pool.AllowAttempt()
	if !ok || probeToken == 0 {
		t.Fatalf("half-open AllowAttempt = (%d, %v), want (non-zero, true)", probeToken, ok)
	}
	if _, ok := pool.AllowAttempt(); ok {
		t.Fatal("expected concurrent second half-open AllowAttempt to fail while probe is active")
	}

	// Stale pre-trip request finishes: its ReleaseProbe / NoteSuccess / NoteNeutral / NoteFailure must NOT stomp active probe.
	pool.ReleaseProbe(preTripToken)
	pool.NoteSuccess(preTripToken)
	pool.NoteNeutral(preTripToken)
	pool.NoteFailure(preTripToken)

	if _, ok := pool.AllowAttempt(); ok {
		t.Fatal("A1: stale pre-trip caller released or closed active half-open probe")
	}

	// Now probe owner fails -> breaker re-trips with backoff and releases probe slot.
	if pause, tripped := pool.NoteFailure(probeToken); !tripped || pause <= 40*time.Millisecond {
		t.Fatalf("probe failure = (%v, %v), want re-trip > 40ms", pause, tripped)
	}
	// Stale defer ReleaseProbe(probeToken) after new probe acquires cannot release the newer probe.
	time.Sleep(95 * time.Millisecond)
	probeToken2, ok := pool.AllowAttempt()
	if !ok || probeToken2 == 0 || probeToken2 == probeToken {
		t.Fatalf("second half-open AllowAttempt = (%d, %v), want distinct token > 0", probeToken2, ok)
	}
	pool.ReleaseProbe(probeToken)
	if _, ok := pool.AllowAttempt(); ok {
		t.Fatal("stale probeToken released probeToken2's active half-open slot")
	}

	// Probe owner 2 succeeds -> closes breaker completely.
	pool.NoteSuccess(probeToken2)
	if pool.Open() {
		t.Fatal("expected breaker closed after probe owner NoteSuccess")
	}
	if _, ok := pool.AllowAttempt(); !ok {
		t.Fatal("expected AllowAttempt to succeed once breaker closed")
	}
}

func TestProxyHostCachedOnTransportZeroAllocsAfterPoolInit(t *testing.T) {
	proxies := []string{
		"http://user:pass@10.0.0.1:1001",
		"http://user:pass@10.0.0.1:1002",
		"http://user:pass@10.0.0.2:2001",
		"http://user:pass@10.0.0.3:3001#pool",
	}
	transports, err := transportPool(proxies, config.PerformanceConfig{
		MaxIdleConns:           4,
		MaxIdleConnsPerHost:    4,
		IdleConnTimeoutSeconds: 30,
		ConnectTimeoutSeconds:  2,
		FailureCooldownSeconds: 5,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("transportPool: %v", err)
	}
	if !transports.items[0].hostCached || transports.items[0].host != "10.0.0.1" {
		t.Fatalf("cached host = (%q, %v), want (\"10.0.0.1\", true)", transports.items[0].host, transports.items[0].hostCached)
	}
	if !transports.items[3].hostCached || transports.items[3].host != "" {
		t.Fatalf("pool host = (%q, %v), want (\"\", true)", transports.items[3].host, transports.items[3].hostCached)
	}
	// Manually constructed transport without hostCached falls back to proxyHost(name).
	manual := &proxyTransport{name: "http://10.9.9.9:8080"}
	if got := manual.proxyHostName(); got != "10.9.9.9" {
		t.Fatalf("manual proxyHostName = %q, want 10.9.9.9", got)
	}

	pool := anonymousPool(true, transports, 5*time.Second, anonymousBackoff{})
	cursor := anonymousCursor{pool: pool, start: 0, failedHosts: map[string]bool{"10.0.0.1": true}}
	allocs := testing.AllocsPerRun(50, func() {
		cursor.MarkHostFailed(pool.nodes[1])
		_ = pool.nodes[2].proxy.proxyHostName()
	})
	if allocs > 0 {
		t.Fatalf("expected 0 allocs with cached proxyHostName, got %.1f", allocs)
	}
}
