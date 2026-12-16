package hub

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"unified2api/internal/buildinfo"
	"unified2api/internal/compression"
)

func (s *AdminServer) handleListKeys(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{"keys": s.keys.ListMasked()})
}

func (s *AdminServer) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "body_too_large", "API key payload exceeds 64 KiB.")
			return
		}
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read API key payload.")
		return
	}
	var input struct {
		Name           string                          `json:"name"`
		Key            string                          `json:"key"`
		Scopes         []string                        `json:"scopes"`
		ProviderScopes map[ProviderID]ProviderKeyScope `json:"provider_scopes"`
		Compression    *compression.KeyOverride        `json:"compression,omitempty"`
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
	if !s.validateKeyCompressionOverride(w, input.Compression) {
		return
	}

	rec, err := s.keys.CreateWithCompression(input.Name, input.Key, input.Scopes, input.ProviderScopes, input.Compression)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "create_key_failed", err.Error())
		return
	}
	s.refreshAllSecrets()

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
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "body_too_large", "API key patch exceeds 64 KiB.")
			return
		}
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
	if patch.ClearCompression && patch.Compression != nil {
		writeAuthError(w, http.StatusBadRequest, "update_key_failed", "cannot specify both compression and clear_compression")
		return
	}
	if !patch.ClearCompression && !s.validateKeyCompressionOverride(w, patch.Compression) {
		return
	}
	view, err := s.keys.Update(id, patch)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errAPIKeyNotFound) {
			status = http.StatusNotFound
		}
		writeAuthError(w, status, "update_key_failed", err.Error())
		return
	}
	writeAuthJSON(w, http.StatusOK, view)
}

func (s *AdminServer) validateKeyCompressionOverride(w http.ResponseWriter, override *compression.KeyOverride) bool {
	if override == nil {
		return true
	}
	norm, err := compression.NormalizeKeyOverride(override)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_compression_override", err.Error())
		return false
	}
	if s.compression != nil && norm != nil && strings.EqualFold(norm.Mode, "combo") {
		combo, ok, err := s.compression.GetCombo(norm.ComboID)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("failed to validate key compression combo", "error", err)
			}
			writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to validate compression combo.")
			return false
		}
		if !ok || combo.ID != norm.ComboID {
			writeAuthError(w, http.StatusBadRequest, "invalid_combo", "Unknown compression combo: "+norm.ComboID)
			return false
		}
	}
	return true
}

func (s *AdminServer) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "API key ID is required.")
		return
	}
	if err := s.keys.Delete(id); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errAPIKeyNotFound) {
			status = http.StatusNotFound
		}
		writeAuthError(w, status, "delete_key_failed", err.Error())
		return
	}
	s.refreshAllSecrets()
	w.WriteHeader(http.StatusNoContent)
}

func (s *AdminServer) handleRevealKey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "API key ID is required.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read API key reveal payload.")
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if s.requireReauthForReveal() {
		if input.Password == "" {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", "Password is required.")
			return
		}
		if !s.verifyReauthRequest(w, input.Password, http.StatusForbidden, "invalid_credentials", "Admin password is incorrect.") {
			return
		}
	}
	rec, err := s.keys.Reveal(id)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errAPIKeyNotFound) {
			status = http.StatusNotFound
		}
		writeAuthError(w, status, "reveal_key_failed", err.Error())
		return
	}
	if s.logger != nil {
		s.logger.Info("API key revealed", "event", "api_key_revealed", "key_id", rec.ID)
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"id":      rec.ID,
		"raw_key": rec.Key,
	})
}

func (s *AdminServer) handleAdminHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": buildinfo.Version,
		"channel": string(s.channel),
		"boot_id": s.bootID,
	})
}

func (s *AdminServer) handleRestart(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.onRestart == nil {
		writeAuthJSON(w, http.StatusOK, map[string]any{
			"restarting": false,
			"manual":     true,
			"reason":     "manual_restart_required",
			"boot_id":    s.bootID,
		})
		return
	}
	if !s.restarting.CompareAndSwap(false, true) {
		writeAuthError(w, http.StatusConflict, "restart_in_progress", "A process restart is already in progress.")
		return
	}

	writeAuthJSON(w, http.StatusOK, map[string]any{
		"restarting": true,
		"boot_id":    s.bootID,
	})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	trigger := s.onRestart
	go func() {
		// Allow the HTTP response to flush cleanly before graceful shutdown begins.
		time.Sleep(250 * time.Millisecond)
		trigger()
	}()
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

func (s *AdminServer) handleApplyUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.channel != ChannelProduction {
		writeAuthError(w, http.StatusForbidden, "update_apply_forbidden", "Self-update is only enabled on the production channel.")
		return
	}
	if s.releaseApplier == nil {
		writeAuthError(w, http.StatusServiceUnavailable, "update_applier_unavailable", "Release update applier is not configured.")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read update apply payload.")
		return
	}
	var input struct {
		Version string `json:"version"`
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := decodeStrictObject(body, &input); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}

	res, err := s.releaseApplier.Apply(r.Context(), input.Version)
	if err != nil {
		var applyErr *ReleaseApplyError
		if errors.As(err, &applyErr) {
			writeAuthError(w, applyErr.StatusCode, applyErr.Code, applyErr.Message)
			return
		}
		writeAuthError(w, http.StatusBadGateway, "update_apply_failed", err.Error())
		return
	}
	writeAuthJSON(w, http.StatusOK, res)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func isProviderReauthSubPath(subPath string) bool {
	trimmed := strings.Trim(strings.TrimSpace(subPath), "/")
	return trimmed == "reveal" || strings.HasSuffix(trimmed, "/reveal") ||
		trimmed == "export" || strings.HasSuffix(trimmed, "/export")
}

func shouldSerializeProviderWithPool(providerID ProviderID, method, subPath string) bool {
	if providerID != "opencode" || method == http.MethodGet || method == http.MethodHead {
		return false
	}
	trimmed := strings.Trim(strings.TrimSpace(subPath), "/")
	return trimmed == "config" || strings.HasPrefix(trimmed, "config/") ||
		trimmed == "proxies" || strings.HasPrefix(trimmed, "proxies/")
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
	if r.Method == http.MethodPost && isProviderReauthSubPath(subPath) && s.requireReauthForReveal() {
		if limited, _ := s.auth.ReauthRateLimitStatus(); limited {
			s.writeReauthRateLimited(w)
			return
		}
	}
	if shouldSerializeProviderWithPool(providerID, r.Method, subPath) {
		s.poolUpdateMu.Lock()
		defer s.poolUpdateMu.Unlock()
	}
	if _, hasStartupMirror := s.startupMirrors[providerID]; hasStartupMirror && subPath == "config" && (r.Method == http.MethodPut || r.Method == http.MethodGet) {
		s.serveMirrorProviderConfig(w, r, providerID, handler)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		sw := &statusCaptureWriter{ResponseWriter: w, status: http.StatusOK}
		handler.ServeHTTP(sw, r)
		if sw.status >= http.StatusOK && sw.status < http.StatusMultipleChoices {
			s.refreshAllSecrets()
		}
		return
	}
	handler.ServeHTTP(w, r)
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	if !w.wroteHeader && (code < 100 || code >= 200) {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCaptureWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusCaptureWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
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
		s.refreshAllSecrets()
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
	return s.mirrorLaunchURLsFor("claude", r, ticket)
}

func (s *AdminServer) mirrorLaunchURLsFor(providerID ProviderID, r *http.Request, ticket string) (string, string) {
	key := string(providerID)
	listen := s.effective.Mirrors[key]
	if listen == "" && s.registry != nil {
		if mp, ok := s.registry.Get(providerID); ok {
			if m, isMirror := mp.(MirrorProvider); isMirror {
				listen = m.MirrorListenAddr()
			}
		}
	}
	if listen == "" {
		if providerID == "gemini" {
			listen = "127.0.0.1:8790"
		} else {
			listen = "127.0.0.1:8789"
		}
	}

	mHost, mPort, err := net.SplitHostPort(listen)
	if err != nil || mPort == "" {
		mHost = "127.0.0.1"
		if providerID == "gemini" {
			mPort = "8790"
		} else {
			mPort = "8789"
		}
	}
	reqHost := mirrorRequestHost(r)
	if mHost == "" || mHost == "0.0.0.0" || mHost == "::" {
		if reqHost != "" {
			mHost = reqHost
		}
		if mHost == "" || mHost == "0.0.0.0" || mHost == "::" {
			mHost = "127.0.0.1"
		}
	} else if mHost == "127.0.0.1" && strings.EqualFold(reqHost, "localhost") {
		// Keep the mirror iframe same-site with a localhost WebUI so Chromium does not
		// drop SameSite=Lax mirror session cookies across localhost vs 127.0.0.1.
		mHost = "localhost"
	} else if strings.EqualFold(mHost, "localhost") && reqHost == "127.0.0.1" {
		mHost = "127.0.0.1"
	}

	scheme := "http"
	if r != nil && requestHTTPS(r) {
		scheme = "https"
	}
	origin := scheme + "://" + net.JoinHostPort(mHost, mPort)
	target := origin + "/__hub_launch?ticket=" + ticket
	return target, target
}

func mirrorRequestHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := extractHostOnly(r.Host)
	if host == "127.0.0.1" {
		if originRaw := strings.TrimSpace(r.Header.Get("Origin")); originRaw != "" {
			if u, err := url.Parse(originRaw); err == nil {
				if originHost := extractHostOnly(u.Host); strings.EqualFold(originHost, "localhost") {
					return "localhost"
				}
			}
		}
	}
	return host
}

func extractHostOnly(hostport string) string {
	trimmed := strings.TrimSpace(hostport)
	if trimmed == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(trimmed); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(trimmed, "[]")
}
