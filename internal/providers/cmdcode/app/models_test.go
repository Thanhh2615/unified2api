package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCatalogStoreFetchETag304AndFallback(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			w.Header().Set("ETag", `"v1"`)
			_, _ = fmt.Fprint(w, `{"models":[{"id":"claude-sonnet-4-6","aliases":["sonnet"],"context_length":200000,"maxOutputTokens":16384,"category":"premium","minimumPlan":"individual-pro"},{"id":"openai/o3-deep","hidden":true,"category":"premium","minimumPlan":null}]}`)
		case 2:
			if r.Header.Get("If-None-Match") != `"v1"` {
				t.Fatalf("expected If-None-Match v1, got %q", r.Header.Get("If-None-Match"))
			}
			w.WriteHeader(http.StatusNotModified)
		case 3:
			w.Header().Set("ETag", `"v2"`)
			_, _ = fmt.Fprint(w, `{"models":[{"id":"qwen3-coder","category":"opensource"}]}`)
		}
	}))
	defer srv.Close()

	store := NewCatalogStore(srv.Client(), nil)
	store.Fetch(context.Background(), srv.URL, "key")
	got := store.Get()
	if len(got) != 2 || got[0].ID != "claude-sonnet-4-6" || !got[1].MinimumPlanSet || got[1].MinimumPlan != nil {
		t.Fatalf("fetch 1 = %+v", got)
	}
	if store.ResolveCanonical("sonnet") != "claude-sonnet-4-6" {
		t.Fatalf("alias resolution failed: %q", store.ResolveCanonical("sonnet"))
	}
	if store.ResolveCanonical("gpt-4o") != "openai/gpt-4o" {
		t.Fatalf("fallback prefix inference failed: %q", store.ResolveCanonical("gpt-4o"))
	}

	// 304 keeps previous catalog.
	store.Fetch(context.Background(), srv.URL, "key")
	if len(store.Get()) != 2 {
		t.Fatalf("304 modified catalog: %+v", store.Get())
	}

	// New ETag updates catalog.
	store.Fetch(context.Background(), srv.URL, "key")
	if got := store.Get(); len(got) != 1 || got[0].ID != "qwen3-coder" {
		t.Fatalf("fetch 3 = %+v", got)
	}
}

func TestRefreshCatalogWorksWhenOnlyAccountQuotaExceededAndReportsErrors(t *testing.T) {
	var failUpstream atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/provider/v1/models" {
			http.NotFound(w, r)
			return
		}
		if failUpstream.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"error":{"message":"upstream catalog unavailable"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"object":"list",
			"catalogVersion":"1",
			"data":[
				{
					"id":"claude-sonnet-5-5",
					"name":"Claude Sonnet 5.5",
					"aliases":[],
					"category":"opensource",
					"context_length":1000000,
					"maxOutputTokens":null,
					"minimumPlan":"individual-goat",
					"inputModalities":["text","image"],
					"reasoningEfforts":["low","medium"],
					"zdr":true
				},
				{
					"id":"gpt-5-mini",
					"name":"GPT-5 Mini",
					"category":"opensource",
					"context_length":200000,
					"maxOutputTokens":16384,
					"minimumPlan":"individual-go"
				}
			]
		}`)
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:          srv.URL,
			NewModelsDefault: NewModelsExpose,
			Accounts:         []AccountConfig{{Name: "acct-exceeded", APIKey: "cc-key-1", Enabled: boolPtr(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Seed an exceeded quota snapshot so AcquireOrderScoped(..., quotaLookup) blocks the only account.
	acctID := rt.Pool().List()[0].IDValue()
	resetAt := time.Now().Add(2 * time.Hour)
	rt.Usage().SetQuota(acctID, &QuotaSnapshot{
		Plan: &QuotaPlan{PlanID: "individual-goat", Name: "GOAT"},
		FiveHour: &QuotaWindow{
			Exceeded: true,
			ResetAt:  &resetAt,
		},
		Exceeded: "five_hour",
		Limited:  true,
	})

	if count := rt.RefreshCatalog(context.Background()); count != 2 {
		t.Fatalf("expected RefreshCatalog to load 2 models even when only account is quota-exceeded, got %d", count)
	}

	// Simulate an empty catalog with upstream error: POST /models/refresh must report error instead of 200 empty.
	rt.Catalog().Set(nil)
	failUpstream.Store(true)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/models/refresh", nil)
	rt.AdminHandler(AdminCallbacks{}).ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected non-200 status when catalog refresh fails on empty catalog, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestModelInfoFromProviderDropsImpossibleMaxOutputTokens(t *testing.T) {
	impossible := modelInfoFromProvider(CCProviderModel{
		ID:              "stealth/glyph-cluster:free",
		ContextLength:   256000,
		MaxOutputTokens: 256000,
	})
	if impossible.MaxOutputTokens != 0 {
		t.Fatalf("stealth/glyph-cluster:free MaxOutputTokens = %d, want 0 when >= ContextWindow (256000)", impossible.MaxOutputTokens)
	}

	valid := modelInfoFromProvider(CCProviderModel{
		ID:              "deepseek/deepseek-v4.1-flash",
		ContextLength:   256000,
		MaxOutputTokens: 64000,
	})
	if valid.MaxOutputTokens != 64000 {
		t.Fatalf("valid MaxOutputTokens = %d, want 64000", valid.MaxOutputTokens)
	}
}
