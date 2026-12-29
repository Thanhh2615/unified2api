package engine

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"unified2api/internal/security"
)

type AdminCallbacks struct {
	VerifyPassword         func(password string) bool
	RequireReauthForReveal func() bool
	RefreshSecrets         func()
}

func (cb AdminCallbacks) shouldRequireRevealReauth() bool {
	return cb.RequireReauthForReveal == nil || cb.RequireReauthForReveal()
}

func (rt *Runtime) AdminHandler(cb AdminCallbacks) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /overview", func(w http.ResponseWriter, r *http.Request) {
		stats, reqs, pTok, cTok := rt.Stats(r.Context())
		sources, _ := rt.repo.ListSources(r.Context())
		cfg := rt.ConfigSnapshot()
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"enabled":            rt.IsEnabled(),
			"version":            Version,
			"db_path":            rt.repo.Path(),
			"stats":              stats,
			"requests_total":     reqs,
			"prompt_tokens":      pTok,
			"completion_tokens":  cTok,
			"models_count":       len(rt.Models(AccountScope{})),
			"sources_count":      len(sources),
			"clearance_mode":     cfg.ClearanceMode,
			"proxy_configured":   cfg.ProxyURL != "",
			"auto_refresh":       cfg.AutoRefreshEnabled(),
			"catalog_updated_at": rt.CatalogUpdatedAt(),
		})
	})

	mux.HandleFunc("GET /accounts", func(w http.ResponseWriter, r *http.Request) {
		list, err := rt.repo.ListAccounts(r.Context())
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		views := make([]AccountView, 0, len(list))
		for _, a := range list {
			views = append(views, a.View())
		}
		stats, _, _, _ := rt.Stats(r.Context())
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"accounts": views,
			"stats":    stats,
		})
	})

	mux.HandleFunc("POST /accounts", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			IDToken      string `json:"id_token"`
			Name         string `json:"name"`
			Proxy        string `json:"proxy"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		proxyNorm := ""
		if strings.TrimSpace(body.Proxy) != "" {
			norm, _, perr := validateAndNormalizeProxyURL(body.Proxy)
			if perr != nil {
				writeAdminError(w, http.StatusBadRequest, perr.Error())
				return
			}
			proxyNorm = norm
		}
		acct := Account{
			AccessToken:  body.AccessToken,
			RefreshToken: body.RefreshToken,
			IDToken:      body.IDToken,
			Name:         body.Name,
			Proxy:        proxyNorm,
		}
		if err := ApplyTokenClaims(&acct); err != nil {
			rt.logErrf("[ChatGPT] Account add rejected | Error = %v", err)
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		saved, updated, err := rt.repo.UpsertAccount(r.Context(), acct)
		if err != nil {
			rt.logErrf("[ChatGPT] Account add failed | Error = %v", err)
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rt.logf("[ChatGPT] Account added/updated | Account = %s | Updated = %v", accountDisplayLabel(saved), updated)
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		rt.triggerCatalogRefreshAsync()
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"account": saved.View(),
			"updated": updated,
		})
	})

	mux.HandleFunc("POST /accounts/import", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Payload string `json:"payload"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		parsed, err := ParseImportPayload(body.Payload)
		if err != nil {
			rt.logErrf("[ChatGPT] Account import parse failed | Error = %v", err)
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		added, updated, failed := 0, 0, 0
		var errs []string
		for _, acct := range parsed {
			_, wasUpdate, uerr := rt.repo.UpsertAccount(r.Context(), acct)
			if uerr != nil {
				failed++
				errs = append(errs, uerr.Error())
				continue
			}
			if wasUpdate {
				updated++
			} else {
				added++
			}
		}
		if failed > 0 {
			rt.logWarnf("[ChatGPT] Accounts imported with warnings | Added = %d | Updated = %d | Failed = %d", added, updated, failed)
		} else {
			rt.logf("[ChatGPT] Accounts imported | Added = %d | Updated = %d | Failed = %d", added, updated, failed)
		}
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		if added > 0 || updated > 0 {
			rt.triggerCatalogRefreshAsync()
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"added":   added,
			"updated": updated,
			"failed":  failed,
			"errors":  errs,
		})
	})

	mux.HandleFunc("POST /accounts/refresh-all", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Force bool `json:"force"`
		}
		_ = decodeAdminBody(r, &body)
		summary := rt.RefreshAllAccounts(r.Context(), body.Force)
		if summary.Failed > 0 {
			rt.logWarnf("[ChatGPT] Refresh-all completed | Checked = %d | Refreshed = %d | Failed = %d | Removed = %d",
				summary.Checked, summary.Refreshed, summary.Failed, summary.Removed)
		} else {
			rt.logf("[ChatGPT] Refresh-all completed | Checked = %d | Refreshed = %d | Failed = %d | Removed = %d",
				summary.Checked, summary.Refreshed, summary.Failed, summary.Removed)
		}
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, summary)
	})

	mux.HandleFunc("POST /accounts/test-all", func(w http.ResponseWriter, r *http.Request) {
		writeGatewayJSON(w, http.StatusOK, rt.TestAllAccounts(r.Context()))
	})

	mux.HandleFunc("POST /accounts/delete-invalid", func(w http.ResponseWriter, r *http.Request) {
		removed, err := rt.DeleteInvalidAccounts(r.Context())
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if removed > 0 && cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{"removed": removed})
	})

	mux.HandleFunc("POST /accounts/export", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string   `json:"password"`
			IDs      []string `json:"ids"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if cb.shouldRequireRevealReauth() {
			if strings.TrimSpace(body.Password) == "" {
				writeAdminError(w, http.StatusBadRequest, "admin password is required")
				return
			}
			if cb.VerifyPassword == nil || !cb.VerifyPassword(body.Password) {
				writeAdminError(w, http.StatusForbidden, "invalid admin password")
				return
			}
		}
		accts, err := rt.repo.ListAccounts(r.Context())
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		filter := make(map[string]struct{}, len(body.IDs))
		for _, rawID := range body.IDs {
			if trimmed := strings.TrimSpace(rawID); trimmed != "" {
				filter[trimmed] = struct{}{}
			}
		}
		out := make([]map[string]any, 0, len(accts))
		for _, a := range accts {
			if len(filter) > 0 {
				if _, ok := filter[a.ID]; !ok {
					continue
				}
			}
			out = append(out, map[string]any{
				"id":            a.ID,
				"email":         a.Email,
				"name":          a.Name,
				"plan":          a.Plan,
				"status":        a.Status,
				"enabled":       a.Enabled,
				"access_token":  a.AccessToken,
				"refresh_token": a.RefreshToken,
				"id_token":      a.IDToken,
			})
		}
		w.Header().Set("Cache-Control", "no-store")
		writeGatewayJSON(w, http.StatusOK, map[string]any{"accounts": out})
	})

	mux.HandleFunc("PATCH /accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var body struct {
			Enabled *bool   `json:"enabled"`
			Name    *string `json:"name"`
			Proxy   *string `json:"proxy"`
			Status  *string `json:"status"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		updates := map[string]any{}
		if body.Enabled != nil {
			updates["enabled"] = *body.Enabled
			if *body.Enabled {
				updates["status"] = StatusActive
				updates["fail_count"] = 0
				updates["last_error"] = ""
			} else {
				updates["status"] = StatusDisabled
			}
		}
		if body.Name != nil {
			updates["name"] = strings.TrimSpace(*body.Name)
		}
		proxyMutated := false
		maskedProxySkipped := false
		if body.Proxy != nil {
			trimmedProxy := strings.TrimSpace(*body.Proxy)
			if IsMaskedProxyPlaceholder(trimmedProxy) {
				maskedProxySkipped = true
			} else {
				normProxy := ""
				if trimmedProxy != "" {
					norm, _, perr := validateAndNormalizeProxyURL(trimmedProxy)
					if perr != nil {
						writeAdminError(w, http.StatusBadRequest, perr.Error())
						return
					}
					normProxy = norm
				}
				updates["proxy"] = normProxy
				proxyMutated = true
			}
		}
		if body.Status != nil {
			nextStatus := strings.TrimSpace(*body.Status)
			if strings.EqualFold(nextStatus, StatusRateLimited) {
				writeAdminError(w, http.StatusBadRequest, "rate_limited status is managed automatically via cooldown")
				return
			}
			updates["status"] = nextStatus
		}
		if len(updates) == 0 {
			if maskedProxySkipped {
				existing, err := rt.repo.GetAccount(r.Context(), id)
				if errors.Is(err, ErrNotFound) {
					writeAdminError(w, http.StatusNotFound, "account not found")
					return
				}
				if err != nil {
					writeAdminError(w, http.StatusInternalServerError, err.Error())
					return
				}
				writeGatewayJSON(w, http.StatusOK, map[string]any{"account": existing.View()})
				return
			}
			writeAdminError(w, http.StatusBadRequest, "no fields to update")
			return
		}
		updated, err := rt.repo.UpdateAccountFields(r.Context(), id, updates)
		if errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		if err != nil {
			rt.logErrf("[ChatGPT] Account update failed | ID = %s | Error = %v", id, err)
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if body.Enabled != nil && *body.Enabled {
			if cerr := rt.repo.ClearCooldownCtx(r.Context(), id); cerr != nil {
				rt.logErrf("[ChatGPT] Clear cooldown on re-enable failed | ID = %s | Error = %v", id, cerr)
			}
			if fresh, ferr := rt.repo.GetAccount(r.Context(), id); ferr == nil {
				updated = fresh
			}
		}
		rt.logf("[ChatGPT] Account updated | Account = %s", accountDisplayLabel(updated))
		if proxyMutated {
			rt.notifySecretsChanged()
			if cb.RefreshSecrets != nil {
				cb.RefreshSecrets()
			}
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{"account": updated.View()})
	})

	mux.HandleFunc("DELETE /accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := rt.repo.DeleteAccount(r.Context(), id); errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		} else if err != nil {
			rt.logErrf("[ChatGPT] Account deletion failed | ID = %s | Error = %v", id, err)
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rt.logf("[ChatGPT] Account deleted | ID = %s", id)
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /accounts/{id}/cooldown/clear", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, err := rt.repo.GetAccount(r.Context(), id); errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		} else if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := rt.repo.ClearCooldownCtx(r.Context(), id); err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		updated, err := rt.repo.GetAccount(r.Context(), id)
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rt.logf("[ChatGPT] Account cooldown cleared | Account = %s", accountDisplayLabel(updated))
		writeGatewayJSON(w, http.StatusOK, map[string]any{"ok": true, "account": updated.View()})
	})

	mux.HandleFunc("POST /accounts/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		email, err := rt.TestAccount(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		if err != nil {
			writeGatewayJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{"ok": true, "email": email})
	})

	mux.HandleFunc("POST /accounts/{id}/refresh", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		acct, changed, err := rt.RefreshAccount(r.Context(), id, true)
		if errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		if err != nil {
			writeGatewayJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"changed": changed,
			"account": acct.View(),
		})
	})

	mux.HandleFunc("GET /accounts/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		settings, acct, err := rt.QueryMemory(r.Context(), r.PathValue("id"))
		if err != nil {
			writeAccountActionError(w, err)
			return
		}
		writeGatewayJSON(w, http.StatusOK, memorySettingsResponse(settings, acct))
	})

	mux.HandleFunc("PUT /accounts/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if body.Enabled == nil {
			writeAdminError(w, http.StatusBadRequest, "enabled boolean is required")
			return
		}
		settings, acct, err := rt.SetMemoryEnabled(r.Context(), r.PathValue("id"), *body.Enabled)
		if err != nil {
			writeAccountActionError(w, err)
			return
		}
		rt.logf("[ChatGPT] Memory setting updated | Account = %s | Enabled = %t",
			accountDisplayLabel(acct), settings.MemoryEnabled)
		writeGatewayJSON(w, http.StatusOK, memorySettingsResponse(settings, acct))
	})

	mux.HandleFunc("POST /accounts/{id}/conversations/clear", func(w http.ResponseWriter, r *http.Request) {
		acct, err := rt.ClearConversations(r.Context(), r.PathValue("id"))
		if err != nil {
			writeAccountActionError(w, err)
			return
		}
		rt.logf("[ChatGPT] Conversations cleared | Account = %s", accountDisplayLabel(acct))
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"cleared": true,
			"account": acct.View(),
		})
	})

	mux.HandleFunc("POST /accounts/{id}/reveal", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if cb.shouldRequireRevealReauth() {
			if strings.TrimSpace(body.Password) == "" {
				writeAdminError(w, http.StatusBadRequest, "admin password is required")
				return
			}
			if cb.VerifyPassword == nil || !cb.VerifyPassword(body.Password) {
				writeAdminError(w, http.StatusForbidden, "invalid admin password")
				return
			}
		}
		acct, err := rt.repo.GetAccount(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"access_token":  acct.AccessToken,
			"refresh_token": acct.RefreshToken,
			"id_token":      acct.IDToken,
		})
	})

	// OAuth PKCE endpoints
	mux.HandleFunc("POST /oauth/start", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Email string `json:"email"`
		}
		_ = decodeAdminBody(r, &body)
		session := rt.oauth.Start(body.Email)
		rt.logf("[ChatGPT] OAuth flow started | Email = %s", firstNonEmpty(strings.TrimSpace(body.Email), "-"))
		writeGatewayJSON(w, http.StatusOK, session)
	})

	mux.HandleFunc("POST /oauth/complete", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SessionID string `json:"session_id"`
			Callback  string `json:"callback"`
			Code      string `json:"code"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		cbValue := firstNonEmpty(body.Callback, body.Code)
		acct, err := rt.oauth.Finish(r.Context(), body.SessionID, cbValue)
		if err != nil {
			rt.logErrf("[ChatGPT] OAuth completion failed | Session = %s | Error = %v", strings.TrimSpace(body.SessionID), err)
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		saved, updated, err := rt.repo.UpsertAccount(r.Context(), acct)
		if err != nil {
			rt.logErrf("[ChatGPT] OAuth account save failed | Error = %v", err)
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rt.logf("[ChatGPT] OAuth account connected | Account = %s | Updated = %v", accountDisplayLabel(saved), updated)
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"account": saved.View(),
			"updated": updated,
		})
	})

	mux.HandleFunc("POST /oauth/cancel", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SessionID string `json:"session_id"`
		}
		_ = decodeAdminBody(r, &body)
		rt.oauth.Cancel(body.SessionID)
		rt.logf("[ChatGPT] OAuth flow canceled | Session = %s", firstNonEmpty(strings.TrimSpace(body.SessionID), "-"))
		writeGatewayJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// CPA & Sub2API import source management
	mux.HandleFunc("GET /sources", func(w http.ResponseWriter, r *http.Request) {
		list, err := rt.repo.ListSources(r.Context())
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		views := make([]ImportSourceView, 0, len(list))
		for _, s := range list {
			views = append(views, s.View())
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{"sources": views})
	})

	mux.HandleFunc("POST /sources", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID        string `json:"id"`
			Kind      string `json:"kind"`
			Name      string `json:"name"`
			BaseURL   string `json:"base_url"`
			SecretKey string `json:"secret_key"`
			APIKey    string `json:"api_key"`
			Email     string `json:"email"`
			Password  string `json:"password"`
			GroupID   string `json:"group_id"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		src := ImportSource{
			ID:        strings.TrimSpace(body.ID),
			Kind:      body.Kind,
			Name:      strings.TrimSpace(body.Name),
			BaseURL:   body.BaseURL,
			SecretKey: strings.TrimSpace(body.SecretKey),
			APIKey:    strings.TrimSpace(body.APIKey),
			Email:     strings.TrimSpace(body.Email),
			Password:  strings.TrimSpace(body.Password),
			GroupID:   strings.TrimSpace(body.GroupID),
		}
		if src.ID != "" {
			if prev, err := rt.repo.GetSource(r.Context(), src.ID); err == nil {
				if src.SecretKey == "" {
					src.SecretKey = prev.SecretKey
				}
				if src.APIKey == "" {
					src.APIKey = prev.APIKey
				}
				if src.Password == "" {
					src.Password = prev.Password
				}
				src.CreatedAt = prev.CreatedAt
			}
		}
		saved, err := rt.repo.SaveSource(r.Context(), src)
		if err != nil {
			rt.logErrf("[ChatGPT] Import source save failed | Name = %s | Error = %v", firstNonEmpty(src.Name, src.Kind), err)
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		rt.logf("[ChatGPT] Import source saved | Name = %s | Kind = %s", firstNonEmpty(saved.Name, saved.ID), saved.Kind)
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{"source": saved.View()})
	})

	mux.HandleFunc("DELETE /sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := rt.repo.DeleteSource(r.Context(), id); errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "source not found")
			return
		} else if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rt.logf("[ChatGPT] Import source deleted | ID = %s", id)
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /sources/{id}/sync", func(w http.ResponseWriter, r *http.Request) {
		src, err := rt.repo.GetSource(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrNotFound) {
			writeAdminError(w, http.StatusNotFound, "source not found")
			return
		}
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		res, serr := rt.SyncSource(r.Context(), src)
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		if serr != nil {
			writeGatewayJSON(w, http.StatusOK, map[string]any{
				"ok":     false,
				"error":  serr.Error(),
				"result": res,
			})
			return
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"result": res,
		})
	})

	// Proxy connectivity check
	mux.HandleFunc("POST /proxy/test", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ProxyURL string `json:"proxy_url"`
		}
		_ = decodeAdminBody(r, &body)
		res := rt.proxy.TestProxy(r.Context(), body.ProxyURL)
		okVal, _ := res["ok"].(bool)
		redactedProxy := firstNonEmpty(security.RedactURL(NormalizeProxyURL(body.ProxyURL)), "(global)")
		if okVal {
			rt.logf("[ChatGPT] Proxy test passed | Proxy = %s | Status = %v", redactedProxy, res["status"])
		} else {
			rt.logWarnf("[ChatGPT] Proxy test failed | Proxy = %s | Error = %v", redactedProxy, res["error"])
		}
		writeGatewayJSON(w, http.StatusOK, res)
	})

	// Models catalog management (text-only)
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, _ *http.Request) {
		cfg := rt.ConfigSnapshot()
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"models":             rt.AllModels(),
			"new_models_default": cfg.NewModelsDefault,
			"exclude_models":     cfg.ExcludeModels,
			"expose_models":      cfg.ExposeModels,
			"catalog_updated_at": rt.CatalogUpdatedAt(),
		})
	})

	mux.HandleFunc("PUT /models", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			NewModelsDefault *string  `json:"new_models_default"`
			ExcludeModels    []string `json:"exclude_models"`
			ExposeModels     []string `json:"expose_models"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		updated, err := rt.UpdateConfig(func(c *PersistedConfig) {
			if body.NewModelsDefault != nil {
				c.NewModelsDefault = *body.NewModelsDefault
			}
			if body.ExcludeModels != nil {
				c.ExcludeModels = body.ExcludeModels
			}
			if body.ExposeModels != nil {
				c.ExposeModels = body.ExposeModels
			}
		})
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rt.logf("[ChatGPT] Model visibility updated | Default = %s | Exposed = %d | Excluded = %d",
			updated.NewModelsDefault, len(updated.ExposeModels), len(updated.ExcludeModels))
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"models":             rt.AllModels(),
			"new_models_default": updated.NewModelsDefault,
			"exclude_models":     updated.ExcludeModels,
			"expose_models":      updated.ExposeModels,
		})
	})

	mux.HandleFunc("POST /models/refresh", func(w http.ResponseWriter, r *http.Request) {
		count, err := rt.RefreshCatalog(r.Context())
		if err != nil {
			rt.logErrf("[ChatGPT] Catalog refresh failed | Error = %v", err)
			writeAdminError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeGatewayJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"count":  count,
			"models": rt.AllModels(),
		})
	})

	// Settings
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, _ *http.Request) {
		writeGatewayJSON(w, http.StatusOK, settingsView(rt.ConfigSnapshot()))
	})

	mux.HandleFunc("PUT /settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DefaultModel       *string `json:"default_model"`
			ThinkingEffort     *string `json:"thinking_effort"`
			SystemPrompt       *string `json:"system_prompt"`
			ProxyURL           *string `json:"proxy_url"`
			ClearanceMode      *string `json:"clearance_mode"`
			FlareSolverrURL    *string `json:"flaresolverr_url"`
			CFClearance        *string `json:"cf_clearance"`
			CFCookies          *string `json:"cf_cookies"`
			ClearCFClearance   bool    `json:"clear_cf_clearance"`
			ClearCFCookies     bool    `json:"clear_cf_cookies"`
			ClearanceUserAgent *string `json:"clearance_user_agent"`
			AutoRefresh        *bool   `json:"auto_refresh"`
			RefreshIntervalMin *int    `json:"refresh_interval_min"`
			AutoRemoveInvalid  *bool   `json:"auto_remove_invalid"`
			RemoveConversation *bool   `json:"remove_conversation"`
			TimeoutSec         *int    `json:"timeout_sec"`
			Debug              *bool   `json:"debug"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		updated, err := rt.UpdateConfig(func(c *PersistedConfig) {
			if body.DefaultModel != nil {
				c.DefaultModel = *body.DefaultModel
			}
			if body.ThinkingEffort != nil {
				c.ThinkingEffort = *body.ThinkingEffort
			}
			if body.SystemPrompt != nil {
				c.SystemPrompt = *body.SystemPrompt
			}
			if body.ProxyURL != nil {
				trimmedProxy := strings.TrimSpace(*body.ProxyURL)
				if !IsMaskedProxyPlaceholder(trimmedProxy) {
					if trimmedProxy == "" {
						c.ProxyURL = ""
					} else {
						c.ProxyURL = NormalizeProxyURL(trimmedProxy)
					}
				}
			}
			if body.ClearanceMode != nil {
				c.ClearanceMode = *body.ClearanceMode
			}
			if body.FlareSolverrURL != nil {
				c.FlareSolverrURL = *body.FlareSolverrURL
			}
			if body.ClearCFClearance {
				c.CFClearance = ""
			} else if body.CFClearance != nil && strings.TrimSpace(*body.CFClearance) != "" {
				c.CFClearance = strings.TrimSpace(*body.CFClearance)
			}
			if body.ClearCFCookies {
				c.CFCookies = ""
			} else if body.CFCookies != nil && strings.TrimSpace(*body.CFCookies) != "" {
				c.CFCookies = strings.TrimSpace(*body.CFCookies)
			}
			if body.ClearanceUserAgent != nil {
				c.ClearanceUserAgent = strings.TrimSpace(*body.ClearanceUserAgent)
			}
			if body.AutoRefresh != nil {
				v := *body.AutoRefresh
				c.AutoRefresh = &v
			}
			if body.RefreshIntervalMin != nil {
				c.RefreshIntervalMin = *body.RefreshIntervalMin
			}
			if body.AutoRemoveInvalid != nil {
				c.AutoRemoveInvalid = *body.AutoRemoveInvalid
			}
			if body.RemoveConversation != nil {
				v := *body.RemoveConversation
				c.RemoveConversation = &v
			}
			if body.TimeoutSec != nil {
				c.TimeoutSec = *body.TimeoutSec
			}
			if body.Debug != nil {
				c.Debug = *body.Debug
			}
		})
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rt.proxy.ResetClients()
		rt.logf("[ChatGPT] Settings updated | DefaultModel = %s | ClearanceMode = %s | Proxy = %s",
			updated.DefaultModel, updated.ClearanceMode, firstNonEmpty(security.RedactURL(updated.ProxyURL), "none"))
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeGatewayJSON(w, http.StatusOK, settingsView(updated))
	})

	mux.HandleFunc("GET /logs", func(w http.ResponseWriter, _ *http.Request) {
		writeGatewayJSON(w, http.StatusOK, map[string]any{"logs": rt.logs.Snapshot()})
	})

	return mux
}

func settingsView(cfg PersistedConfig) map[string]any {
	return map[string]any{
		"default_model":   cfg.DefaultModel,
		"thinking_effort": cfg.ThinkingEffort,
		"system_prompt":   cfg.SystemPrompt,
		"proxy_url": func() string {
			if strings.TrimSpace(cfg.ProxyURL) == "" {
				return ""
			}
			return security.RedactURL(NormalizeProxyURL(cfg.ProxyURL))
		}(),
		"clearance_mode":          cfg.ClearanceMode,
		"flaresolverr_url":        cfg.FlareSolverrURL,
		"cf_clearance_configured": cfg.CFClearance != "",
		"cf_cookies_configured":   cfg.CFCookies != "",
		"clearance_user_agent":    cfg.ClearanceUserAgent,
		"auto_refresh":            cfg.AutoRefreshEnabled(),
		"refresh_interval_min":    cfg.RefreshIntervalMin,
		"auto_remove_invalid":     cfg.AutoRemoveInvalid,
		"remove_conversation":     cfg.RemoveConversationEnabled(),
		"timeout_sec":             cfg.TimeoutSec,
		"debug":                   cfg.Debug,
	}
}

func decodeAdminBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func memorySettingsResponse(settings MemorySettings, acct Account) map[string]any {
	resp := map[string]any{
		"memory_enabled": settings.MemoryEnabled,
		"account":        acct.View(),
	}
	if settings.MemoryOptedOut != nil {
		resp["memory_opted_out"] = *settings.MemoryOptedOut
	}
	return resp
}

func writeAccountActionError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		writeAdminError(w, http.StatusNotFound, "account not found")
		return
	}
	if errors.Is(err, ErrTokenInvalidated) {
		writeAdminError(w, http.StatusBadGateway, "account token is invalid; re-authenticate or import fresh credentials")
		return
	}
	writeAdminError(w, http.StatusBadGateway, err.Error())
}

func writeAdminError(w http.ResponseWriter, status int, msg string) {
	writeGatewayJSON(w, status, map[string]any{"error": msg})
}
