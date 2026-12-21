package engine

import (
	"context"
	"testing"
	"time"
)

func TestChatGPTHardeningCooldownCursor429AndClearanceKey(t *testing.T) {
	repo, err := OpenRepository(t.TempDir())
	if err != nil {
		t.Fatalf("OpenRepository: %v", err)
	}
	defer func() { _ = repo.Close() }()
	ctx := context.Background()

	a1, _, err := repo.UpsertAccount(ctx, Account{Email: "one@example.com", Plan: "plus", Enabled: true, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	a2, _, err := repo.UpsertAccount(ctx, Account{Email: "two@example.com", Plan: "plus", Enabled: true, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	a3, _, err := repo.UpsertAccount(ctx, Account{Email: "three@example.com", Plan: "plus", Enabled: true, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}

	// 1) Cooldown skips cooling account cleanly.
	repo.MarkCooldown(a1.ID, time.Now().UTC().Add(time.Minute))
	excluded := map[string]bool{}
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		got, gerr := repo.NextActiveAccount(ctx, AccountScope{}, excluded, nil)
		if gerr != nil {
			t.Fatalf("NextActiveAccount %d: %v", i, gerr)
		}
		if got.ID == a1.ID {
			t.Fatalf("cooling account %s should be skipped", a1.ID)
		}
		seen[got.ID] = true
		excluded[got.ID] = true
	}
	if !seen[a2.ID] || !seen[a3.ID] {
		t.Fatalf("expected both uncooled accounts visited, got %+v", seen)
	}

	// 2) 429 is NOT treated as transient retry on same account.
	if isTransientError(&UpstreamHTTPError{Context: "test", StatusCode: 429, Body: "rate limit"}) {
		t.Fatal("expected HTTP 429 not to be retried as transient on the same ChatGPT account")
	}
	if !isTransientError(&UpstreamHTTPError{Context: "test", StatusCode: 503, Body: "unavailable"}) {
		t.Fatal("expected HTTP 503 to remain transient")
	}

	// 3) Per-proxy clearance cache key isolates distinct proxies.
	k1 := clearanceCacheKey("https://chatgpt.com", "http://127.0.0.1:10001")
	k2 := clearanceCacheKey("https://chatgpt.com", "http://127.0.0.1:10002")
	if k1 == k2 {
		t.Fatalf("expected distinct clearance keys for different proxies, both %q", k1)
	}
}
