package repository

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Account 是一条账号记录。
type Account struct {
	ID               uint              `json:"-" gorm:"primaryKey"`
	Email            string            `json:"email" gorm:"uniqueIndex;not null"`
	OrgUUID          string            `json:"org_uuid" gorm:"column:org_uuid"`
	ProxyID          string            `json:"proxy_id" gorm:"column:proxy_id;not null;default:''"`
	Cookies          map[string]string `json:"-" gorm:"serializer:json"`
	Status           string            `json:"status,omitempty"`
	SubscriptionPlan string            `json:"subscription_plan"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
	Usage            *AccountUsage     `json:"usage" gorm:"serializer:json;type:text"`
	UsageUpdatedAt   *time.Time        `json:"usage_updated_at"`
	Models           []AccountModel    `json:"models" gorm:"serializer:json;type:text"`
	ModelsUpdatedAt  *time.Time        `json:"models_updated_at"`
}

type AccountModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Thinking      bool   `json:"thinking"`
	ContextWindow int    `json:"context_window"`
}

// AccountUsage 保存最近一次对话返回的额度窗口。
type AccountUsage struct {
	Windows map[string]UsageWindow `json:"windows"`
}

type UsageWindow struct {
	Status      string  `json:"status"`
	ResetsAt    int64   `json:"resets_at"`
	Utilization float64 `json:"utilization"`
}

var accountCache struct {
	mu      sync.RWMutex
	db      *gorm.DB
	valid   bool
	items   []Account
	byEmail map[string]int
}

// InvalidateAccountCache clears the in-memory account cache so the next read
// reloads fresh state from SQLite.
func InvalidateAccountCache() {
	accountCache.mu.Lock()
	accountCache.db = nil
	accountCache.valid = false
	accountCache.items = nil
	accountCache.byEmail = nil
	accountCache.mu.Unlock()
}

// ReloadAccounts forces an immediate reload of the in-memory account cache from SQLite.
func ReloadAccounts() []Account {
	currentDB := db
	accountCache.mu.Lock()
	defer accountCache.mu.Unlock()
	return reloadAccountCacheLocked(currentDB)
}

func reloadAccountCacheLocked(currentDB *gorm.DB) []Account {
	if currentDB == nil {
		accountCache.db = nil
		accountCache.valid = false
		accountCache.items = nil
		accountCache.byEmail = nil
		return []Account{}
	}
	var out []Account
	if err := currentDB.Order("id ASC").Find(&out).Error; err != nil {
		accountCache.db = nil
		accountCache.valid = false
		accountCache.items = nil
		accountCache.byEmail = nil
		return []Account{}
	}
	byEmail := make(map[string]int, len(out))
	for i := range out {
		byEmail[out[i].Email] = i
	}
	accountCache.db = currentDB
	accountCache.items = out
	accountCache.byEmail = byEmail
	accountCache.valid = true
	if len(out) == 0 {
		return []Account{}
	}
	return slices.Clone(out)
}

func ensureAccountCacheLoaded(currentDB *gorm.DB) {
	accountCache.mu.RLock()
	ok := currentDB != nil && accountCache.valid && accountCache.db == currentDB
	accountCache.mu.RUnlock()
	if ok {
		return
	}
	accountCache.mu.Lock()
	if !(currentDB != nil && accountCache.valid && accountCache.db == currentDB) {
		reloadAccountCacheLocked(currentDB)
	}
	accountCache.mu.Unlock()
}

func cloneAccount(a Account) Account {
	if a.Cookies != nil {
		a.Cookies = maps.Clone(a.Cookies)
	}
	if a.Models != nil {
		a.Models = slices.Clone(a.Models)
	}
	if a.Usage != nil {
		usageCopy := *a.Usage
		if a.Usage.Windows != nil {
			usageCopy.Windows = maps.Clone(a.Usage.Windows)
		}
		a.Usage = &usageCopy
	}
	return a
}

// LoadAccounts 读取全部账号（优先命中 RWMutex 内存缓存，写操作与 InitDB 时失效）。
func LoadAccounts() []Account {
	currentDB := db
	if currentDB == nil {
		return []Account{}
	}
	accountCache.mu.RLock()
	if accountCache.valid && accountCache.db == currentDB {
		out := slices.Clone(accountCache.items)
		accountCache.mu.RUnlock()
		if out == nil {
			return []Account{}
		}
		return out
	}
	accountCache.mu.RUnlock()

	accountCache.mu.Lock()
	defer accountCache.mu.Unlock()
	if accountCache.valid && accountCache.db == currentDB {
		out := slices.Clone(accountCache.items)
		if out == nil {
			return []Account{}
		}
		return out
	}
	return reloadAccountCacheLocked(currentDB)
}

// AccountByEmail 按邮箱取账号（返回隔离副本，避免调用方修改污染缓存）。
func AccountByEmail(email string) *Account {
	currentDB := db
	if email == "" || currentDB == nil {
		return nil
	}
	ensureAccountCacheLoaded(currentDB)
	accountCache.mu.RLock()
	defer accountCache.mu.RUnlock()
	if !accountCache.valid || accountCache.db != currentDB {
		return nil
	}
	idx, ok := accountCache.byEmail[email]
	if !ok || idx < 0 || idx >= len(accountCache.items) {
		return nil
	}
	copied := cloneAccount(accountCache.items[idx])
	return &copied
}

// UpsertAccount 写入或更新账号。
func UpsertAccount(a *Account) error {
	if db == nil {
		return errors.New("claude database is not initialized")
	}
	err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "email"}},
		DoUpdates: clause.AssignmentColumns([]string{"org_uuid", "cookies", "status", "subscription_plan", "updated_at", "models", "models_updated_at"}),
	}).Create(a).Error
	if err == nil {
		InvalidateAccountCache()
	}
	return err
}

// UpdateAccount 修改指定账号。
func UpdateAccount(email string, mutate func(*Account)) bool {
	if db == nil {
		return false
	}
	a := AccountByEmail(email)
	if a == nil {
		return false
	}
	mutate(a)
	if db.Omit("Usage", "UsageUpdatedAt").Save(a).Error != nil {
		return false
	}
	InvalidateAccountCache()
	return true
}

// UpdateAccountUsage 只更新额度，避免与账号刷新互相覆盖。
func UpdateAccountUsage(email string, usage *AccountUsage, capturedAt time.Time) error {
	if db == nil {
		return errors.New("claude database is not initialized")
	}
	res := db.Model(&Account{}).
		Where("email = ? AND (usage_updated_at IS NULL OR usage_updated_at < ?)", email, capturedAt).
		Select("Usage", "UsageUpdatedAt").
		UpdateColumns(&Account{Usage: usage, UsageUpdatedAt: &capturedAt})
	if res.Error == nil && res.RowsAffected > 0 {
		InvalidateAccountCache()
	}
	return res.Error
}

// DeleteAccount 删除账号。
func DeleteAccount(email string) int {
	if db == nil {
		return 0
	}
	res := db.Where("email = ?", email).Delete(&Account{})
	if res.Error != nil {
		return 0
	}
	if res.RowsAffected > 0 {
		InvalidateAccountCache()
	}
	return int(res.RowsAffected)
}

// DeleteAccountsByStatus 按状态删除账号。
func DeleteAccountsByStatus(statuses []string) []string {
	if db == nil {
		return []string{}
	}
	removed := make([]string, 0)
	for _, a := range LoadAccounts() {
		for _, s := range statuses {
			if a.Status == s {
				if db.Where("email = ?", a.Email).Delete(&Account{}).Error == nil {
					removed = append(removed, a.Email)
				}
				break
			}
		}
	}
	if len(removed) > 0 {
		InvalidateAccountCache()
	}
	return removed
}

// UpdateAccountProxy updates proxy_id for a single Claude account identified by email.
func UpdateAccountProxy(email, proxyID string) (bool, error) {
	if db == nil {
		return false, errors.New("claude database is not initialized")
	}
	email = strings.TrimSpace(email)
	if email == "" {
		return false, errors.New("email is required")
	}
	res := db.Model(&Account{}).
		Where("email = ?", email).
		Update("proxy_id", strings.TrimSpace(proxyID))
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected > 0 {
		InvalidateAccountCache()
	}
	return res.RowsAffected > 0, nil
}

// UpdateAccountsProxyBatch atomically updates proxy_id for multiple accounts in one SQLite transaction.
func UpdateAccountsProxyBatch(updates map[string]string) error {
	if len(updates) == 0 {
		return nil
	}
	if db == nil {
		return errors.New("claude database is not initialized")
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		for rawEmail, rawProxyID := range updates {
			email := strings.TrimSpace(rawEmail)
			if email == "" {
				continue
			}
			if err := tx.Model(&Account{}).
				Where("email = ?", email).
				Update("proxy_id", strings.TrimSpace(rawProxyID)).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		InvalidateAccountCache()
	}
	return err
}

// AccountProxyCounts returns the count of accounts currently bound to each non-empty proxy_id.
func AccountProxyCounts() map[string]int {
	counts := make(map[string]int)
	if db == nil {
		return counts
	}
	for _, acct := range LoadAccounts() {
		if id := strings.TrimSpace(acct.ProxyID); id != "" {
			counts[id]++
		}
	}
	return counts
}
