package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var ErrNotFound = errors.New("record not found")

// Repository persists ChatGPT accounts and import sources in <DataDir>/chatgpt/chatgpt.db.
type Repository struct {
	db    *gorm.DB
	sqlDB *sql.DB
	path  string

	rrMu       sync.Mutex
	cursor     uint64
	cooldownMu sync.Mutex
	cooldowns  map[string]time.Time
}

func OpenRepository(dataDir string) (*Repository, error) {
	dir := filepath.Join(strings.TrimSpace(dataDir), "chatgpt")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create chatgpt data dir: %w", err)
	}
	dbPath := filepath.Join(dir, "chatgpt.db")
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("open chatgpt sqlite: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("unwrap chatgpt sql.DB: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	if err := db.AutoMigrate(&Account{}, &ImportSource{}); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("migrate chatgpt sqlite: %w", err)
	}
	repo := &Repository{db: db, sqlDB: sqlDB, path: dbPath, cooldowns: map[string]time.Time{}}
	if _, err := repo.RecoverLegacyRateLimitedAccounts(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("recover legacy rate_limited chatgpt accounts: %w", err)
	}
	repo.seedActiveCooldowns(context.Background())
	return repo, nil
}

// RecoverLegacyRateLimitedAccounts migrates rows stuck with persisted
// status='rate_limited' back to status='active' (preserving enabled) so runtime
// cooldowns own temporary throttling cleanly across restarts.
func (r *Repository) RecoverLegacyRateLimitedAccounts(ctx context.Context) (int64, error) {
	res := r.db.WithContext(ctx).Model(&Account{}).
		Where("status = ?", StatusRateLimited).
		Updates(map[string]any{
			"status":     StatusActive,
			"updated_at": time.Now().UTC(),
		})
	return res.RowsAffected, res.Error
}

func (r *Repository) seedActiveCooldowns(ctx context.Context) {
	list, err := r.ListAccounts(ctx)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	r.cooldownMu.Lock()
	defer r.cooldownMu.Unlock()
	if r.cooldowns == nil {
		r.cooldowns = map[string]time.Time{}
	}
	for _, a := range list {
		if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
			r.cooldowns[a.ID] = a.CooldownUntil.UTC()
		}
	}
}

func (r *Repository) Path() string { return r.path }

func (r *Repository) Close() error {
	if r == nil || r.sqlDB == nil {
		return nil
	}
	// Checkpoint WAL before closing so Windows temp dir cleanup succeeds immediately.
	_, _ = r.sqlDB.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return r.sqlDB.Close()
}

func DeriveAccountID(email string) string {
	sum := sha256.Sum256([]byte("chatgpt|" + strings.ToLower(strings.TrimSpace(email))))
	return "cgpt_" + hex.EncodeToString(sum[:8])
}

func (r *Repository) ListAccounts(ctx context.Context) ([]Account, error) {
	var list []Account
	if err := r.db.WithContext(ctx).Order("created_at ASC, id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

func (r *Repository) GetAccount(ctx context.Context, id string) (Account, error) {
	var acct Account
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&acct).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Account{}, ErrNotFound
	}
	return acct, err
}

func (r *Repository) GetAccountByEmail(ctx context.Context, email string) (Account, error) {
	var acct Account
	err := r.db.WithContext(ctx).Where("LOWER(email) = ?", strings.ToLower(strings.TrimSpace(email))).First(&acct).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Account{}, ErrNotFound
	}
	return acct, err
}

func (r *Repository) UpsertAccount(ctx context.Context, incoming Account) (Account, bool, error) {
	incoming.Email = strings.ToLower(strings.TrimSpace(incoming.Email))
	if incoming.Email == "" {
		return Account{}, false, errors.New("account email is required")
	}
	if incoming.ID == "" {
		incoming.ID = DeriveAccountID(incoming.Email)
	}
	if incoming.Name == "" {
		incoming.Name = incoming.Email
	}
	if incoming.Plan == "" {
		incoming.Plan = "free"
	}
	if incoming.Status == "" {
		incoming.Status = StatusActive
	}
	now := time.Now().UTC()

	existing, err := r.GetAccountByEmail(ctx, incoming.Email)
	if err == nil {
		merged := existing
		if incoming.AccessToken != "" {
			merged.AccessToken = incoming.AccessToken
		}
		if incoming.RefreshToken != "" {
			merged.RefreshToken = incoming.RefreshToken
		}
		if incoming.IDToken != "" {
			merged.IDToken = incoming.IDToken
		}
		if incoming.UserID != "" {
			merged.UserID = incoming.UserID
		}
		if incoming.AccountID != "" {
			merged.AccountID = incoming.AccountID
		}
		if incoming.Plan != "" && !shouldPreserveExistingPlan(existing.Plan, incoming) {
			merged.Plan = incoming.Plan
		}
		if incoming.Name != "" {
			merged.Name = incoming.Name
		}
		if incoming.Proxy != "" {
			merged.Proxy = incoming.Proxy
		}
		if incoming.ExpiresAt > 0 {
			merged.ExpiresAt = incoming.ExpiresAt
		}
		merged.Status = StatusActive
		merged.Enabled = true
		merged.LastError = ""
		merged.FailCount = 0
		merged.UpdatedAt = now
		if err := r.db.WithContext(ctx).Save(&merged).Error; err != nil {
			return Account{}, true, err
		}
		return merged, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Account{}, false, err
	}

	incoming.Enabled = true
	incoming.CreatedAt = now
	incoming.UpdatedAt = now
	if err := r.db.WithContext(ctx).Create(&incoming).Error; err != nil {
		return Account{}, false, err
	}
	return incoming, false, nil
}

func shouldPreserveExistingPlan(existingPlan string, incoming Account) bool {
	existing := strings.ToLower(strings.TrimSpace(existingPlan))
	incomingPlan := strings.ToLower(strings.TrimSpace(incoming.Plan))
	if existing == "" || existing == "free" || incomingPlan != "free" {
		return false
	}
	claims := DecodeJWTClaims(incoming.AccessToken)
	if len(claims) == 0 {
		return true
	}
	auth, _ := claims["https://api.openai.com/auth"].(map[string]any)
	claimed, _ := auth["chatgpt_plan_type"].(string)
	return strings.TrimSpace(claimed) == ""
}

func (r *Repository) UpdateAccountFields(ctx context.Context, id string, fields map[string]any) (Account, error) {
	fields["updated_at"] = time.Now().UTC()
	res := r.db.WithContext(ctx).Model(&Account{}).Where("id = ?", id).Updates(fields)
	if res.Error != nil {
		return Account{}, res.Error
	}
	if res.RowsAffected == 0 {
		return Account{}, ErrNotFound
	}
	return r.GetAccount(ctx, id)
}

func (r *Repository) DeleteAccount(ctx context.Context, id string) error {
	res := r.db.WithContext(ctx).Where("id = ?", id).Delete(&Account{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// ReplaceAccountTokenIfMatches writes refreshed credentials only when the stored
// access token still equals oldAccessToken, preventing stale refreshes from
// overwriting newer imports or concurrent refreshes.
func (r *Repository) ReplaceAccountTokenIfMatches(ctx context.Context, id string, oldAccessToken string, item Account) (Account, bool, error) {
	existing, err := r.GetAccount(ctx, id)
	if err != nil {
		return Account{}, false, err
	}
	now := time.Now().UTC()
	values := map[string]any{
		"access_token":    item.AccessToken,
		"refresh_token":   item.RefreshToken,
		"id_token":        item.IDToken,
		"plan":            item.Plan,
		"user_id":         item.UserID,
		"account_id":      item.AccountID,
		"expires_at":      item.ExpiresAt,
		"last_refresh_at": item.LastRefreshAt,
		"last_error":      "",
		"updated_at":      now,
	}
	if existing.Status != StatusDisabled && existing.Enabled {
		values["status"] = StatusActive
		values["fail_count"] = 0
	}
	res := r.db.WithContext(ctx).Model(&Account{}).
		Where("id = ? AND access_token = ?", id, oldAccessToken).
		Updates(values)
	if res.Error != nil {
		return Account{}, false, res.Error
	}
	current, err := r.GetAccount(ctx, id)
	if err != nil {
		return Account{}, false, err
	}
	return current, res.RowsAffected > 0, nil
}

// MarkInvalidIfTokenMatches marks an account as errored only when the failed
// token is still the stored token and the account is not disabled.
func (r *Repository) MarkInvalidIfTokenMatches(ctx context.Context, id string, failedToken string, reason string) (bool, error) {
	values := map[string]any{
		"status":     StatusError,
		"last_error": reason,
		"updated_at": time.Now().UTC(),
	}
	res := r.db.WithContext(ctx).Model(&Account{}).
		Where("id = ? AND access_token = ? AND status <> ?", id, failedToken, StatusDisabled).
		Updates(values)
	return res.RowsAffected > 0, res.Error
}

// DeleteAccountIfTokenMatches deletes an invalid account only when its stored
// access token still matches the token that failed authentication.
func (r *Repository) DeleteAccountIfTokenMatches(ctx context.Context, id string, failedToken string) (bool, error) {
	res := r.db.WithContext(ctx).
		Where("id = ? AND access_token = ? AND status <> ?", id, failedToken, StatusDisabled).
		Delete(&Account{})
	return res.RowsAffected > 0, res.Error
}

func (r *Repository) UpdateAccountPlanIfTokenMatches(ctx context.Context, id string, accessToken string, plan string, accountID string) (bool, error) {
	plan = strings.ToLower(strings.TrimSpace(plan))
	if plan == "" {
		return false, nil
	}
	values := map[string]any{
		"plan":       plan,
		"updated_at": time.Now().UTC(),
	}
	if trimmed := strings.TrimSpace(accountID); trimmed != "" {
		values["account_id"] = trimmed
	}
	res := r.db.WithContext(ctx).Model(&Account{}).
		Where("id = ? AND access_token = ? AND status <> ?", id, accessToken, StatusDisabled).
		Updates(values)
	return res.RowsAffected > 0, res.Error
}

func tokenExpiresWithin(token string, window time.Duration) bool {
	claims := DecodeJWTClaims(token)
	exp, _ := claims["exp"].(float64)
	return exp > 0 && time.Until(time.Unix(int64(exp), 0)) <= window
}

// BindAccountsProxyBatch atomically updates the per-account proxy URL on multiple accounts.
func (r *Repository) BindAccountsProxyBatch(ctx context.Context, updates map[string]string) error {
	if len(updates) == 0 {
		return nil
	}
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for acctID, proxyURL := range updates {
			res := tx.Model(&Account{}).Where("id = ?", acctID).Updates(map[string]any{
				"proxy":      strings.TrimSpace(proxyURL),
				"updated_at": now,
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return fmt.Errorf("%w: %s", ErrNotFound, acctID)
			}
		}
		return nil
	})
}

func (r *Repository) AccountProxyCountsByURL(ctx context.Context) map[string]int {
	out := make(map[string]int)
	list, err := r.ListAccounts(ctx)
	if err != nil {
		return out
	}
	for _, a := range list {
		if px := strings.TrimSpace(a.Proxy); px != "" {
			out[px]++
		}
	}
	return out
}

func (r *Repository) AccountProxyURLMap(ctx context.Context) map[string]string {
	out := make(map[string]string)
	list, err := r.ListAccounts(ctx)
	if err != nil {
		return out
	}
	for _, a := range list {
		out[a.ID] = strings.TrimSpace(a.Proxy)
	}
	return out
}

func (r *Repository) AccountLabels(ctx context.Context) map[string]string {
	out := make(map[string]string)
	list, err := r.ListAccounts(ctx)
	if err != nil {
		return out
	}
	for _, a := range list {
		label := strings.TrimSpace(a.Email)
		if label == "" {
			label = strings.TrimSpace(a.Name)
		}
		if label == "" {
			label = a.ID
		}
		out[a.ID] = label
	}
	return out
}

func (r *Repository) SetCooldown(ctx context.Context, id string, until time.Time, reason string) error {
	if id == "" || until.IsZero() {
		return nil
	}
	target := until.UTC()
	r.cooldownMu.Lock()
	cur, hasCur := r.cooldowns[id]
	r.cooldownMu.Unlock()

	if hasCur && !target.After(cur) {
		return nil
	}

	now := time.Now().UTC()
	updates := map[string]any{
		"cooldown_until":  target,
		"cooldown_reason": truncateRunes(strings.TrimSpace(reason), 240),
		"updated_at":      now,
	}
	if err := r.db.WithContext(ctx).Model(&Account{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return err
	}

	r.cooldownMu.Lock()
	if r.cooldowns == nil {
		r.cooldowns = map[string]time.Time{}
	}
	if latest, ok := r.cooldowns[id]; !ok || target.After(latest) {
		r.cooldowns[id] = target
	}
	r.cooldownMu.Unlock()
	return nil
}

func (r *Repository) MarkCooldown(id string, until time.Time) {
	_ = r.SetCooldown(context.Background(), id, until, "")
}

func (r *Repository) ClearCooldown(id string) {
	_ = r.ClearCooldownCtx(context.Background(), id)
}

func (r *Repository) ClearCooldownCtx(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	if err := r.db.WithContext(ctx).Model(&Account{}).Where("id = ?", id).Updates(map[string]any{
		"cooldown_until":  nil,
		"cooldown_reason": "",
		"updated_at":      time.Now().UTC(),
	}).Error; err != nil {
		return err
	}
	r.cooldownMu.Lock()
	delete(r.cooldowns, id)
	r.cooldownMu.Unlock()
	return nil
}

func (r *Repository) CooldownUntilFor(id string, now time.Time) (time.Time, bool) {
	if id == "" {
		return time.Time{}, false
	}
	r.cooldownMu.Lock()
	defer r.cooldownMu.Unlock()
	until, ok := r.cooldowns[id]
	if !ok {
		return time.Time{}, false
	}
	if !until.After(now) {
		delete(r.cooldowns, id)
		return time.Time{}, false
	}
	return until, true
}

func (r *Repository) IsCooling(id string, now time.Time) bool {
	_, cooling := r.CooldownUntilFor(id, now)
	return cooling
}

func (r *Repository) RecordUsage(ctx context.Context, id string, promptTok, compTok int64) {
	_ = r.ClearCooldownCtx(ctx, id)
	now := time.Now().UTC()
	_ = r.db.WithContext(ctx).Model(&Account{}).Where("id = ?", id).Updates(map[string]any{
		"total_requests":  gorm.Expr("total_requests + 1"),
		"prompt_tokens":   gorm.Expr("prompt_tokens + ?", promptTok),
		"comp_tokens":     gorm.Expr("comp_tokens + ?", compTok),
		"fail_count":      0,
		"last_error":      "",
		"status":          StatusActive,
		"cooldown_until":  nil,
		"cooldown_reason": "",
		"last_used_at":    now,
		"updated_at":      now,
	}).Error
}

func (r *Repository) RecordFailure(ctx context.Context, id string, status string, errMsg string) {
	now := time.Now().UTC()
	updates := map[string]any{
		"fail_count": gorm.Expr("fail_count + 1"),
		"last_error": errMsg,
		"updated_at": now,
	}
	if status != "" {
		updates["status"] = status
	}
	_ = r.db.WithContext(ctx).Model(&Account{}).Where("id = ?", id).Updates(updates).Error
}

type AccountSelectReason int

const (
	AccountSelectOK AccountSelectReason = iota
	AccountSelectNoneAuthorized
	AccountSelectAllCooling
)

func (r *Repository) NextActiveAccountDetailed(
	ctx context.Context,
	scope AccountScope,
	excludedIDs map[string]bool,
	allowedPlans map[string]bool,
) (Account, AccountSelectReason, time.Duration, error) {
	all, err := r.ListAccounts(ctx)
	if err != nil {
		return Account{}, AccountSelectNoneAuthorized, 0, err
	}
	if len(all) == 0 {
		return Account{}, AccountSelectNoneAuthorized, 0, ErrNotFound
	}
	now := time.Now().UTC()
	r.rrMu.Lock()
	start := int(r.cursor % uint64(len(all)))
	r.cursor++
	r.rrMu.Unlock()

	coolingMatches := 0
	var minRetryWait time.Duration
	for offset := 0; offset < len(all); offset++ {
		a := all[(start+offset)%len(all)]
		if !a.Enabled || a.Status == StatusDisabled || a.Status == StatusError {
			continue
		}
		if excludedIDs[a.ID] {
			continue
		}
		if !scope.Allows(a) {
			continue
		}
		if len(allowedPlans) > 0 && !allowedPlans[strings.ToLower(a.Plan)] {
			continue
		}
		if until, cooling := r.CooldownUntilFor(a.ID, now); cooling {
			coolingMatches++
			wait := until.Sub(now)
			if wait < time.Second {
				wait = time.Second
			}
			if minRetryWait == 0 || wait < minRetryWait {
				minRetryWait = wait
			}
			continue
		}
		return a, AccountSelectOK, 0, nil
	}
	if coolingMatches > 0 {
		return Account{}, AccountSelectAllCooling, minRetryWait, ErrNotFound
	}
	return Account{}, AccountSelectNoneAuthorized, 0, ErrNotFound
}

func (r *Repository) NextActiveAccount(ctx context.Context, scope AccountScope, excludedIDs map[string]bool, allowedPlans map[string]bool) (Account, error) {
	acct, _, _, err := r.NextActiveAccountDetailed(ctx, scope, excludedIDs, allowedPlans)
	return acct, err
}

func (r *Repository) Stats(ctx context.Context) (PoolStats, int64, int64, int64) {
	stats := PoolStats{ByPlan: map[string]int{}}
	all, err := r.ListAccounts(ctx)
	if err != nil {
		return stats, 0, 0, 0
	}
	now := time.Now().UTC()
	var reqs, promptTok, compTok int64
	for _, a := range all {
		stats.Total++
		if a.Enabled {
			stats.Enabled++
		}
		cooling := r.IsCooling(a.ID, now) || (a.CooldownUntil != nil && a.CooldownUntil.After(now))
		if cooling && a.Enabled && a.Status != StatusDisabled && a.Status != StatusError {
			stats.RateLimited++
		} else {
			switch a.EffectiveStatus(now) {
			case StatusActive:
				if a.Enabled {
					stats.Active++
				}
			case StatusRateLimited:
				stats.RateLimited++
			case StatusError:
				stats.ErrorCount++
			}
		}
		plan := a.Plan
		if plan == "" {
			plan = "free"
		}
		stats.ByPlan[plan]++
		reqs += a.TotalRequests
		promptTok += a.PromptTokens
		compTok += a.CompTokens
	}
	return stats, reqs, promptTok, compTok
}

func (r *Repository) AllSecrets(ctx context.Context) []string {
	var out []string
	accounts, err := r.ListAccounts(ctx)
	if err == nil {
		for _, a := range accounts {
			if a.AccessToken != "" {
				out = append(out, a.AccessToken)
			}
			if a.RefreshToken != "" {
				out = append(out, a.RefreshToken)
			}
			if a.IDToken != "" {
				out = append(out, a.IDToken)
			}
			out = append(out, ExtractProxySecrets(a.Proxy)...)
		}
	}
	sources, err := r.ListSources(ctx)
	if err == nil {
		for _, s := range sources {
			if s.SecretKey != "" {
				out = append(out, s.SecretKey)
			}
			if s.APIKey != "" {
				out = append(out, s.APIKey)
			}
			if s.Password != "" {
				out = append(out, s.Password)
			}
		}
	}
	return out
}

// ImportSource CRUD

func (r *Repository) ListSources(ctx context.Context) ([]ImportSource, error) {
	var list []ImportSource
	if err := r.db.WithContext(ctx).Order("created_at ASC, id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

func (r *Repository) GetSource(ctx context.Context, id string) (ImportSource, error) {
	var src ImportSource
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&src).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ImportSource{}, ErrNotFound
	}
	return src, err
}

func (r *Repository) SaveSource(ctx context.Context, src ImportSource) (ImportSource, error) {
	now := time.Now().UTC()
	src.BaseURL = strings.TrimRight(strings.TrimSpace(src.BaseURL), "/")
	src.Kind = strings.ToLower(strings.TrimSpace(src.Kind))
	if src.Kind != SourceKindCPA && src.Kind != SourceKindSub2API {
		return ImportSource{}, fmt.Errorf("unsupported source kind %q", src.Kind)
	}
	if src.BaseURL == "" {
		return ImportSource{}, errors.New("source base_url is required")
	}
	if src.ID == "" {
		sum := sha256.Sum256([]byte(src.Kind + "|" + src.BaseURL + "|" + now.Format(time.RFC3339Nano)))
		src.ID = "src_" + hex.EncodeToString(sum[:8])
		src.CreatedAt = now
	}
	src.UpdatedAt = now
	if err := r.db.WithContext(ctx).Save(&src).Error; err != nil {
		return ImportSource{}, err
	}
	return src, nil
}

func (r *Repository) DeleteSource(ctx context.Context, id string) error {
	res := r.db.WithContext(ctx).Where("id = ?", id).Delete(&ImportSource{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
