package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultUpdateCacheTTL     = 15 * time.Minute
	defaultUpdateCheckTimeout = 10 * time.Second
	defaultCheckCooldown      = 5 * time.Second
	maxUpstreamResponseBytes  = 1 << 20
	maxCommitMessageRunes     = 160
)

// ErrUpdateCheckRateLimited is returned when manual update checks exceed 1 req / 5s.
var ErrUpdateCheckRateLimited = errors.New("upstream update check rate limit exceeded; retry after 5 seconds")

// UpdateService provides cached and on-demand update snapshots for either
// dev upstream repositories or production GitHub Releases.
type UpdateService interface {
	Snapshot(ctx context.Context) UpstreamUpdatesSnapshot
	CheckNow(ctx context.Context) (UpstreamUpdatesSnapshot, error)
	CachedSnapshot() (UpstreamUpdatesSnapshot, bool)
}

// ReleaseAsset describes a downloadable artifact attached to a GitHub Release.
type ReleaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest,omitempty"`
}

// UpstreamRepoUpdateItem mirrors UpstreamRepoStatus in web/src/types/hub.ts.
type UpstreamRepoUpdateItem struct {
	ProviderID          ProviderID     `json:"provider_id"`
	ProviderName        string         `json:"provider_name"`
	Repo                string         `json:"repo"`
	RepoURL             string         `json:"repo_url"`
	ForkRepo            string         `json:"fork_repo,omitempty"`
	Branch              string         `json:"branch"`
	EmbeddedVersion     string         `json:"embedded_version"`
	EmbeddedCommit      string         `json:"embedded_commit"`
	EmbeddedForkCommit  string         `json:"embedded_fork_commit,omitempty"`
	LatestVersion       string         `json:"latest_version,omitempty"`
	LatestCommit        string         `json:"latest_commit,omitempty"`
	LatestCommitDate    string         `json:"latest_commit_date,omitempty"`
	LatestCommitMessage string         `json:"latest_commit_message,omitempty"`
	ForkLatestCommit    string         `json:"fork_latest_commit,omitempty"`
	ForkCompareURL      string         `json:"fork_compare_url,omitempty"`
	UpdateAvailable     bool           `json:"update_available"`
	CheckFailed         bool           `json:"check_failed"`
	Error               string         `json:"error,omitempty"`
	ReleaseURL          string         `json:"release_url,omitempty"`
	CompareURL          string         `json:"compare_url,omitempty"`
	CheckedAt           string         `json:"checked_at"`
	ReleaseName         string         `json:"release_name,omitempty"`
	ReleaseNotes        string         `json:"release_notes,omitempty"`
	PublishedAt         string         `json:"published_at,omitempty"`
	Assets              []ReleaseAsset `json:"assets,omitempty"`
	ApplySupported      bool           `json:"apply_supported,omitempty"`
}

// UpstreamRepoStatus is an alias matching the TypeScript interface name.
type UpstreamRepoStatus = UpstreamRepoUpdateItem

// UpstreamUpdatesSnapshot mirrors UpstreamUpdatesSnapshot in web/src/types/hub.ts.
type UpstreamUpdatesSnapshot struct {
	Channel   string                   `json:"channel,omitempty"`
	CheckedAt string                   `json:"checked_at"`
	AnyUpdate bool                     `json:"any_update"`
	Items     []UpstreamRepoUpdateItem `json:"items"`
}

// UpdateCheckerOptions configures UpdateChecker caching, rate limits, and HTTP dependencies.
type UpdateCheckerOptions struct {
	HTTPClient    *http.Client
	APIBaseURL    string
	CacheTTL      time.Duration
	CheckCooldown time.Duration
	Now           func() time.Time
}

// UpdateChecker checks upstream repositories registered in a Registry with caching and rate limiting.
type UpdateChecker struct {
	registry      *Registry
	client        *http.Client
	apiBaseURL    string
	cacheTTL      time.Duration
	checkCooldown time.Duration
	now           func() time.Time

	refreshMu       sync.Mutex
	mu              sync.Mutex
	hasCache        bool
	cachedAt        time.Time
	cached          UpstreamUpdatesSnapshot
	lastManualCheck time.Time
}

// NewUpdateChecker creates an UpdateChecker with default 15m cache TTL and 5s manual check cooldown.
func NewUpdateChecker(registry *Registry, client *http.Client) *UpdateChecker {
	return NewUpdateCheckerWithOptions(registry, UpdateCheckerOptions{HTTPClient: client})
}

// NewUpdateCheckerWithOptions creates an UpdateChecker with custom options.
func NewUpdateCheckerWithOptions(registry *Registry, opts UpdateCheckerOptions) *UpdateChecker {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultUpdateCheckTimeout}
	}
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
	return &UpdateChecker{
		registry:      registry,
		client:        client,
		apiBaseURL:    strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/"),
		cacheTTL:      cacheTTL,
		checkCooldown: cooldown,
		now:           nowFn,
	}
}

// CachedSnapshot returns the most recent cached snapshot without performing network requests.
func (u *UpdateChecker) CachedSnapshot() (UpstreamUpdatesSnapshot, bool) {
	if u == nil {
		return UpstreamUpdatesSnapshot{}, false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.hasCache {
		return UpstreamUpdatesSnapshot{}, false
	}
	return cloneUpdatesSnapshot(u.cached), true
}

// Snapshot returns a cached snapshot within TTL or refreshes upstream status from registered providers.
func (u *UpdateChecker) Snapshot(ctx context.Context) UpstreamUpdatesSnapshot {
	if snap, ok := u.freshCachedSnapshot(); ok {
		return snap
	}
	u.refreshMu.Lock()
	defer u.refreshMu.Unlock()
	if snap, ok := u.freshCachedSnapshot(); ok {
		return snap
	}
	snap := u.refresh(ctx)
	u.storeCache(snap)
	return snap
}

// CheckNow bypasses the TTL cache subject to a 1 req / 5s cooldown.
func (u *UpdateChecker) CheckNow(ctx context.Context) (UpstreamUpdatesSnapshot, error) {
	now := u.now()
	u.mu.Lock()
	if !u.lastManualCheck.IsZero() && now.Sub(u.lastManualCheck) < u.checkCooldown {
		u.mu.Unlock()
		return UpstreamUpdatesSnapshot{}, ErrUpdateCheckRateLimited
	}
	u.lastManualCheck = now
	u.mu.Unlock()

	u.refreshMu.Lock()
	defer u.refreshMu.Unlock()
	snap := u.refresh(ctx)
	u.storeCache(snap)
	return snap, nil
}

func (u *UpdateChecker) freshCachedSnapshot() (UpstreamUpdatesSnapshot, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.hasCache || u.now().Sub(u.cachedAt) >= u.cacheTTL {
		return UpstreamUpdatesSnapshot{}, false
	}
	return cloneUpdatesSnapshot(u.cached), true
}

func (u *UpdateChecker) storeCache(snap UpstreamUpdatesSnapshot) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.cached = cloneUpdatesSnapshot(snap)
	u.cachedAt = u.now()
	u.hasCache = true
}

func (u *UpdateChecker) refresh(ctx context.Context) UpstreamUpdatesSnapshot {
	now := u.now().UTC()
	checkedAt := now.Format(time.RFC3339)
	if u.registry == nil {
		return UpstreamUpdatesSnapshot{
			Channel:   string(ChannelDev),
			CheckedAt: checkedAt,
			Items:     []UpstreamRepoUpdateItem{},
		}
	}
	repos := u.registry.UpstreamRepos()
	dedup := newUpdateFetchCache()
	items := make([]UpstreamRepoUpdateItem, len(repos))
	var wg sync.WaitGroup
	for i, meta := range repos {
		wg.Add(1)
		go func(idx int, m UpstreamRepoMeta) {
			defer wg.Done()
			items[idx] = u.checkOne(ctx, m, checkedAt, dedup)
		}(i, meta)
	}
	wg.Wait()

	anyUpdate := false
	for _, item := range items {
		if item.UpdateAvailable {
			anyUpdate = true
			break
		}
	}
	return UpstreamUpdatesSnapshot{
		Channel:   string(ChannelDev),
		CheckedAt: checkedAt,
		AnyUpdate: anyUpdate,
		Items:     items,
	}
}

type releaseFetchResult struct {
	tag    string
	relURL string
	err    error
}

type rawVersionFetchResult struct {
	ver string
	err error
}

type commitFetchResult struct {
	info commitHeadInfo
	err  error
}

type flightEntry[T any] struct {
	done chan struct{}
	val  T
}

type updateFetchCache struct {
	mu       sync.Mutex
	releases map[string]*flightEntry[releaseFetchResult]
	commits  map[string]*flightEntry[commitFetchResult]
	rawVers  map[string]*flightEntry[rawVersionFetchResult]
}

func newUpdateFetchCache() *updateFetchCache {
	return &updateFetchCache{
		releases: make(map[string]*flightEntry[releaseFetchResult]),
		commits:  make(map[string]*flightEntry[commitFetchResult]),
		rawVers:  make(map[string]*flightEntry[rawVersionFetchResult]),
	}
}

func doCachedFetch[T any](mu *sync.Mutex, m map[string]*flightEntry[T], key string, fn func() T) T {
	mu.Lock()
	if entry, ok := m[key]; ok {
		mu.Unlock()
		<-entry.done
		return entry.val
	}
	entry := &flightEntry[T]{done: make(chan struct{})}
	m[key] = entry
	mu.Unlock()

	defer close(entry.done)
	entry.val = fn()
	return entry.val
}

func (u *UpdateChecker) checkOne(ctx context.Context, meta UpstreamRepoMeta, checkedAt string, cache *updateFetchCache) UpstreamRepoUpdateItem {
	branch := strings.TrimSpace(meta.Branch)
	if branch == "" {
		branch = "main"
	}
	item := UpstreamRepoUpdateItem{
		ProviderID:         meta.ProviderID,
		ProviderName:       meta.ProviderName,
		Repo:               meta.Repo,
		RepoURL:            meta.RepoURL,
		ForkRepo:           meta.ForkRepo,
		Branch:             branch,
		EmbeddedVersion:    meta.EmbeddedVersion,
		EmbeddedCommit:     meta.EmbeddedCommit,
		EmbeddedForkCommit: meta.EmbeddedForkCommit,
		CheckedAt:          checkedAt,
	}

	apiBase := u.resolveAPIBase(meta.RepoURL)
	var errs []string

	relKey := strings.ToLower(strings.TrimSpace(meta.RepoURL)) + "\x00" + strings.ToLower(strings.Trim(meta.Repo, "/")) + "\x00" + apiBase
	relRes := doCachedFetch(&cache.mu, cache.releases, relKey, func() releaseFetchResult {
		t, uRL, err := u.fetchLatestRelease(ctx, meta.RepoURL, apiBase, meta.Repo)
		return releaseFetchResult{tag: t, relURL: uRL, err: err}
	})
	tag, relURL, relErr := relRes.tag, relRes.relURL, relRes.err
	if relErr != nil {
		errs = append(errs, relErr.Error())
	} else {
		item.LatestVersion = tag
		item.ReleaseURL = relURL
	}

	if strings.TrimSpace(meta.RawVersionURL) != "" {
		rawRes := doCachedFetch(&cache.mu, cache.rawVers, strings.TrimSpace(meta.RawVersionURL), func() rawVersionFetchResult {
			v, err := u.fetchRawVersion(ctx, meta.RawVersionURL)
			return rawVersionFetchResult{ver: v, err: err}
		})
		rawVer, rawErr := rawRes.ver, rawRes.err
		if rawErr != nil {
			errs = append(errs, rawErr.Error())
		} else if rawVer != "" {
			if item.LatestVersion == "" || compareVersionText(rawVer, item.LatestVersion) > 0 {
				item.LatestVersion = rawVer
				if rawVer != tag {
					item.ReleaseURL = ""
				}
			}
		}
	}

	if strings.TrimSpace(meta.Repo) != "" && apiBase != "" {
		commitKey := strings.ToLower(apiBase) + "\x00" + strings.ToLower(strings.Trim(meta.Repo, "/")) + "\x00" + branch
		commitRes := doCachedFetch(&cache.mu, cache.commits, commitKey, func() commitFetchResult {
			c, err := u.fetchBranchHead(ctx, apiBase, meta.Repo, branch)
			return commitFetchResult{info: c, err: err}
		})
		commit, commitErr := commitRes.info, commitRes.err
		if commitErr != nil {
			errs = append(errs, commitErr.Error())
		} else {
			item.LatestCommit = commit.sha
			item.LatestCommitDate = commit.date
			item.LatestCommitMessage = commit.message
			if meta.EmbeddedCommit != "" && commit.sha != "" && !sameCommitPrefix(meta.EmbeddedCommit, commit.sha) && meta.RepoURL != "" {
				item.CompareURL = strings.TrimRight(meta.RepoURL, "/") + "/compare/" + meta.EmbeddedCommit + "..." + shortSHA(commit.sha)
			}
		}
	}

	if strings.TrimSpace(meta.ForkRepo) != "" && apiBase != "" {
		forkKey := strings.ToLower(apiBase) + "\x00" + strings.ToLower(strings.Trim(meta.ForkRepo, "/")) + "\x00" + branch
		forkRes := doCachedFetch(&cache.mu, cache.commits, forkKey, func() commitFetchResult {
			c, err := u.fetchBranchHead(ctx, apiBase, meta.ForkRepo, branch)
			return commitFetchResult{info: c, err: err}
		})
		forkCommit, forkErr := forkRes.info, forkRes.err
		if forkErr != nil {
			errs = append(errs, "fork: "+forkErr.Error())
		} else {
			item.ForkLatestCommit = forkCommit.sha
			if meta.EmbeddedForkCommit != "" && forkCommit.sha != "" && !sameCommitPrefix(meta.EmbeddedForkCommit, forkCommit.sha) {
				if base := resolveRepoHostBase(meta.RepoURL); base != "" {
					item.ForkCompareURL = base + "/" + strings.Trim(meta.ForkRepo, "/") + "/compare/" + meta.EmbeddedForkCommit + "..." + shortSHA(forkCommit.sha)
				}
			}
		}
	}

	if len(errs) > 0 {
		item.CheckFailed = true
		item.Error = strings.Join(errs, "; ")
	}
	item.UpdateAvailable = isUpdateAvailable(meta, item)
	return item
}

func resolveRepoHostBase(repoURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(repoURL))
	if err == nil && parsed.Scheme != "" && parsed.Host != "" {
		return strings.ToLower(parsed.Scheme) + "://" + parsed.Host
	}
	return "https://github.com"
}

func (u *UpdateChecker) resolveAPIBase(repoURL string) string {
	if u.apiBaseURL != "" {
		return u.apiBaseURL
	}
	parsed, err := url.Parse(strings.TrimSpace(repoURL))
	if err == nil && parsed.Scheme != "" && parsed.Host != "" && !strings.EqualFold(parsed.Hostname(), "github.com") {
		return parsed.Scheme + "://" + parsed.Host
	}
	return "https://api.github.com"
}

func (u *UpdateChecker) fetchLatestRelease(ctx context.Context, repoURL, apiBase, repo string) (string, string, error) {
	var redirectErr error
	if strings.TrimSpace(repoURL) != "" {
		latestURL := strings.TrimRight(repoURL, "/") + "/releases/latest"
		tag, resolvedLoc, err := u.fetchReleaseRedirect(ctx, latestURL)
		if err == nil && tag != "" {
			return tag, resolvedLoc, nil
		}
		redirectErr = err
	}

	if strings.TrimSpace(repo) == "" || apiBase == "" {
		return "", "", redirectErr
	}

	apiURL := apiBase + "/repos/" + strings.Trim(repo, "/") + "/releases/latest"
	body, status, err := u.doGET(ctx, apiURL, true)
	if err != nil {
		if redirectErr != nil {
			return "", "", fmt.Errorf("release check failed: %w", err)
		}
		return "", "", fmt.Errorf("release API failed: %w", err)
	}
	if status == http.StatusNotFound {
		return "", "", nil
	}
	if status < 200 || status >= 300 {
		return "", "", fmt.Errorf("release API HTTP %d", status)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", "", errors.New("invalid release API JSON")
	}
	return strings.TrimSpace(payload.TagName), strings.TrimSpace(payload.HTMLURL), nil
}

func (u *UpdateChecker) fetchReleaseRedirect(ctx context.Context, targetURL string) (string, string, error) {
	noRedirect := *u.client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "unified2api-update-checker")

	resp, err := noRedirect.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("release redirect HTTP %d", resp.StatusCode)
	}
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if loc == "" {
		return "", "", errors.New("missing release Location header")
	}
	baseURL, err := url.Parse(targetURL)
	if err != nil {
		return "", "", err
	}
	locURL, err := url.Parse(loc)
	if err != nil {
		return "", "", err
	}
	resolved := baseURL.ResolveReference(locURL)
	tag := extractTagFromReleaseURL(resolved.Path)
	if tag == "" {
		return "", "", errors.New("release redirect missing tag")
	}
	return tag, resolved.String(), nil
}

func extractTagFromReleaseURL(urlPath string) string {
	idx := strings.Index(urlPath, "/releases/tag/")
	if idx < 0 {
		return ""
	}
	rest := strings.Trim(urlPath[idx+len("/releases/tag/"):], "/")
	if rest == "" {
		return ""
	}
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		return rest[:slash]
	}
	return rest
}

func (u *UpdateChecker) fetchRawVersion(ctx context.Context, rawURL string) (string, error) {
	body, status, err := u.doGET(ctx, rawURL, false)
	if err != nil {
		return "", fmt.Errorf("raw version failed: %w", err)
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("raw version HTTP %d", status)
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "", nil
	}
	if strings.HasPrefix(text, "{") {
		var pkg struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(body, &pkg); err != nil {
			return "", errors.New("invalid raw version JSON")
		}
		return strings.TrimSpace(pkg.Version), nil
	}
	if strings.HasPrefix(text, "<") {
		return "", errors.New("unexpected HTML in raw version response")
	}
	if line, _, ok := strings.Cut(text, "\n"); ok {
		text = strings.TrimSpace(line)
	}
	return text, nil
}

type commitHeadInfo struct {
	sha     string
	date    string
	message string
}

func (u *UpdateChecker) fetchBranchHead(ctx context.Context, apiBase, repo, branch string) (commitHeadInfo, error) {
	apiURL := apiBase + "/repos/" + strings.Trim(repo, "/") + "/commits/" + url.PathEscape(branch)
	body, status, err := u.doGET(ctx, apiURL, true)
	if err != nil {
		return commitHeadInfo{}, fmt.Errorf("branch HEAD failed: %w", err)
	}
	if status < 200 || status >= 300 {
		return commitHeadInfo{}, fmt.Errorf("branch HEAD HTTP %d", status)
	}
	var payload struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message   string `json:"message"`
			Committer struct {
				Date string `json:"date"`
			} `json:"committer"`
			Author struct {
				Date string `json:"date"`
			} `json:"author"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return commitHeadInfo{}, errors.New("invalid commit API JSON")
	}
	date := strings.TrimSpace(payload.Commit.Committer.Date)
	if date == "" {
		date = strings.TrimSpace(payload.Commit.Author.Date)
	}
	return commitHeadInfo{
		sha:     strings.TrimSpace(payload.SHA),
		date:    date,
		message: conciseFirstLine(payload.Commit.Message),
	}, nil
}

func (u *UpdateChecker) doGET(ctx context.Context, targetURL string, githubAPI bool) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "unified2api-update-checker")
	if githubAPI {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	resp, err := u.client.Do(req)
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

func conciseFirstLine(msg string) string {
	line := strings.TrimSpace(strings.ReplaceAll(msg, "\r\n", "\n"))
	if first, _, ok := strings.Cut(line, "\n"); ok {
		line = strings.TrimSpace(first)
	}
	runes := []rune(line)
	if len(runes) > maxCommitMessageRunes {
		return string(runes[:maxCommitMessageRunes-3]) + "..."
	}
	return line
}

func shortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func sameCommitPrefix(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) >= 7 && strings.HasPrefix(b, a) {
		return true
	}
	if len(b) >= 7 && strings.HasPrefix(a, b) {
		return true
	}
	return false
}

func isUpdateAvailable(meta UpstreamRepoMeta, item UpstreamRepoUpdateItem) bool {
	if item.LatestVersion != "" && meta.EmbeddedVersion != "" {
		if compareVersionText(item.LatestVersion, meta.EmbeddedVersion) > 0 {
			return true
		}
	}
	if item.LatestCommit != "" && meta.EmbeddedCommit != "" && !sameCommitPrefix(meta.EmbeddedCommit, item.LatestCommit) {
		return true
	}
	if strings.TrimSpace(meta.ForkRepo) != "" && item.ForkLatestCommit != "" && meta.EmbeddedForkCommit != "" && !sameCommitPrefix(meta.EmbeddedForkCommit, item.ForkLatestCommit) {
		return true
	}
	return false
}

func compareVersionText(candidate, baseline string) int {
	cNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(candidate), "v"), "V")
	bNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(baseline), "v"), "V")
	if strings.EqualFold(cNorm, bNorm) {
		return 0
	}
	cParts, cOK := parseSemverTuple(cNorm)
	bParts, bOK := parseSemverTuple(bNorm)
	if cOK && bOK {
		for i := range 3 {
			if cParts[i] > bParts[i] {
				return 1
			}
			if cParts[i] < bParts[i] {
				return -1
			}
		}
		return 0
	}
	if cNorm != "" && bNorm != "" && !strings.EqualFold(cNorm, bNorm) {
		return 1
	}
	return 0
}

func parseSemverTuple(v string) ([3]int, bool) {
	core := v
	if idx := strings.IndexAny(core, "-+"); idx >= 0 {
		core = core[:idx]
	}
	segments := strings.Split(core, ".")
	if len(segments) < 2 || len(segments) > 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, seg := range segments {
		n, err := strconv.Atoi(seg)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func cloneUpdatesSnapshot(s UpstreamUpdatesSnapshot) UpstreamUpdatesSnapshot {
	s.Items = slices.Clone(s.Items)
	for i := range s.Items {
		if len(s.Items[i].Assets) > 0 {
			s.Items[i].Assets = slices.Clone(s.Items[i].Assets)
		}
	}
	return s
}
