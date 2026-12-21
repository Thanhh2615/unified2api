package adapter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/service"

	"github.com/gin-gonic/gin"
)

func TestAdapterLogsEarlyRejectionsAndErrorStatusCodes(t *testing.T) {
	if err := repository.InitDB(filepath.Join(t.TempDir(), "claude-logs.db")); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = repository.CloseDB() })

	old := runner
	runner = testRunner(func(context.Context, string, service.Prompt, func(string)) (service.CompletionResult, error) {
		return service.CompletionResult{Account: "err@example.com", StatusCode: 0}, &service.CompletionError{
			StatusCode: http.StatusServiceUnavailable,
			Err:        errors.New("no accounts available"),
		}
	})
	defer func() { runner = old }()

	call := func(path, body string, fn gin.HandlerFunc) int {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		fn(c)
		return w.Code
	}

	if code := call("/v1/chat/completions", `{bad json`, OpenAIChat); code != http.StatusBadRequest {
		t.Fatalf("chat bad json code = %d, want 400", code)
	}
	if code := call("/v1/responses", `{"model":"claude-sonnet-4-6","input":[]}`, OpenAIResponses); code != http.StatusBadRequest {
		t.Fatalf("responses empty input code = %d, want 400", code)
	}
	if code := call("/v1/messages", `{"model":"claude-sonnet-4-6","messages":[]}`, AnthropicMessages); code != http.StatusBadRequest {
		t.Fatalf("messages empty messages code = %d, want 400", code)
	}
	if code := call("/v1/chat/completions", `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`, OpenAIChat); code != http.StatusServiceUnavailable {
		t.Fatalf("runner 503 code = %d, want 503", code)
	}

	logs := repository.ListAPILogs(20, 0)
	if len(logs) != 4 {
		t.Fatalf("expected 4 APILog entries (3 early 400s + 1 503), got %d: %+v", len(logs), logs)
	}
	wantStatuses := map[int]int{http.StatusBadRequest: 0, http.StatusServiceUnavailable: 0}
	for _, entry := range logs {
		if entry.StatusCode == 0 {
			t.Errorf("unexpected StatusCode=0 in log entry: %+v", entry)
		}
		wantStatuses[entry.StatusCode]++
	}
	if wantStatuses[http.StatusBadRequest] != 3 || wantStatuses[http.StatusServiceUnavailable] != 1 {
		t.Errorf("unexpected status counts %+v in logs=%+v", wantStatuses, logs)
	}
}
