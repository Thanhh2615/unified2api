package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestReleaseUpdateCheckerLatestReleaseAndComparison(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/Thanhh2615/unified2api/releases/latest" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v1.2.0",
			"name":         "Unified2API v1.2.0",
			"body":         "Added channel-aware updates.",
			"html_url":     "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
			"published_at": "2026-12-12T10:00:00Z",
			"assets": []map[string]any{
				{
					"name":                 "unified2api-linux-amd64",
					"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-linux-amd64",
					"size":                 12000000,
				},
				{
					"name":                 "unified2api-windows-amd64.exe",
					"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-amd64.exe",
					"size":                 15000000,
					"digest":               "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				},
				{
					"name":                 "SHA256SUMS.txt",
					"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/SHA256SUMS.txt",
					"size":                 128,
				},
			},
		})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
		Repo:           DefaultReleaseRepo,
		CurrentVersion: "v1.1.0",
		HTTPClient:     srv.Client(),
		APIBaseURL:     srv.URL,
		Now:            func() time.Time { return now },
		GOOS:           "windows",
		GOARCH:         "amd64",
	})

	snap := checker.Snapshot(context.Background())
	if snap.Channel != string(ChannelProduction) {
		t.Fatalf("snap.Channel = %q, want production", snap.Channel)
	}
	if !snap.AnyUpdate {
		t.Fatal("expected AnyUpdate=true for v1.1.0 -> v1.2.0")
	}
	if len(snap.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(snap.Items))
	}
	item := snap.Items[0]
	if item.ProviderID != "app" || item.ProviderName != "Unified2API" {
		t.Fatalf("unexpected item identity: %+v", item)
	}
	if item.EmbeddedVersion != "v1.1.0" || item.LatestVersion != "v1.2.0" {
		t.Fatalf("unexpected versions: current=%q latest=%q", item.EmbeddedVersion, item.LatestVersion)
	}
	if item.ReleaseName != "Unified2API v1.2.0" || item.ReleaseNotes != "Added channel-aware updates." || item.PublishedAt != "2026-12-12T10:00:00Z" {
		t.Fatalf("missing release metadata: %+v", item)
	}
	if !item.ApplySupported {
		t.Fatal("expected ApplySupported=true on windows/amd64 with matching exe asset")
	}
	if len(item.Assets) != 3 {
		t.Fatalf("expected 3 assets, got %d", len(item.Assets))
	}

	// Cache TTL: second Snapshot within 15m makes no HTTP request.
	now = now.Add(10 * time.Minute)
	_ = checker.Snapshot(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("expected cached snapshot within TTL, got %d hits", hits.Load())
	}

	// Past TTL refreshes.
	now = now.Add(6 * time.Minute)
	_ = checker.Snapshot(context.Background())
	if hits.Load() != 2 {
		t.Fatalf("expected refresh after TTL, got %d hits", hits.Load())
	}

	// Manual check cooldown.
	if _, err := checker.CheckNow(context.Background()); err != nil {
		t.Fatalf("first CheckNow failed: %v", err)
	}
	if _, err := checker.CheckNow(context.Background()); !errors.Is(err, ErrUpdateCheckRateLimited) {
		t.Fatalf("expected ErrUpdateCheckRateLimited, got %v", err)
	}
	now = now.Add(5 * time.Second)
	if _, err := checker.CheckNow(context.Background()); err != nil {
		t.Fatalf("CheckNow after cooldown failed: %v", err)
	}
}

func TestReleaseUpdateCheckerVersionComparisonMatrix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v1.1.0",
			"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.1.0",
			"assets": []map[string]any{
				{
					"name":                 "unified2api-windows-amd64.exe",
					"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.1.0/unified2api-windows-amd64.exe",
					"size":                 1024,
				},
			},
		})
	}))
	defer srv.Close()

	cases := []struct {
		name           string
		current        string
		goos           string
		wantUpdate     bool
		wantApply      bool
	}{
		{name: "older stable updates", current: "v1.0.5", goos: "windows", wantUpdate: true, wantApply: true},
		{name: "prerelease updates to matching stable", current: "v1.1.0-test", goos: "windows", wantUpdate: true, wantApply: true},
		{name: "same version up to date", current: "v1.1.0", goos: "windows", wantUpdate: false, wantApply: true},
		{name: "newer local does not downgrade", current: "v1.2.0", goos: "windows", wantUpdate: false, wantApply: true},
		{name: "dev unstamped never marks update or apply", current: "dev", goos: "windows", wantUpdate: false, wantApply: false},
		{name: "empty unstamped never marks update or apply", current: "", goos: "windows", wantUpdate: false, wantApply: false},
		{name: "linux does not mark apply_supported", current: "v1.0.5", goos: "linux", wantUpdate: true, wantApply: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: tc.current,
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           tc.goos,
				GOARCH:         "amd64",
			})
			snap := checker.Snapshot(context.Background())
			if len(snap.Items) != 1 {
				t.Fatalf("expected 1 item, got %d", len(snap.Items))
			}
			item := snap.Items[0]
			if item.UpdateAvailable != tc.wantUpdate || snap.AnyUpdate != tc.wantUpdate {
				t.Fatalf("UpdateAvailable=%v AnyUpdate=%v, want %v", item.UpdateAvailable, snap.AnyUpdate, tc.wantUpdate)
			}
			if item.ApplySupported != tc.wantApply {
				t.Fatalf("ApplySupported=%v, want %v", item.ApplySupported, tc.wantApply)
			}
		})
	}
}

func TestReleaseUpdateCheckerNoMatchingAsset404And500(t *testing.T) {
	t.Run("no matching windows exe marks apply_supported false and reports error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-linux-amd64.tar.gz",
						"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-linux-amd64.tar.gz",
						"size":                 100,
					},
				},
			})
		}))
		defer srv.Close()

		checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
			Repo:           DefaultReleaseRepo,
			CurrentVersion: "v1.1.0",
			HTTPClient:     srv.Client(),
			APIBaseURL:     srv.URL,
			GOOS:           "windows",
			GOARCH:         "amd64",
		})
		snap := checker.Snapshot(context.Background())
		if len(snap.Items) != 1 {
			t.Fatalf("expected 1 item, got %d", len(snap.Items))
		}
		item := snap.Items[0]
		if item.ApplySupported {
			t.Fatal("expected ApplySupported=false when no windows amd64 exe asset exists")
		}
		if item.Error != "no_matching_asset" {
			t.Fatalf("item.Error = %q, want no_matching_asset", item.Error)
		}
		if item.CheckFailed {
			t.Fatal("missing platform asset must not mark CheckFailed=true")
		}
	})

	t.Run("404 means no releases published yet", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		defer srv.Close()

		checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
			Repo:           DefaultReleaseRepo,
			CurrentVersion: "v1.1.0",
			HTTPClient:     srv.Client(),
			APIBaseURL:     srv.URL,
		})
		snap := checker.Snapshot(context.Background())
		if snap.Channel != string(ChannelProduction) || snap.AnyUpdate || len(snap.Items) != 0 {
			t.Fatalf("expected empty production snapshot on 404, got %+v", snap)
		}
	})

	t.Run("500 sets CheckFailed with error message", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "upstream down", http.StatusInternalServerError)
		}))
		defer srv.Close()

		checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
			Repo:           DefaultReleaseRepo,
			CurrentVersion: "v1.1.0",
			HTTPClient:     srv.Client(),
			APIBaseURL:     srv.URL,
		})
		snap := checker.Snapshot(context.Background())
		if len(snap.Items) != 1 || !snap.Items[0].CheckFailed || snap.Items[0].Error == "" {
			t.Fatalf("expected CheckFailed=true with error on 500, got %+v", snap)
		}
	})
}

func TestNewUpdateServiceSelectsImplementationByChannel(t *testing.T) {
	reg := NewRegistry()
	devSvc := NewUpdateService(reg, ChannelDev, ReleaseUpdateOptions{Repo: DefaultReleaseRepo, CurrentVersion: "dev"})
	if _, ok := devSvc.(*UpdateChecker); !ok {
		t.Fatalf("ChannelDev returned %T, want *UpdateChecker", devSvc)
	}
	prodSvc := NewUpdateService(reg, ChannelProduction, ReleaseUpdateOptions{Repo: DefaultReleaseRepo, CurrentVersion: "v1.1.0"})
	if _, ok := prodSvc.(*ReleaseUpdateChecker); !ok {
		t.Fatalf("ChannelProduction returned %T, want *ReleaseUpdateChecker", prodSvc)
	}
}

func TestSelectWindowsAMD64AssetRejectsConflictingArchitectures(t *testing.T) {
	t.Run("rejects windows arm64 and 386 binaries on amd64", func(t *testing.T) {
		assets := []ReleaseAsset{
			{Name: "unified2api-windows-arm64.exe", URL: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-arm64.exe"},
			{Name: "unified2api-windows-386.exe", URL: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-386.exe"},
			{Name: "unified2api-windows-x86.exe", URL: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-x86.exe"},
		}
		if got, ok := selectWindowsAMD64Asset(assets); ok {
			t.Fatalf("expected no match for non-amd64 windows binaries, got %+v", got)
		}
	})

	t.Run("accepts x86_64 and arch-agnostic windows exe fallback", func(t *testing.T) {
		x8664 := []ReleaseAsset{
			{Name: "unified2api-windows-arm64.exe", URL: "https://github.com/a/b/arm64.exe"},
			{Name: "unified2api-windows-x86_64.exe", URL: "https://github.com/a/b/x86_64.exe"},
		}
		got, ok := selectWindowsAMD64Asset(x8664)
		if !ok || got.Name != "unified2api-windows-x86_64.exe" {
			t.Fatalf("got (%+v, %v), want unified2api-windows-x86_64.exe", got, ok)
		}

		generic := []ReleaseAsset{
			{Name: "unified2api-windows.exe", URL: "https://github.com/a/b/windows.exe"},
		}
		got, ok = selectWindowsAMD64Asset(generic)
		if !ok || got.Name != "unified2api-windows.exe" {
			t.Fatalf("got (%+v, %v), want unified2api-windows.exe", got, ok)
		}
	})
}

func TestReleaseUpdateCheckerBlocksUntrustedRedirects(t *testing.T) {
	var evilHits atomic.Int32
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		evilHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v9.9.9"})
	}))
	defer evilSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilSrv.URL+"/evil-release", http.StatusFound)
	}))
	defer apiSrv.Close()

	checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
		Repo:           DefaultReleaseRepo,
		CurrentVersion: "v1.1.0",
		HTTPClient:     apiSrv.Client(),
		APIBaseURL:     apiSrv.URL,
	})
	snap := checker.Snapshot(context.Background())
	if len(snap.Items) != 1 || !snap.Items[0].CheckFailed {
		t.Fatalf("expected CheckFailed on untrusted redirect, got %+v", snap)
	}
	if evilHits.Load() != 0 {
		t.Fatalf("untrusted redirect target was contacted %d times, want 0", evilHits.Load())
	}

	// Direct allowlist verification for production hosts & schemes.
	for _, allowed := range []string{
		"https://api.github.com/repos/Thanhh2615/unified2api/releases/latest",
		"https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
		"https://objects.githubusercontent.com/github-production-release-asset/123",
	} {
		if err := validateReleaseCheckRedirectURL(allowed, defaultGitHubAPIBase); err != nil {
			t.Fatalf("expected %s allowed, got error: %v", allowed, err)
		}
	}
	for _, blocked := range []string{
		"http://api.github.com/repos/Thanhh2615/unified2api/releases/latest",
		"https://evil.example/repos/Thanhh2615/unified2api/releases/latest",
		"https://user:pass@api.github.com/repos/Thanhh2615/unified2api/releases/latest",
		"https://api.github.com:8443/repos/Thanhh2615/unified2api/releases/latest",
	} {
		if err := validateReleaseCheckRedirectURL(blocked, defaultGitHubAPIBase); err == nil {
			t.Fatalf("expected %s to be rejected by redirect allowlist", blocked)
		}
	}
}
