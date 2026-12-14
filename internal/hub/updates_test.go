package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type stubRepoProvider struct {
	id   ProviderID
	meta UpstreamRepoMeta
}

func (s *stubRepoProvider) ID() ProviderID      { return s.id }
func (s *stubRepoProvider) Name() string        { return s.meta.ProviderName }
func (s *stubRepoProvider) Enabled() bool       { return true }
func (s *stubRepoProvider) MaxBodyBytes() int64 { return 1024 }
func (s *stubRepoProvider) Models(context.Context) ([]ProviderModel, error) {
	return nil, nil
}
func (s *stubRepoProvider) HandlesModel(context.Context, string) bool { return false }
func (s *stubRepoProvider) Status(context.Context) ProviderStatus {
	return ProviderStatus{ID: s.id, Name: s.meta.ProviderName, Enabled: true, Status: "ok"}
}
func (s *stubRepoProvider) GatewayHandler() http.Handler        { return http.NotFoundHandler() }
func (s *stubRepoProvider) AdminHandler(AdminDeps) http.Handler { return http.NotFoundHandler() }
func (s *stubRepoProvider) Shutdown(context.Context) error      { return nil }
func (s *stubRepoProvider) UpstreamRepo() UpstreamRepoMeta      { return s.meta }

func TestUpdateCheckerInspectsRedirectReleaseAndBranchHEAD(t *testing.T) {
	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	mux.HandleFunc("GET /acme/opencode/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/acme/opencode/releases/tag/v1.5.3", http.StatusFound)
	})
	mux.HandleFunc("GET /repos/acme/opencode/commits/main", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": "abc1234999999999999999999999999999999999",
			"commit": map[string]any{
				"message": "fix: streaming parser\n\nmore details",
				"committer": map[string]any{
					"date": "2026-12-01T10:00:00Z",
				},
			},
		})
	})

	reg := NewRegistry()
	if err := reg.Register(&stubRepoProvider{
		id: "opencode",
		meta: UpstreamRepoMeta{
			ProviderID:      "opencode",
			ProviderName:    "OpenCode",
			Repo:            "acme/opencode",
			RepoURL:         srv.URL + "/acme/opencode",
			Branch:          "main",
			EmbeddedVersion: "v1.5.2",
			EmbeddedCommit:  "389637e",
		},
	}); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	checker := NewUpdateCheckerWithOptions(reg, UpdateCheckerOptions{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Now:        func() time.Time { return now },
	})

	snap := checker.Snapshot(context.Background())
	if !snap.AnyUpdate {
		t.Fatal("expected AnyUpdate=true")
	}
	if len(snap.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(snap.Items))
	}
	item := snap.Items[0]
	if item.CheckFailed {
		t.Fatalf("unexpected check failure: %s", item.Error)
	}
	if item.LatestVersion != "v1.5.3" {
		t.Fatalf("latest_version=%q, want v1.5.3", item.LatestVersion)
	}
	if item.LatestCommit != "abc1234999999999999999999999999999999999" {
		t.Fatalf("latest_commit=%q", item.LatestCommit)
	}
	if item.LatestCommitMessage != "fix: streaming parser" {
		t.Fatalf("latest_commit_message=%q", item.LatestCommitMessage)
	}
	if item.CompareURL != srv.URL+"/acme/opencode/compare/389637e...abc1234" {
		t.Fatalf("compare_url=%q", item.CompareURL)
	}

	// Verify exact JSON field names expected by web/src/types/hub.ts.
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	for _, key := range []string{"checked_at", "any_update", "items"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing snapshot JSON key %q", key)
		}
	}
	items := decoded["items"].([]any)
	first := items[0].(map[string]any)
	for _, key := range []string{
		"provider_id", "provider_name", "repo", "repo_url", "branch",
		"embedded_version", "embedded_commit", "latest_version", "latest_commit",
		"latest_commit_date", "latest_commit_message", "update_available",
		"check_failed", "release_url", "compare_url", "checked_at",
	} {
		if _, ok := first[key]; !ok {
			t.Fatalf("missing item JSON key %q", key)
		}
	}
}

func TestUpdateCheckerAPIFallbackRawVersionForkAndCacheRateLimit(t *testing.T) {
	var hits atomic.Int32
	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	// No redirect on /releases/latest -> triggers GitHub API fallback.
	mux.HandleFunc("GET /acme/claude/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "no redirect", http.StatusNotFound)
	})
	mux.HandleFunc("GET /repos/acme/claude/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v1.1.0",
			"html_url": srv.URL + "/acme/claude/releases/tag/v1.1.0",
		})
	})
	mux.HandleFunc("GET /raw/claude/VERSION", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("v1.1.0\n"))
	})
	mux.HandleFunc("GET /repos/acme/claude/commits/main", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": "66340b71234567890abcdef",
			"commit": map[string]any{
				"message": "chore: release v1.1.0",
				"committer": map[string]any{
					"date": "2026-12-02T00:00:00Z",
				},
			},
		})
	})
	mux.HandleFunc("GET /repos/fork/claude/commits/main", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": "feedbeef11111111",
			"commit": map[string]any{
				"message": "fork head",
			},
		})
	})

	// Second provider fails branch HEAD check -> partial error recorded without failing snapshot.
	mux.HandleFunc("GET /acme/broken/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/acme/broken/releases/tag/v2.0.0", http.StatusFound)
	})
	mux.HandleFunc("GET /repos/acme/broken/commits/dev", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream 502", http.StatusBadGateway)
	})

	reg := NewRegistry()
	_ = reg.Register(&stubRepoProvider{
		id: "claude",
		meta: UpstreamRepoMeta{
			ProviderID:      "claude",
			ProviderName:    "Claude",
			Repo:            "acme/claude",
			RepoURL:         srv.URL + "/acme/claude",
			ForkRepo:        "fork/claude",
			Branch:          "main",
			EmbeddedVersion: "v1.1.0",
			EmbeddedCommit:  "66340b7",
			RawVersionURL:   srv.URL + "/raw/claude/VERSION",
		},
	})
	_ = reg.Register(&stubRepoProvider{
		id: "broken",
		meta: UpstreamRepoMeta{
			ProviderID:      "broken",
			ProviderName:    "Broken",
			Repo:            "acme/broken",
			RepoURL:         srv.URL + "/acme/broken",
			Branch:          "dev",
			EmbeddedVersion: "v2.0.0",
			EmbeddedCommit:  "1111111",
		},
	})

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	checker := NewUpdateCheckerWithOptions(reg, UpdateCheckerOptions{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Now:        func() time.Time { return now },
	})

	snap := checker.Snapshot(context.Background())
	if len(snap.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(snap.Items))
	}

	claudeItem := snap.Items[0]
	if claudeItem.CheckFailed || claudeItem.UpdateAvailable {
		t.Fatalf("unexpected claude state: failed=%v update=%v err=%q", claudeItem.CheckFailed, claudeItem.UpdateAvailable, claudeItem.Error)
	}
	if claudeItem.ForkLatestCommit != "feedbeef11111111" {
		t.Fatalf("fork_latest_commit=%q, want feedbeef11111111", claudeItem.ForkLatestCommit)
	}
	if claudeItem.ReleaseURL != srv.URL+"/acme/claude/releases/tag/v1.1.0" {
		t.Fatalf("release_url=%q", claudeItem.ReleaseURL)
	}

	brokenItem := snap.Items[1]
	if !brokenItem.CheckFailed || brokenItem.Error == "" {
		t.Fatalf("expected broken item CheckFailed=true with concise error, got %+v", brokenItem)
	}

	// Within 15m TTL -> cached (zero new HTTP hits).
	beforeCacheHits := hits.Load()
	now = now.Add(14 * time.Minute)
	_ = checker.Snapshot(context.Background())
	if hits.Load() != beforeCacheHits {
		t.Fatalf("expected cached snapshot within 15m TTL, hits went from %d to %d", beforeCacheHits, hits.Load())
	}

	// Past 15m TTL -> refreshes.
	now = now.Add(2 * time.Minute)
	_ = checker.Snapshot(context.Background())
	if hits.Load() <= beforeCacheHits {
		t.Fatal("expected cache refresh after 15m TTL")
	}

	// Manual CheckNow works immediately once, then rate-limits within 5s.
	if _, err := checker.CheckNow(context.Background()); err != nil {
		t.Fatalf("first CheckNow failed: %v", err)
	}
	if _, err := checker.CheckNow(context.Background()); !errors.Is(err, ErrUpdateCheckRateLimited) {
		t.Fatalf("expected ErrUpdateCheckRateLimited, got %v", err)
	}

	// After 5s cooldown -> succeeds again.
	now = now.Add(5 * time.Second)
	if _, err := checker.CheckNow(context.Background()); err != nil {
		t.Fatalf("CheckNow after cooldown failed: %v", err)
	}
}

func TestCheckUpdatesClearsStaleReleaseURLWhenRawVersionNewer(t *testing.T) {
	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	mux.HandleFunc("GET /acme/claude/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/acme/claude/releases/tag/v1.1.0", http.StatusFound)
	})
	mux.HandleFunc("GET /raw/claude/VERSION", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("v1.2.0\n"))
	})
	mux.HandleFunc("GET /repos/acme/claude/commits/main", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": "abcdef1234567890abcdef1234567890abcdef12",
			"commit": map[string]any{
				"message": "chore: bump version to v1.2.0",
				"committer": map[string]any{
					"date": "2026-12-08T10:00:00Z",
				},
			},
		})
	})

	reg := NewRegistry()
	if err := reg.Register(&stubRepoProvider{
		id: "claude",
		meta: UpstreamRepoMeta{
			ProviderID:      "claude",
			ProviderName:    "Claude",
			Repo:            "acme/claude",
			RepoURL:         srv.URL + "/acme/claude",
			Branch:          "main",
			EmbeddedVersion: "v1.1.0",
			EmbeddedCommit:  "66340b7",
			RawVersionURL:   srv.URL + "/raw/claude/VERSION",
		},
	}); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	checker := NewUpdateCheckerWithOptions(reg, UpdateCheckerOptions{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
	})
	snap := checker.Snapshot(context.Background())
	if len(snap.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(snap.Items))
	}
	item := snap.Items[0]
	if item.LatestVersion != "v1.2.0" {
		t.Fatalf("latest_version = %q, want v1.2.0", item.LatestVersion)
	}
	if item.ReleaseURL != "" {
		t.Fatalf("release_url = %q, want empty string when raw version overrides older release tag", item.ReleaseURL)
	}
	if !item.UpdateAvailable {
		t.Fatal("expected UpdateAvailable=true")
	}
}

func TestUpdateCheckerForkCommitMatchingAndDelta(t *testing.T) {
	var forkHead atomic.Value
	forkHead.Store("389637e2ab2551cb1ce4ace28e44b7dff425a298")

	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	mux.HandleFunc("GET /upstream/opencode/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/upstream/opencode/releases/tag/v1.5.2", http.StatusFound)
	})
	mux.HandleFunc("GET /repos/upstream/opencode/commits/main", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": "2e938ef0e3d030ceee7036a4cec8ee44d859d959",
			"commit": map[string]any{
				"message": "fix(models): update Zen and Go docs URLs",
			},
		})
	})
	mux.HandleFunc("GET /repos/myfork/opencode/commits/main", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": forkHead.Load().(string),
			"commit": map[string]any{
				"message": "fork commit",
			},
		})
	})

	reg := NewRegistry()
	if err := reg.Register(&stubRepoProvider{
		id: "opencode",
		meta: UpstreamRepoMeta{
			ProviderID:         "opencode",
			ProviderName:       "OpenCode2API",
			Repo:               "upstream/opencode",
			RepoURL:            srv.URL + "/upstream/opencode",
			ForkRepo:           "myfork/opencode",
			Branch:             "main",
			EmbeddedVersion:    "v1.5.2",
			EmbeddedCommit:     "2e938ef0e3d030ceee7036a4cec8ee44d859d959",
			EmbeddedForkCommit: "389637e2ab2551cb1ce4ace28e44b7dff425a298",
		},
	}); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	now := time.Date(2026, 12, 8, 21, 20, 0, 0, time.UTC)
	checker := NewUpdateCheckerWithOptions(reg, UpdateCheckerOptions{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
		Now:        func() time.Time { return now },
	})

	snap := checker.Snapshot(context.Background())
	if snap.AnyUpdate || len(snap.Items) != 1 {
		t.Fatalf("expected AnyUpdate=false when both upstream and fork commits match, got %+v", snap)
	}
	item := snap.Items[0]
	if item.UpdateAvailable || item.CompareURL != "" || item.ForkCompareURL != "" {
		t.Fatalf("expected clean synced item, got %+v", item)
	}
	if item.EmbeddedForkCommit != "389637e2ab2551cb1ce4ace28e44b7dff425a298" {
		t.Fatalf("embedded_fork_commit = %q", item.EmbeddedForkCommit)
	}

	// Fork moves ahead while upstream stays at 2e938ef -> flags UpdateAvailable + ForkCompareURL.
	forkHead.Store("deadbeef1234567890abcdef1234567890abcdef")
	snap2, err := checker.CheckNow(context.Background())
	if err != nil {
		t.Fatalf("CheckNow failed: %v", err)
	}
	if !snap2.AnyUpdate || len(snap2.Items) != 1 {
		t.Fatalf("expected AnyUpdate=true after fork commit moved ahead, got %+v", snap2)
	}
	item2 := snap2.Items[0]
	wantForkCompare := srv.URL + "/myfork/opencode/compare/389637e2ab2551cb1ce4ace28e44b7dff425a298...deadbee"
	if !item2.UpdateAvailable || item2.CompareURL != "" || item2.ForkCompareURL != wantForkCompare {
		t.Fatalf("unexpected fork delta item: %+v (wantForkCompare=%q)", item2, wantForkCompare)
	}
}

func TestUpdateCheckerDeduplicatesByRepoAndBranch(t *testing.T) {
	var releaseHits, mainCommitHits, devCommitHits atomic.Int32
	var mux http.ServeMux
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	mux.HandleFunc("GET /acme/shared/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		releaseHits.Add(1)
		http.Redirect(w, r, srv.URL+"/acme/shared/releases/tag/v3.0.0", http.StatusFound)
	})
	mux.HandleFunc("GET /repos/acme/shared/commits/main", func(w http.ResponseWriter, r *http.Request) {
		mainCommitHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": "aaaaaaa111111111111111111111111111111111",
			"commit": map[string]any{
				"message": "main head",
			},
		})
	})
	mux.HandleFunc("GET /repos/acme/shared/commits/dev", func(w http.ResponseWriter, r *http.Request) {
		devCommitHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha": "bbbbbbb222222222222222222222222222222222",
			"commit": map[string]any{
				"message": "dev head",
			},
		})
	})

	reg := NewRegistry()
	_ = reg.Register(&stubRepoProvider{
		id: "p1",
		meta: UpstreamRepoMeta{
			ProviderID:      "p1",
			ProviderName:    "Provider 1",
			Repo:            "acme/shared",
			RepoURL:         srv.URL + "/acme/shared",
			Branch:          "main",
			EmbeddedVersion: "v3.0.0",
			EmbeddedCommit:  "aaaaaaa",
		},
	})
	_ = reg.Register(&stubRepoProvider{
		id: "p2",
		meta: UpstreamRepoMeta{
			ProviderID:      "p2",
			ProviderName:    "Provider 2",
			Repo:            "acme/shared",
			RepoURL:         srv.URL + "/acme/shared",
			Branch:          "main",
			EmbeddedVersion: "v2.9.0",
			EmbeddedCommit:  "1234567",
		},
	})
	_ = reg.Register(&stubRepoProvider{
		id: "p3",
		meta: UpstreamRepoMeta{
			ProviderID:      "p3",
			ProviderName:    "Provider 3",
			Repo:            "acme/shared",
			RepoURL:         srv.URL + "/acme/shared",
			Branch:          "dev",
			EmbeddedVersion: "v3.0.0",
			EmbeddedCommit:  "bbbbbbb",
		},
	})

	checker := NewUpdateCheckerWithOptions(reg, UpdateCheckerOptions{
		HTTPClient: srv.Client(),
		APIBaseURL: srv.URL,
	})
	snap := checker.Snapshot(context.Background())
	if len(snap.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(snap.Items))
	}
	if releaseHits.Load() != 1 {
		t.Fatalf("expected release fetch deduplicated to 1 call across same Repo, got %d", releaseHits.Load())
	}
	if mainCommitHits.Load() != 1 {
		t.Fatalf("expected main commit fetch deduplicated to 1 call across same (Repo, Branch), got %d", mainCommitHits.Load())
	}
	if devCommitHits.Load() != 1 {
		t.Fatalf("expected dev commit fetch called 1 time, got %d", devCommitHits.Load())
	}
	if snap.Items[0].UpdateAvailable {
		t.Fatalf("p1 should be up-to-date, got %+v", snap.Items[0])
	}
	if !snap.Items[1].UpdateAvailable {
		t.Fatalf("p2 should show update available, got %+v", snap.Items[1])
	}
}

func TestUpdatesSnapshotMarksDevChannel(t *testing.T) {
	reg := NewRegistry()
	checker := NewUpdateCheckerWithOptions(reg, UpdateCheckerOptions{})
	var svc UpdateService = checker
	snap := svc.Snapshot(context.Background())
	if snap.Channel != string(ChannelDev) {
		t.Fatalf("snap.Channel = %q, want %q", snap.Channel, ChannelDev)
	}
	if len(snap.Items) != 0 {
		t.Fatalf("expected 0 items on empty registry, got %d", len(snap.Items))
	}
}

func TestDoCachedFetchClosesDoneChannelOnPanic(t *testing.T) {
	var mu sync.Mutex
	cache := make(map[string]*flightEntry[string])

	started := make(chan struct{})
	release := make(chan struct{})
	panicked := make(chan any, 1)

	go func() {
		defer func() {
			panicked <- recover()
		}()
		_ = doCachedFetch(&mu, cache, "same-key", func() string {
			close(started)
			<-release
			panic("boom")
		})
	}()

	<-started
	waiterDone := make(chan string, 1)
	go func() {
		waiterDone <- doCachedFetch(&mu, cache, "same-key", func() string {
			return "should-not-run"
		})
	}()
	// Give the waiter a moment to park on <-entry.done, then trigger the panic.
	time.Sleep(15 * time.Millisecond)
	close(release)

	if r := <-panicked; r == nil {
		t.Fatal("expected leader to panic")
	}
	select {
	case <-waiterDone:
	case <-time.After(time.Second):
		t.Fatal("waiter deadlocked after leader panicked in doCachedFetch")
	}
}
