package search

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBraveBackendSendsTokenAndParsesWebResults(t *testing.T) {
	var gotQuery, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("q")
		gotToken = r.Header.Get("X-Subscription-Token")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"web": map[string]any{"results": []map[string]any{
				{"title": "Go docs", "url": "https://go.dev/doc", "description": "The Go language", "age": "2 days ago"},
			}},
		})
	}))
	defer srv.Close()

	backend := NewBraveBackend("brave-secret", srv.Client())
	backend.BaseURL = srv.URL
	results, err := backend.Search(context.Background(), Request{Query: "golang", MaxResults: 3, Freshness: "pw"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotQuery != "golang" || gotToken != "brave-secret" {
		t.Fatalf("query/token = %q/%q", gotQuery, gotToken)
	}
	if len(results) != 1 || results[0].Title != "Go docs" || results[0].Snippet != "The Go language" {
		t.Fatalf("results = %#v", results)
	}
}

func TestExaBackendSendsAPIKeyAndParsesResults(t *testing.T) {
	var gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-api-key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"title": "Exa hit", "url": "https://exa.ai/x", "text": "content", "publishedDate": "2026-01-02"},
			},
		})
	}))
	defer srv.Close()

	backend := NewExaBackend("exa-secret", srv.Client())
	backend.BaseURL = srv.URL
	results, err := backend.Search(context.Background(), Request{Query: "semantic", MaxResults: 4})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotKey != "exa-secret" {
		t.Fatalf("x-api-key = %q", gotKey)
	}
	if gotBody["query"] != "semantic" || gotBody["numResults"] != float64(4) {
		t.Fatalf("body = %#v", gotBody)
	}
	if len(results) != 1 || results[0].PublishedAt != "2026-01-02" {
		t.Fatalf("results = %#v", results)
	}
}

func TestTavilyBackendSendsKeyInBody(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"title": "Tavily hit", "url": "https://tavily.com/x", "content": "snippet", "published_date": "2026-02-03"},
			},
		})
	}))
	defer srv.Close()

	backend := NewTavilyBackend("tavily-secret", srv.Client())
	backend.BaseURL = srv.URL
	results, err := backend.Search(context.Background(), Request{Query: "news", MaxResults: 2})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotBody["api_key"] != "tavily-secret" || gotBody["query"] != "news" {
		t.Fatalf("body = %#v", gotBody)
	}
	if len(results) != 1 || results[0].Snippet != "snippet" {
		t.Fatalf("results = %#v", results)
	}
}

func TestBackendsReportMissingKeys(t *testing.T) {
	if _, err := NewBraveBackend("", nil).Search(context.Background(), Request{Query: "q"}); err == nil {
		t.Fatal("brave accepted a missing key")
	}
	if _, err := NewExaBackend("", nil).Search(context.Background(), Request{Query: "q"}); err == nil {
		t.Fatal("exa accepted a missing key")
	}
	if _, err := NewTavilyBackend("", nil).Search(context.Background(), Request{Query: "q"}); err == nil {
		t.Fatal("tavily accepted a missing key")
	}
}

func TestBackendSurfacesUpstreamStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"rate limited"}`, http.StatusTooManyRequests)
	}))
	defer srv.Close()

	backend := NewBraveBackend("key", srv.Client())
	backend.BaseURL = srv.URL
	_, err := backend.Search(context.Background(), Request{Query: "q"})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("error = %v, want a 429 status", err)
	}
}
