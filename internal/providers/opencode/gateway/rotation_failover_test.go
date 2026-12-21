package gateway

import (
	"net/http"
	"testing"
	"time"
)

func TestOpenCodeHardeningCursorDedupeAnd402408Retryable(t *testing.T) {
	// 1) isNonRetryableClientResponse treats 402 and 408 as retryable.
	for _, status := range []int{http.StatusPaymentRequired, http.StatusRequestTimeout} {
		if isNonRetryableClientResponse(&http.Response{StatusCode: status}, nil) {
			t.Fatalf("expected HTTP %d to be retryable across keys", status)
		}
	}

	// 2) nodeCursor skips already-tried nodes even when healthy proxy node is cooling and unhealthy node is ready.
	pHealthy := &proxyTransport{name: "p-healthy"}
	pHealthy.healthy.Store(true)
	pUnhealthy := &proxyTransport{name: "p-unhealthy"}
	pUnhealthy.healthy.Store(false)

	n1 := &upstreamNode{key: "k1", index: 0}
	n1.proxyIndex.Store(0)
	n2 := &upstreamNode{key: "k2", index: 1}
	n2.proxyIndex.Store(1)
	nodes := &upstreamNodes{
		nodes:      []*upstreamNode{n1, n2},
		cooldown:   5 * time.Second,
		transports: &proxyTransports{items: []*proxyTransport{pHealthy, pUnhealthy}},
	}

	c := nodes.Cursor()
	first := c.Next()
	if first == nil {
		t.Fatal("expected first node")
	}
	// Mark first failed with 402 -> cooling, >= 30m.
	nodes.MarkFailure(first, &http.Response{StatusCode: http.StatusPaymentRequired, Header: http.Header{}}, nil)
	if rem := time.Until(time.Unix(0, first.cooldownUntil.Load())); rem < 29*time.Minute {
		t.Fatalf("expected 402 cooldown >= 29m, got %v", rem)
	}
	second := c.Next()
	if second == nil || second == first {
		t.Fatalf("expected cursor to advance to second distinct node, got %v", second)
	}
	if third := c.Next(); third != nil {
		t.Fatalf("expected cursor exhaustion after trying both nodes, got %v", third)
	}
}
