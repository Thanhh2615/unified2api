package handler

import (
	"log/slog"
	"net/http"

	"unified2api/internal/providers/claude/repository"

	"github.com/gin-gonic/gin"
)

func AdminUsage(c *gin.Context) {
	var query struct {
		Days           int    `form:"days" binding:"gte=0"`
		TimezoneOffset int    `form:"timezone_offset"`
		Account        string `form:"account"`
		Group          string `form:"group" binding:"required,oneof=account model"`
		Offset         int    `form:"offset" binding:"gte=0"`
		Limit          int    `form:"limit" binding:"required,gt=0"`
	}
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid range or group parameter"})
		return
	}
	usage, err := repository.LoadUsage(query.Days, query.TimezoneOffset, query.Account, query.Group, query.Offset, query.Limit)
	if err != nil {
		slog.Error("[claude-usage] query failed", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load usage data, please retry"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"usage": usage, "token_source": "estimated", "current_token_method": "cl100k_base", "cache_tokens": nil})
}
