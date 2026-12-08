package hub

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
)

func (s *AdminServer) handleListKeys(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{"keys": s.keys.ListMasked()})
}

func (s *AdminServer) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read API key payload.")
		return
	}
	var input struct {
		Name           string                        `json:"name"`
		Key            string                        `json:"key"`
		Scopes         []string                      `json:"scopes"`
		ProviderScopes map[ProviderID]ProviderKeyScope `json:"provider_scopes"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	for _, scope := range input.Scopes {
		trimmed := strings.TrimSpace(scope)
		if trimmed != "*" && trimmed != "" {
			if _, ok := s.registry.Get(ProviderID(trimmed)); !ok {
				writeAuthError(w, http.StatusBadRequest, "invalid_scope", "Unknown provider scope: "+trimmed)
				return
			}
		}
	}
	for pid := range input.ProviderScopes {
		trimmed := ProviderID(strings.TrimSpace(string(pid)))
		if _, ok := s.registry.Get(trimmed); !ok {
			writeAuthError(w, http.StatusBadRequest, "invalid_scope", "Unknown provider scope: "+string(pid))
			return
		}
	}

	rec, err := s.keys.Create(input.Name, input.Key, input.Scopes, input.ProviderScopes)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "create_key_failed", err.Error())
		return
	}
	s.store.RefreshRedactor(s.registry.AllSecrets()...)

	var view APIKeyView
	for _, candidate := range s.keys.ListMasked() {
		if candidate.ID == rec.ID {
			view = candidate
			break
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusCreated, map[string]any{
		"key":     view,
		"raw_key": rec.Key,
	})
}

func (s *AdminServer) handlePatchKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "API key ID is required.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read API key patch.")
		return
	}
	var patch APIKeyPatch
	if err := decodeStrictObject(body, &patch); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if patch.Scopes != nil {
		for _, scope := range *patch.Scopes {
			trimmed := strings.TrimSpace(scope)
			if trimmed != "*" && trimmed != "" {
				if _, ok := s.registry.Get(ProviderID(trimmed)); !ok {
					writeAuthError(w, http.StatusBadRequest, "invalid_scope", "Unknown provider scope: "+trimmed)
					return
				}
			}
		}
	}
	if patch.ProviderScopes != nil {
		for pid := range *patch.ProviderScopes {
			trimmed := ProviderID(strings.TrimSpace(string(pid)))
			if _, ok := s.registry.Get(trimmed); !ok {
				writeAuthError(w, http.StatusBadRequest, "invalid_scope", "Unknown provider scope: "+string(pid))
				return
			}
		}
	}
	view, err := s.keys.Update(id, patch)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeAuthError(w, status, "update_key_failed", err.Error())
		return
	}
	writeAuthJSON(w, http.StatusOK, view)
}

func (s *AdminServer) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "API key ID is required.")
		return
	}
	if err := s.keys.Delete(id); err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeAuthError(w, status, "delete_key_failed", err.Error())
		return
	}
	s.store.RefreshRedactor(s.registry.AllSecrets()...)
	w.WriteHeader(http.StatusNoContent)
}

func (s *AdminServer) handleGetUpdates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, s.updates.Snapshot(r.Context()))
}

func (s *AdminServer) handleCheckUpdates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	snap, err := s.updates.CheckNow(r.Context())
	if err != nil {
		if errors.Is(err, ErrUpdateCheckRateLimited) {
			writeAuthError(w, http.StatusTooManyRequests, "rate_limited", err.Error())
			return
		}
		writeAuthError(w, http.StatusBadGateway, "update_check_failed", err.Error())
		return
	}
	writeAuthJSON(w, http.StatusOK, snap)
}

func (s *AdminServer) handleProviderAdmin(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/providers/")
	idStr, subPath, _ := strings.Cut(rest, "/")
	if idStr == "" {
		writeAuthError(w, http.StatusNotFound, "provider_not_found", "Provider identifier is required.")
		return
	}
	providerID := ProviderID(idStr)
	handler, ok := s.providerAdmins[providerID]
	if !ok {
		writeAuthError(w, http.StatusNotFound, "provider_not_found", "Unknown provider: "+idStr)
		return
	}
	if _, hasStartupMirror := s.startupMirrors[providerID]; hasStartupMirror && subPath == "config" && (r.Method == http.MethodPut || r.Method == http.MethodGet) {
		s.serveMirrorProviderConfig(w, r, providerID, handler)
		return
	}
	handler.ServeHTTP(w, r)
}

func (s *AdminServer) serveMirrorProviderConfig(w http.ResponseWriter, r *http.Request, id ProviderID, handler http.Handler) {
	cw := newMemoryWriter()
	handler.ServeHTTP(cw, r)

	for k, vals := range cw.header {
		if strings.EqualFold(k, "Content-Length") {
			continue
		}
		w.Header()[k] = slices.Clone(vals)
	}
	if cw.status != http.StatusOK {
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.buf.Bytes())
		return
	}
	if r.Method == http.MethodPut {
		s.store.RefreshRedactor(s.registry.AllSecrets()...)
	}

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(cw.buf.Bytes(), &payload); err != nil || payload == nil {
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.buf.Bytes())
		return
	}
	restartFields := s.providerMirrorRestartFields(id)
	reqBytes, err := json.Marshal(len(restartFields) > 0)
	if err != nil {
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.buf.Bytes())
		return
	}
	fieldsBytes, err := json.Marshal(restartFields)
	if err != nil {
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.buf.Bytes())
		return
	}
	payload["restart_required"] = reqBytes
	payload["restart_fields"] = fieldsBytes
	writeAuthJSON(w, http.StatusOK, payload)
}

func (s *AdminServer) currentMirrorConfig(id ProviderID) MirrorConfig {
	var cur MirrorConfig
	if entry, ok := s.store.ProviderEntry(id); ok && entry.Mirror != nil {
		cur = *entry.Mirror
	}
	cur.Listen = strings.TrimSpace(cur.Listen)
	if cur.Listen == "" {
		if p, ok := s.registry.Get(id); ok {
			if mp, isMirror := p.(MirrorProvider); isMirror {
				cur.Listen = strings.TrimSpace(mp.MirrorListenAddr())
			}
		}
	}
	return cur
}

func (s *AdminServer) providerMirrorRestartFields(id ProviderID) []string {
	startup, ok := s.startupMirrors[id]
	if !ok {
		return []string{}
	}
	cur := s.currentMirrorConfig(id)
	fields := make([]string, 0, 3)
	if cur.Enabled != startup.Enabled {
		fields = append(fields, "mirror.enabled")
	}
	if cur.Listen != strings.TrimSpace(startup.Listen) {
		fields = append(fields, "mirror.listen")
	}
	if cur.LegacyAPIEnabled != startup.LegacyAPIEnabled {
		fields = append(fields, "mirror.legacy_api_enabled")
	}
	return fields
}

func (s *AdminServer) mirrorLaunchURLs(r *http.Request, ticket string) (string, string) {
	listen := s.effective.Mirrors["claude"]
	if listen == "" {
		if mp, ok := s.registry.Get("claude"); ok {
			if m, isMirror := mp.(MirrorProvider); isMirror {
				listen = m.MirrorListenAddr()
			}
		}
	}
	if listen == "" {
		listen = "127.0.0.1:8789"
	}

	mHost, mPort, err := net.SplitHostPort(listen)
	if err != nil || mPort == "" {
		mHost = "127.0.0.1"
		mPort = "8789"
	}
	if mHost == "" || mHost == "0.0.0.0" || mHost == "::" {
		if r != nil && r.Host != "" {
			if reqHost, _, hErr := net.SplitHostPort(r.Host); hErr == nil && reqHost != "" {
				mHost = reqHost
			} else if !strings.Contains(r.Host, ":") {
				mHost = r.Host
			}
		}
		if mHost == "" || mHost == "0.0.0.0" || mHost == "::" {
			mHost = "127.0.0.1"
		}
	}

	scheme := "http"
	if r != nil && requestHTTPS(r) {
		scheme = "https"
	}
	origin := scheme + "://" + net.JoinHostPort(mHost, mPort)
	target := origin + "/__hub_launch?ticket=" + ticket
	return target, target
}
