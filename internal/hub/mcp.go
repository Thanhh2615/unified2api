package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"unified2api/internal/buildinfo"
)

const (
	maxMCPBodyBytes = 64 << 10
	mcpProtocolName = "2024-11-05"
)

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpToolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type mcpTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpToolResult struct {
	Content []mcpTextContent `json:"content"`
	IsError bool             `json:"isError,omitempty"`
}

// handleMCP serves the MCP Streamable HTTP transport for hosted web tools.
func (g *gatewayRouter) handleMCP(w http.ResponseWriter, r *http.Request) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	if !g.requireWebToolsScope(w, r, rec, bypass) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMCPBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeGatewayError(w, false, http.StatusRequestEntityTooLarge, "request body exceeds maximum size", "invalid_request_error", "request_too_large")
			return
		}
		writeGatewayError(w, false, http.StatusBadRequest, "could not read request body", "invalid_request_error", "invalid_body")
		return
	}
	var request mcpRPCRequest
	if err := json.Unmarshal(body, &request); err != nil {
		writeGatewayOK(w, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &mcpRPCError{Code: -32700, Message: "parse error: request body must be JSON-RPC"},
		})
		return
	}

	method := strings.TrimSpace(request.Method)
	if strings.HasPrefix(method, "notifications/") || (len(bytes.TrimSpace(request.ID)) == 0 && method != "") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	response := mcpRPCResponse{JSONRPC: "2.0", ID: request.ID}
	switch method {
	case "initialize":
		response.Result = map[string]any{
			"protocolVersion": mcpProtocolName,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "unified2api", "version": buildinfo.Version},
		}
	case "ping":
		response.Result = map[string]any{}
	case "tools/list":
		response.Result = map[string]any{"tools": mcpHostedToolDescriptors()}
	case "tools/call":
		response.Result = g.mcpToolsCall(r, rec, bypass, request.Params)
	default:
		response.Error = &mcpRPCError{Code: -32601, Message: "method not found: " + request.Method}
	}
	writeGatewayOK(w, response)
}

func (g *gatewayRouter) mcpToolsCall(r *http.Request, rec APIKeyRecord, bypass bool, rawParams json.RawMessage) mcpToolResult {
	var params mcpToolCallParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return mcpToolError("invalid tools/call params")
	}
	switch strings.TrimSpace(params.Name) {
	case "web_search":
		var args struct {
			Query          string   `json:"query"`
			MaxResults     int      `json:"max_results"`
			AllowedDomains []string `json:"allowed_domains"`
			BlockedDomains []string `json:"blocked_domains"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			return mcpToolError("invalid web_search arguments")
		}
		return g.runMCPWebSearch(r, rec, bypass, args.Query, args.MaxResults, args.AllowedDomains, args.BlockedDomains)
	case "web_fetch":
		var args struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			return mcpToolError("invalid web_fetch arguments")
		}
		return g.runMCPWebFetch(r, rec, bypass, args.URL)
	default:
		return mcpToolError("unknown tool: " + params.Name)
	}
}

func (g *gatewayRouter) runMCPWebSearch(r *http.Request, rec APIKeyRecord, bypass bool, query string, maxResults int, allowed, blocked []string) mcpToolResult {
	trimmedQuery := strings.TrimSpace(query)
	if trimmedQuery == "" {
		return mcpToolError("query is required")
	}
	if g.extras.Search == nil || !g.extras.Search.Enabled() {
		return mcpToolError("hosted web search is disabled")
	}
	manager := g.extras.Search.Manager()
	if manager == nil {
		return mcpToolError("no search backend is configured")
	}
	g.recordUsage(rec, bypass, webToolsUsageScope)
	searchCtx, cancel := context.WithTimeout(r.Context(), maxWebSearchRequestTimeout)
	defer cancel()
	results, err := manager.Search(searchCtx, searchRequest(trimmedQuery, maxResults, allowed, blocked))
	if err != nil {
		g.logger.Warn("hosted web search tool failed", "component", "mcp", "error", err)
		return mcpToolError("search failed: all search backends failed")
	}
	payload, err := json.Marshal(results)
	if err != nil {
		return mcpToolError("search results could not be encoded")
	}
	return mcpToolResult{Content: []mcpTextContent{{Type: "text", Text: string(payload)}}}
}

func (g *gatewayRouter) runMCPWebFetch(r *http.Request, rec APIKeyRecord, bypass bool, rawURL string) mcpToolResult {
	trimmedURL := strings.TrimSpace(rawURL)
	if trimmedURL == "" {
		return mcpToolError("url is required")
	}
	if g.extras.Fetch == nil {
		return mcpToolError("hosted web fetch is not available")
	}
	g.recordUsage(rec, bypass, webToolsUsageScope)
	page, err := g.extras.Fetch.Fetch(r.Context(), trimmedURL)
	if err != nil {
		g.logger.Warn("hosted web fetch tool failed", "component", "mcp", "error", err)
		return mcpToolError("fetch failed: target blocked or unreachable")
	}
	payload, err := json.Marshal(page)
	if err != nil {
		return mcpToolError("page could not be encoded")
	}
	return mcpToolResult{Content: []mcpTextContent{{Type: "text", Text: string(payload)}}}
}

func mcpToolError(message string) mcpToolResult {
	return mcpToolResult{Content: []mcpTextContent{{Type: "text", Text: message}}, IsError: true}
}

func mcpHostedToolDescriptors() []map[string]any {
	return []map[string]any{
		{
			"name":        "web_search",
			"description": "Search the public web and return ranked titles, URLs, and snippets.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":       map[string]any{"type": "string", "description": "Search query."},
					"max_results": map[string]any{"type": "integer", "description": "1-10, defaults to 5."},
					"allowed_domains": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Only return results from these domains.",
					},
					"blocked_domains": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Drop results from these domains.",
					},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "web_fetch",
			"description": "Fetch a public web page, strip HTML, and return its text.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{"type": "string", "description": "Public http(s) URL."},
				},
				"required": []string{"url"},
			},
		},
	}
}
