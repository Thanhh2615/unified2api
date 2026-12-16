package handler

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/providers/claude/repository"

	"github.com/gin-gonic/gin"
)

func TestAdminRefreshAccountEmitsEnglishSlog(t *testing.T) {
	if err := repository.InitDB(filepath.Join(t.TempDir(), "claude-admin-logs.db")); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = repository.CloseDB() })

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/accounts/refresh", strings.NewReader(`{"email":"missing@example.com"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	AdminRefreshAccount(c)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
	out := buf.String()
	if !strings.Contains(out, "[claude-admin]") || !strings.Contains(out, "missing@example.com") {
		t.Fatalf("expected [claude-admin] refresh log, got: %s", out)
	}
}
