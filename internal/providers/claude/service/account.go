package service

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
)

// PublicAccount 是前端账号视图。
type PublicAccount struct {
	Email            string                    `json:"email"`
	OrgUUID          string                    `json:"org_uuid"`
	ProxyID          string                    `json:"proxy_id"`
	Status           string                    `json:"status,omitempty"`
	SubscriptionPlan string                    `json:"subscription_plan"`
	CreatedAt        time.Time                 `json:"created_at"`
	UpdatedAt        time.Time                 `json:"updated_at"`
	HasSession       bool                      `json:"has_session"`
	Usage            *repository.AccountUsage  `json:"usage"`
	UsageUpdatedAt   *time.Time                `json:"usage_updated_at"`
	Models           []repository.AccountModel `json:"models"`
	ModelsUpdatedAt  *time.Time                `json:"models_updated_at"`
}

func SessionKey(account *repository.Account) string {
	if account == nil || account.Cookies == nil {
		return ""
	}
	return account.Cookies["sessionKey"]
}

func AccountUsable(account *repository.Account) bool {
	return SessionKey(account) != "" && account.Status != "expired" && account.Status != "error"
}

func accountUsageBlockedUntil(account *repository.Account, now time.Time) time.Time {
	return accountUsageBlockedUntilForModel(account, "", now)
}

func accountUsageBlockedUntilForModel(account *repository.Account, model string, now time.Time) time.Time {
	if account == nil || account.Usage == nil || len(account.Usage.Windows) == 0 {
		return time.Time{}
	}
	var latest time.Time
	for name, w := range account.Usage.Windows {
		if !usageWindowAppliesToModel(name, model) {
			continue
		}
		if w.ResetsAt <= 0 {
			continue
		}
		resetAt := time.Unix(w.ResetsAt, 0).UTC()
		if !resetAt.After(now) {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(w.Status))
		blocked := w.Utilization >= 1.0 ||
			status == "rate_limited" ||
			status == "exhausted" ||
			status == "rejected" ||
			status == "blocked"
		if blocked && resetAt.After(latest) {
			latest = resetAt
		}
	}
	return latest
}

func usageWindowAppliesToModel(windowName, model string) bool {
	key := strings.ToLower(strings.TrimSpace(windowName))
	m := strings.ToLower(strings.TrimSpace(model))
	for _, family := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(key, family) {
			if m == "" {
				return true
			}
			return strings.Contains(m, family)
		}
	}
	return true
}

func AccountByEmail(email string) *repository.Account {
	account := repository.AccountByEmail(email)
	if !AccountUsable(account) {
		return nil
	}
	return account
}

func PublicAccountView(account *repository.Account) *PublicAccount {
	if account == nil {
		return nil
	}
	return &PublicAccount{
		Email:            account.Email,
		OrgUUID:          account.OrgUUID,
		ProxyID:          account.ProxyID,
		Status:           account.Status,
		SubscriptionPlan: account.SubscriptionPlan,
		CreatedAt:        account.CreatedAt,
		UpdatedAt:        account.UpdatedAt,
		HasSession:       SessionKey(account) != "",
		Usage:            account.Usage,
		UsageUpdatedAt:   account.UsageUpdatedAt,
		Models:           AccountModels(account),
		ModelsUpdatedAt:  account.ModelsUpdatedAt,
	}
}

// PublicAccounts 返回前端账号列表。
func PublicAccounts() []PublicAccount {
	src := repository.LoadAccounts()
	out := make([]PublicAccount, 0, len(src))
	for i := range src {
		out = append(out, *PublicAccountView(&src[i]))
	}
	return out
}

// StartAccountStatusMonitor periodically refreshes account statuses until ctx is cancelled.
func StartAccountStatusMonitor(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	runAccountStatusMonitor(ctx, 0, checkAccountStatuses)
}

func runAccountStatusMonitor(ctx context.Context, fixedInterval time.Duration, onTick func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			interval := fixedInterval
			if interval <= 0 {
				interval = time.Duration(config.Get().StatusCheckIntervalSeconds) * time.Second
			}
			if interval <= 0 {
				interval = 6 * time.Hour
			}
			ticker := time.NewTicker(interval)
			select {
			case <-ctx.Done():
				ticker.Stop()
				return
			case <-ticker.C:
				ticker.Stop()
				if onTick != nil {
					onTick()
				}
			}
		}
	}()
	return done
}

var fetchAccountUserInfo = func(sessionKey, proxyURL, email string) (*UserInfo, error) {
	return NewClaudeAI(sessionKey, proxyURL, email).GetUserInfo(context.Background())
}

type refreshOutcome int

const (
	refreshOutcomeTransient refreshOutcome = iota
	refreshOutcomeExpired
	refreshOutcomeForbidden
)

func looksLikeCloudflareChallenge(body string) bool {
	low := strings.ToLower(body)
	return strings.Contains(low, "just a moment") ||
		strings.Contains(low, "attention required") ||
		strings.Contains(low, "cf-mitigated") ||
		strings.Contains(low, "cf_chl") ||
		strings.Contains(low, "cloudflare")
}

func classifyRefreshFailure(err error) refreshOutcome {
	if err == nil {
		return refreshOutcomeTransient
	}
	msg := err.Error()
	if strings.Contains(msg, "account_session_invalid") {
		return refreshOutcomeExpired
	}
	var httpErr *userInfoHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.statusCode {
		case http.StatusUnauthorized:
			return refreshOutcomeExpired
		case http.StatusForbidden:
			if looksLikeCloudflareChallenge(httpErr.body) {
				return refreshOutcomeTransient
			}
			return refreshOutcomeForbidden
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
			return refreshOutcomeTransient
		default:
			if httpErr.statusCode >= 500 {
				return refreshOutcomeTransient
			}
			return refreshOutcomeTransient
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return refreshOutcomeTransient
	}
	if strings.Contains(msg, "HTTP 401") {
		return refreshOutcomeExpired
	}
	if strings.Contains(msg, "HTTP 403") && !looksLikeCloudflareChallenge(msg) {
		return refreshOutcomeForbidden
	}
	return refreshOutcomeTransient
}

func RefreshAccount(email string) (*repository.Account, bool) {
	acct, removed, _ := RefreshAccountDetailed(email)
	return acct, removed
}

func RefreshAccountDetailed(email string) (*repository.Account, bool, error) {
	account := repository.AccountByEmail(email)
	sessionKey := SessionKey(account)
	if sessionKey == "" {
		return nil, false, errors.New("account not found or missing sessionKey")
	}

	proxyURL, proxyErr := ResolveAccountProxy(account, config.Get().Proxy)
	if proxyErr != nil {
		slog.Warn("[ClaudeAccount] Bound proxy unavailable during refresh; keeping account unchanged", "email", account.Email, "proxy_id", account.ProxyID, "err", proxyErr)
		return account, false, proxyErr
	}

	info, err := fetchAccountUserInfo(sessionKey, proxyURL, email)
	if repository.AccountByEmail(account.Email) == nil {
		return nil, false, errors.New("account removed during refresh")
	}
	if err != nil || info == nil || info.Email == "" {
		if err == nil {
			err = errors.New("account info missing email")
			repository.UpdateAccount(account.Email, func(a *repository.Account) { a.Status = "error" })
			slog.Warn("[claude-account] account info incomplete during refresh", "email", account.Email)
			return repository.AccountByEmail(account.Email), false, err
		}
		switch classifyRefreshFailure(err) {
		case refreshOutcomeExpired:
			if config.Get().RemoveInvalidAccount {
				repository.DeleteAccount(account.Email)
				slog.Warn("[claude-account] removed expired account on refresh", "email", account.Email)
				return nil, true, err
			}
			repository.UpdateAccount(account.Email, func(a *repository.Account) { a.Status = "expired" })
			return repository.AccountByEmail(account.Email), false, err
		case refreshOutcomeForbidden:
			repository.UpdateAccount(account.Email, func(a *repository.Account) { a.Status = "error" })
			slog.Warn("[claude-account] permission rejected on refresh; marked error", "email", account.Email, "err", err)
			return repository.AccountByEmail(account.Email), false, err
		default:
			slog.Warn("[claude-account] transient refresh failure; keeping existing status", "email", account.Email, "status", account.Status, "err", err)
			return repository.AccountByEmail(account.Email), false, err
		}
	}

	repository.UpdateAccount(account.Email, func(a *repository.Account) {
		a.Email, a.OrgUUID, a.Status = info.Email, info.OrgUUID, "active"
		a.SubscriptionPlan = info.SubscriptionPlan
		now := time.Now().UTC()
		a.Models, a.ModelsUpdatedAt = info.Models, &now
	})
	return repository.AccountByEmail(info.Email), false, nil
}

// AccountModels 按套餐筛选目录；Free 仅开放 Sonnet 和 Haiku。
func AccountModels(account *repository.Account) []repository.AccountModel {
	models := []repository.AccountModel{}
	if account.SubscriptionPlan == "" {
		return models
	}
	for _, model := range account.Models {
		if account.SubscriptionPlan == "claude_free" && !strings.HasPrefix(model.ID, "claude-sonnet-") && !strings.HasPrefix(model.ID, "claude-haiku-") {
			continue
		}
		models = append(models, model)
	}
	return models
}

func AccountSupportsModel(account *repository.Account, model string) bool {
	base := strings.TrimSuffix(model, "-thinking")
	for _, available := range AccountModels(account) {
		if available.ID == base && (base == model || available.Thinking) {
			return true
		}
	}
	return false
}

// ReloadAccounts refreshes the in-memory account cache from SQLite.
func ReloadAccounts() []repository.Account {
	return repository.ReloadAccounts()
}

// InvalidateAccountCache clears the cached accounts so the next read reloads from SQLite.
func InvalidateAccountCache() {
	repository.InvalidateAccountCache()
}

func checkAccountStatuses() {
	for _, account := range repository.LoadAccounts() {
		if SessionKey(&account) == "" {
			continue
		}
		RefreshAccount(account.Email)
	}
}
