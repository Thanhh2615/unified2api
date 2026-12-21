package app

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultRateLimitCooldown = time.Minute
	creditCooldownMin        = 10 * time.Minute
	forbiddenCooldown        = time.Minute
	authTransientCooldown    = 30 * time.Second
	serverTransientCooldown  = 15 * time.Second
	maxRateLimitCooldown     = 24 * time.Hour
	authErrorThreshold       = 3
)

// Account is one upstream Command Code credential plus its ephemeral health state.
type Account struct {
	ID      string
	Name    string
	APIKey  string
	Enabled bool
	Errors  atomic.Int64

	mu               sync.Mutex
	lastError        string
	lastErrorAt      time.Time
	lastUsedAt       time.Time
	rateLimitedUntil time.Time
	modelCooldowns   map[string]time.Time
	authFailures     atomic.Int64
	pauseBelow       float64
	paused           bool
	lastRemaining    *float64
	zdr              string
	moatCredits      string
	onCooldown       func(accountID string, until time.Time)
}

func newAccount(name, apiKey string, enabled bool, pauseBelow float64) *Account {
	return &Account{
		ID:         accountID(apiKey),
		Name:       name,
		APIKey:     apiKey,
		Enabled:    enabled,
		pauseBelow: pauseBelow,
	}
}

func accountID(apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return "a" + hex.EncodeToString(sum[:4])
}

func (a *Account) MaskedKey() string {
	a.mu.Lock()
	key := a.APIKey
	a.mu.Unlock()
	if len(key) > 12 {
		return key[:6] + "..." + key[len(key)-4:]
	}
	return strings.Repeat("*", len(key))
}

func (a *Account) KeyValue() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.APIKey
}

func (a *Account) NameValue() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Name
}

func (a *Account) IDValue() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ID
}

func (a *Account) IsEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Enabled
}

func (a *Account) RateLimited(now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return now.Before(a.rateLimitedUntil)
}

func (a *Account) Paused() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paused
}

func (a *Account) ZDRMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.zdr == "" {
		return ZDRInherit
	}
	return a.zdr
}

func (a *Account) SetZDRMode(mode string) {
	norm, ok := normalizeZDRMode(mode)
	if !ok {
		norm = ZDRInherit
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if norm == ZDRInherit {
		a.zdr = ""
	} else {
		a.zdr = norm
	}
}

func (a *Account) MoatCreditsMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.moatCredits == "" {
		return MoatCreditsInherit
	}
	return a.moatCredits
}

func (a *Account) SetMoatCreditsMode(mode string) {
	norm, ok := normalizeMoatCreditsMode(mode)
	if !ok {
		norm = MoatCreditsInherit
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if norm == MoatCreditsInherit {
		a.moatCredits = ""
	} else {
		a.moatCredits = norm
	}
}

func (a *Account) PauseThreshold() float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pauseBelow
}

func (a *Account) SetPauseThreshold(v float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pauseBelow = v
	a.applyPauseLocked()
}

func (a *Account) ApplyQuotaThreshold(remaining *float64) {
	if remaining == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	value := *remaining
	a.lastRemaining = &value
	a.applyPauseLocked()
}

func (a *Account) applyPauseLocked() {
	if a.pauseBelow <= 0 || a.lastRemaining == nil {
		a.paused = false
		return
	}
	a.paused = *a.lastRemaining <= a.pauseBelow
}

func (a *Account) RecordSuccess() {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastUsedAt = now
	a.lastError = ""
	a.lastErrorAt = time.Time{}
	a.authFailures.Store(0)
}

func (a *Account) setRateLimitUntilLocked(until time.Time) bool {
	if until.After(a.rateLimitedUntil) {
		a.rateLimitedUntil = until
		return true
	}
	return false
}

func (a *Account) RecordModelCooldown(model string, d time.Duration) {
	model = strings.TrimSpace(model)
	if model == "" || d <= 0 {
		return
	}
	until := time.Now().Add(d)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.modelCooldowns == nil {
		a.modelCooldowns = map[string]time.Time{}
	}
	if prev, ok := a.modelCooldowns[model]; !ok || until.After(prev) {
		a.modelCooldowns[model] = until
	}
}

func (a *Account) IsModelCooling(model string, now time.Time) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.modelCooldowns[model]
	if !ok {
		return false
	}
	if !until.After(now) {
		delete(a.modelCooldowns, model)
		return false
	}
	return true
}

func (a *Account) RecordFailure(err error) {
	now := time.Now()
	a.Errors.Add(1)

	a.mu.Lock()
	a.lastError = err.Error()
	a.lastErrorAt = now

	var changed bool
	var upstreamErr *upstreamAPIError
	if errors.As(err, &upstreamErr) {
		switch {
		case upstreamErr.Status == http.StatusTooManyRequests:
			changed = a.setRateLimitUntilLocked(now.Add(parseRetryAfterCooldown(upstreamErr.RetryAfter, now)))
		case upstreamErr.Status == http.StatusPaymentRequired || (upstreamErr.Status == http.StatusBadRequest && isAccountCreditOrPlanError(upstreamErr)):
			d := creditCooldownMin
			if parsed, ok := parseRetryAfterDuration(upstreamErr.RetryAfter, now); ok && parsed > d {
				d = parsed
			}
			if d > maxRateLimitCooldown {
				d = maxRateLimitCooldown
			}
			changed = a.setRateLimitUntilLocked(now.Add(d))
		case upstreamErr.Status == http.StatusForbidden:
			changed = a.setRateLimitUntilLocked(now.Add(forbiddenCooldown))
		case upstreamErr.Status == http.StatusUnauthorized:
			failures := a.authFailures.Add(1)
			if failures < authErrorThreshold {
				changed = a.setRateLimitUntilLocked(now.Add(authTransientCooldown))
			} else if !a.rateLimitedUntil.IsZero() {
				a.rateLimitedUntil = time.Time{}
				changed = true
			}
		case upstreamErr.Status == http.StatusRequestTimeout || upstreamErr.Status >= http.StatusInternalServerError:
			changed = a.setRateLimitUntilLocked(now.Add(serverTransientCooldown))
		}
	} else {
		changed = a.setRateLimitUntilLocked(now.Add(serverTransientCooldown))
	}
	hook := a.onCooldown
	id := a.ID
	until := a.rateLimitedUntil
	a.mu.Unlock()

	if changed && hook != nil {
		hook(id, until)
	}
}

func parseRetryAfterDuration(raw string, now time.Time) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if secs, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) && secs > 0 {
		if secs >= maxRateLimitCooldown.Seconds() {
			return maxRateLimitCooldown, true
		}
		d := time.Duration(secs * float64(time.Second))
		if d < time.Second {
			d = time.Second
		}
		if d > maxRateLimitCooldown {
			d = maxRateLimitCooldown
		}
		return d, true
	}
	if retryAt, err := http.ParseTime(raw); err == nil && retryAt.After(now) {
		if retryAt.After(now.Add(maxRateLimitCooldown)) {
			return maxRateLimitCooldown, true
		}
		d := retryAt.Sub(now)
		if d < time.Second {
			d = time.Second
		}
		return d, true
	}
	return 0, false
}

func parseRetryAfterCooldown(raw string, now time.Time) time.Duration {
	if d, ok := parseRetryAfterDuration(raw, now); ok {
		return d
	}
	return defaultRateLimitCooldown
}

// AccountView is the JSON projection of an account for the admin API.
type AccountView struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	KeyMasked         string     `json:"key_masked"`
	Enabled           bool       `json:"enabled"`
	RateLimited       bool       `json:"rate_limited"`
	Paused            bool       `json:"paused"`
	PauseBelowCredits float64    `json:"pause_below_credits"`
	ZDR               string     `json:"zdr"`
	MoatCredits       string     `json:"moat_credits"`
	Status            string     `json:"status"`
	Errors            int64      `json:"errors"`
	AuthFailures      int        `json:"auth_failures"`
	LastError         string     `json:"last_error,omitempty"`
	LastErrorAt       *time.Time `json:"last_error_at,omitempty"`
	LastUsedAt        *time.Time `json:"last_used_at,omitempty"`
	RateLimitedUntil  *time.Time `json:"rate_limited_until,omitempty"`
}

func (a *Account) View() AccountView {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()

	masked := strings.Repeat("*", len(a.APIKey))
	if len(a.APIKey) > 12 {
		masked = a.APIKey[:6] + "..." + a.APIKey[len(a.APIKey)-4:]
	}

	view := AccountView{
		ID:                a.ID,
		Name:              a.Name,
		KeyMasked:         masked,
		Enabled:           a.Enabled,
		Paused:            a.paused,
		PauseBelowCredits: a.pauseBelow,
		ZDR:               ZDRInherit,
		MoatCredits:       MoatCreditsInherit,
		Errors:            a.Errors.Load(),
		AuthFailures:      int(a.authFailures.Load()),
	}
	if a.zdr != "" {
		view.ZDR = a.zdr
	}
	if a.moatCredits != "" {
		view.MoatCredits = a.moatCredits
	}
	if a.lastError != "" {
		view.LastError = a.lastError
		lastErrorAt := a.lastErrorAt
		view.LastErrorAt = &lastErrorAt
	}
	if !a.lastUsedAt.IsZero() {
		lastUsedAt := a.lastUsedAt
		view.LastUsedAt = &lastUsedAt
	}
	if now.Before(a.rateLimitedUntil) {
		rateLimitedUntil := a.rateLimitedUntil
		view.RateLimitedUntil = &rateLimitedUntil
		view.RateLimited = true
	}
	switch {
	case !a.Enabled:
		view.Status = "disabled"
	case a.authFailures.Load() >= authErrorThreshold:
		view.Status = "auth_error"
	case now.Before(a.rateLimitedUntil):
		view.Status = "rate_limited"
	case a.paused:
		view.Status = "paused"
	default:
		view.Status = "ok"
	}
	return view
}

// AccountPool holds the configured upstream accounts and rotates between them.
type AccountPool struct {
	mu         sync.RWMutex
	accounts   []*Account
	cursor     atomic.Uint64
	onCooldown func(accountID string, until time.Time)
}

func (p *AccountPool) SetOnCooldownChange(fn func(accountID string, until time.Time)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onCooldown = fn
	for _, a := range p.accounts {
		a.mu.Lock()
		a.onCooldown = fn
		a.mu.Unlock()
	}
}

func (p *AccountPool) SnapshotCooldowns(now time.Time) map[string]time.Time {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out map[string]time.Time
	for _, a := range p.accounts {
		a.mu.Lock()
		until := a.rateLimitedUntil
		id := a.ID
		a.mu.Unlock()
		if until.After(now) {
			if out == nil {
				out = make(map[string]time.Time)
			}
			out[id] = until
		}
	}
	return out
}

func (p *AccountPool) RestoreCooldowns(cooldowns map[string]time.Time, now time.Time) {
	if len(cooldowns) == 0 {
		return
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, a := range p.accounts {
		a.mu.Lock()
		if until, ok := cooldowns[a.ID]; ok && until.After(now) {
			a.setRateLimitUntilLocked(until)
		}
		a.mu.Unlock()
	}
}

func NewAccountPool(list []AccountConfig) *AccountPool {
	pool := &AccountPool{}
	seen := make(map[string]bool, len(list))
	for _, ac := range list {
		key := strings.TrimSpace(ac.APIKey)
		if key == "" {
			continue
		}
		id := accountID(key)
		if seen[id] {
			continue
		}
		seen[id] = true
		acct := newAccount(ac.Name, key, ac.IsEnabled(), ac.PauseBelowCredits)
		acct.SetZDRMode(ac.ZDR)
		acct.SetMoatCreditsMode(ac.MoatCredits)
		pool.accounts = append(pool.accounts, acct)
	}
	return pool
}

// MatchesScope checks whether acct is permitted under scope using quotaLookup for plan matching.
func AccountMatchesScope(acct *Account, scope AccountScope, quotaLookup func(accountID string) *QuotaSnapshot) bool {
	if acct == nil {
		return false
	}
	switch scope.normalizedMode() {
	case "all":
		return true
	case "accounts":
		if len(scope.Accounts) == 0 {
			return false
		}
		id := acct.IDValue()
		name := acct.NameValue()
		for _, want := range scope.Accounts {
			w := strings.TrimSpace(want)
			if w == "" {
				continue
			}
			if strings.EqualFold(w, id) || strings.EqualFold(w, name) {
				return true
			}
		}
		return false
	case "plans":
		if len(scope.Plans) == 0 || quotaLookup == nil {
			return false
		}
		snap := quotaLookup(acct.IDValue())
		if snap == nil || snap.Plan == nil || strings.TrimSpace(snap.Plan.PlanID) == "" {
			return false
		}
		for _, wantPlan := range scope.Plans {
			if PlanMatchesScope(snap.Plan.PlanID, wantPlan) {
				return true
			}
		}
		return false
	default:
		// Unknown scope modes fail closed.
		return false
	}
}

func (p *AccountPool) Acquire() *Account {
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()

	n := len(p.accounts)
	if n == 0 {
		return nil
	}
	start := int((p.cursor.Add(1) - 1) % uint64(n))
	for i := 0; i < n; i++ {
		a := p.accounts[(start+i)%n]
		if !a.IsEnabled() || a.RateLimited(now) || a.Paused() || a.authFailures.Load() >= authErrorThreshold {
			continue
		}
		return a
	}
	return nil
}

func (p *AccountPool) AcquireOrder(sessionID string) []*Account {
	return p.AcquireOrderScoped(sessionID, AccountScope{}, nil)
}

func (p *AccountPool) AcquireOrderScoped(sessionID string, scope AccountScope, quotaLookup func(string) *QuotaSnapshot) []*Account {
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()

	n := len(p.accounts)
	if n == 0 {
		return nil
	}
	var start int
	if sessionID != "" {
		sum := sha256.Sum256([]byte(sessionID))
		start = int(binary.BigEndian.Uint64(sum[:8]) % uint64(n))
	} else {
		start = int((p.cursor.Add(1) - 1) % uint64(n))
	}
	out := make([]*Account, 0, n)
	for i := 0; i < n; i++ {
		a := p.accounts[(start+i)%n]
		if !a.IsEnabled() || a.RateLimited(now) || a.Paused() || a.authFailures.Load() >= authErrorThreshold {
			continue
		}
		if quotaLookup != nil {
			if snap := quotaLookup(a.IDValue()); snap != nil {
				if blocked, _ := snap.BlockedAt(now); blocked {
					continue
				}
			}
		}
		if !AccountMatchesScope(a, scope, quotaLookup) {
			continue
		}
		out = append(out, a)
	}
	return out
}

func (p *AccountPool) Len() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.accounts)
}

func (p *AccountPool) List() []*Account {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]*Account(nil), p.accounts...)
}

func (p *AccountPool) EnabledAccountsScoped(scope AccountScope, quotaLookup func(string) *QuotaSnapshot) []*Account {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]*Account, 0, len(p.accounts))
	for _, a := range p.accounts {
		if a.IsEnabled() && AccountMatchesScope(a, scope, quotaLookup) {
			out = append(out, a)
		}
	}
	return out
}

func (p *AccountPool) EnabledCount() int {
	return p.EnabledCountScoped(AccountScope{}, nil)
}

func (p *AccountPool) EnabledCountScoped(scope AccountScope, quotaLookup func(string) *QuotaSnapshot) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	n := 0
	for _, a := range p.accounts {
		if a.IsEnabled() && AccountMatchesScope(a, scope, quotaLookup) {
			n++
		}
	}
	return n
}

func (p *AccountPool) Primary() *Account {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, a := range p.accounts {
		if a.IsEnabled() {
			return a
		}
	}
	if len(p.accounts) > 0 {
		return p.accounts[0]
	}
	return nil
}

func (p *AccountPool) Get(id string) *Account {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, a := range p.accounts {
		if a.IDValue() == id {
			return a
		}
	}
	return nil
}

var errDuplicateAccount = errors.New("an account with this key already exists")

func (p *AccountPool) Add(name, apiKey string, enabled bool) (*Account, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, fmt.Errorf("api_key is required")
	}
	id := accountID(apiKey)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, existing := range p.accounts {
		if existing.IDValue() == id {
			return nil, errDuplicateAccount
		}
	}
	account := newAccount(name, apiKey, enabled, 0)
	account.onCooldown = p.onCooldown
	p.accounts = append(p.accounts, account)
	return account, nil
}

func (p *AccountPool) Remove(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, a := range p.accounts {
		if a.IDValue() == id {
			p.accounts = append(p.accounts[:i], p.accounts[i+1:]...)
			return true
		}
	}
	return false
}

func (p *AccountPool) SetEnabled(id string, enabled bool) bool {
	a := p.Get(id)
	if a == nil {
		return false
	}
	a.mu.Lock()
	a.Enabled = enabled
	a.mu.Unlock()
	return true
}

func (p *AccountPool) SetPauseBelowCredits(id string, v float64) bool {
	a := p.Get(id)
	if a == nil {
		return false
	}
	a.SetPauseThreshold(v)
	return true
}

func (p *AccountPool) SetZDR(id, mode string) bool {
	a := p.Get(id)
	if a == nil {
		return false
	}
	a.SetZDRMode(mode)
	return true
}

func (p *AccountPool) SetMoatCredits(id, mode string) bool {
	a := p.Get(id)
	if a == nil {
		return false
	}
	a.SetMoatCreditsMode(mode)
	return true
}

func (p *AccountPool) PausedCount() int {
	return p.PausedCountScoped(AccountScope{}, nil)
}

func (p *AccountPool) PausedCountScoped(scope AccountScope, quotaLookup func(string) *QuotaSnapshot) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	n := 0
	for _, a := range p.accounts {
		if a.IsEnabled() && a.Paused() && AccountMatchesScope(a, scope, quotaLookup) {
			n++
		}
	}
	return n
}

func (p *AccountPool) AuthErrorCountScoped(scope AccountScope, quotaLookup func(string) *QuotaSnapshot) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	n := 0
	for _, a := range p.accounts {
		if a.IsEnabled() && a.authFailures.Load() >= authErrorThreshold && AccountMatchesScope(a, scope, quotaLookup) {
			n++
		}
	}
	return n
}

func (p *AccountPool) Rename(id, name string) bool {
	a := p.Get(id)
	if a == nil {
		return false
	}
	a.mu.Lock()
	a.Name = name
	a.mu.Unlock()
	return true
}

func (p *AccountPool) SetKey(id, newKey string) (string, error) {
	newKey = strings.TrimSpace(newKey)
	if newKey == "" {
		return "", fmt.Errorf("api_key cannot be empty")
	}
	newID := accountID(newKey)

	p.mu.Lock()
	var a *Account
	for _, cand := range p.accounts {
		if cand.IDValue() == id {
			a = cand
			break
		}
	}
	if a == nil {
		p.mu.Unlock()
		return "", fmt.Errorf("account not found")
	}
	for _, other := range p.accounts {
		if other != a && other.IDValue() == newID {
			p.mu.Unlock()
			return "", errDuplicateAccount
		}
	}
	a.mu.Lock()
	a.APIKey = newKey
	a.ID = newID
	a.authFailures.Store(0)
	a.rateLimitedUntil = time.Time{}
	a.paused = false
	a.lastRemaining = nil
	a.lastError = ""
	a.lastErrorAt = time.Time{}
	a.mu.Unlock()
	hook := p.onCooldown
	p.mu.Unlock()
	if hook != nil {
		hook(id, time.Time{})
		if newID != id {
			hook(newID, time.Time{})
		}
	}
	return newID, nil
}

func (p *AccountPool) EarliestRateLimitWait(now time.Time) time.Duration {
	return p.EarliestRateLimitWaitScoped(now, AccountScope{}, nil)
}

func (p *AccountPool) EarliestRateLimitWaitScoped(now time.Time, scope AccountScope, quotaLookup func(string) *QuotaSnapshot) time.Duration {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var earliest time.Time
	for _, a := range p.accounts {
		if !a.IsEnabled() || a.Paused() || a.authFailures.Load() >= authErrorThreshold || !AccountMatchesScope(a, scope, quotaLookup) {
			continue
		}
		a.mu.Lock()
		until := a.rateLimitedUntil
		a.mu.Unlock()
		if !until.After(now) {
			until = time.Time{}
		}
		if quotaLookup != nil {
			if snap := quotaLookup(a.IDValue()); snap != nil {
				if blocked, resetAt := snap.BlockedAt(now); blocked {
					if resetAt.IsZero() {
						// Indefinitely quota-blocked without a known reset time; cannot estimate unlock.
						continue
					}
					if resetAt.After(until) {
						until = resetAt
					}
				}
			}
		}
		if until.After(now) && (earliest.IsZero() || until.Before(earliest)) {
			earliest = until
		}
	}
	if earliest.IsZero() {
		return 0
	}
	return earliest.Sub(now)
}

func (p *AccountPool) Views() []AccountView {
	p.mu.RLock()
	defer p.mu.RUnlock()
	views := make([]AccountView, 0, len(p.accounts))
	for _, a := range p.accounts {
		views = append(views, a.View())
	}
	return views
}

// PoolStats summarizes account health states across the pool.
type PoolStats struct {
	Total       int `json:"total"`
	Enabled     int `json:"enabled"`
	Active      int `json:"active"`
	RateLimited int `json:"rate_limited"`
	Paused      int `json:"paused"`
	AuthError   int `json:"auth_error"`
}

func (p *AccountPool) DetailedStats() PoolStats {
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	var s PoolStats
	s.Total = len(p.accounts)
	for _, a := range p.accounts {
		if !a.IsEnabled() {
			continue
		}
		s.Enabled++
		rl := a.RateLimited(now)
		authErr := a.authFailures.Load() >= authErrorThreshold
		paused := a.Paused()
		if rl {
			s.RateLimited++
		}
		if authErr {
			s.AuthError++
		}
		if paused {
			s.Paused++
		}
		if !rl && !authErr && !paused {
			s.Active++
		}
	}
	return s
}

func (p *AccountPool) Stats() (total, enabled, rateLimited int) {
	st := p.DetailedStats()
	return st.Total, st.Enabled, st.RateLimited
}

func (p *AccountPool) Secrets() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, 0, len(p.accounts))
	for _, a := range p.accounts {
		if key := strings.TrimSpace(a.KeyValue()); key != "" {
			out = append(out, key)
		}
	}
	return out
}

func (p *AccountPool) Config() []AccountConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	list := make([]AccountConfig, 0, len(p.accounts))
	for _, a := range p.accounts {
		enabled := a.IsEnabled()
		zdr := a.ZDRMode()
		if zdr == ZDRInherit {
			zdr = ""
		}
		moatCredits := a.MoatCreditsMode()
		if moatCredits == MoatCreditsInherit {
			moatCredits = ""
		}
		list = append(list, AccountConfig{
			Name:              a.NameValue(),
			APIKey:            a.KeyValue(),
			Enabled:           &enabled,
			PauseBelowCredits: a.PauseThreshold(),
			ZDR:               zdr,
			MoatCredits:       moatCredits,
		})
	}
	return list
}
