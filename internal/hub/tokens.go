package hub

import (
	"encoding/json"
	"net/http"

	"unified2api/internal/hub/tokencount"
)

// maxCountTokensBodyBytes bounds the count_tokens body. The endpoint only
// estimates, so a body larger than this is a client bug rather than a prompt.
const maxCountTokensBodyBytes = 1 << 20

// handleCountTokens answers Anthropic's POST /v1/messages/count_tokens with a
// local cl100k_base estimate. Anthropic SDKs and Claude Code call this before
// sending a message and treat a 404 as a hard failure, so the route must exist
// even though the exact upstream tokenizer is unavailable.
func (g *gatewayRouter) handleCountTokens(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := g.authenticate(w, r); !ok {
		return
	}
	body, ok := g.readLimitedBody(w, r, maxCountTokensBodyBytes, true)
	if !ok {
		return
	}
	total, err := tokencount.EstimateMessages(body, "anthropic_messages")
	if err != nil {
		writeGatewayError(w, true, http.StatusBadRequest, "invalid JSON request body", "invalid_request_error", "invalid_json")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"input_tokens": total})
}
