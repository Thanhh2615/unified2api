package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultGitHubAPIBase    = "https://api.github.com"
	maxReleaseNotesRunes    = 8000
	releaseProviderID       = ProviderID("app")
	releaseProviderName     = "Unified2API"
	defaultReleaseBranchTag = "main"
)

// ReleaseUpdateOptions configures ReleaseUpdateChecker for production GitHub Releases.
type ReleaseUpdateOptions struct {
	Repo           string
	CurrentVersion string
	HTTPClient     *http.Client
	APIBaseURL     string
	CacheTTL       time.Duration
	CheckCooldown  time.Duration
	Now            func() time.Time
	GOOS           string
	GOARCH         string
}

// ReleaseUpdateChecker queries the official Unified2API GitHub Releases API and
// implements UpdateService for the production channel.
type ReleaseUpdateChecker struct {
	repo           string
	currentVersion string
	client         *http.Client
	apiBaseURL     string
	cacheTTL       time.Duration
	checkCooldown  time.Duration
	now            func() time.Time
	goos           string
	goarch         string

	refreshMu       sync.Mutex
	mu              sync.Mutex
	hasCache        bool
	cachedAt        time.Time
	cached          UpstreamUpdatesSnapshot
	lastManualCheck time.Time
}

// NewUpdateService constructs the channel-appropriate UpdateService implementation.
func NewUpdateService(registry *Registry, channel ReleaseChannel, opts ReleaseUpdateOptions) UpdateService {
	if channel == ChannelProduction {
		return NewReleaseUpdateChecker(opts)
	}
	return NewUpdateChecker(registry, opts.HTTPClient)
}

// NewReleaseUpdateChecker constructs a ReleaseUpdateChecker with safe defaults.
func NewReleaseUpdateChecker(opts ReleaseUpdateOptions) *ReleaseUpdateChecker {
	repo, err := NormalizeReleaseRepo(opts.Repo)
	if err != nil {
		repo = DefaultReleaseRepo
	}
	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = defaultGitHubAPIBase
	}
	baseClient := opts.HTTPClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: defaultUpdateCheckTimeout}
	}
	client := buildReleaseCheckClient(baseClient, apiBase)
	cacheTTL := opts.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultUpdateCacheTTL
	}
	cooldown := opts.CheckCooldown
	if cooldown <= 0 {
		cooldown = defaultCheckCooldown
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.GOARCH)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return &ReleaseUpdateChecker{
		repo:           repo,
		currentVersion: strings.TrimSpace(opts.CurrentVersion),
		client:         client,
		apiBaseURL:     apiBase,
		cacheTTL:       cacheTTL,
		checkCooldown:  cooldown,
		now:            nowFn,
		goos:           goos,
		goarch:         goarch,
	}
}

func buildReleaseCheckClient(base *http.Client, apiBaseURL string) *http.Client {
	cloned := *base
	if cloned.Timeout <= 0 {
		cloned.Timeout = defaultUpdateCheckTimeout
	}
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxReleaseRedirects {
			return errors.New("too many redirects while checking release metadata")
		}
		return validateReleaseCheckRedirectURL(req.URL.String(), apiBaseURL)
	}
	return &cloned
}

func validateReleaseCheckRedirectURL(rawURL, apiBaseURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("release check redirect URL is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return errors.New("release check redirect URL is invalid")
	}
	if parsed.User != nil {
		return errors.New("release check redirect URL must not contain credentials")
	}
	// In unit tests pointed at a loopback mock API server, permit redirects only back to
	// that exact loopback server host/scheme while still rejecting external or cross-server redirects.
	if baseParsed, baseErr := url.Parse(strings.TrimSpace(apiBaseURL)); baseErr == nil && baseParsed.Host != "" {
		baseHost := strings.ToLower(baseParsed.Hostname())
		if (baseHost == "127.0.0.1" || baseHost == "localhost") &&
			strings.EqualFold(parsed.Scheme, baseParsed.Scheme) &&
			strings.EqualFold(parsed.Host, baseParsed.Host) {
			return nil
		}
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("release check redirect URL must use https (got %q)", parsed.Scheme)
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return fmt.Errorf("release check redirect URL must not use non-standard port %q", port)
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "github.com" || host == "api.github.com" || isAllowedGitHubUserContentHost(host) {
		return nil
	}
	return fmt.Errorf("release check redirect host %q is outside the GitHub allowlist", host)
}

// Repo returns the normalized "owner/repo" slug tracked by this checker.
func (r *ReleaseUpdateChecker) Repo() string {
	if r == nil {
		return DefaultReleaseRepo
	}
	return r.repo
}

// CurrentVersion returns the running build version configured on this checker.
func (r *ReleaseUpdateChecker) CurrentVersion() string {
	if r == nil {
		return ""
	}
	return r.currentVersion
}

// CachedSnapshot returns the most recent cached release snapshot without network I/O.
func (r *ReleaseUpdateChecker) CachedSnapshot() (UpstreamUpdatesSnapshot, bool) {
	if r == nil {
		return UpstreamUpdatesSnapshot{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.hasCache {
		return UpstreamUpdatesSnapshot{}, false
	}
	return cloneUpdatesSnapshot(r.cached), true
}

// Snapshot returns a cached release snapshot within TTL or fetches the latest GitHub Release.
func (r *ReleaseUpdateChecker) Snapshot(ctx context.Context) UpstreamUpdatesSnapshot {
	if snap, ok := r.freshCachedSnapshot(); ok {
		return snap
	}
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	if snap, ok := r.freshCachedSnapshot(); ok {
		return snap
	}
	snap := r.refresh(ctx)
	r.storeCache(snap)
	return snap
}

// CheckNow bypasses the TTL cache subject to the manual-check cooldown.
func (r *ReleaseUpdateChecker) CheckNow(ctx context.Context) (UpstreamUpdatesSnapshot, error) {
	now := r.now()
	r.mu.Lock()
	if !r.lastManualCheck.IsZero() && now.Sub(r.lastManualCheck) < r.checkCooldown {
		r.mu.Unlock()
		return UpstreamUpdatesSnapshot{}, ErrUpdateCheckRateLimited
	}
	r.lastManualCheck = now
	r.mu.Unlock()

	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	snap := r.refresh(ctx)
	r.storeCache(snap)
	return snap, nil
}

// FetchLatestFresh bypasses the cache without consuming the manual-check cooldown;
// used by ReleaseApplier right before downloading so asset URLs and digests come directly from GitHub.
func (r *ReleaseUpdateChecker) FetchLatestFresh(ctx context.Context) (UpstreamUpdatesSnapshot, error) {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	snap := r.refresh(ctx)
	r.storeCache(snap)
	if len(snap.Items) == 1 && snap.Items[0].CheckFailed {
		return snap, errors.New(snap.Items[0].Error)
	}
	return snap, nil
}

func (r *ReleaseUpdateChecker) freshCachedSnapshot() (UpstreamUpdatesSnapshot, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.hasCache || r.now().Sub(r.cachedAt) >= r.cacheTTL {
		return UpstreamUpdatesSnapshot{}, false
	}
	return cloneUpdatesSnapshot(r.cached), true
}

func (r *ReleaseUpdateChecker) storeCache(snap UpstreamUpdatesSnapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cached = cloneUpdatesSnapshot(snap)
	r.cachedAt = r.now()
	r.hasCache = true
}

type githubLatestReleasePayload struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

func (r *ReleaseUpdateChecker) refresh(ctx context.Context) UpstreamUpdatesSnapshot {
	checkedAt := r.now().UTC().Format(time.RFC3339)
	repoURL := "https://github.com/" + r.repo
	apiURL := r.apiBaseURL + "/repos/" + r.repo + "/releases/latest"

	body, status, err := r.doGET(ctx, apiURL)
	if err != nil {
		return r.failedSnapshot(checkedAt, repoURL, fmt.Sprintf("release API failed: %v", err))
	}
	if status == http.StatusNotFound {
		return UpstreamUpdatesSnapshot{
			Channel:   string(ChannelProduction),
			CheckedAt: checkedAt,
			AnyUpdate: false,
			Items:     []UpstreamRepoUpdateItem{},
		}
	}
	if status < 200 || status >= 300 {
		return r.failedSnapshot(checkedAt, repoURL, fmt.Sprintf("release API HTTP %d", status))
	}

	var payload githubLatestReleasePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return r.failedSnapshot(checkedAt, repoURL, "invalid release API JSON")
	}

	tag := strings.TrimSpace(payload.TagName)
	if tag == "" {
		return r.failedSnapshot(checkedAt, repoURL, "release API missing tag_name")
	}

	assets := make([]ReleaseAsset, 0, len(payload.Assets))
	for _, rawAsset := range payload.Assets {
		name := strings.TrimSpace(rawAsset.Name)
		dlURL := strings.TrimSpace(rawAsset.BrowserDownloadURL)
		if name == "" || dlURL == "" {
			continue
		}
		assets = append(assets, ReleaseAsset{
			Name:   name,
			URL:    dlURL,
			Size:   rawAsset.Size,
			Digest: strings.TrimSpace(rawAsset.Digest),
		})
	}

	unstamped := isUnstampedVersion(r.currentVersion)
	updateAvailable := !unstamped && compareReleaseVersions(tag, r.currentVersion) > 0

	applySupported := false
	itemErr := ""
	if r.goos == "windows" && r.goarch == "amd64" {
		if _, ok := selectWindowsAMD64Asset(assets); ok {
			applySupported = !unstamped
		} else {
			itemErr = "no_matching_asset"
		}
	}

	releaseURL := strings.TrimSpace(payload.HTMLURL)
	if releaseURL == "" {
		releaseURL = repoURL + "/releases/tag/" + tag
	}

	item := UpstreamRepoUpdateItem{
		ProviderID:      releaseProviderID,
		ProviderName:    releaseProviderName,
		Repo:            r.repo,
		RepoURL:         repoURL,
		Branch:          defaultReleaseBranchTag,
		EmbeddedVersion: r.currentVersion,
		LatestVersion:   tag,
		UpdateAvailable: updateAvailable,
		CheckFailed:     false,
		Error:           itemErr,
		ReleaseURL:      releaseURL,
		CheckedAt:       checkedAt,
		ReleaseName:     strings.TrimSpace(payload.Name),
		ReleaseNotes:    truncateRunes(strings.TrimSpace(payload.Body), maxReleaseNotesRunes),
		PublishedAt:     strings.TrimSpace(payload.PublishedAt),
		Assets:          assets,
		ApplySupported:  applySupported,
	}

	return UpstreamUpdatesSnapshot{
		Channel:   string(ChannelProduction),
		CheckedAt: checkedAt,
		AnyUpdate: updateAvailable,
		Items:     []UpstreamRepoUpdateItem{item},
	}
}

func (r *ReleaseUpdateChecker) failedSnapshot(checkedAt, repoURL, errMsg string) UpstreamUpdatesSnapshot {
	return UpstreamUpdatesSnapshot{
		Channel:   string(ChannelProduction),
		CheckedAt: checkedAt,
		AnyUpdate: false,
		Items: []UpstreamRepoUpdateItem{
			{
				ProviderID:      releaseProviderID,
				ProviderName:    releaseProviderName,
				Repo:            r.repo,
				RepoURL:         repoURL,
				Branch:          defaultReleaseBranchTag,
				EmbeddedVersion: r.currentVersion,
				CheckFailed:     true,
				Error:           errMsg,
				CheckedAt:       checkedAt,
			},
		},
	}
}

func (r *ReleaseUpdateChecker) doGET(ctx context.Context, targetURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "unified2api-release-checker")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamResponseBytes))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// isUnstampedVersion reports whether a build version string represents a local
// dev build rather than a stamped release version.
func isUnstampedVersion(version string) bool {
	norm := strings.ToLower(strings.TrimSpace(version))
	return norm == "" || norm == "dev" || strings.HasPrefix(norm, "dev-") || strings.HasPrefix(norm, "dev.")
}

// compareReleaseVersions compares two release tags using SemVer precedence
// (including prerelease ordering: v1.1.0 > v1.1.0-test).
func compareReleaseVersions(candidate, baseline string) int {
	cNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(candidate), "v"), "V")
	bNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(baseline), "v"), "V")
	if cNorm == "" || bNorm == "" {
		return 0
	}
	if strings.EqualFold(cNorm, bNorm) {
		return 0
	}

	cCore, cPre := splitSemverCoreAndPre(cNorm)
	bCore, bPre := splitSemverCoreAndPre(bNorm)
	cParts, cOK := parseSemverTuple(cCore)
	bParts, bOK := parseSemverTuple(bCore)
	if !cOK || !bOK {
		return 0
	}

	for i := range 3 {
		if cParts[i] > bParts[i] {
			return 1
		}
		if cParts[i] < bParts[i] {
			return -1
		}
	}

	// Equal major.minor.patch: stable > prerelease.
	if cPre == "" && bPre == "" {
		return 0
	}
	if cPre == "" {
		return 1
	}
	if bPre == "" {
		return -1
	}
	return compareSemverPrerelease(cPre, bPre)
}

func splitSemverCoreAndPre(v string) (core, pre string) {
	if plus := strings.IndexByte(v, '+'); plus >= 0 {
		v = v[:plus]
	}
	if dash := strings.IndexByte(v, '-'); dash >= 0 {
		return v[:dash], v[dash+1:]
	}
	return v, ""
}

func compareSemverPrerelease(a, b string) int {
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	n := min(len(aParts), len(bParts))
	for i := range n {
		ap, bp := aParts[i], bParts[i]
		if ap == bp {
			continue
		}
		ai, aErr := strconv.Atoi(ap)
		bi, bErr := strconv.Atoi(bp)
		switch {
		case aErr == nil && bErr == nil:
			if ai > bi {
				return 1
			}
			return -1
		case aErr == nil && bErr != nil:
			return -1
		case aErr != nil && bErr == nil:
			return 1
		default:
			if ap > bp {
				return 1
			}
			return -1
		}
	}
	if len(aParts) > len(bParts) {
		return 1
	}
	if len(aParts) < len(bParts) {
		return -1
	}
	return 0
}

// selectWindowsAMD64Asset chooses the primary Windows x64 executable asset from a release.
// Assets carrying a conflicting architecture tag (such as arm64 or 386) are never selected.
func selectWindowsAMD64Asset(assets []ReleaseAsset) (ReleaseAsset, bool) {
	var fallback *ReleaseAsset
	for i := range assets {
		name := strings.ToLower(strings.TrimSpace(assets[i].Name))
		if !strings.HasSuffix(name, ".exe") || !strings.Contains(name, "windows") {
			continue
		}
		if hasAMD64ArchToken(name) {
			return assets[i], true
		}
		if fallback == nil && !hasConflictingArchToken(name) {
			candidate := assets[i]
			fallback = &candidate
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return ReleaseAsset{}, false
}

func hasAMD64ArchToken(lowerName string) bool {
	return strings.Contains(lowerName, "amd64") ||
		strings.Contains(lowerName, "x86_64") ||
		strings.Contains(lowerName, "x64")
}

func hasConflictingArchToken(lowerName string) bool {
	// Strip x86_64 first so "x86" check does not falsely match 64-bit names.
	stripped := strings.ReplaceAll(lowerName, "x86_64", "")
	for _, tok := range []string{"arm64", "aarch64", "armv", "arm", "386", "i386", "i686", "x86", "win32"} {
		if containsArchSegment(stripped, tok) {
			return true
		}
	}
	return false
}

func containsArchSegment(name, tok string) bool {
	idx := 0
	for {
		pos := strings.Index(name[idx:], tok)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(tok)
		beforeOK := start == 0 || isArchSep(name[start-1])
		afterOK := end == len(name) || isArchSep(name[end])
		if beforeOK && afterOK {
			return true
		}
		idx = start + 1
	}
}

func isArchSep(b byte) bool {
	return b == '-' || b == '_' || b == '.' || b == ' ' || b == '/'
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
