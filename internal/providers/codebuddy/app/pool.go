package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"unified2api/internal/security"
)

var errDuplicateAccount = errors.New("account credential already exists")

const (
	maxLogRingEntries  = 200
	maxStickySessions  = 512
	stickySessionTTL   = 30 * time.Minute
)

type stickyBinding struct {
	accountID string
	expiresAt time.Time
}

// LogRing stores bounded recent diagnostic logs for the admin console.
type LogRing struct {
	mu      sync.Mutex
	entries []LogEntry
}

func NewLogRing() *LogRing {
	return &LogRing{entries: make([]LogEntry, 0, maxLogRingEntries)}
}

func normalizeCodeBuddyLogLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error", "err":
		return "error"
	case "warn", "warning":
		return "warn"
	default:
		return "info"
	}
}

func (r *LogRing) Add(level, msg string) {
	if r == nil {
		return
	}
	cleaned := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(security.ScrubURLCredentials(msg)))
	if cleaned == "" {
		return
	}
	lvl := normalizeCodeBuddyLogLevel(level)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entries) >= maxLogRingEntries {
		copy(r.entries, r.entries[1:])
		r.entries = r.entries[:maxLogRingEntries-1]
	}
	r.entries = append(r.entries, LogEntry{
		Time:    time.Now().UTC(),
		Level:   lvl,
		Message: cleaned,
	})
}

func (r *LogRing) Snapshot() []LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]LogEntry, len(r.entries))
	copy(out, r.entries)
	return out
}

// AccountPool manages CodeBuddy credentials with sticky conversation affinity,
// round-robin selection, region matching, scope filtering, cooldown tracking, and secret extraction.
type AccountPool struct {
	mu            sync.RWMutex
	accounts      []*Account
	byID          map[string]*Account
	cursor        uint64
	ring          *LogRing
	sessionSticky map[string]stickyBinding
}

// SetLogRing wires the runtime log ring so pool cooldowns and failures emit structured logs.
func (p *AccountPool) SetLogRing(ring *LogRing) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.ring = ring
	p.mu.Unlock()
}

func NewAccountPool(initial []Account) *AccountPool {
	p := &AccountPool{
		accounts:      make([]*Account, 0, len(initial)),
		byID:          make(map[string]*Account, len(initial)),
		sessionSticky: make(map[string]stickyBinding),
	}
	for _, a := range initial {
		cp := normalizeAccount(a)
		if cp.ID == "" {
			cp.ID = deriveAccountID(cp)
		}
		if _, exists := p.byID[cp.ID]; exists {
			continue
		}
		p.accounts = append(p.accounts, &cp)
		p.byID[cp.ID] = &cp
	}
	return p
}

func normalizeAccount(a Account) Account {
	a.Region = DetectRegion(a.Domain, a.AccessToken, a.Region)
	if a.AuthKind == "" {
		if strings.HasPrefix(strings.TrimSpace(a.APIKey), "ck_") {
			a.AuthKind = AuthKindAPIKey
		} else {
			a.AuthKind = AuthKindOAuth
		}
	}
	a.AccessToken = strings.TrimSpace(a.AccessToken)
	a.RefreshToken = strings.TrimSpace(a.RefreshToken)
	a.APIKey = strings.TrimSpace(a.APIKey)
	a.Name = strings.TrimSpace(a.Name)
	a.Proxy = NormalizeProxyURL(a.Proxy)
	if a.Domain == "" {
		a.Domain = AccountDomain(a)
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = a.CreatedAt
	}
	return a
}

func deriveAccountID(a Account) string {
	seed := a.Region + "|" + a.AuthKind + "|"
	switch {
	case a.AuthKind == AuthKindAPIKey && a.APIKey != "":
		seed += a.APIKey
	case a.UserID != "":
		seed += a.UserID + "|" + a.Domain
	case a.Email != "":
		seed += strings.ToLower(a.Email) + "|" + a.Domain
	case a.AccessToken != "":
		seed += a.AccessToken
	default:
		seed += randomHex(12)
	}
	sum := sha256.Sum256([]byte(seed))
	return "cb_" + hex.EncodeToString(sum[:8])
}

func MaskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "***"
	}
	if len(s) <= 10 {
		return s[:2] + "..." + s[len(s)-2:]
	}
	return s[:6] + "..." + s[len(s)-4:]
}

func accountStatus(a *Account, now time.Time) string {
	if !a.Enabled {
		return "disabled"
	}
	if IsAccountRestrictedError(0, a.LastError) {
		return "restricted"
	}
	if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
		return "cooldown"
	}
	if a.FailCount >= 3 && strings.Contains(strings.ToLower(a.LastError), "401") {
		return "auth_error"
	}
	return "active"
}

func toAccountView(a *Account, now time.Time) AccountView {
	cred := a.AccessToken
	if a.AuthKind == AuthKindAPIKey {
		cred = a.APIKey
	}
	proxyMasked := ""
	if strings.TrimSpace(a.Proxy) != "" {
		proxyMasked = security.RedactURL(a.Proxy)
	}
	v := AccountView{
		ID:               a.ID,
		Name:             a.Name,
		Enabled:          a.Enabled,
		Status:           accountStatus(a, now),
		Region:           a.Region,
		AuthKind:         a.AuthKind,
		CredentialMasked: MaskSecret(cred),
		HasRefreshToken:  a.RefreshToken != "",
		ExpiresAt:        a.ExpiresAt,
		UserID:           a.UserID,
		Email:            a.Email,
		Domain:           a.Domain,
		EnterpriseID:     a.EnterpriseID,
		TenantID:         a.TenantID,
		Proxy:            proxyMasked,
		CreatedAt:        a.CreatedAt,
		UpdatedAt:        a.UpdatedAt,
		LastError:        a.LastError,
		FailCount:        a.FailCount,
		TotalRequests:    a.TotalRequests,
		PromptTokens:     a.PromptTokens,
		CompletionTokens: a.CompletionTokens,
	}
	if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
		t := *a.CooldownUntil
		v.CooldownUntil = &t
	}
	if a.Quota != nil {
		q := *a.Quota
		v.Quota = &q
	}
	if a.Checkin != nil {
		c := *a.Checkin
		v.Checkin = &c
	}
	return v
}

func (p *AccountPool) Len() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.accounts)
}

func (p *AccountPool) SnapshotAccounts() []Account {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]Account, 0, len(p.accounts))
	for _, a := range p.accounts {
		cp := *a
		out = append(out, cp)
	}
	return out
}

func (p *AccountPool) Views() []AccountView {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now().UTC()
	out := make([]AccountView, 0, len(p.accounts))
	for _, a := range p.accounts {
		out = append(out, toAccountView(a, now))
	}
	return out
}

func (p *AccountPool) DetailedStats() PoolStats {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now().UTC()
	var s PoolStats
	s.Total = len(p.accounts)
	for _, a := range p.accounts {
		if a.Region == RegionCN {
			s.CNCount++
		} else {
			s.IntlCount++
		}
		if a.Enabled {
			s.Enabled++
		}
		switch accountStatus(a, now) {
		case "active":
			s.Active++
		case "cooldown":
			s.RateLimited++
		case "restricted":
			s.Restricted++
		case "auth_error":
			s.AuthError++
		}
	}
	return s
}

func (p *AccountPool) Get(id string) (Account, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	a, ok := p.byID[id]
	if !ok {
		return Account{}, false
	}
	return *a, true
}

// Upsert inserts a new account or updates tokens/metadata when the same credential ID exists.
func (p *AccountPool) Upsert(a Account, allowUpdate bool) (Account, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	norm := normalizeAccount(a)
	if norm.AuthKind == AuthKindAPIKey && norm.APIKey == "" {
		return Account{}, false, errors.New("api_key is required")
	}
	if norm.AuthKind == AuthKindOAuth && norm.AccessToken == "" && norm.RefreshToken == "" {
		return Account{}, false, errors.New("access_token or refresh_token is required")
	}
	if norm.ID == "" {
		norm.ID = deriveAccountID(norm)
	}
	if norm.Name == "" {
		if norm.Email != "" {
			norm.Name = norm.Email
		} else if norm.UserID != "" {
			norm.Name = norm.UserID
		} else {
			norm.Name = fmt.Sprintf("codebuddy-%s-%d", norm.Region, len(p.accounts)+1)
		}
	}
	if existing, ok := p.byID[norm.ID]; ok {
		if !allowUpdate {
			return Account{}, false, errDuplicateAccount
		}
		if norm.AccessToken != "" {
			existing.AccessToken = norm.AccessToken
		}
		if norm.RefreshToken != "" {
			existing.RefreshToken = norm.RefreshToken
		}
		if norm.APIKey != "" {
			existing.APIKey = norm.APIKey
		}
		if norm.ExpiresAt > 0 {
			existing.ExpiresAt = norm.ExpiresAt
		}
		if norm.Email != "" {
			existing.Email = norm.Email
		}
		if norm.UserID != "" {
			existing.UserID = norm.UserID
		}
		if norm.Domain != "" {
			existing.Domain = norm.Domain
		}
		if norm.EnterpriseID != "" {
			existing.EnterpriseID = norm.EnterpriseID
		}
		if norm.TenantID != "" {
			existing.TenantID = norm.TenantID
		}
		if norm.Name != "" {
			existing.Name = norm.Name
		}
		if norm.Proxy != "" {
			existing.Proxy = norm.Proxy
		}
		existing.Region = norm.Region
		existing.LastError = ""
		existing.FailCount = 0
		existing.CooldownUntil = nil
		existing.UpdatedAt = time.Now().UTC()
		return *existing, true, nil
	}
	cp := norm
	p.accounts = append(p.accounts, &cp)
	p.byID[cp.ID] = &cp
	return cp, false, nil
}

func (p *AccountPool) Remove(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.byID[id]; !ok {
		return false
	}
	delete(p.byID, id)
	for i, a := range p.accounts {
		if a.ID == id {
			p.accounts = append(p.accounts[:i], p.accounts[i+1:]...)
			break
		}
	}
	return true
}

func (p *AccountPool) RemoveIfRefreshToken(id, refreshToken string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	account, ok := p.byID[id]
	if !ok || account.AuthKind != AuthKindOAuth || account.RefreshToken != refreshToken {
		return false
	}
	delete(p.byID, id)
	for i, item := range p.accounts {
		if item.ID == id {
			p.accounts = append(p.accounts[:i], p.accounts[i+1:]...)
			break
		}
	}
	return true
}

func (p *AccountPool) RemoveIfCredentialMatches(id string, tested Account) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	account, ok := p.byID[id]
	if !ok || account.AuthKind != tested.AuthKind || account.APIKey != tested.APIKey || account.AccessToken != tested.AccessToken || account.RefreshToken != tested.RefreshToken {
		return false
	}
	delete(p.byID, id)
	for i, item := range p.accounts {
		if item.ID == id {
			p.accounts = append(p.accounts[:i], p.accounts[i+1:]...)
			break
		}
	}
	return true
}

func (p *AccountPool) ApplyRefreshedAccount(expected, refreshed Account) (Account, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	current, ok := p.byID[expected.ID]
	if !ok || current.AuthKind != expected.AuthKind {
		return Account{}, false
	}
	if current.AccessToken == refreshed.AccessToken && current.RefreshToken == refreshed.RefreshToken {
		return *current, true
	}
	if current.AccessToken != expected.AccessToken || current.RefreshToken != expected.RefreshToken {
		return Account{}, false
	}
	current.AccessToken = refreshed.AccessToken
	current.RefreshToken = refreshed.RefreshToken
	current.ExpiresAt = refreshed.ExpiresAt
	current.Domain = refreshed.Domain
	current.UpdatedAt = time.Now().UTC()
	return *current, true
}

func (p *AccountPool) Update(id string, fn func(a *Account)) (Account, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.byID[id]
	if !ok {
		return Account{}, false
	}
	fn(a)
	a.UpdatedAt = time.Now().UTC()
	return *a, true
}

// MatchScope reports whether an account satisfies Hub API key provider_scopes (fail-closed).
func MatchScope(a Account, scope AccountScope) bool {
	if scope.PinnedID != "" && a.ID != scope.PinnedID {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(scope.Mode))
	switch mode {
	case "", "all":
		if len(scope.Accounts) > 0 && !matchCodeBuddyAccountList(a, scope.Accounts) {
			return false
		}
		if len(scope.Plans) > 0 && !matchCodeBuddyPlanList(a, scope.Plans) {
			return false
		}
		return true
	case "accounts":
		return matchCodeBuddyAccountList(a, scope.Accounts)
	case "plans":
		return matchCodeBuddyPlanList(a, scope.Plans)
	default:
		return false
	}
}

func matchCodeBuddyAccountList(a Account, accounts []string) bool {
	if len(accounts) == 0 {
		return false
	}
	for _, target := range accounts {
		t := strings.TrimSpace(target)
		if t == "" {
			continue
		}
		if strings.EqualFold(a.ID, t) || strings.EqualFold(a.Name, t) || strings.EqualFold(a.Email, t) {
			return true
		}
	}
	return false
}

func matchCodeBuddyPlanList(a Account, plans []string) bool {
	if len(plans) == 0 {
		return false
	}
	for _, plan := range plans {
		pl := strings.ToLower(strings.TrimSpace(plan))
		if pl == "" {
			continue
		}
		if pl == a.Region || pl == a.AuthKind || (a.Quota != nil && strings.EqualFold(a.Quota.Plan, pl)) {
			return true
		}
	}
	return false
}

// PickCandidates returns ordered eligible accounts for a request, filtering by
// region preference (if specified), scope, enabled state, and cooldown.
func (p *AccountPool) PickCandidates(preferredRegion string, scope AccountScope) []Account {
	return p.PickCandidatesForSession(preferredRegion, scope, "")
}

// PickCandidatesForSession behaves like PickCandidates while keeping multi-turn
// conversations sticky to the previously used healthy account when sessionKey is set.
func (p *AccountPool) PickCandidatesForSession(preferredRegion string, scope AccountScope, sessionKey string) []Account {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.accounts)
	if n == 0 {
		return nil
	}
	now := time.Now().UTC()

	stickyKey := strings.TrimSpace(sessionKey)
	stickyID := ""
	if stickyKey != "" && len(p.sessionSticky) > 0 {
		if b, ok := p.sessionSticky[stickyKey]; ok {
			if b.expiresAt.After(now) {
				if acct, exists := p.byID[b.accountID]; exists && acct.Enabled && MatchScope(*acct, scope) &&
					(acct.CooldownUntil == nil || !acct.CooldownUntil.After(now)) &&
					(preferredRegion == "" || acct.Region == preferredRegion) {
					stickyID = b.accountID
				}
			} else {
				delete(p.sessionSticky, stickyKey)
			}
		}
	}

	start := int(p.cursor % uint64(n))
	if stickyID == "" {
		p.cursor++
	}

	var stickyAcct []Account
	var preferred, fallback []Account
	for offset := 0; offset < n; offset++ {
		a := p.accounts[(start+offset)%n]
		if !a.Enabled {
			continue
		}
		if !MatchScope(*a, scope) {
			continue
		}
		if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
			continue
		}
		if stickyID != "" && a.ID == stickyID {
			stickyAcct = append(stickyAcct, *a)
			continue
		}
		if preferredRegion == "" || a.Region == preferredRegion {
			preferred = append(preferred, *a)
		} else {
			fallback = append(fallback, *a)
		}
	}
	out := make([]Account, 0, len(stickyAcct)+len(preferred)+len(fallback))
	out = append(out, stickyAcct...)
	if len(preferred) > 0 {
		out = append(out, preferred...)
		out = append(out, fallback...)
		return out
	}
	out = append(out, fallback...)
	return out
}

// BindSession pins an inbound conversation/session key to an account ID with bounded TTL.
func (p *AccountPool) BindSession(sessionKey, accountID string) {
	key := strings.TrimSpace(sessionKey)
	id := strings.TrimSpace(accountID)
	if key == "" || id == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sessionSticky == nil {
		p.sessionSticky = make(map[string]stickyBinding)
	}
	now := time.Now().UTC()
	if len(p.sessionSticky) >= maxStickySessions {
		for k, b := range p.sessionSticky {
			if !b.expiresAt.After(now) {
				delete(p.sessionSticky, k)
			}
		}
		if len(p.sessionSticky) >= maxStickySessions {
			// Evict oldest entry to stay strictly bounded.
			var oldestKey string
			var oldestExp time.Time
			for k, b := range p.sessionSticky {
				if oldestKey == "" || b.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = b.expiresAt
				}
			}
			if oldestKey != "" {
				delete(p.sessionSticky, oldestKey)
			}
		}
	}
	p.sessionSticky[key] = stickyBinding{
		accountID: id,
		expiresAt: now.Add(stickySessionTTL),
	}
}

func (p *AccountPool) clearStickyForAccountLocked(accountID string) {
	if len(p.sessionSticky) == 0 || accountID == "" {
		return
	}
	for k, b := range p.sessionSticky {
		if b.accountID == accountID {
			delete(p.sessionSticky, k)
		}
	}
}

// ShortestCooldownRemaining returns the shortest remaining cooldown among enabled
// accounts matching scope, or 0 if any matching account is immediately available
// or none are enabled for scope.
func (p *AccountPool) ShortestCooldownRemaining(scope AccountScope) time.Duration {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now().UTC()
	var shortest time.Duration
	for _, a := range p.accounts {
		if !a.Enabled || !MatchScope(*a, scope) {
			continue
		}
		if a.CooldownUntil == nil || !a.CooldownUntil.After(now) {
			return 0
		}
		rem := a.CooldownUntil.Sub(now)
		if shortest == 0 || rem < shortest {
			shortest = rem
		}
	}
	return shortest
}

func progressiveServerCooldown(failCount int) time.Duration {
	switch {
	case failCount <= 1:
		return 2 * time.Second
	case failCount == 2:
		return 5 * time.Second
	case failCount == 3:
		return 15 * time.Second
	default:
		return 30 * time.Second
	}
}

func (p *AccountPool) RecordSuccess(id string, promptTokens, completionTokens int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.byID[id]
	if !ok {
		return
	}
	a.TotalRequests++
	a.PromptTokens += promptTokens
	a.CompletionTokens += completionTokens
	a.FailCount = 0
	a.LastError = ""
	a.CooldownUntil = nil
	a.UpdatedAt = time.Now().UTC()
}

func isCodeBuddyAccountQuotaOrRegionError(statusCode int, errMsg string) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusNotFound {
		return false
	}
	lower := strings.ToLower(errMsg)
	for _, marker := range []string{
		"insufficient credit",
		"insufficient balance",
		"out of credit",
		"quota exceeded",
		"credit exhausted",
		"not available in your country",
		"not available in your region",
		"not supported in your region",
		"region not supported",
		"unsupported region",
		"region mismatch",
		"region_restricted",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (p *AccountPool) RecordFailure(id string, statusCode int, errMsg string, retryAfter time.Duration) {
	errMsg = security.ScrubURLCredentials(errMsg)
	p.mu.Lock()
	a, ok := p.byID[id]
	if !ok {
		p.mu.Unlock()
		return
	}
	restricted := IsAccountRestrictedError(statusCode, errMsg)
	quotaOrRegion := isCodeBuddyAccountQuotaOrRegionError(statusCode, errMsg)
	a.FailCount++
	a.LastError = truncateStr(errMsg, 300)
	var dur time.Duration
	if restricted || statusCode == http.StatusTooManyRequests || statusCode >= 500 ||
		statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden ||
		statusCode == http.StatusPaymentRequired || statusCode == http.StatusRequestTimeout ||
		retryAfter > 0 || quotaOrRegion {
		dur = retryAfter
		if dur <= 0 {
			switch {
			case restricted:
				dur = restrictedAccountCooldown
			case statusCode == http.StatusTooManyRequests:
				dur = 60 * time.Second
			case statusCode == http.StatusUnauthorized:
				dur = 5 * time.Minute
			case statusCode == http.StatusForbidden:
				dur = 5 * time.Minute
			case statusCode == http.StatusPaymentRequired:
				dur = 30 * time.Minute
			case statusCode == http.StatusRequestTimeout:
				dur = 15 * time.Second
			case quotaOrRegion && statusCode == http.StatusNotFound:
				dur = 2 * time.Minute
			case quotaOrRegion:
				dur = 10 * time.Minute
			default:
				dur = progressiveServerCooldown(a.FailCount)
			}
		}
		until := time.Now().UTC().Add(dur)
		a.CooldownUntil = &until
		p.clearStickyForAccountLocked(id)
	}
	a.UpdatedAt = time.Now().UTC()
	ring := p.ring
	acctLabel := firstNonEmpty(strings.TrimSpace(a.Name), strings.TrimSpace(a.Email), strings.TrimSpace(a.ID))
	failCount := a.FailCount
	trimmedErr := truncateStr(errMsg, 160)
	p.mu.Unlock()

	if ring == nil {
		return
	}
	if dur > 0 {
		lvl := "error"
		if statusCode == http.StatusTooManyRequests {
			lvl = "warn"
		}
		ring.Add(lvl, fmt.Sprintf("[CodeBuddy] Cooldown applied | Account = %s | Status = %d | Cooldown = %s | FailCount = %d | Error = %s",
			acctLabel, statusCode, dur, failCount, trimmedErr))
		return
	}
	if statusCode > 0 {
		ring.Add("error", fmt.Sprintf("[CodeBuddy] Account failure recorded | Account = %s | Status = %d | FailCount = %d | Error = %s",
			acctLabel, statusCode, failCount, trimmedErr))
	}
}

// ParseRetryAfter extracts a Retry-After duration from HTTP response headers.
func ParseRetryAfter(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	val := strings.TrimSpace(h.Get("Retry-After"))
	if val == "" {
		return 0
	}
	if secs, err := strconv.Atoi(val); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(val); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// Secrets returns all raw bearer/refresh/API-key secrets for Hub log redaction.
func (p *AccountPool) Secrets() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, 0, len(p.accounts)*2)
	for _, a := range p.accounts {
		if a.AccessToken != "" {
			out = append(out, a.AccessToken)
		}
		if a.RefreshToken != "" {
			out = append(out, a.RefreshToken)
		}
		if a.APIKey != "" {
			out = append(out, a.APIKey)
		}
		out = append(out, extractProxySecrets(a.Proxy)...)
	}
	return out
}

// BindProxyBatch updates per-account proxy URLs atomically in memory.
func (p *AccountPool) BindProxyBatch(updates map[string]string) int {
	if len(updates) == 0 {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().UTC()
	changed := 0
	for id, rawURL := range updates {
		a, ok := p.byID[id]
		if !ok {
			continue
		}
		a.Proxy = NormalizeProxyURL(rawURL)
		a.UpdatedAt = now
		changed++
	}
	return changed
}

// ProxyCountsByURL returns assigned account counts keyed by unredacted proxy URL.
func (p *AccountPool) ProxyCountsByURL() map[string]int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]int)
	for _, a := range p.accounts {
		if px := strings.TrimSpace(a.Proxy); px != "" {
			out[px]++
		}
	}
	return out
}

// ProxyURLMap returns account_id -> bound unredacted proxy URL.
func (p *AccountPool) ProxyURLMap() map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]string, len(p.accounts))
	for _, a := range p.accounts {
		out[a.ID] = strings.TrimSpace(a.Proxy)
	}
	return out
}

// Labels returns account_id -> display label for Hub batch proxy targeting.
func (p *AccountPool) Labels() map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]string, len(p.accounts))
	for _, a := range p.accounts {
		label := strings.TrimSpace(a.Name)
		if label == "" {
			label = strings.TrimSpace(a.Email)
		}
		if label == "" {
			label = strings.TrimSpace(a.UserID)
		}
		if label == "" {
			label = a.ID
		}
		out[a.ID] = label
	}
	return out
}

// NormalizeProxyURL strips shared-pool markers and ensures a proxy scheme prefix.
func NormalizeProxyURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if len(v) >= 5 && strings.EqualFold(v[:5], "pool+") {
		v = strings.TrimSpace(v[5:])
	}
	if len(v) >= 5 && strings.EqualFold(v[len(v)-5:], "#pool") {
		v = strings.TrimSpace(v[:len(v)-5])
	}
	if v == "" {
		return ""
	}
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	return v
}

// IsMaskedProxyPlaceholder reports whether raw holds an already-redacted credential marker.
func IsMaskedProxyPlaceholder(raw string) bool {
	lower := strings.ToLower(NormalizeProxyURL(raw))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "://***@") ||
		strings.Contains(lower, "://***:") ||
		strings.Contains(lower, "://%2a%2a%2a@") ||
		strings.Contains(lower, "://%2a%2a%2a:") ||
		strings.Contains(lower, "[redacted]@") ||
		strings.Contains(lower, "[redacted]:")
}

func truncateStr(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
