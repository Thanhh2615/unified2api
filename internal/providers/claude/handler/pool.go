package handler

import (
	"log/slog"
	"net/http"

	"unified2api/internal/providers/claude/middleware"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/service"

	"github.com/gin-gonic/gin"
)

func PoolList(c *gin.Context) {
	current, _ := c.Cookie("pool_acct")
	apiKey := middleware.CurrentAPIKey(c)
	items := []gin.H{}
	for _, account := range repository.LoadAccounts() {
		if !service.AccountUsable(&account) || !apiKey.AllowsAccount(&account) {
			continue
		}
		status := account.Status
		if status == "" {
			status = "unknown"
		}
		items = append(items, gin.H{"email": account.Email, "status": status, "subscription_plan": account.SubscriptionPlan, "usage": account.Usage, "usage_updated_at": account.UsageUpdatedAt})
	}
	c.JSON(http.StatusOK, gin.H{"accounts": items, "current": current})
}

func PoolSelect(c *gin.Context) {
	email := c.Query("email")
	apiKey := middleware.CurrentAPIKey(c)
	if acct := service.AccountByEmail(email); acct != nil && apiKey.AllowsAccount(acct) {
		c.SetCookie("pool_acct", email, 31536000, "/", "", false, false)
		c.SetCookie("mirror", "claude", 31536000, "/", "", false, false)
		slog.Info("[pool] switched active account", "email", email)
	} else {
		c.SetCookie("pool_acct", "", -1, "/", "", false, false)
		slog.Info("[pool] switched to auto round-robin")
	}
	c.Redirect(http.StatusFound, "/new")
}
