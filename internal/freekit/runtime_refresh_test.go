package freekit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func refreshPending(rt *Runtime) bool {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.refreshActive
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitSignal(t *testing.T, ch <-chan struct{}, timeout time.Duration, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// TestEnsureStartedImmediateRefreshIsCoalesced covers Task 2B item 2: enabling a
// provider with keys refreshes models immediately, concurrent triggers collapse
// into the in-flight refresh, and Shutdown still returns.
func TestEnsureStartedImmediateRefreshIsCoalesced(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	var fetchCalls atomic.Int32

	exec := &stubExecutor{fetchModelsFn: func(ctx context.Context, _ *http.Client, _ string, _ KeyConfig) ([]ModelEntry, error) {
		fetchCalls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return []ModelEntry{{ID: "nvidia/nemotron-3-ultra-550b-a55b", Free: true}}, nil
	}}
	raw := json.RawMessage(`{"keys":[{"id":"k1","api_key":"nvapi_refresh_key_1","enabled":true}]}`)
	rt, _, _ := newTestRuntime(t, spec, raw, exec)

	rt.EnsureStarted()
	waitSignal(t, started, 15*time.Second, "the immediate startup refresh")

	for i := 0; i < 5; i++ {
		rt.TriggerRefreshModelsAsync()
	}
	time.Sleep(100 * time.Millisecond)
	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("coalesced refresh fetch calls = %d, want 1", got)
	}

	close(release)
	waitFor(t, 15*time.Second, "the first refresh to finish", func() bool { return !refreshPending(rt) })

	rt.TriggerRefreshModelsAsync()
	waitSignal(t, started, 15*time.Second, "the post-key refresh")
	waitFor(t, 15*time.Second, "the second refresh to finish", func() bool { return !refreshPending(rt) })
	if got := fetchCalls.Load(); got != 2 {
		t.Fatalf("refresh fetch calls = %d, want 2", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// TestShutdownCancelsInFlightRefresh proves a hung upstream cannot block shutdown:
// the refresh runs on the runtime context and is canceled with it.
func TestShutdownCancelsInFlightRefresh(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	started := make(chan struct{}, 4)
	exec := &stubExecutor{fetchModelsFn: func(ctx context.Context, _ *http.Client, _ string, _ KeyConfig) ([]ModelEntry, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	raw := json.RawMessage(`{"keys":[{"id":"k1","api_key":"nvapi_refresh_key_2","enabled":true}]}`)
	rt, _, _ := newTestRuntime(t, spec, raw, exec)

	rt.EnsureStarted()
	waitSignal(t, started, 2*time.Second, "the immediate startup refresh")

	begin := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown must not fail when the refresh honors cancellation: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("Shutdown took %v, want a prompt cancellation", elapsed)
	}
}

// TestValidateKeyRefreshesCatalog covers Task 2B item 3: a validation probe that
// passes also refreshes the catalog, and the synced list lands in the disk cache.
func TestValidateKeyRefreshesCatalog(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	exec := &stubExecutor{fetchModelsFn: func(context.Context, *http.Client, string, KeyConfig) ([]ModelEntry, error) {
		return []ModelEntry{
			{ID: "acme/chat-1", Name: "Chat One"},
			{ID: "acme/chat-2", Name: "Chat Two"},
		}, nil
	}}
	raw := json.RawMessage(`{"keys":[{"id":"k1","api_key":"nvapi_validate_key_1","enabled":true}]}`)
	rt, _, _ := newTestRuntime(t, spec, raw, exec, func(opts *RuntimeOptions) {
		opts.ValidateKeyFunc = func(context.Context, *http.Client, string, KeyConfig) KeyTestResult {
			return KeyTestResult{OK: true, Status: http.StatusOK}
		}
	})

	res, err := rt.TestKey(context.Background(), "k1")
	if err != nil {
		t.Fatalf("TestKey: %v", err)
	}
	if !res.OK || res.Models != 2 {
		t.Fatalf("TestKey result = %+v, want ok with 2 models", res)
	}
	if _, ok := rt.Catalog().Lookup("acme/chat-1"); !ok {
		t.Fatal("validated key did not merge the upstream catalog")
	}

	cachePath := filepath.Join(rt.opts.DataDir, "freekit", ProviderNvidiaNIM+"_catalog.json")
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("validated key catalog was not persisted: %v", err)
	}
	reloaded := NewCatalogStoreWithCache(ProviderNvidiaNIM, cachePath)
	if _, ok := reloaded.Lookup("acme/chat-2"); !ok {
		t.Fatal("persisted catalog missing the synced models")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestFetchUpstreamModelsDropsImpossibleMaxOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object": "list",
			"data": [
				{"id": "acme/impossible", "context_window": 128000, "max_completion_tokens": 128000},
				{"id": "acme/valid", "context_window": 128000, "max_completion_tokens": 16384}
			]
		}`))
	}))
	defer srv.Close()

	models, err := FetchOpenAIModelsFiltered(context.Background(), srv.Client(), srv.URL+"/models", nil, ProviderNvidiaNIM, nil, nil, nil)
	if err != nil {
		t.Fatalf("FetchOpenAIModelsFiltered: %v", err)
	}
	byID := make(map[string]ModelEntry, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}
	if got := byID["acme/impossible"].MaxOutput; got != 0 {
		t.Fatalf("acme/impossible MaxOutput = %d, want 0 when >= ContextWindow (128000)", got)
	}
	if got := byID["acme/valid"].MaxOutput; got != 16384 {
		t.Fatalf("acme/valid MaxOutput = %d, want 16384", got)
	}
}
