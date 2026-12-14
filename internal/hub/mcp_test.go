package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"unified2api/internal/webtools"
)

func TestMCPToolsListReturnsHostedTools(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Result.Tools) != 2 || payload.Result.Tools[0].Name != "web_search" || payload.Result.Tools[1].Name != "web_fetch" {
		t.Fatalf("tools = %s", rec.Body.String())
	}
}

func TestMCPWebSearchCallReturnsBackendText(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001",
		[]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"web_search","arguments":{"query":"go"}}}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Result.IsError || len(payload.Result.Content) != 1 {
		t.Fatalf("result = %s", rec.Body.String())
	}
	if !strings.Contains(payload.Result.Content[0].Text, "example.com") {
		t.Fatalf("text = %q, want the backend result JSON", payload.Result.Content[0].Text)
	}
}

func TestMCPUnknownMethodAndTool(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001", []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/unknown"}`))
	if !strings.Contains(rec.Body.String(), "-32601") {
		t.Fatalf("body = %s, want -32601", rec.Body.String())
	}

	rec = doJSONReq(t, router, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001",
		[]byte(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope","arguments":{}}}`))
	if !strings.Contains(rec.Body.String(), "unknown tool") {
		t.Fatalf("body = %s, want an unknown tool error", rec.Body.String())
	}
}

func TestMCPWebFetchRejectsPrivateURL(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := replaceFetchWithPublicFetcher(router, t)

	rec := doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001",
		[]byte(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"web_fetch","arguments":{"url":"http://127.0.0.1:1/"}}}`))
	if !strings.Contains(rec.Body.String(), "fetch failed") {
		t.Fatalf("body = %s, want a fetch failure", rec.Body.String())
	}
}

// mcpResultText decodes a tools/call response and requires an error result.
func mcpResultText(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode mcp response: %v (%s)", err, rec.Body.String())
	}
	if !payload.Result.IsError {
		t.Fatalf("mcp result = %s, want an isError result", rec.Body.String())
	}
	if len(payload.Result.Content) != 1 {
		t.Fatalf("mcp content = %s, want exactly one text item", rec.Body.String())
	}
	return payload.Result.Content[0].Text
}

// TestMCPRejectsProviderScopedKeys pins A-2: the hosted MCP server fronts the
// Hub's shared web tools, so provider-scoped keys must not reach it.
func TestMCPRejectsProviderScopedKeys(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)

	call := doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-or-0001",
		[]byte(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"web_search","arguments":{"query":"go"}}}`))
	if call.Code != http.StatusForbidden || !strings.Contains(call.Body.String(), "insufficient_scope") {
		t.Fatalf("provider-scoped tools/call = %d: %s", call.Code, call.Body.String())
	}

	initialize := doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-or-0001",
		[]byte(`{"jsonrpc":"2.0","id":12,"method":"initialize"}`))
	if initialize.Code != http.StatusForbidden {
		t.Fatalf("provider-scoped initialize = %d: %s", initialize.Code, initialize.Body.String())
	}
}

// TestMCPWebFetchScrubsTransportErrors pins H4 for MCP: the client gets a
// generic failure, never dial or resolver detail.
func TestMCPWebFetchScrubsTransportErrors(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)
	g.extras.Fetch = &webtools.Fetcher{AllowPrivate: true}

	rec := doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001",
		[]byte(`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"web_fetch","arguments":{"url":"http://127.0.0.1:1/"}}}`))
	text := mcpResultText(t, rec)
	if !strings.Contains(text, "fetch failed") {
		t.Fatalf("text = %q, want a fetch failure", text)
	}
	for _, leak := range []string{"dial", "127.0.0.1", "connectex"} {
		if strings.Contains(strings.ToLower(text), leak) {
			t.Fatalf("text leaked %q: %s", leak, text)
		}
	}
}

// TestMCPWebSearchScrubsBackendErrors pins H4 for search: backend/vendor detail
// stays in the server log, the tool text stays generic.
func TestMCPWebSearchScrubsBackendErrors(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)
	mockSearchProviderFrom(t, g).searchErr = errors.New("tavily backend failed: tvly-secret-abc HTTP 401")

	rec := doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001",
		[]byte(`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"web_search","arguments":{"query":"go"}}}`))
	text := mcpResultText(t, rec)
	if !strings.Contains(text, "search failed") {
		t.Fatalf("text = %q, want a search failure", text)
	}
	for _, leak := range []string{"tavily", "tvly-secret-abc", "401"} {
		if strings.Contains(strings.ToLower(text), leak) {
			t.Fatalf("text leaked %q: %s", leak, text)
		}
	}
}

func TestMCPBodyTooLargeParseErrorNotificationsEmptyQueryAndBilling(t *testing.T) {
	router, _, _ := newWebToolsTestRouter(t, true)
	g := gatewayRouterFrom(t, router)
	startUsage := keyUsageFor(t, g, "key-all", "webtools")

	// Oversized body -> HTTP 413, no usage billed.
	bigBody := []byte(`{"jsonrpc":"2.0","id":20,"method":"ping","params":"` + strings.Repeat("a", maxMCPBodyBytes+1024) + `"}`)
	rec := doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001", bigBody)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413: %s", rec.Code, rec.Body.String())
	}

	// Invalid JSON -> JSON-RPC 2.0 parse error -32700, no usage billed.
	rec = doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001", []byte(`{"jsonrpc":`))
	if !strings.Contains(rec.Body.String(), `"jsonrpc":"2.0"`) || !strings.Contains(rec.Body.String(), `-32700`) {
		t.Fatalf("parse error body = %s, want JSON-RPC -32700", rec.Body.String())
	}

	// Any notifications/* -> HTTP 202 empty body, no usage billed.
	rec = doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001", []byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`))
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("notifications/cancelled = %d body=%q, want 202 empty", rec.Code, rec.Body.String())
	}

	// Control methods (initialize, ping, tools/list) must not increment webtools usage.
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":21,"method":"initialize"}`,
		`{"jsonrpc":"2.0","id":22,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":23,"method":"tools/list"}`,
	} {
		rec = doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001", []byte(body))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", body, rec.Code, rec.Body.String())
		}
	}

	// Empty search query -> MCP tool error result (isError:true) with "query is required", no usage billed.
	rec = doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001",
		[]byte(`{"jsonrpc":"2.0","id":24,"method":"tools/call","params":{"name":"web_search","arguments":{"query":"   "}}}`))
	text := mcpResultText(t, rec)
	if !strings.Contains(strings.ToLower(text), "query is required") {
		t.Fatalf("empty query error text = %q, want 'query is required'", text)
	}

	if got := keyUsageFor(t, g, "key-all", "webtools") - startUsage; got != 0 {
		t.Fatalf("non-actionable / invalid MCP calls billed %d usage, want 0", got)
	}

	// Valid actionable web_search call bills exactly 1 usage.
	rec = doJSONReq(t, g, http.MethodPost, "/v1/mcp", "sk-u2a-all-0001",
		[]byte(`{"jsonrpc":"2.0","id":25,"method":"tools/call","params":{"name":"web_search","arguments":{"query":"golang"}}}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid search status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := keyUsageFor(t, g, "key-all", "webtools") - startUsage; got != 1 {
		t.Fatalf("valid MCP search billed %d usage, want 1", got)
	}
}
