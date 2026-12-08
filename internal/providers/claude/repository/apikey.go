package repository

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
)

const (
	ScopeAll      = "all"
	ScopeAccounts = "accounts"
	ScopePlans    = "plans"
)

// APIKey 是访问密钥。
type APIKey struct {
	ID            int64    `json:"id" gorm:"primaryKey"`
	Key           string   `json:"key" gorm:"uniqueIndex;not null;column:key"`
	Name          string   `json:"name" gorm:"not null;default:''"`
	Enabled       bool     `json:"enabled" gorm:"not null;default:true"`
	ScopeType     string   `json:"scope_type" gorm:"not null;default:'all'"`
	ScopeAccounts []string `json:"scope_accounts" gorm:"serializer:json;type:text"`
	ScopePlans    []string `json:"scope_plans" gorm:"serializer:json;type:text"`
	CreatedAt     string   `json:"created_at" gorm:"not null;default:''"`
	KeyRef        string   `json:"-" gorm:"-"`
}

func normalizeKeyRecord(k *APIKey) {
	if k == nil {
		return
	}
	if k.ScopeType == "" {
		k.ScopeType = ScopeAll
	}
	if k.ScopeAccounts == nil {
		k.ScopeAccounts = []string{}
	}
	if k.ScopePlans == nil {
		k.ScopePlans = []string{}
	}
}

func cleanStringList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// NormalizeAPIKeyScope validates and normalizes an API key scope configuration.
func NormalizeAPIKeyScope(scopeType string, accounts, plans []string) (string, []string, []string, error) {
	st := strings.ToLower(strings.TrimSpace(scopeType))
	if st == "" {
		st = ScopeAll
	}
	switch st {
	case ScopeAll:
		return ScopeAll, []string{}, []string{}, nil
	case ScopeAccounts:
		clean := cleanStringList(accounts)
		if len(clean) == 0 {
			return "", nil, nil, errors.New("accounts scope requires at least one account")
		}
		return ScopeAccounts, clean, []string{}, nil
	case ScopePlans:
		clean := cleanStringList(plans)
		if len(clean) == 0 {
			return "", nil, nil, errors.New("plans scope requires at least one subscription plan")
		}
		return ScopePlans, []string{}, clean, nil
	default:
		return "", nil, nil, errors.New("invalid scope_type")
	}
}

// IsScoped reports whether the API key restricts access beyond all accounts.
func (k *APIKey) IsScoped() bool {
	return k != nil && k.ScopeType != "" && k.ScopeType != ScopeAll
}

// AllowsAccount reports whether acct is permitted by this API key's scope.
func (k *APIKey) AllowsAccount(acct *Account) bool {
	if acct == nil {
		return false
	}
	if !k.IsScoped() {
		return true
	}
	switch k.ScopeType {
	case ScopeAccounts:
		return slices.Contains(k.ScopeAccounts, acct.Email)
	case ScopePlans:
		return acct.SubscriptionPlan != "" && slices.Contains(k.ScopePlans, acct.SubscriptionPlan)
	default:
		return false
	}
}

// RoundRobinKey returns a stable map key used for independent per-key round-robin scheduling.
func (k *APIKey) RoundRobinKey() string {
	if k == nil {
		return "default"
	}
	if k.KeyRef != "" {
		return k.KeyRef
	}
	if k.ID != 0 {
		return strconv.FormatInt(k.ID, 10)
	}
	return "default"
}

// GenerateAPIKey 生成随机密钥。
func GenerateAPIKey() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "sk-" + hex.EncodeToString(b), nil
}

// ListAPIKeys 返回全部密钥。
func ListAPIKeys() []APIKey {
	var out []APIKey
	if err := db.Order("id ASC").Find(&out).Error; err != nil {
		return []APIKey{}
	}
	for i := range out {
		normalizeKeyRecord(&out[i])
	}
	return out
}

// CreateAPIKey 新建密钥。
func CreateAPIKey(name, value, scopeType string, scopeAccounts, scopePlans []string) (APIKey, error) {
	st, accounts, plans, err := NormalizeAPIKeyScope(scopeType, scopeAccounts, scopePlans)
	if err != nil {
		return APIKey{}, err
	}
	if value == "" {
		if value, err = GenerateAPIKey(); err != nil {
			return APIKey{}, err
		}
	}
	k := APIKey{
		Key:           value,
		Name:          name,
		Enabled:       true,
		ScopeType:     st,
		ScopeAccounts: accounts,
		ScopePlans:    plans,
		CreatedAt:     nowUTC(),
	}
	if err := db.Create(&k).Error; err != nil {
		return APIKey{}, err
	}
	normalizeKeyRecord(&k)
	return k, nil
}

// UpdateAPIKey updates an API key's name and scope configuration.
func UpdateAPIKey(id int64, name, scopeType string, scopeAccounts, scopePlans []string) (APIKey, error) {
	if id <= 0 {
		return APIKey{}, errors.New("invalid API key ID")
	}
	st, accounts, plans, err := NormalizeAPIKeyScope(scopeType, scopeAccounts, scopePlans)
	if err != nil {
		return APIKey{}, err
	}
	var k APIKey
	if err := db.First(&k, id).Error; err != nil {
		return APIKey{}, errors.New("API key not found")
	}
	k.Name = name
	k.ScopeType = st
	k.ScopeAccounts = accounts
	k.ScopePlans = plans
	if err := db.Save(&k).Error; err != nil {
		return APIKey{}, err
	}
	normalizeKeyRecord(&k)
	return k, nil
}

// DeleteAPIKey 删除密钥。
func DeleteAPIKey(id int64) int {
	res := db.Delete(&APIKey{}, id)
	if res.Error != nil {
		return 0
	}
	return int(res.RowsAffected)
}

// APIKeyByValue looks up an enabled API key by its raw token value.
func APIKeyByValue(value string) *APIKey {
	if value == "" || db == nil {
		return nil
	}
	var k APIKey
	if err := db.Where("key = ? AND enabled = 1", value).First(&k).Error; err != nil {
		return nil
	}
	normalizeKeyRecord(&k)
	return &k
}

// ValidateAPIKey 校验密钥。
func ValidateAPIKey(value string) bool {
	return APIKeyByValue(value) != nil
}
