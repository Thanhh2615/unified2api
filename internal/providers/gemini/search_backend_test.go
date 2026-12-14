package gemini

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/providers/gemini/engine"
	"unified2api/internal/search"
)

func TestParseSearchTextExtractsSources(t *testing.T) {
	text := "Go is a compiled language.\n\n---\nSources:\n1. The Go Programming Language — https://go.dev/doc\n2. Effective Go — https://go.dev/doc/effective_go\n"
	results := ParseSearchText(text, 10)

	if len(results) != 2 {
		t.Fatalf("results = %#v, want 2 sources", results)
	}
	if results[0].URL != "https://go.dev/doc" || results[0].Title != "The Go Programming Language" {
		t.Fatalf("first result = %#v", results[0])
	}
	if !strings.Contains(results[0].Snippet, "compiled language") {
		t.Fatalf("answer snippet missing: %#v", results[0])
	}
	if results[1].URL != "https://go.dev/doc/effective_go" {
		t.Fatalf("second result = %#v", results[1])
	}
}

func TestParseSearchTextFallsBackToAnswer(t *testing.T) {
	results := ParseSearchText("Only an answer without sources.", 10)
	if len(results) != 1 {
		t.Fatalf("results = %#v, want 1", results)
	}
	if results[0].URL != "" || results[0].Snippet != "Only an answer without sources." {
		t.Fatalf("fallback = %#v", results[0])
	}
}

func TestParseSearchTextRespectsMaxResults(t *testing.T) {
	text := "answer\n\n---\nSources:\n1. A — https://a.test\n2. B — https://b.test\n3. C — https://c.test\n"
	results := ParseSearchText(text, 2)
	if len(results) != 2 {
		t.Fatalf("results = %#v, want 2", results)
	}
}

func TestSearchBackendKeepsSourceLessAnswerThroughManager(t *testing.T) {
	backend := &stubSearchBackend{results: ParseSearchText("plain answer", 5)}
	manager := search.NewManager([]string{"gemini"}, map[string]search.Backend{"gemini": backend}, 0)

	results, err := manager.Search(t.Context(), search.Request{Query: "q"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Snippet != "plain answer" {
		t.Fatalf("results = %#v, want the source-less answer", results)
	}
}

type stubSearchBackend struct {
	results []search.Result
}

func (s *stubSearchBackend) Name() string { return "gemini" }

func (s *stubSearchBackend) Search(_ context.Context, _ search.Request) ([]search.Result, error) {
	return s.results, nil
}

// TestSearchRejectsDisabledProvider pins J19: a disabled Gemini provider must
// refuse to host /v1/search (so the manager fails over to a hosted backend)
// instead of booting the embedded engine and calling Google.
func TestSearchRejectsDisabledProvider(t *testing.T) {
	store := newGeminiTestStore(t, false)
	provider, err := NewProvider(store, func() {})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	defer shutdownGeminiProvider(t, provider)

	engineWasRunning := engine.Running()
	if _, err := provider.Search(context.Background(), search.Request{Query: "test"}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Search on a disabled provider = %v, want a 'disabled' error", err)
	}
	if engine.Running() && !engineWasRunning {
		t.Fatal("a disabled provider must not boot the embedded engine")
	}
	dbPath := filepath.Join(store.DataDir(), "gemini", "gemini.db")
	if _, statErr := os.Stat(dbPath); !os.IsNotExist(statErr) {
		t.Fatalf("disabled provider created %s (stat err = %v), want no database", dbPath, statErr)
	}
}
