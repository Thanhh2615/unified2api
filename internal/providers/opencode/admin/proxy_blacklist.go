package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"unified2api/internal/providers/opencode/httpx"
)

func (a *Server) handleGetProxyBlacklist(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, a.manager.ProxyBlacklist())
}

func (a *Server) handleDeleteProxyBlacklist(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.URL.Query().Get("id"))
	if target == "" {
		target = strings.TrimSpace(r.URL.Query().Get("proxy"))
	}
	if target == "" && r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			writeAdminError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			var payload struct {
				ID    string `json:"id"`
				Proxy string `json:"proxy"`
			}
			if err := json.Unmarshal(raw, &payload); err != nil {
				writeAdminError(w, http.StatusBadRequest, "invalid_request", "request body must be a JSON object")
				return
			}
			target = strings.TrimSpace(payload.ID)
			if target == "" {
				target = strings.TrimSpace(payload.Proxy)
			}
		}
	}
	cleared, snapshot, err := a.manager.ClearProxyBlacklist(target)
	if err != nil {
		writeAdminError(w, http.StatusInternalServerError, "blacklist_clear_failed", "failed to persist proxy blacklist update")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"cleared":  cleared,
		"snapshot": snapshot,
	})
}
