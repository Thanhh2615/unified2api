package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"unified2api/internal/providers/opencode/telemetry"
)

func newLogTestServer(t *testing.T) (*Server, *telemetry.LogBroker) {
	t.Helper()
	logs := telemetry.LogHub(2000)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(nil, nil, logs, logger), logs
}

func publishLogEvents(logs *telemetry.LogBroker, count int) {
	now := time.Now().UTC()
	for i := 0; i < count; i++ {
		logs.Publish(telemetry.LogEvent{Time: now, Level: "info", Message: fmt.Sprintf("event-%d", i+1)})
	}
}

func cancelledLogRequest(method, target string) *http.Request {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return httptest.NewRequest(method, target, nil).WithContext(ctx)
}

func TestHandleLogStreamReplaysAfterStaleCursor(t *testing.T) {
	srv, logs := newLogTestServer(t)
	publishLogEvents(logs, 5)

	req := cancelledLogRequest(http.MethodGet, "/logs/stream")
	req.Header.Set("Last-Event-ID", "99")
	rec := httptest.NewRecorder()
	srv.handleLogStream(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "event: reset") {
		t.Fatalf("expected reset event before replay after a stale cursor, got %q", body)
	}
	if !strings.Contains(body, "event: log") || !strings.Contains(body, `"message":"event-5"`) {
		t.Fatalf("expected replay after a stale cursor, got %q", body)
	}
	if got := logs.LatestSequence(); got != 5 {
		t.Fatalf("LatestSequence() = %d, want 5", got)
	}
}

func TestHandleLogStreamCapsFreshReplayAndResumesDeep(t *testing.T) {
	srv, logs := newLogTestServer(t)
	publishLogEvents(logs, 600)

	freshRec := httptest.NewRecorder()
	srv.handleLogStream(freshRec, cancelledLogRequest(http.MethodGet, "/logs/stream"))
	if got := strings.Count(freshRec.Body.String(), "event: log"); got != 500 {
		t.Fatalf("fresh replay events = %d, want 500", got)
	}

	resumeReq := cancelledLogRequest(http.MethodGet, "/logs/stream")
	resumeReq.Header.Set("Last-Event-ID", "1")
	resumeRec := httptest.NewRecorder()
	srv.handleLogStream(resumeRec, resumeReq)
	if got := strings.Count(resumeRec.Body.String(), "event: log"); got != 599 {
		t.Fatalf("resume replay events = %d, want 599", got)
	}
}

func TestHandleLogsIgnoresStaleAfterCursor(t *testing.T) {
	srv, logs := newLogTestServer(t)
	publishLogEvents(logs, 5)

	rec := httptest.NewRecorder()
	srv.handleLogs(rec, httptest.NewRequest(http.MethodGet, "/logs?limit=200&after=99", nil))

	var payload struct {
		Events []telemetry.LogEvent `json:"events"`
		Gap    bool                 `json:"gap"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode logs response: %v", err)
	}
	if len(payload.Events) != 5 || payload.Gap {
		t.Fatalf("events = %d gap = %v, want 5 events and no gap", len(payload.Events), payload.Gap)
	}
}
