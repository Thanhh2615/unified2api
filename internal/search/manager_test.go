package search

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeBackend struct {
	name    string
	results []Result
	err     error
	delay   time.Duration
	calls   int
	lastReq Request
}

func (f *fakeBackend) Name() string { return f.name }

func (f *fakeBackend) Search(ctx context.Context, req Request) ([]Result, error) {
	f.calls++
	f.lastReq = req
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.results, f.err
}

func TestManagerFailsOverToNextBackend(t *testing.T) {
	first := &fakeBackend{name: "first", err: errors.New("boom")}
	second := &fakeBackend{name: "second", results: []Result{{Title: "hit", URL: "https://example.com/a"}}}
	manager := NewManager([]string{"first", "second"}, map[string]Backend{"first": first, "second": second}, time.Second)

	results, err := manager.Search(context.Background(), Request{Query: "go"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Title != "hit" {
		t.Fatalf("results = %#v", results)
	}
	if first.calls != 1 || second.calls != 1 {
		t.Fatalf("calls = %d/%d, want 1/1", first.calls, second.calls)
	}
}

func TestManagerAggregatesAllFailures(t *testing.T) {
	first := &fakeBackend{name: "first", err: errors.New("boom")}
	second := &fakeBackend{name: "second", err: errors.New("bang")}
	manager := NewManager([]string{"first", "second"}, map[string]Backend{"first": first, "second": second}, time.Second)

	_, err := manager.Search(context.Background(), Request{Query: "go"})
	if err == nil {
		t.Fatal("expected an aggregated error")
	}
	message := err.Error()
	if !strings.Contains(message, "first") || !strings.Contains(message, "second") {
		t.Fatalf("error = %q, want both backend names", message)
	}
}

func TestManagerClampsMaxResults(t *testing.T) {
	backend := &fakeBackend{name: "only", results: []Result{{Title: "a", URL: "https://example.com/a"}}}
	manager := NewManager([]string{"only"}, map[string]Backend{"only": backend}, time.Second)

	if _, err := manager.Search(context.Background(), Request{Query: "go"}); err != nil {
		t.Fatalf("default limit: %v", err)
	}
	if backend.lastReq.MaxResults != 5 {
		t.Fatalf("default MaxResults = %d, want 5", backend.lastReq.MaxResults)
	}

	backend.calls = 0
	if _, err := manager.Search(context.Background(), Request{Query: "go", MaxResults: 50}); err != nil {
		t.Fatalf("hard cap: %v", err)
	}
	if backend.lastReq.MaxResults != 10 {
		t.Fatalf("capped MaxResults = %d, want 10", backend.lastReq.MaxResults)
	}
}

func TestManagerFiltersDomains(t *testing.T) {
	backend := &fakeBackend{name: "only", results: []Result{
		{Title: "allowed", URL: "https://docs.example.com/a"},
		{Title: "root", URL: "https://example.com/b"},
		{Title: "other", URL: "https://other.test/c"},
	}}
	manager := NewManager([]string{"only"}, map[string]Backend{"only": backend}, time.Second)

	results, err := manager.Search(context.Background(), Request{Query: "go", AllowedDomains: []string{"example.com"}})
	if err != nil {
		t.Fatalf("allowed: %v", err)
	}
	if len(results) != 2 || results[0].Title != "allowed" || results[1].Title != "root" {
		t.Fatalf("allowed results = %#v", results)
	}

	results, err = manager.Search(context.Background(), Request{Query: "go", BlockedDomains: []string{"other.test"}})
	if err != nil {
		t.Fatalf("blocked: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("blocked results = %#v", results)
	}
	for _, item := range results {
		if strings.Contains(item.URL, "other.test") {
			t.Fatalf("blocked domain leaked: %#v", results)
		}
	}
}

func TestManagerTimesOutPerBackend(t *testing.T) {
	slow := &fakeBackend{name: "slow", delay: 200 * time.Millisecond, results: []Result{{Title: "late", URL: "https://example.com/a"}}}
	fast := &fakeBackend{name: "fast", results: []Result{{Title: "fast", URL: "https://example.com/b"}}}
	manager := NewManager([]string{"slow", "fast"}, map[string]Backend{"slow": slow, "fast": fast}, 20*time.Millisecond)

	start := time.Now()
	results, err := manager.Search(context.Background(), Request{Query: "go"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Title != "fast" {
		t.Fatalf("results = %#v, want the fast backend", results)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("elapsed = %v, want a bounded wait", elapsed)
	}
}

func TestManagerSkipsEmptyBackendResults(t *testing.T) {
	empty := &fakeBackend{name: "empty"}
	second := &fakeBackend{name: "second", results: []Result{{Title: "hit", URL: "https://example.com/a"}}}
	manager := NewManager([]string{"empty", "second"}, map[string]Backend{"empty": empty, "second": second}, time.Second)

	results, err := manager.Search(context.Background(), Request{Query: "go"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %#v", results)
	}
}

func TestManagerCapsOverallDeadlineAcrossSequentialFallbacks(t *testing.T) {
	b1 := &fakeBackend{name: "b1", delay: 200 * time.Millisecond, results: []Result{{Title: "1", URL: "https://a.test"}}}
	b2 := &fakeBackend{name: "b2", delay: 200 * time.Millisecond, results: []Result{{Title: "2", URL: "https://b.test"}}}
	b3 := &fakeBackend{name: "b3", delay: 200 * time.Millisecond, results: []Result{{Title: "3", URL: "https://c.test"}}}
	b4 := &fakeBackend{name: "b4", delay: 200 * time.Millisecond, results: []Result{{Title: "4", URL: "https://d.test"}}}

	// Per-backend timeout is 25ms, so overall cap must stop before walking all 4 backends (4*25ms = 100ms+).
	manager := NewManager([]string{"b1", "b2", "b3", "b4"}, map[string]Backend{
		"b1": b1, "b2": b2, "b3": b3, "b4": b4,
	}, 25*time.Millisecond)

	start := time.Now()
	_, err := manager.Search(context.Background(), Request{Query: "go"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error across slow backends")
	}
	if b3.calls != 0 || b4.calls != 0 {
		t.Fatalf("expected overall deadline to halt fallback before b3/b4, got calls b1=%d b2=%d b3=%d b4=%d (elapsed=%v)",
			b1.calls, b2.calls, b3.calls, b4.calls, elapsed)
	}
}

func TestManagerStopsOnCallerDeadline(t *testing.T) {
	b1 := &fakeBackend{name: "b1", delay: 150 * time.Millisecond}
	b2 := &fakeBackend{name: "b2", results: []Result{{Title: "2", URL: "https://b.test"}}}
	manager := NewManager([]string{"b1", "b2"}, map[string]Backend{"b1": b1, "b2": b2}, 200*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	_, err := manager.Search(ctx, Request{Query: "go"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if b2.calls != 0 {
		t.Fatalf("b2.calls = %d, want 0 after caller deadline expired", b2.calls)
	}
}
