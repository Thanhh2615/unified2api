package hub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func testSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestValidateReleaseAssetURL(t *testing.T) {
	allowed := []string{
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.1.0/unified2api-windows-amd64.exe",
		"https://github.com:443/Thanhh2615/unified2api/releases/download/v1.1.0/unified2api-windows-amd64.exe",
		"https://api.github.com/repos/Thanhh2615/unified2api/releases/assets/12345",
		"https://objects.githubusercontent.com/github-production-release-asset-123/asset",
		"https://release-assets.githubusercontent.com/github-production-release-asset-123/asset",
	}
	for _, u := range allowed {
		if err := validateReleaseAssetURL(u, false); err != nil {
			t.Fatalf("expected %q allowed, got error: %v", u, err)
		}
	}

	rejected := []string{
		"",
		"http://github.com/Thanhh2615/unified2api/releases/download/v1.1.0/a.exe",
		"https://github.com:8443/Thanhh2615/unified2api/releases/download/v1.1.0/a.exe",
		"https://.githubusercontent.com/a.exe",
		"https://..githubusercontent.com/a.exe",
		"https://objects..githubusercontent.com/a.exe",
		"https://evil.example/unified2api-windows-amd64.exe",
		"https://github.com.evil.example/a.exe",
		"https://notgithubusercontent.com/a.exe",
		"https://raw.githubusercontent.com/Thanhh2615/unified2api/main/unified2api-windows-amd64.exe",
		"https://gist.githubusercontent.com/Thanhh2615/123456/raw/unified2api-windows-amd64.exe",
		"https://avatars.githubusercontent.com/u/1",
		"file:///C:/Windows/System32/cmd.exe",
		"https://user:pass@github.com/Thanhh2615/unified2api/a.exe",
	}
	for _, u := range rejected {
		if err := validateReleaseAssetURL(u, false); err == nil {
			t.Fatalf("expected %q rejected", u)
		}
	}

	// Redirect to disallowed host must fail closed.
	evilTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("evil"))
	}))
	defer evilTarget.Close()

	client := buildReleaseDownloadClient(evilTarget.Client(), DefaultReleaseRepo, false)
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilTarget.URL+"/asset.exe", http.StatusFound)
	}))
	defer redirSrv.Close()

	resp, err := client.Get(redirSrv.URL)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected redirect to non-allowlisted host to be rejected")
	}

	// Redirect to raw/gist/cross-repo github.com/api.github.com must fail closed.
	disallowedRedirects := []string{
		"https://raw.githubusercontent.com/Thanhh2615/unified2api/main/unified2api-windows-amd64.exe",
		"https://gist.githubusercontent.com/attacker/12345/raw/unified2api-windows-amd64.exe",
		"https://github.com/other/repo/releases/download/v1.2.0/unified2api-windows-amd64.exe",
		"https://github.com/Thanhh2615/unified2api/raw/main/unified2api-windows-amd64.exe",
		"https://api.github.com/repos/other/repo/releases/assets/99",
	}
	for _, target := range disallowedRedirects {
		if err := validateReleaseRedirectURL(target, DefaultReleaseRepo, false); err == nil {
			t.Fatalf("expected redirect target %q rejected", target)
		}
		badRedirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target, http.StatusFound)
		}))
		rResp, rErr := client.Get(badRedirSrv.URL)
		if rResp != nil {
			rResp.Body.Close()
		}
		badRedirSrv.Close()
		if rErr == nil {
			t.Fatalf("expected HTTP client redirect to %q to fail closed", target)
		}
	}

	allowedRedirects := []string{
		"https://objects.githubusercontent.com/github-production-release-asset-123/asset",
		"https://release-assets.githubusercontent.com/github-production-release-asset-123/asset",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-amd64.exe",
		"https://api.github.com/repos/Thanhh2615/unified2api/releases/assets/12345",
	}
	for _, target := range allowedRedirects {
		if err := validateReleaseRedirectURL(target, DefaultReleaseRepo, false); err != nil {
			t.Fatalf("expected redirect target %q allowed, got error: %v", target, err)
		}
	}
}

func TestValidateInitialReleaseDownloadURL(t *testing.T) {
	allowed := []string{
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-amd64.exe",
		"https://github.com/thanhh2615/UNIFIED2API/releases/download/v1.2.0/SHA256SUMS.txt",
		"https://github.com:443/Thanhh2615/unified2api/releases/download/v1.2.0-rc.1/unified2api-windows-amd64.exe",
	}
	for _, u := range allowed {
		if err := validateInitialReleaseDownloadURL(u, DefaultReleaseRepo, false); err != nil {
			t.Fatalf("expected initial URL %q allowed, got error: %v", u, err)
		}
	}

	rejected := []string{
		"https://github.com/other/repo/releases/download/v1.2.0/unified2api-windows-amd64.exe",
		"https://github.com/Thanhh2615/other-repo/releases/download/v1.2.0/unified2api-windows-amd64.exe",
		"https://github.com/Thanhh2615/unified2api/raw/main/unified2api-windows-amd64.exe",
		"https://raw.githubusercontent.com/Thanhh2615/unified2api/main/unified2api-windows-amd64.exe",
		"https://gist.githubusercontent.com/Thanhh2615/123456/raw/unified2api-windows-amd64.exe",
		"https://objects.githubusercontent.com/github-production-release-asset-123/asset",
		"https://release-assets.githubusercontent.com/github-production-release-asset-123/asset",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/../../other/repo/a.exe",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/%2e%2e/a.exe",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0%2f..%2fother/a.exe",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0//unified2api-windows-amd64.exe",
		"https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/nested/unified2api-windows-amd64.exe",
		"http://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/a.exe",
	}
	for _, u := range rejected {
		if err := validateInitialReleaseDownloadURL(u, DefaultReleaseRepo, false); err == nil {
			t.Fatalf("expected initial URL %q rejected", u)
		}
	}
	// Reject Unicode case-folding homoglyphs (e.g. Kelvin sign U+212A -> ASCII 'k') that change UTF-8 byte length.
	if err := validateInitialReleaseDownloadURL("https://github.com/\u212a/repo/releases/download/v1.2.0/a.exe", "k/repo", false); err == nil {
		t.Fatal("expected Unicode Kelvin sign homoglyph in repo path to be rejected")
	}
}

func TestReleaseApplierSucceedsWithDigestAndSwapsBinary(t *testing.T) {
	newPayload := []byte("MZ-new-unified2api-v1.2.0-binary-content")
	newHash := testSHA256Hex(newPayload)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Thanhh2615/unified2api/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": srv.URL + "/download/unified2api-windows-amd64.exe",
						"size":                 len(newPayload),
						"digest":               "sha256:" + newHash,
					},
				},
			})
		case "/download/unified2api-windows-amd64.exe":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(newPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	workDir := t.TempDir()
	dataDir := filepath.Join(workDir, "data")
	exePath := filepath.Join(workDir, "unified2api.exe")
	oldPayload := []byte("MZ-old-unified2api-v1.1.0")
	if err := os.WriteFile(exePath, oldPayload, 0o755); err != nil {
		t.Fatal(err)
	}

	checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
		Repo:           DefaultReleaseRepo,
		CurrentVersion: "v1.1.0",
		HTTPClient:     srv.Client(),
		APIBaseURL:     srv.URL,
		GOOS:           "windows",
		GOARCH:         "amd64",
	})

	restarted := false
	applier := NewReleaseApplier(ReleaseApplierOptions{
		Checker:                 checker,
		DataDir:                 dataDir,
		ExecutablePath:          exePath,
		HTTPClient:              srv.Client(),
		GOOS:                    "windows",
		AllowInsecureURLForTest: true,
		OnRestart:               func() { restarted = true },
	})

	res, err := applier.Apply(context.Background(), "v1.2.0")
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if !res.Applied || !res.Restarting || res.Version != "v1.2.0" || res.PreviousVersion != "v1.1.0" {
		t.Fatalf("unexpected ApplyResult: %+v", res)
	}
	if !restarted {
		t.Fatal("expected OnRestart callback to be invoked")
	}

	// Second Apply call while restart is pending must fail closed with 409 and preserve .old backup.
	if _, dupErr := applier.Apply(context.Background(), "v1.2.0"); dupErr == nil {
		t.Fatal("expected second Apply after swap to fail with 409 update_restart_pending")
	} else {
		var applyErr *ReleaseApplyError
		if !errors.As(dupErr, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "update_restart_pending" {
			t.Fatalf("expected 409 update_restart_pending, got %v", dupErr)
		}
	}

	gotExe, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(gotExe, newPayload) {
		t.Fatalf("swapped executable content mismatch: err=%v got=%q", err, gotExe)
	}
	gotOld, err := os.ReadFile(exePath + ".old")
	if err != nil || !bytes.Equal(gotOld, oldPayload) {
		t.Fatalf("backup .old executable content mismatch: err=%v got=%q", err, gotOld)
	}

	// Cleanup removes this installation's staging files while preserving shared data.
	if err := os.WriteFile(exePath+".new", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	ownPart := exePath + ".download-1234567890.part"
	if err := os.WriteFile(ownPart, []byte("part"), 0o600); err != nil {
		t.Fatal(err)
	}
	updatesDir := filepath.Join(dataDir, "updates")
	if err := os.MkdirAll(updatesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	partFile := filepath.Join(updatesDir, "leftover.part")
	if err := os.WriteFile(partFile, []byte("part"), 0o600); err != nil {
		t.Fatal(err)
	}

	CleanupStaleUpdateArtifacts(exePath, updatesDir)

	for _, p := range []string{exePath + ".new", ownPart} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be removed by startup cleanup, stat err=%v", p, err)
		}
	}
	if _, err := os.Stat(partFile); err != nil {
		t.Fatalf("expected unrelated shared staging file to be preserved: %v", err)
	}
	if _, err := os.Stat(exePath + ".old"); err != nil {
		t.Fatalf("expected fresh .old rollback binary to be preserved on first boot, stat err=%v", err)
	}

	// Once .old ages past the retention window, startup cleanup prunes it.
	expired := time.Now().Add(-(oldBinaryRetentionWindow + time.Hour))
	if err := os.Chtimes(exePath+".old", expired, expired); err != nil {
		t.Fatal(err)
	}
	CleanupStaleUpdateArtifacts(exePath, updatesDir)
	if _, err := os.Stat(exePath + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired .old to be removed by startup cleanup, stat err=%v", err)
	}
}

func TestReleaseApplierSHA256SumsFallbackAndFailures(t *testing.T) {
	newPayload := []byte("MZ-valid-binary-via-sha256sums")
	validHash := testSHA256Hex(newPayload)

	t.Run("verifies via SHA256SUMS.txt when asset digest omitted", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/Thanhh2615/unified2api/releases/latest":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v1.2.0",
					"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
					"assets": []map[string]any{
						{
							"name":                 "unified2api-windows-amd64.exe",
							"browser_download_url": srv.URL + "/dl/unified2api-windows-amd64.exe",
							"size":                 len(newPayload),
						},
						{
							"name":                 "SHA256SUMS.txt",
							"browser_download_url": srv.URL + "/dl/SHA256SUMS.txt",
							"size":                 100,
						},
					},
				})
			case "/dl/SHA256SUMS.txt":
				_, _ = w.Write([]byte(validHash + "  unified2api-windows-amd64.exe\n"))
			case "/dl/unified2api-windows-amd64.exe":
				_, _ = w.Write(newPayload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		_ = os.WriteFile(exe, []byte("old"), 0o755)

		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "windows",
				GOARCH:         "amd64",
			}),
			DataDir:                 filepath.Join(dir, "data"),
			ExecutablePath:          exe,
			HTTPClient:              srv.Client(),
			GOOS:                    "windows",
			AllowInsecureURLForTest: true,
		})
		res, err := applier.Apply(context.Background(), "")
		if err != nil || !res.Applied {
			t.Fatalf("Apply via SHA256SUMS.txt failed: res=%+v err=%v", res, err)
		}
		if res.Restarting || res.Reason != "manual_restart_required" {
			t.Fatalf("expected standalone apply (OnRestart=nil) to report Restarting=false, Reason=manual_restart_required; got %+v", res)
		}
	})

	t.Run("standalone mode without OnRestart swaps binary cleanly and requests manual restart", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/Thanhh2615/unified2api/releases/latest":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v1.2.0",
					"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
					"assets": []map[string]any{
						{
							"name":                 "unified2api-windows-amd64.exe",
							"browser_download_url": srv.URL + "/dl/unified2api-windows-amd64.exe",
							"size":                 len(newPayload),
							"digest":               "sha256:" + validHash,
						},
					},
				})
			case "/dl/unified2api-windows-amd64.exe":
				_, _ = w.Write(newPayload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		if err := os.WriteFile(exe, []byte("old-standalone-exe"), 0o755); err != nil {
			t.Fatal(err)
		}

		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "windows",
				GOARCH:         "amd64",
			}),
			DataDir:                 filepath.Join(dir, "data"),
			ExecutablePath:          exe,
			HTTPClient:              srv.Client(),
			GOOS:                    "windows",
			GOARCH:                  "amd64",
			AllowInsecureURLForTest: true,
			OnRestart:               nil,
		})

		res, err := applier.Apply(context.Background(), "v1.2.0")
		if err != nil {
			t.Fatalf("standalone Apply failed: %v", err)
		}
		if !res.Applied || res.Restarting || res.Manual || res.Reason != "manual_restart_required" || res.Version != "v1.2.0" {
			t.Fatalf("unexpected standalone ApplyResult: %+v", res)
		}
		gotExe, err := os.ReadFile(exe)
		if err != nil || !bytes.Equal(gotExe, newPayload) {
			t.Fatalf("standalone binary swap mismatch: err=%v got=%q", err, gotExe)
		}
		// Second Apply after standalone swap must return 409 update_restart_pending with manual-restart guidance.
		if _, dupErr := applier.Apply(context.Background(), "v1.2.0"); dupErr == nil {
			t.Fatal("expected second standalone Apply to fail with 409 update_restart_pending")
		} else {
			var applyErr *ReleaseApplyError
			if !errors.As(dupErr, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "update_restart_pending" || !strings.Contains(applyErr.Message, "restart Unified2API") {
				t.Fatalf("expected 409 update_restart_pending with manual restart hint, got %v", dupErr)
			}
		}
	})

	t.Run("rejects wrong-repo and raw/gist initial download URLs when allowTestHTTP is false", func(t *testing.T) {
		badAssetURLs := []string{
			"https://raw.githubusercontent.com/Thanhh2615/unified2api/main/unified2api-windows-amd64.exe",
			"https://gist.githubusercontent.com/attacker/12345/raw/unified2api-windows-amd64.exe",
			"https://github.com/other/repo/releases/download/v1.2.0/unified2api-windows-amd64.exe",
		}
		for _, badURL := range badAssetURLs {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v1.2.0",
					"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
					"assets": []map[string]any{
						{
							"name":                 "unified2api-windows-amd64.exe",
							"browser_download_url": badURL,
							"size":                 len(newPayload),
							"digest":               "sha256:" + validHash,
						},
					},
				})
			}))
			dir := t.TempDir()
			exe := filepath.Join(dir, "unified2api.exe")
			_ = os.WriteFile(exe, []byte("old"), 0o755)
			applier := NewReleaseApplier(ReleaseApplierOptions{
				Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
					Repo:           DefaultReleaseRepo,
					CurrentVersion: "v1.1.0",
					HTTPClient:     srv.Client(),
					APIBaseURL:     srv.URL,
					GOOS:           "windows",
					GOARCH:         "amd64",
				}),
				DataDir:                 filepath.Join(dir, "data"),
				ExecutablePath:          exe,
				HTTPClient:              srv.Client(),
				GOOS:                    "windows",
				GOARCH:                  "amd64",
				AllowInsecureURLForTest: false,
			})
			_, err := applier.Apply(context.Background(), "")
			srv.Close()
			var applyErr *ReleaseApplyError
			if !errors.As(err, &applyErr) || applyErr.Code != "invalid_asset_url" {
				t.Fatalf("url %q: expected invalid_asset_url, got %v", badURL, err)
			}
		}

		// Also reject wrong-repo SHA256SUMS.txt URL even when main asset URL matches the expected repo.
		checksumSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-amd64.exe",
						"size":                 len(newPayload),
					},
					{
						"name":                 "SHA256SUMS.txt",
						"browser_download_url": "https://github.com/other/repo/releases/download/v1.2.0/SHA256SUMS.txt",
						"size":                 100,
					},
				},
			})
		}))
		defer checksumSrv.Close()

		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		_ = os.WriteFile(exe, []byte("old"), 0o755)
		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     checksumSrv.Client(),
				APIBaseURL:     checksumSrv.URL,
				GOOS:           "windows",
				GOARCH:         "amd64",
			}),
			DataDir:                 filepath.Join(dir, "data"),
			ExecutablePath:          exe,
			HTTPClient:              checksumSrv.Client(),
			GOOS:                    "windows",
			GOARCH:                  "amd64",
			AllowInsecureURLForTest: false,
		})
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.Code != "invalid_checksum_url" {
			t.Fatalf("expected invalid_checksum_url for wrong-repo SHA256SUMS.txt, got %v", err)
		}
	})

	t.Run("fails closed when checksum is missing", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": srv.URL + "/dl/unified2api-windows-amd64.exe",
						"size":                 len(newPayload),
					},
				},
			})
		}))
		defer srv.Close()

		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		_ = os.WriteFile(exe, []byte("old"), 0o755)
		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "windows",
				GOARCH:         "amd64",
			}),
			DataDir:                 filepath.Join(dir, "data"),
			ExecutablePath:          exe,
			HTTPClient:              srv.Client(),
			GOOS:                    "windows",
			AllowInsecureURLForTest: true,
		})
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.Code != "missing_checksum" {
			t.Fatalf("expected missing_checksum error, got %v", err)
		}
	})

	t.Run("rejects checksum mismatch and removes staging files", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/Thanhh2615/unified2api/releases/latest":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v1.2.0",
					"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
					"assets": []map[string]any{
						{
							"name":                 "unified2api-windows-amd64.exe",
							"browser_download_url": srv.URL + "/dl/unified2api-windows-amd64.exe",
							"size":                 len(newPayload),
							"digest":               "sha256:" + strings.Repeat("a", 64),
						},
					},
				})
			case "/dl/unified2api-windows-amd64.exe":
				_, _ = w.Write(newPayload)
			}
		}))
		defer srv.Close()

		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		_ = os.WriteFile(exe, []byte("original-exe"), 0o755)
		dataDir := filepath.Join(dir, "data")
		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "windows",
				GOARCH:         "amd64",
			}),
			DataDir:                 dataDir,
			ExecutablePath:          exe,
			HTTPClient:              srv.Client(),
			GOOS:                    "windows",
			AllowInsecureURLForTest: true,
		})
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.Code != "checksum_mismatch" {
			t.Fatalf("expected checksum_mismatch error, got %v", err)
		}
		gotExe, _ := os.ReadFile(exe)
		if string(gotExe) != "original-exe" {
			t.Fatalf("original exe was modified after checksum mismatch: %q", gotExe)
		}
		entries, err := filepath.Glob(exe + ".download-*.part")
		if err != nil || len(entries) != 0 {
			t.Fatalf("unexpected staging files after checksum mismatch: files=%v err=%v", entries, err)
		}
		if _, err := os.Stat(exe + ".new"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected staged binary after checksum mismatch: %v", err)
		}
	})

	t.Run("enforces max asset size limit", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": srv.URL + "/dl/unified2api-windows-amd64.exe",
						"size":                 defaultMaxReleaseAssetBytes + 10,
						"digest":               "sha256:" + validHash,
					},
				},
			})
		}))
		defer srv.Close()

		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		_ = os.WriteFile(exe, []byte("old"), 0o755)
		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "windows",
				GOARCH:         "amd64",
			}),
			DataDir:                 filepath.Join(dir, "data"),
			ExecutablePath:          exe,
			HTTPClient:              srv.Client(),
			GOOS:                    "windows",
			AllowInsecureURLForTest: true,
		})
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.Code != "asset_too_large" {
			t.Fatalf("expected asset_too_large error, got %v", err)
		}
	})
}

func TestReleaseApplierGuardsManualConcurrencyAndRollback(t *testing.T) {
	t.Run("non-windows returns manual instructions", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-amd64.exe",
						"size":                 100,
						"digest":               "sha256:" + strings.Repeat("b", 64),
					},
				},
			})
		}))
		defer srv.Close()

		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "linux",
				GOARCH:         "amd64",
			}),
			DataDir: t.TempDir(),
			GOOS:    "linux",
		})
		res, err := applier.Apply(context.Background(), "")
		if err != nil {
			t.Fatalf("expected manual fallback without error, got %v", err)
		}
		if res.Applied || !res.Manual || res.Version != "v1.2.0" || res.ReleaseURL == "" {
			t.Fatalf("unexpected manual result: %+v", res)
		}
	})

	t.Run("rejects unstamped dev build and non-newer version", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.1.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.1.0",
				"assets":   []map[string]any{},
			})
		}))
		defer srv.Close()

		devApplier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "dev",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
			}),
			DataDir: t.TempDir(),
			GOOS:    "windows",
		})
		_, err := devApplier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusBadRequest || applyErr.Code != "unstamped_build" {
			t.Fatalf("expected 400 unstamped_build, got %v", err)
		}

		sameApplier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
			}),
			DataDir: t.TempDir(),
			GOOS:    "windows",
		})
		_, err = sameApplier.Apply(context.Background(), "")
		if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusBadRequest || applyErr.Code != "already_up_to_date" {
			t.Fatalf("expected 400 already_up_to_date, got %v", err)
		}
	})

	t.Run("rejects concurrent apply with 409", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			http.Error(w, "done", http.StatusNotFound)
		}))
		defer srv.Close()

		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
			}),
			DataDir: t.TempDir(),
			GOOS:    "windows",
		})

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = applier.Apply(context.Background(), "")
		}()

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("first Apply did not reach server")
		}

		_, err := applier.Apply(context.Background(), "")
		close(release)
		wg.Wait()

		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "update_apply_in_progress" {
			t.Fatalf("expected 409 update_apply_in_progress, got %v", err)
		}
	})

	t.Run("swapBinaryAtomic rolls back when second rename fails", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		orig := []byte("original-exe-bytes")
		if err := os.WriteFile(exe, orig, 0o755); err != nil {
			t.Fatal(err)
		}
		// Point stagedNew to a nonexistent path so step 2 fails after step 1 renames exe -> exe.old.
		err := swapBinaryAtomic(exe, filepath.Join(dir, "missing.new"))
		if err == nil {
			t.Fatal("expected swapBinaryAtomic to fail when staged file is missing")
		}
		got, readErr := os.ReadFile(exe)
		if readErr != nil || !bytes.Equal(got, orig) {
			t.Fatalf("rollback failed: readErr=%v got=%q", readErr, got)
		}
	})

	t.Run("windows arm64 returns manual fallback instead of installing amd64", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.0",
				"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-amd64.exe",
						"size":                 100,
						"digest":               "sha256:" + strings.Repeat("b", 64),
					},
				},
			})
		}))
		defer srv.Close()

		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "windows",
				GOARCH:         "arm64",
			}),
			DataDir: t.TempDir(),
			GOOS:    "windows",
			GOARCH:  "arm64",
		})
		res, err := applier.Apply(context.Background(), "")
		if err != nil {
			t.Fatalf("expected manual fallback on windows/arm64, got %v", err)
		}
		if res.Applied || !res.Manual || res.Reason != "self_update_windows_amd64_only" {
			t.Fatalf("unexpected arm64 manual result: %+v", res)
		}
	})

	t.Run("enforces streamed body size cap without Content-Length and cleans up part file", func(t *testing.T) {
		oversized := bytes.Repeat([]byte("A"), 2048)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/Thanhh2615/unified2api/releases/latest":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v1.2.0",
					"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
					"assets": []map[string]any{
						{
							"name":                 "unified2api-windows-amd64.exe",
							"browser_download_url": srv.URL + "/dl/unified2api-windows-amd64.exe",
							"size":                 100, // understated metadata
							"digest":               "sha256:" + testSHA256Hex(oversized),
						},
					},
				})
			case "/dl/unified2api-windows-amd64.exe":
				// Flush chunks without Content-Length header to test streaming cap.
				if f, ok := w.(http.Flusher); ok {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(oversized[:1024])
					f.Flush()
					_, _ = w.Write(oversized[1024:])
					return
				}
				_, _ = w.Write(oversized)
			}
		}))
		defer srv.Close()

		dir := t.TempDir()
		exe := filepath.Join(dir, "unified2api.exe")
		_ = os.WriteFile(exe, []byte("old"), 0o755)
		dataDir := filepath.Join(dir, "data")
		applier := NewReleaseApplier(ReleaseApplierOptions{
			Checker: NewReleaseUpdateChecker(ReleaseUpdateOptions{
				Repo:           DefaultReleaseRepo,
				CurrentVersion: "v1.1.0",
				HTTPClient:     srv.Client(),
				APIBaseURL:     srv.URL,
				GOOS:           "windows",
				GOARCH:         "amd64",
			}),
			DataDir:                 dataDir,
			ExecutablePath:          exe,
			HTTPClient:              srv.Client(),
			GOOS:                    "windows",
			GOARCH:                  "amd64",
			MaxBytes:                512,
			AllowInsecureURLForTest: true,
		})
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.Code != "asset_too_large" {
			t.Fatalf("expected asset_too_large on streamed overflow, got %v", err)
		}
		entries, err := filepath.Glob(exe + ".download-*.part")
		if err != nil || len(entries) != 0 {
			t.Fatalf("unexpected staging files after streamed overflow: files=%v err=%v", entries, err)
		}
		if _, err := os.Stat(exe + ".new"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected staged binary after streamed overflow: %v", err)
		}
		gotExe, err := os.ReadFile(exe)
		if err != nil || string(gotExe) != "old" {
			t.Fatalf("original executable changed after streamed overflow: content=%q err=%v", gotExe, err)
		}
	})
}

func TestLookupSHA256SumFormats(t *testing.T) {
	hash := strings.Repeat("c", 64)
	content := strings.Join([]string{
		hash + "  ./dist/unified2api-windows-amd64.exe",
		strings.Repeat("d", 64) + " *My Unified App windows amd64.exe",
	}, "\r\n")

	if got, ok := lookupSHA256Sum(content, "unified2api-windows-amd64.exe"); !ok || got != hash {
		t.Fatalf("lookup ./dist/ file = (%q, %v), want %q", got, ok, hash)
	}
	if got, ok := lookupSHA256Sum(content, "My Unified App windows amd64.exe"); !ok || got != strings.Repeat("d", 64) {
		t.Fatalf("lookup spaced filename = (%q, %v), want d*64", got, ok)
	}
}

// TestReleaseApplierLiveExeHelper acts as a short-lived child process for TestSwapBinaryAtomicWhileExeRunningOnWindows.
func TestReleaseApplierLiveExeHelper(t *testing.T) {
	if os.Getenv("U2A_LIVE_SWAP_HELPER") != "1" {
		return
	}
	_, _ = io.WriteString(os.Stdout, "READY\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestSwapBinaryAtomicWhileExeRunningOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("live running-executable NTFS rename check is Windows-specific")
	}
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	liveExe := filepath.Join(dir, "unified2api-live.exe")
	if err := copyFileSync(selfExe, liveExe, 0o755); err != nil {
		t.Fatalf("copy test binary: %v", err)
	}

	cmd := exec.Command(liveExe, "-test.run=^TestReleaseApplierLiveExeHelper$")
	cmd.Env = append(os.Environ(), "U2A_LIVE_SWAP_HELPER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start live child exe: %v", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	readyLine, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(readyLine) != "READY" {
		t.Fatalf("live child did not report READY: line=%q err=%v", readyLine, err)
	}

	// While liveExe is actively running on Windows, stage and atomically swap a replacement file.
	stagedNew := liveExe + ".new"
	replacement := []byte("MZ-replacement-binary-v1.2.0")
	if err := os.WriteFile(stagedNew, replacement, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := swapBinaryAtomic(liveExe, stagedNew); err != nil {
		t.Fatalf("swapBinaryAtomic failed on live running Windows exe: %v", err)
	}
	gotNew, err := os.ReadFile(liveExe)
	if err != nil || !bytes.Equal(gotNew, replacement) {
		t.Fatalf("liveExe content after swap mismatch: err=%v len=%d", err, len(gotNew))
	}
	if _, err := os.Stat(liveExe + ".old"); err != nil {
		t.Fatalf("expected running original binary to be moved to .old: %v", err)
	}

	// Shut down the old running process cleanly, then verify startup cleanup preserves
	// fresh .old for rollback and removes it once past retention window.
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("live child wait failed: %v", err)
	}
	CleanupStaleUpdateArtifacts(liveExe, filepath.Join(dir, "updates"))
	if _, err := os.Stat(liveExe + ".old"); err != nil {
		t.Fatalf("expected fresh .old rollback binary to survive first boot, stat err=%v", err)
	}
	expired := time.Now().Add(-(oldBinaryRetentionWindow + time.Hour))
	if err := os.Chtimes(liveExe+".old", expired, expired); err != nil {
		t.Fatal(err)
	}
	CleanupStaleUpdateArtifacts(liveExe, filepath.Join(dir, "updates"))
	if _, err := os.Stat(liveExe + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired .old to be deleted after retention window, stat err=%v", err)
	}
}

type blockedReleaseBody struct {
	io.Reader
	closed chan struct{}
	resume chan struct{}
}

func (b *blockedReleaseBody) Close() error {
	close(b.closed)
	<-b.resume
	return nil
}

type releaseRaceTransport struct {
	payload []byte
	body    *blockedReleaseBody
}

func (tr *releaseRaceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body io.ReadCloser
	if strings.HasSuffix(req.URL.Path, "/releases/latest") {
		metadata, err := json.Marshal(map[string]any{
			"tag_name": "v1.2.0",
			"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
			"assets": []map[string]any{{
				"name":                 "unified2api-windows-amd64.exe",
				"browser_download_url": "http://127.0.0.1/download/unified2api-windows-amd64.exe",
				"size":                 len(tr.payload), "digest": "sha256:" + testSHA256Hex(tr.payload),
			}},
		})
		if err != nil {
			return nil, err
		}
		body = io.NopCloser(bytes.NewReader(metadata))
	} else {
		body = tr.body
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, ContentLength: -1, Request: req}, nil
}

func TestReleaseAppliersDoNotInstallAnotherDownloadsBytes(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(exePath, []byte("old-version"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeApplier := func(payload string) (*ReleaseApplier, *blockedReleaseBody) {
		body := &blockedReleaseBody{Reader: strings.NewReader(payload), closed: make(chan struct{}), resume: make(chan struct{})}
		client := &http.Client{Transport: &releaseRaceTransport{payload: []byte(payload), body: body}}
		checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{Repo: DefaultReleaseRepo, CurrentVersion: "v1.1.0", HTTPClient: client, APIBaseURL: "http://127.0.0.1", GOOS: "windows", GOARCH: "amd64"})
		return NewReleaseApplier(ReleaseApplierOptions{Checker: checker, DataDir: dir, ExecutablePath: exePath, HTTPClient: client, GOOS: "windows", GOARCH: "amd64", AllowInsecureURLForTest: true}), body
	}
	first, firstBody := makeApplier("verified-version-A")
	second, secondBody := makeApplier("verified-version-B")
	firstDone := make(chan error, 1)
	secondDone := make(chan error, 1)
	go func() { _, err := first.Apply(context.Background(), ""); firstDone <- err }()
	select {
	case <-firstBody.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("first download did not finish")
	}
	go func() { _, err := second.Apply(context.Background(), ""); secondDone <- err }()
	var secondErr error
	select {
	case secondErr = <-secondDone:
	case <-secondBody.closed:
		close(secondBody.resume)
		close(firstBody.resume)
		<-secondDone
		<-firstDone
		t.Fatal("second updater started downloading while the first held the lock")
	case <-time.After(5 * time.Second):
		close(secondBody.resume)
		close(firstBody.resume)
		t.Fatal("second updater did not finish while the lock was held")
	}
	close(secondBody.resume)
	close(firstBody.resume)
	firstErr := <-firstDone
	var applyErr *ReleaseApplyError
	if !errors.As(secondErr, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "update_apply_in_progress" {
		t.Fatalf("second update error = %v, want 409 update_apply_in_progress", secondErr)
	}
	installed, readErr := os.ReadFile(exePath)
	if firstErr != nil || readErr != nil {
		t.Fatalf("first update failed: apply=%v read=%v", firstErr, readErr)
	}
	if string(installed) != "verified-version-A" {
		t.Fatalf("first update installed bytes from a different download: %q", installed)
	}
	backup, err := os.ReadFile(exePath + ".old")
	if err != nil || string(backup) != "old-version" {
		t.Fatalf("original backup changed: content=%q err=%v", backup, err)
	}
}

func TestReleaseCleanupPreservesActiveDownload(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(exePath, []byte("old-version"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := "verified-version-A"
	body := &blockedReleaseBody{Reader: strings.NewReader(payload), closed: make(chan struct{}), resume: make(chan struct{})}
	client := &http.Client{Transport: &releaseRaceTransport{payload: []byte(payload), body: body}}
	checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{Repo: DefaultReleaseRepo, CurrentVersion: "v1.1.0", HTTPClient: client, APIBaseURL: "http://127.0.0.1", GOOS: "windows", GOARCH: "amd64"})
	applier := NewReleaseApplier(ReleaseApplierOptions{Checker: checker, DataDir: dir, ExecutablePath: exePath, HTTPClient: client, GOOS: "windows", GOARCH: "amd64", AllowInsecureURLForTest: true})
	done := make(chan error, 1)
	go func() { _, err := applier.Apply(context.Background(), ""); done <- err }()
	select {
	case <-body.closed:
	case <-time.After(5 * time.Second):
		close(body.resume)
		t.Fatal("download did not finish")
	}
	CleanupStaleUpdateArtifacts(exePath, filepath.Join(dir, "updates"))
	close(body.resume)
	if err := <-done; err != nil {
		t.Fatalf("startup cleanup interrupted an active update: %v", err)
	}
	installed, err := os.ReadFile(exePath)
	if err != nil || string(installed) != payload {
		t.Fatalf("expected active update to install verified bytes, got %q, err=%v", installed, err)
	}
}

func TestReleaseCleanupPreservesOtherInstallationsDownload(t *testing.T) {
	dir := t.TempDir()
	sharedData := filepath.Join(dir, "shared-data")
	if err := os.MkdirAll(sharedData, 0o755); err != nil {
		t.Fatal(err)
	}
	firstExe := filepath.Join(dir, "first.exe")
	secondExe := filepath.Join(dir, "second.exe")
	for _, exe := range []string{firstExe, secondExe} {
		if err := os.WriteFile(exe, []byte("old-version"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	payload := "verified-version-A"
	body := &blockedReleaseBody{Reader: strings.NewReader(payload), closed: make(chan struct{}), resume: make(chan struct{})}
	client := &http.Client{Transport: &releaseRaceTransport{payload: []byte(payload), body: body}}
	checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{Repo: DefaultReleaseRepo, CurrentVersion: "v1.1.0", HTTPClient: client, APIBaseURL: "http://127.0.0.1", GOOS: "windows", GOARCH: "amd64"})
	applier := NewReleaseApplier(ReleaseApplierOptions{Checker: checker, DataDir: sharedData, ExecutablePath: firstExe, HTTPClient: client, GOOS: "windows", GOARCH: "amd64", AllowInsecureURLForTest: true})
	done := make(chan error, 1)
	go func() { _, err := applier.Apply(context.Background(), ""); done <- err }()
	select {
	case <-body.closed:
	case <-time.After(5 * time.Second):
		close(body.resume)
		t.Fatal("download did not finish")
	}
	CleanupStaleUpdateArtifacts(secondExe, filepath.Join(sharedData, "updates"))
	close(body.resume)
	if err := <-done; err != nil {
		t.Fatalf("cleanup for a different installation interrupted update: %v", err)
	}
}

func TestReleaseUpdateLockCoordinatesProcesses(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	unlock, locked, err := tryReleaseUpdateLock(exePath)
	if err != nil || !locked {
		t.Fatalf("parent could not acquire lock: locked=%v err=%v", locked, err)
	}
	probe := func() string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestReleaseUpdateLockProcessHelper$")
		cmd.Env = append(os.Environ(), "U2A_TEST_LOCK_PATH="+exePath)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("child lock probe failed: %v %s", err, out)
		}
		return string(out)
	}
	if out := probe(); !strings.Contains(out, "LOCK_BUSY") {
		unlock()
		t.Fatalf("child should observe the parent lock: %s", out)
	}
	unlock()
	if out := probe(); !strings.Contains(out, "LOCK_ACQUIRED") {
		t.Fatalf("child should acquire lock after release: %s", out)
	}
}

func TestReleaseUpdateLockProcessHelper(t *testing.T) {
	exePath := os.Getenv("U2A_TEST_LOCK_PATH")
	if exePath == "" {
		return
	}
	unlock, locked, err := tryReleaseUpdateLock(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if !locked {
		_, _ = io.WriteString(os.Stdout, "LOCK_BUSY\n")
		return
	}
	defer unlock()
	_, _ = io.WriteString(os.Stdout, "LOCK_ACQUIRED\n")
}
