package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/service"

	"github.com/gin-gonic/gin"
)

func AdminAccounts(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"accounts": service.PublicAccounts()})
}

// AdminImportAccounts 批量导入账号。
func AdminImportAccounts(c *gin.Context) {
	var body struct {
		SessionKeys string `json:"session_keys"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	items := parseImportSessionKeys(body.SessionKeys)
	if len(items) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no sessionKey found to import"})
		return
	}
	h := c.Writer.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	send := func(event string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event, b)
		c.Writer.Flush()
	}
	imported, failed := 0, 0
	send("progress", gin.H{"total": len(items), "completed": 0, "imported": 0, "failed": 0})
	for result := range importAccounts(items) {
		if result.err != "" {
			failed++
		} else {
			imported++
		}
		send("progress", gin.H{"total": len(items), "completed": imported + failed, "imported": imported, "failed": failed, "email": result.email, "error": result.err})
	}
	send("done", gin.H{"done": true, "total": len(items), "imported": imported, "failed": failed})
	slog.Info("[claude-import] batch import completed", "total", len(items), "imported", imported, "failed", failed)
}

func parseImportSessionKeys(text string) []string {
	seen := map[string]bool{}
	items := []string{}
	for _, key := range strings.Fields(text) {
		if !seen[key] {
			seen[key] = true
			items = append(items, key)
		}
	}
	return items
}

type importResult struct{ email, err string }

func importAccounts(items []string) <-chan importResult {
	results := make(chan importResult, len(items))
	go func() {
		defer close(results)
		var wg sync.WaitGroup
		// ponytail: 固定 10 并发，上游限流变化时再改为配置项。
		sem := make(chan struct{}, 10)
		slog.Info("[claude-import] batch import started", "total", len(items))
		for _, key := range items {
			wg.Go(func() {
				sem <- struct{}{}
				defer func() { <-sem }()
				client := service.NewClaudeAI(key, config.Get().Proxy, key)
				info, err := client.GetUserInfo(context.Background())
				if err != nil || info == nil || info.Email == "" {
					slog.Warn("[claude-import] failed to query account info", "err", err)
					message := "failed to fetch account info"
					if err != nil && strings.Contains(err.Error(), "account_session_invalid") {
						message = "sessionKey is invalid or expired"
					}
					results <- importResult{err: message}
					return
				}
				now := time.Now().UTC()
				if err := repository.UpsertAccount(&repository.Account{Email: info.Email, OrgUUID: info.OrgUUID, Cookies: map[string]string{"sessionKey": key}, Status: "active", SubscriptionPlan: info.SubscriptionPlan, Models: info.Models, ModelsUpdatedAt: &now}); err != nil {
					slog.Warn("[claude-import] failed to save account", "email", info.Email, "err", err)
					results <- importResult{email: info.Email, err: "failed to save account"}
					return
				}
				results <- importResult{email: info.Email}
			})
		}
		wg.Wait()
	}()
	return results
}

// AdminRefreshAccount 刷新账号。
func AdminRefreshAccount(c *gin.Context) {
	var body struct {
		Email string `json:"email"`
	}
	_ = c.ShouldBindJSON(&body)
	email := strings.TrimSpace(body.Email)
	account, removed, err := service.RefreshAccountDetailed(email)
	if removed {
		slog.Warn("[claude-admin] removed invalid account on refresh", "email", email)
		c.JSON(http.StatusOK, gin.H{"removed": 1})
		return
	}
	if account == nil {
		slog.Warn("[claude-admin] refresh requested for unknown account", "email", email)
		c.JSON(http.StatusNotFound, gin.H{"error": "account not found or missing sessionKey"})
		return
	}
	if err != nil {
		if errors.Is(err, service.ErrProxyUnavailable) {
			slog.Error("[claude-admin] account refresh failed: bound proxy unavailable", "email", account.Email, "err", err)
			c.JSON(http.StatusBadGateway, gin.H{
				"error":     "bound proxy is unavailable",
				"code":      "proxy_unavailable",
				"refreshed": false,
				"account":   service.PublicAccountView(account),
			})
			return
		}
		if account.Status != "expired" && account.Status != "error" {
			slog.Error("[claude-admin] account refresh failed", "email", account.Email, "status", account.Status, "err", err)
			c.JSON(http.StatusBadGateway, gin.H{
				"error":     "failed to refresh account from upstream",
				"code":      "refresh_failed",
				"refreshed": false,
				"account":   service.PublicAccountView(account),
			})
			return
		}
		slog.Warn("[claude-admin] account refresh marked non-active", "email", account.Email, "status", account.Status, "err", err)
	} else {
		slog.Info("[claude-admin] refreshed account", "email", account.Email, "status", account.Status)
	}
	c.JSON(http.StatusOK, gin.H{"account": service.PublicAccountView(account)})
}

func AdminGetConfig(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"config": config.Get()})
}

func AdminUpdateConfig(c *gin.Context) {
	var patch map[string]any
	_ = c.ShouldBindJSON(&patch)
	cfg := config.Update(patch)
	slog.Info("[claude-config] updated settings", "keys", configKeys(patch))
	c.JSON(http.StatusOK, gin.H{"config": cfg})
}

func AdminDeleteAccount(c *gin.Context) {
	var body struct {
		Email string `json:"email"`
	}
	_ = c.ShouldBindJSON(&body)
	removed := repository.DeleteAccount(body.Email)
	slog.Info("[claude-accounts] deleted account", "email", body.Email, "removed", removed)
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

// AdminUpdateAccountProxy updates or clears proxy_id on a single Claude account.
func AdminUpdateAccountProxy(c *gin.Context) {
	var body struct {
		Email   string `json:"email"`
		ProxyID string `json:"proxy_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}
	email := strings.TrimSpace(body.Email)
	if email == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email is required"})
		return
	}
	proxyID := strings.TrimSpace(body.ProxyID)
	if proxyID != "" {
		if strings.ContainsAny(proxyID, " \t\r\n") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid proxy_id"})
			return
		}
		if _, err := service.ResolveProxyID(proxyID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid or unavailable proxy_id"})
			return
		}
	}
	updated, err := repository.UpdateAccountProxy(email, proxyID)
	if err != nil {
		slog.Error("[claude-accounts] failed to update account proxy", "email", email, "proxy_id", proxyID, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update account proxy"})
		return
	}
	if !updated {
		c.JSON(http.StatusNotFound, gin.H{"error": "account not found"})
		return
	}
	acct := repository.AccountByEmail(email)
	slog.Info("[claude-accounts] updated account proxy", "email", email, "proxy_id", proxyID)
	c.JSON(http.StatusOK, gin.H{"account": service.PublicAccountView(acct)})
}

func AdminDeleteExpired(c *gin.Context) {
	emails := repository.DeleteAccountsByStatus([]string{"expired"})
	slog.Info("[claude-accounts] deleted expired accounts", "count", len(emails))
	c.JSON(http.StatusOK, gin.H{"removed": len(emails), "emails": emails})
}

func AdminListKeys(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"keys": repository.ListAPIKeys()})
}

// AdminCreateKey, AdminUpdateKey, and AdminDeleteKey are retained for standalone
// upstream claude2api parity and handler-level testing; unified Hub mounts /api/hub/api-keys.
func AdminCreateKey(c *gin.Context) {
	var body struct {
		Name          string   `json:"name"`
		Key           string   `json:"key"`
		ScopeType     string   `json:"scope_type"`
		ScopeAccounts []string `json:"scope_accounts"`
		ScopePlans    []string `json:"scope_plans"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}
	k, err := repository.CreateAPIKey(
		strings.TrimSpace(body.Name),
		strings.TrimSpace(body.Key),
		body.ScopeType,
		body.ScopeAccounts,
		body.ScopePlans,
	)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	slog.Info("[keys] created API key", "name", k.Name, "scope_type", k.ScopeType)
	c.JSON(http.StatusOK, gin.H{"key": k})
}

// AdminUpdateKey updates an existing API key's name and scope configuration.
func AdminUpdateKey(c *gin.Context) {
	var body struct {
		ID            int64    `json:"id"`
		Name          string   `json:"name"`
		ScopeType     string   `json:"scope_type"`
		ScopeAccounts []string `json:"scope_accounts"`
		ScopePlans    []string `json:"scope_plans"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}
	k, err := repository.UpdateAPIKey(
		body.ID,
		strings.TrimSpace(body.Name),
		body.ScopeType,
		body.ScopeAccounts,
		body.ScopePlans,
	)
	if err != nil {
		status := http.StatusBadRequest
		if err.Error() == "API key not found" {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	slog.Info("[keys] updated API key", "id", k.ID, "name", k.Name, "scope_type", k.ScopeType)
	c.JSON(http.StatusOK, gin.H{"key": k})
}

func AdminDeleteKey(c *gin.Context) {
	var body struct {
		ID int64 `json:"id"`
	}
	_ = c.ShouldBindJSON(&body)
	removed := repository.DeleteAPIKey(body.ID)
	slog.Info("[claude-keys] deleted API key", "id", body.ID, "removed", removed)
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

func AdminListLogs(c *gin.Context) {
	limit := atoiDefault(c.Query("limit"), 50)
	offset := atoiDefault(c.Query("offset"), 0)
	c.JSON(http.StatusOK, gin.H{
		"logs":  repository.ListAPILogs(limit, offset),
		"total": repository.CountAPILogs(),
	})
}

func AdminGetLog(c *gin.Context) {
	id := int64(atoiDefault(c.Param("id"), 0))
	log, ok := repository.GetAPILog(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "log entry not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"log": log})
}

func AdminDeleteLogs(c *gin.Context) {
	var body struct {
		IDs  []int64 `json:"ids"`
		Keep *int    `json:"keep"`
	}
	_ = c.ShouldBindJSON(&body)
	if body.Keep != nil {
		if *body.Keep < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "keep count must be >= 0"})
			return
		}
		removed := repository.TrimAPILogs(*body.Keep)
		slog.Info("[claude-logs] trimmed logs", "keep", *body.Keep, "removed", removed)
		c.JSON(http.StatusOK, gin.H{"removed": removed})
		return
	}
	if len(body.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "select at least one log entry to delete"})
		return
	}
	removed := repository.DeleteAPILogs(body.IDs)
	slog.Info("[claude-logs] deleted logs", "removed", removed)
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

// configKeys 只记录配置键名。
func configKeys(patch map[string]any) []string {
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	return keys
}

// atoiDefault 解析整数。
func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}
