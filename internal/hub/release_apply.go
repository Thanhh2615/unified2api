package hub

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxReleaseAssetBytes int64 = 200 << 20 // 200 MiB
	maxChecksumsFileBytes       int64 = 64 << 10  // 64 KiB
	releaseDownloadTimeout            = 5 * time.Minute
	maxReleaseRedirects               = 5
)

// ReleaseApplyError carries an HTTP status and machine-readable code for update apply failures.
type ReleaseApplyError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *ReleaseApplyError) Error() string {
	return e.Message
}

// ApplyResult is returned by POST /api/hub/updates/apply.
type ApplyResult struct {
	Applied         bool   `json:"applied"`
	Restarting      bool   `json:"restarting"`
	Manual          bool   `json:"manual,omitempty"`
	Version         string `json:"version"`
	PreviousVersion string `json:"previous_version,omitempty"`
	ReleaseURL      string `json:"release_url,omitempty"`
	AssetURL        string `json:"asset_url,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// ReleaseApplierOptions configures ReleaseApplier paths, HTTP behavior, and restart hook.
type ReleaseApplierOptions struct {
	Checker                 *ReleaseUpdateChecker
	DataDir                 string
	ExecutablePath          string
	HTTPClient              *http.Client
	GOOS                    string
	GOARCH                  string
	MaxBytes                int64
	AllowInsecureURLForTest bool
	OnRestart               func()
}

// ReleaseApplier downloads, SHA-256 verifies, and atomically swaps a Windows release binary.
type ReleaseApplier struct {
	checker                 *ReleaseUpdateChecker
	dataDir                 string
	executablePath          string
	httpClient              *http.Client
	goos                    string
	goarch                  string
	maxBytes                int64
	allowInsecureURLForTest bool
	onRestart               func()

	mu             sync.Mutex
	applying       bool
	restartPending bool
}

// NewReleaseApplier constructs a ReleaseApplier with fail-closed defaults.
func NewReleaseApplier(opts ReleaseApplierOptions) *ReleaseApplier {
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.GOARCH)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxReleaseAssetBytes
	}
	exePath := strings.TrimSpace(opts.ExecutablePath)
	if exePath == "" {
		exePath = ResolveCurrentExecutablePath()
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: releaseDownloadTimeout}
	}
	expectedRepo := DefaultReleaseRepo
	if opts.Checker != nil {
		expectedRepo = opts.Checker.Repo()
	}
	return &ReleaseApplier{
		checker:                 opts.Checker,
		dataDir:                 strings.TrimSpace(opts.DataDir),
		executablePath:          exePath,
		httpClient:              buildReleaseDownloadClient(client, expectedRepo, opts.AllowInsecureURLForTest),
		goos:                    goos,
		goarch:                  goarch,
		maxBytes:                maxBytes,
		allowInsecureURLForTest: opts.AllowInsecureURLForTest,
		onRestart:               opts.OnRestart,
	}
}

// ResolveCurrentExecutablePath resolves the current process executable path,
// dereferencing symlinks when possible so atomic swaps target the real binary.
func ResolveCurrentExecutablePath() string {
	exePath, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, evalErr := filepath.EvalSymlinks(exePath); evalErr == nil && strings.TrimSpace(resolved) != "" {
		return resolved
	}
	return exePath
}

func buildReleaseDownloadClient(base *http.Client, expectedRepo string, allowTestHTTP bool) *http.Client {
	cloned := *base
	if cloned.Timeout <= 0 {
		cloned.Timeout = releaseDownloadTimeout
	}
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxReleaseRedirects {
			return errors.New("too many redirects while downloading release asset")
		}
		return validateReleaseRedirectURL(req.URL.String(), expectedRepo, allowTestHTTP)
	}
	return &cloned
}

// Apply downloads, verifies, and installs the latest GitHub release on supported Windows hosts,
// or returns manual instructions on unsupported platforms / non-writable installations.
func (a *ReleaseApplier) Apply(ctx context.Context, requestedVersion string) (ApplyResult, error) {
	if a == nil || a.checker == nil {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "update_applier_unavailable",
			Message:    "Release update applier is not configured.",
		}
	}

	a.mu.Lock()
	if a.restartPending {
		a.mu.Unlock()
		msg := "An update has already been staged and the process is restarting."
		if a.onRestart == nil {
			msg = "An update has already been applied; restart Unified2API to run the new version."
		}
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusConflict,
			Code:       "update_restart_pending",
			Message:    msg,
		}
	}
	if a.applying {
		a.mu.Unlock()
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusConflict,
			Code:       "update_apply_in_progress",
			Message:    "An update installation is already in progress.",
		}
	}
	a.applying = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.applying = false
		a.mu.Unlock()
	}()

	currentVersion := a.checker.CurrentVersion()
	if isUnstampedVersion(currentVersion) {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusBadRequest,
			Code:       "unstamped_build",
			Message:    "This build does not carry a stamped release version (dev).",
		}
	}

	snap, err := a.checker.FetchLatestFresh(ctx)
	if err != nil {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "release_fetch_failed",
			Message:    err.Error(),
		}
	}
	if len(snap.Items) == 0 {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusNotFound,
			Code:       "no_release_found",
			Message:    "No published GitHub release is available yet.",
		}
	}

	item := snap.Items[0]
	latestTag := strings.TrimSpace(item.LatestVersion)
	reqVer := strings.TrimSpace(requestedVersion)
	if reqVer != "" && !strings.EqualFold(reqVer, latestTag) {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusConflict,
			Code:       "version_mismatch",
			Message:    fmt.Sprintf("Requested version %s does not match latest release %s.", reqVer, latestTag),
		}
	}
	if compareReleaseVersions(latestTag, currentVersion) <= 0 {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusBadRequest,
			Code:       "already_up_to_date",
			Message:    fmt.Sprintf("Running version %s is already up to date with %s.", currentVersion, latestTag),
		}
	}

	asset, hasWinAsset := selectWindowsAMD64Asset(item.Assets)
	if a.goos != "windows" || a.goarch != "amd64" {
		reason := "self_update_windows_only"
		if a.goos == "windows" {
			reason = "self_update_windows_amd64_only"
		}
		return ApplyResult{
			Applied:         false,
			Manual:          true,
			Version:         latestTag,
			PreviousVersion: currentVersion,
			ReleaseURL:      item.ReleaseURL,
			AssetURL:        asset.URL,
			Reason:          reason,
		}, nil
	}
	if !hasWinAsset {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusUnprocessableEntity,
			Code:       "no_matching_asset",
			Message:    "Release does not contain a matching Windows amd64 executable.",
		}
	}
	if a.executablePath == "" || !isExecutableDirWritable(filepath.Dir(a.executablePath)) {
		return ApplyResult{
			Applied:         false,
			Manual:          true,
			Version:         latestTag,
			PreviousVersion: currentVersion,
			ReleaseURL:      item.ReleaseURL,
			AssetURL:        asset.URL,
			Reason:          "executable_dir_not_writable",
		}, nil
	}

	if asset.Size > a.maxBytes {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "asset_too_large",
			Message:    fmt.Sprintf("Release asset exceeds maximum allowed size (%d MiB).", a.maxBytes>>20),
		}
	}
	if err := validateInitialReleaseDownloadURL(asset.URL, a.checker.Repo(), a.allowInsecureURLForTest); err != nil {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "invalid_asset_url",
			Message:    err.Error(),
		}
	}

	expectedSHA, err := a.resolveExpectedSHA256(ctx, asset, item.Assets)
	if err != nil {
		return ApplyResult{}, err
	}

	updatesDir := filepath.Join(a.dataDir, "updates")
	if a.dataDir == "" {
		updatesDir = filepath.Join(filepath.Dir(a.executablePath), "updates")
	}
	if err := os.MkdirAll(updatesDir, 0o755); err != nil {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusInternalServerError,
			Code:       "staging_dir_failed",
			Message:    fmt.Sprintf("Could not prepare updates directory: %v", err),
		}
	}

	safeName := filepath.Base(asset.Name)
	partPath := filepath.Join(updatesDir, safeName+".part")
	defer func() {
		_ = os.Remove(partPath)
	}()

	actualSHA, err := a.downloadToPart(ctx, asset.URL, partPath)
	if err != nil {
		return ApplyResult{}, err
	}
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "checksum_mismatch",
			Message:    "Downloaded release binary failed SHA-256 verification.",
		}
	}

	stagedNew := a.executablePath + ".new"
	if err := copyFileSync(partPath, stagedNew, 0o755); err != nil {
		_ = os.Remove(stagedNew)
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusInternalServerError,
			Code:       "stage_binary_failed",
			Message:    fmt.Sprintf("Could not stage replacement binary: %v", err),
		}
	}
	if err := swapBinaryAtomic(a.executablePath, stagedNew); err != nil {
		_ = os.Remove(stagedNew)
		return ApplyResult{}, &ReleaseApplyError{
			StatusCode: http.StatusInternalServerError,
			Code:       "binary_swap_failed",
			Message:    fmt.Sprintf("Could not replace executable: %v", err),
		}
	}

	a.mu.Lock()
	a.restartPending = true
	a.mu.Unlock()

	if a.onRestart != nil {
		a.onRestart()
		return ApplyResult{
			Applied:         true,
			Restarting:      true,
			Version:         latestTag,
			PreviousVersion: currentVersion,
			ReleaseURL:      item.ReleaseURL,
		}, nil
	}

	return ApplyResult{
		Applied:         true,
		Restarting:      false,
		Version:         latestTag,
		PreviousVersion: currentVersion,
		ReleaseURL:      item.ReleaseURL,
		Reason:          "manual_restart_required",
	}, nil
}

func (a *ReleaseApplier) resolveExpectedSHA256(ctx context.Context, target ReleaseAsset, allAssets []ReleaseAsset) (string, error) {
	if hexDigest, ok := parseSHA256DigestField(target.Digest); ok {
		return hexDigest, nil
	}

	for _, candidate := range allAssets {
		if !strings.EqualFold(strings.TrimSpace(candidate.Name), "SHA256SUMS.txt") {
			continue
		}
		if err := validateInitialReleaseDownloadURL(candidate.URL, a.checker.Repo(), a.allowInsecureURLForTest); err != nil {
			return "", &ReleaseApplyError{
				StatusCode: http.StatusBadGateway,
				Code:       "invalid_checksum_url",
				Message:    err.Error(),
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidate.URL, nil)
		if err != nil {
			return "", &ReleaseApplyError{
				StatusCode: http.StatusBadGateway,
				Code:       "checksum_fetch_failed",
				Message:    err.Error(),
			}
		}
		req.Header.Set("User-Agent", "unified2api-release-applier")
		resp, err := a.httpClient.Do(req)
		if err != nil {
			return "", &ReleaseApplyError{
				StatusCode: http.StatusBadGateway,
				Code:       "checksum_fetch_failed",
				Message:    fmt.Sprintf("Could not download SHA256SUMS.txt: %v", err),
			}
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxChecksumsFileBytes))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", &ReleaseApplyError{
				StatusCode: http.StatusBadGateway,
				Code:       "checksum_fetch_failed",
				Message:    fmt.Sprintf("SHA256SUMS.txt download failed (HTTP %d).", resp.StatusCode),
			}
		}
		if found, ok := lookupSHA256Sum(string(body), target.Name); ok {
			return found, nil
		}
		break
	}

	return "", &ReleaseApplyError{
		StatusCode: http.StatusBadGateway,
		Code:       "missing_checksum",
		Message:    "Release asset does not provide a SHA-256 digest or SHA256SUMS.txt entry.",
	}
}

func (a *ReleaseApplier) downloadToPart(ctx context.Context, assetURL, partPath string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "download_failed",
			Message:    err.Error(),
		}
	}
	req.Header.Set("User-Agent", "unified2api-release-applier")
	req.Header.Set("Accept", "application/octet-stream")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "download_failed",
			Message:    fmt.Sprintf("Release asset download failed: %v", err),
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "download_failed",
			Message:    fmt.Sprintf("Release asset download returned HTTP %d.", resp.StatusCode),
		}
	}
	if resp.ContentLength > a.maxBytes {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "asset_too_large",
			Message:    fmt.Sprintf("Release asset exceeds maximum allowed size (%d MiB).", a.maxBytes>>20),
		}
	}

	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusInternalServerError,
			Code:       "staging_write_failed",
			Message:    fmt.Sprintf("Could not create staging file: %v", err),
		}
	}

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, a.maxBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(f, hasher), limited)
	syncErr := f.Sync()
	closeErr := f.Close()

	if copyErr != nil {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "download_failed",
			Message:    fmt.Sprintf("Interrupted while downloading release asset: %v", copyErr),
		}
	}
	if written == 0 {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "empty_asset",
			Message:    "Downloaded release asset is empty.",
		}
	}
	if written > a.maxBytes {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusBadGateway,
			Code:       "asset_too_large",
			Message:    fmt.Sprintf("Release asset exceeds maximum allowed size (%d MiB).", a.maxBytes>>20),
		}
	}
	if syncErr != nil || closeErr != nil {
		return "", &ReleaseApplyError{
			StatusCode: http.StatusInternalServerError,
			Code:       "staging_write_failed",
			Message:    "Could not flush downloaded release binary to disk.",
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// validateReleaseAssetURL enforces HTTPS and GitHub host allowlist unless allowTestHTTP is set in unit tests.
func validateReleaseAssetURL(rawURL string, allowTestHTTP bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("release asset URL is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return errors.New("release asset URL is invalid")
	}
	if parsed.User != nil {
		return errors.New("release asset URL must not contain credentials")
	}
	if allowTestHTTP {
		host := strings.ToLower(parsed.Hostname())
		if (parsed.Scheme == "http" || parsed.Scheme == "https") && (host == "127.0.0.1" || host == "localhost") {
			return nil
		}
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("release asset URL must use https (got %q)", parsed.Scheme)
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return fmt.Errorf("release asset URL must not use non-standard port %q", port)
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "github.com" || host == "api.github.com" || isAllowedGitHubUserContentHost(host) {
		return nil
	}
	return fmt.Errorf("release asset host %q is outside the GitHub allowlist", host)
}

// validateInitialReleaseDownloadURL enforces that initial release asset and checksum URLs
// target https://github.com/<repo>/releases/download/<tag>/<asset> (case-insensitive repo)
// before following redirects. In unit tests with allowTestHTTP=true, loopback URLs are permitted.
func validateInitialReleaseDownloadURL(rawURL, expectedRepo string, allowTestHTTP bool) error {
	if err := validateReleaseAssetURL(rawURL, allowTestHTTP); err != nil {
		return err
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errors.New("release asset URL is invalid")
	}
	host := strings.ToLower(parsed.Hostname())
	if allowTestHTTP && (host == "127.0.0.1" || host == "localhost") {
		return nil
	}
	if host != "github.com" {
		return fmt.Errorf("initial release download host %q must be github.com", host)
	}
	repo, err := NormalizeReleaseRepo(expectedRepo)
	if err != nil {
		return fmt.Errorf("invalid expected release repo: %w", err)
	}
	escapedLower := strings.ToLower(parsed.EscapedPath())
	if strings.Contains(escapedLower, "%2f") || strings.Contains(escapedLower, "%5c") {
		return errors.New("release download URL must not contain encoded path separators")
	}
	for _, seg := range strings.Split(parsed.Path, "/") {
		if seg == "." || seg == ".." {
			return errors.New("release download URL must not contain path traversal segments")
		}
	}
	expectedPrefix := "/" + repo + "/releases/download/"
	if !hasASCIIPrefixFold(parsed.Path, expectedPrefix) {
		return fmt.Errorf("release download URL must match https://github.com/%s/releases/download/", repo)
	}
	rest := parsed.Path[len(expectedPrefix):]
	tag, file, ok := strings.Cut(rest, "/")
	if !ok || strings.TrimSpace(tag) == "" || strings.TrimSpace(file) == "" || strings.Contains(file, "/") {
		return errors.New("release download URL must include release tag and asset filename")
	}
	return nil
}

// validateReleaseRedirectURL enforces the host allowlist on redirects and keeps any
// redirect back to github.com or api.github.com scoped strictly to expectedRepo.
func validateReleaseRedirectURL(rawURL, expectedRepo string, allowTestHTTP bool) error {
	if err := validateReleaseAssetURL(rawURL, allowTestHTTP); err != nil {
		return err
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errors.New("release asset URL is invalid")
	}
	host := strings.ToLower(parsed.Hostname())
	if allowTestHTTP && (host == "127.0.0.1" || host == "localhost") {
		return nil
	}
	if host == "github.com" {
		return validateInitialReleaseDownloadURL(rawURL, expectedRepo, allowTestHTTP)
	}
	if host == "api.github.com" {
		repo, err := NormalizeReleaseRepo(expectedRepo)
		if err != nil {
			return fmt.Errorf("invalid expected release repo: %w", err)
		}
		escapedLower := strings.ToLower(parsed.EscapedPath())
		if strings.Contains(escapedLower, "%2f") || strings.Contains(escapedLower, "%5c") {
			return errors.New("release download URL must not contain encoded path separators")
		}
		for _, seg := range strings.Split(parsed.Path, "/") {
			if seg == "." || seg == ".." {
				return errors.New("release download URL must not contain path traversal segments")
			}
		}
		if !hasASCIIPrefixFold(parsed.Path, "/repos/"+repo+"/releases/") {
			return fmt.Errorf("release redirect URL on api.github.com must stay within /repos/%s/releases/", repo)
		}
		return nil
	}
	if isAllowedGitHubUserContentHost(host) {
		return nil
	}
	return fmt.Errorf("release redirect host %q is outside the GitHub allowlist", host)
}

func hasASCIIPrefixFold(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := range len(prefix) {
		a := s[i]
		b := prefix[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

func isAllowedGitHubUserContentHost(host string) bool {
	return host == "objects.githubusercontent.com" || host == "release-assets.githubusercontent.com"
}

func parseSHA256DigestField(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if prefix, rest, ok := strings.Cut(trimmed, ":"); ok {
		if !strings.EqualFold(strings.TrimSpace(prefix), "sha256") {
			return "", false
		}
		trimmed = strings.TrimSpace(rest)
	}
	return normalizeSHA256Hex(trimmed)
}

func lookupSHA256Sum(content, assetName string) (string, bool) {
	want := filepath.Base(strings.TrimSpace(assetName))
	if want == "" {
		return "", false
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		sep := strings.IndexAny(line, " \t")
		if sep <= 0 {
			continue
		}
		digest, ok := normalizeSHA256Hex(line[:sep])
		if !ok {
			continue
		}
		rest := strings.TrimLeft(line[sep:], " \t")
		rest = strings.TrimPrefix(rest, "*")
		rest = strings.ReplaceAll(rest, "\\", "/")
		name := filepath.Base(strings.TrimSpace(rest))
		if strings.EqualFold(name, want) {
			return digest, true
		}
	}
	return "", false
}

func normalizeSHA256Hex(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", false
	}
	return s, true
}

func isExecutableDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".u2a-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func copyFileSync(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// oldBinaryRetentionWindow keeps the last-good .old binary on disk across a
// fresh self-update restart so operators can roll back if the new build fails
// after early startup, while still pruning expired backups cleanly.
const oldBinaryRetentionWindow = 24 * time.Hour

// swapBinaryAtomic moves exePath -> exePath.old and stagedNew -> exePath on the same volume,
// rolling back to exePath if the second rename fails.
func swapBinaryAtomic(exePath, stagedNew string) error {
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)

	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("move current binary aside: %w", err)
	}
	if err := os.Rename(stagedNew, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		return fmt.Errorf("promote new binary: %w", err)
	}
	now := time.Now()
	_ = os.Chtimes(oldPath, now, now)
	return nil
}

// CleanupStaleUpdateArtifacts removes leftover .new and *.part staging files
// immediately on startup, and prunes .old rollback binaries only once they
// exceed oldBinaryRetentionWindow so fresh updates retain a local rollback copy.
func CleanupStaleUpdateArtifacts(exePath, updatesDir string) {
	if trimmed := strings.TrimSpace(exePath); trimmed != "" {
		oldPath := trimmed + ".old"
		if info, err := os.Stat(oldPath); err == nil && !info.IsDir() && time.Since(info.ModTime()) >= oldBinaryRetentionWindow {
			_ = os.Remove(oldPath)
		}
		_ = os.Remove(trimmed + ".new")
	}
	if trimmed := strings.TrimSpace(updatesDir); trimmed != "" {
		entries, err := os.ReadDir(trimmed)
		if err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				name := strings.ToLower(entry.Name())
				if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".new") {
					_ = os.Remove(filepath.Join(trimmed, entry.Name()))
				}
			}
		}
	}
}
