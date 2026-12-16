package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleaseApplierRejectsExecutableChangedByAnotherApplier(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(exePath, []byte("original-version"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeApplier := func(payload string) *ReleaseApplier {
		body := &blockedReleaseBody{Reader: strings.NewReader(payload), closed: make(chan struct{}), resume: make(chan struct{})}
		close(body.resume)
		client := &http.Client{Transport: &releaseRaceTransport{payload: []byte(payload), body: body}}
		checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{Repo: DefaultReleaseRepo, CurrentVersion: "v1.1.0", HTTPClient: client, APIBaseURL: "http://127.0.0.1", GOOS: "windows", GOARCH: "amd64"})
		return NewReleaseApplier(ReleaseApplierOptions{Checker: checker, ExecutablePath: exePath, HTTPClient: client, GOOS: "windows", GOARCH: "amd64", AllowInsecureURLForTest: true})
	}
	first := makeApplier("first-verified-release")
	stale := makeApplier("stale-verified-release")
	if _, err := first.Apply(context.Background(), ""); err != nil {
		t.Fatalf("first update failed: %v", err)
	}
	_, err := stale.Apply(context.Background(), "")
	var applyErr *ReleaseApplyError
	if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusConflict {
		t.Errorf("stale updater error = %v, want conflict", err)
	}
	installed, err := os.ReadFile(exePath)
	if err != nil || string(installed) != "first-verified-release" {
		t.Errorf("installed binary = %q, error = %v; want first release", installed, err)
	}
	backup, err := os.ReadFile(exePath + ".old")
	if err != nil || string(backup) != "original-version" {
		t.Errorf("backup binary = %q, error = %v; want original version", backup, err)
	}
}

func TestReleaseCleanupPreservesNestedInstallationDownload(t *testing.T) {
	dir := t.TempDir()
	firstExe := filepath.Join(dir, "app.exe")
	secondExe := filepath.Join(dir, "app.exe.download-prod.exe")
	for _, exe := range []string{firstExe, secondExe} {
		if err := os.WriteFile(exe, []byte("old-version"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	payload := "verified-version"
	body := &blockedReleaseBody{Reader: strings.NewReader(payload), closed: make(chan struct{}), resume: make(chan struct{})}
	client := &http.Client{Transport: &releaseRaceTransport{payload: []byte(payload), body: body}}
	checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{Repo: DefaultReleaseRepo, CurrentVersion: "v1.1.0", HTTPClient: client, APIBaseURL: "http://127.0.0.1", GOOS: "windows", GOARCH: "amd64"})
	applier := NewReleaseApplier(ReleaseApplierOptions{Checker: checker, ExecutablePath: secondExe, HTTPClient: client, GOOS: "windows", GOARCH: "amd64", AllowInsecureURLForTest: true})
	done := make(chan error, 1)
	go func() { _, err := applier.Apply(context.Background(), ""); done <- err }()
	select {
	case <-body.closed:
	case <-time.After(5 * time.Second):
		close(body.resume)
		t.Fatal("download did not finish")
	}
	CleanupStaleUpdateArtifacts(firstExe, "")
	close(body.resume)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cleanup interrupted a nested installation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("update did not finish")
	}
	installed, err := os.ReadFile(secondExe)
	if err != nil || string(installed) != payload {
		t.Fatalf("nested installation = %q, error = %v", installed, err)
	}
}

func TestReleaseCleanupPreservesRecoveryFilesWhenExecutableMissing(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	oldPath, newPath := exePath+".old", exePath+".new"
	if err := os.WriteFile(oldPath, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-oldBinaryRetentionWindow - time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	CleanupStaleUpdateArtifacts(exePath, "")
	for path, want := range map[string]string{oldPath: "original", newPath: "replacement"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("recovery file %q = %q, err=%v; want preserved", path, got, err)
		}
	}
}

type versionedReleaseTransport struct {
	tag     string
	payload []byte
}

func (tr *versionedReleaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if strings.HasSuffix(req.URL.Path, "/releases/latest") {
		var err error
		body, err = json.Marshal(map[string]any{
			"tag_name": tr.tag,
			"html_url": "https://github.com/Thanhh2615/unified2api/releases/tag/" + tr.tag,
			"assets": []map[string]any{{
				"name":                 "unified2api-windows-amd64.exe",
				"browser_download_url": "http://127.0.0.1/download/unified2api-windows-amd64.exe",
				"size":                 len(tr.payload),
				"digest":               "sha256:" + testSHA256Hex(tr.payload),
			}},
		})
		if err != nil {
			return nil, err
		}
	} else {
		body = tr.payload
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        make(http.Header),
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

func makeVersionedTestApplier(exePath, currentVer, targetTag, targetPayload string) *ReleaseApplier {
	client := &http.Client{Transport: &versionedReleaseTransport{tag: targetTag, payload: []byte(targetPayload)}}
	checker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
		Repo:           DefaultReleaseRepo,
		CurrentVersion: currentVer,
		HTTPClient:     client,
		APIBaseURL:     "http://127.0.0.1",
		GOOS:           "windows",
		GOARCH:         "amd64",
	})
	return NewReleaseApplier(ReleaseApplierOptions{
		Checker:                 checker,
		ExecutablePath:          exePath,
		HTTPClient:              client,
		GOOS:                    "windows",
		GOARCH:                  "amd64",
		AllowInsecureURLForTest: true,
	})
}

func TestReleaseApplierRejectsStaleUpdaterCreatedAfterSwap(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(exePath, []byte("original-v1.1.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := makeVersionedTestApplier(exePath, "v1.1.0", "v1.2.0", "first-v1.2.0")
	if _, err := first.Apply(context.Background(), ""); err != nil {
		t.Fatalf("first update failed: %v", err)
	}
	// A stale process instance created AFTER swap with an old CurrentVersion must be rejected via digest marker.
	staleAfter := makeVersionedTestApplier(exePath, "v1.1.0", "v1.3.0", "stale-v1.3.0")
	_, err := staleAfter.Apply(context.Background(), "")
	var applyErr *ReleaseApplyError
	if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "stale_updater" {
		t.Fatalf("stale updater created after swap = %v, want 409 stale_updater", err)
	}
	installed, err := os.ReadFile(exePath)
	if err != nil || string(installed) != "first-v1.2.0" {
		t.Fatalf("installed binary = %q, err=%v; want first-v1.2.0", installed, err)
	}
}

func TestReleaseApplierAllowsFreshUpgradedProcessToUpgradeAgain(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(exePath, []byte("original-v1.1.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := makeVersionedTestApplier(exePath, "v1.1.0", "v1.2.0", "binary-v1.2.0")
	if _, err := first.Apply(context.Background(), ""); err != nil {
		t.Fatalf("first upgrade v1.1.0 -> v1.2.0 failed: %v", err)
	}
	// Cleanup must preserve installed version markers so subsequent upgrades keep provenance.
	CleanupStaleUpdateArtifacts(exePath, "")

	freshNext := makeVersionedTestApplier(exePath, "v1.2.0", "v1.3.0", "binary-v1.3.0")
	res, err := freshNext.Apply(context.Background(), "")
	if err != nil {
		t.Fatalf("second upgrade v1.2.0 -> v1.3.0 failed: %v", err)
	}
	if !res.Applied || res.Version != "v1.3.0" {
		t.Fatalf("unexpected second upgrade result: %+v", res)
	}
	installed, err := os.ReadFile(exePath)
	if err != nil || string(installed) != "binary-v1.3.0" {
		t.Fatalf("installed binary = %q, err=%v; want binary-v1.3.0", installed, err)
	}
}

func TestReleaseApplierFailsClosedOnCorruptOrConflictingMarker(t *testing.T) {
	t.Run("corrupt installed marker", func(t *testing.T) {
		dir := t.TempDir()
		exePath := filepath.Join(dir, "app.exe")
		payload := []byte("installed-v1.1.0")
		if err := os.WriteFile(exePath, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		markerPath := releaseVersionMarkerPath(exePath, testSHA256Hex(payload))
		if err := os.WriteFile(markerPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		applier := makeVersionedTestApplier(exePath, "v1.1.0", "v1.2.0", "binary-v1.2.0")
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "update_marker_corrupt" {
			t.Fatalf("corrupt marker error = %v, want 409 update_marker_corrupt", err)
		}
	})

	t.Run("canonical version mismatch fails closed", func(t *testing.T) {
		dir := t.TempDir()
		exePath := filepath.Join(dir, "app.exe")
		payload := []byte("installed-v1.2.0-build")
		if err := os.WriteFile(exePath, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ensureReleaseVersionMarker(exePath, testSHA256Hex(payload), "v1.2.0+hotfix"); err != nil {
			t.Fatal(err)
		}
		applier := makeVersionedTestApplier(exePath, "v1.2.0", "v1.3.0", "binary-v1.3.0")
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "stale_updater" {
			t.Fatalf("build metadata mismatch error = %v, want 409 stale_updater", err)
		}
	})

	t.Run("conflicting target digest marker rejected", func(t *testing.T) {
		dir := t.TempDir()
		exePath := filepath.Join(dir, "app.exe")
		if err := os.WriteFile(exePath, []byte("installed-v1.1.0"), 0o600); err != nil {
			t.Fatal(err)
		}
		targetPayload := []byte("shared-payload-bytes")
		if _, err := ensureReleaseVersionMarker(exePath, testSHA256Hex(targetPayload), "v1.2.0"); err != nil {
			t.Fatal(err)
		}
		applier := makeVersionedTestApplier(exePath, "v1.1.0", "v1.3.0", string(targetPayload))
		_, err := applier.Apply(context.Background(), "")
		var applyErr *ReleaseApplyError
		if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "update_marker_conflict" {
			t.Fatalf("conflicting target marker error = %v, want 409 update_marker_conflict", err)
		}
	})
}

func TestReleaseApplierRejectsSameDigestBeforeWritingMarker(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	sameBytes := []byte("identical-binary-bytes")
	if err := os.WriteFile(exePath, sameBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	applier := makeVersionedTestApplier(exePath, "v1.1.0", "v1.2.0", string(sameBytes))
	_, err := applier.Apply(context.Background(), "")
	var applyErr *ReleaseApplyError
	if !errors.As(err, &applyErr) || applyErr.StatusCode != http.StatusConflict || applyErr.Code != "binary_unchanged" {
		t.Fatalf("same digest error = %v, want 409 binary_unchanged", err)
	}
	markerPath := releaseVersionMarkerPath(exePath, testSHA256Hex(sameBytes))
	if _, statErr := os.Stat(markerPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("identical digest update unexpectedly wrote marker %q (stat err=%v)", markerPath, statErr)
	}
	if _, statErr := os.Stat(exePath + ".old"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("identical digest update unexpectedly touched .old backup (stat err=%v)", statErr)
	}
}

func TestReleaseApplierSwapFailurePreservesExecutableAndCleansNewMarker(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(exePath, []byte("original-v1.1.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Make app.exe.old a non-empty directory so swapBinaryAtomic fails moving current exe aside cleanly.
	oldDir := exePath + ".old"
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "keep"), []byte("block-remove"), 0o600); err != nil {
		t.Fatal(err)
	}
	targetBytes := "new-v1.2.0"
	applier := makeVersionedTestApplier(exePath, "v1.1.0", "v1.2.0", targetBytes)
	_, err := applier.Apply(context.Background(), "")
	var applyErr *ReleaseApplyError
	if !errors.As(err, &applyErr) || applyErr.Code != "binary_swap_failed" {
		t.Fatalf("expected binary_swap_failed, got %v", err)
	}
	installed, err := os.ReadFile(exePath)
	if err != nil || string(installed) != "original-v1.1.0" {
		t.Fatalf("installed binary = %q, err=%v; want original-v1.1.0", installed, err)
	}
	targetMarker := releaseVersionMarkerPath(exePath, testSHA256Hex([]byte(targetBytes)))
	if _, statErr := os.Stat(targetMarker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected newly created target marker %q to be removed after failed swap, err=%v", targetMarker, statErr)
	}
}
