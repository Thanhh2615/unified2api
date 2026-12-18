package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"unified2api/internal/security"
)

// AdminCallbacks injects Hub security/redaction hooks without importing internal/hub.
type AdminCallbacks struct {
	VerifyPassword         func(password string) bool
	RequireReauthForReveal func() bool
	RefreshSecrets         func()
}

func (cb AdminCallbacks) shouldRequireRevealReauth() bool {
	return cb.RequireReauthForReveal == nil || cb.RequireReauthForReveal()
}

// AdminHandler returns the complete CodeBuddy Admin HTTP mux mounted under /api/providers/codebuddy/*.
func (rt *Runtime) AdminHandler(cb AdminCallbacks) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /overview", rt.handleAdminOverview)
	mux.HandleFunc("GET /accounts", rt.handleAdminAccountsList)
	mux.HandleFunc("POST /accounts", rt.handleAdminAccountAdd(cb))
	mux.HandleFunc("POST /accounts/import", rt.handleAdminAccountsImport(cb))
	mux.HandleFunc("POST /accounts/test-all", rt.handleAdminAccountsTestAll)
	mux.HandleFunc("POST /accounts/delete-invalid", rt.handleAdminAccountsDeleteInvalid(cb))
	mux.HandleFunc("POST /accounts/export", rt.handleAdminAccountsExport(cb))
	mux.HandleFunc("PATCH /accounts/{id}", rt.handleAdminAccountPatch(cb))
	mux.HandleFunc("DELETE /accounts/{id}", rt.handleAdminAccountDelete(cb))
	mux.HandleFunc("POST /accounts/{id}/test", rt.handleAdminAccountTest)
	mux.HandleFunc("POST /accounts/{id}/refresh", rt.handleAdminAccountRefresh(cb))
	mux.HandleFunc("POST /accounts/{id}/quota", rt.handleAdminAccountQuota)
	mux.HandleFunc("POST /accounts/{id}/checkin", rt.handleAdminAccountCheckin)
	mux.HandleFunc("POST /accounts/{id}/appeal", rt.handleAdminAccountAppeal)
	mux.HandleFunc("POST /accounts/{id}/reveal", rt.handleAdminAccountReveal(cb))
	mux.HandleFunc("POST /quotas/refresh", rt.handleAdminQuotasRefreshAll)
	mux.HandleFunc("POST /checkin/all", rt.handleAdminCheckinAll)
	mux.HandleFunc("POST /proxy/test", rt.handleAdminProxyTest)
	mux.HandleFunc("POST /oauth/start", rt.handleAdminOAuthStart)
	mux.HandleFunc("GET /oauth/poll", rt.handleAdminOAuthPoll(cb))
	mux.HandleFunc("POST /oauth/poll", rt.handleAdminOAuthPoll(cb))
	mux.HandleFunc("POST /oauth/cancel", rt.handleAdminOAuthCancel)
	mux.HandleFunc("GET /models", rt.handleAdminModelsGet)
	mux.HandleFunc("PUT /models", rt.handleAdminModelsPut)
	mux.HandleFunc("POST /models/refresh", rt.handleAdminModelsRefresh)
	mux.HandleFunc("GET /settings", rt.handleAdminSettingsGet)
	mux.HandleFunc("PUT /settings", rt.handleAdminSettingsPut)
	mux.HandleFunc("GET /logs", rt.handleAdminLogs)
	return mux
}

func writeAdminJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAdminError(w http.ResponseWriter, status int, msg string) {
	writeAdminJSON(w, status, map[string]any{"error": msg})
}

func decodeAdminBody(r *http.Request, target any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("request body is required")
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func (rt *Runtime) handleAdminOverview(w http.ResponseWriter, _ *http.Request) {
	cfg := rt.ConfigSnapshot()
	stats := rt.pool.DetailedStats()
	reqs, promptTok, compTok := rt.UsageTotals()
	catalog := rt.catalog.Get()
	exposed := rt.Models(AccountScope{})

	writeAdminJSON(w, http.StatusOK, map[string]any{
		"version":                 Version,
		"uptime_seconds":          rt.UptimeSeconds(),
		"enabled":                 rt.Enabled(),
		"default_region":          cfg.DefaultRegion,
		"auto_checkin":            cfg.AutoCheckin,
		"auto_checkin_hour":       cfg.AutoCheckinHour,
		"server_tools_enabled":    cfg.ServerToolsActive(),
		"sanitize_agent_prompt":   cfg.SanitizeAgentPromptActive(),
		"thinking_ladder_enabled": cfg.ThinkingLadderActive(),
		"prompt_cache_enabled":    cfg.PromptCacheActive(),
		"accounts":                stats,
		"models": map[string]any{
			"loaded":    len(catalog),
			"available": len(exposed),
			"dynamic":   rt.catalog.DynamicCount(),
		},
		"usage": map[string]any{
			"total_requests":    reqs,
			"prompt_tokens":     promptTok,
			"completion_tokens": compTok,
		},
	})
}

func (rt *Runtime) handleAdminAccountsList(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"accounts": rt.pool.Views(),
	})
}

func (rt *Runtime) handleAdminAccountAdd(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name         string `json:"name"`
			Region       string `json:"region"`
			APIKey       string `json:"api_key"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			Domain       string `json:"domain"`
			EnterpriseID string `json:"enterprise_id"`
			Proxy        string `json:"proxy"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if proxy := strings.TrimSpace(body.Proxy); proxy != "" {
			if IsMaskedProxyPlaceholder(proxy) {
				writeAdminError(w, http.StatusBadRequest, "masked proxy cannot be used for a new account")
				return
			}
			if _, err := parseConfiguredProxy(proxy); err != nil {
				writeAdminError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		cfg := rt.ConfigSnapshot()
		reg := NormalizeRegion(firstNonEmpty(body.Region, cfg.DefaultRegion))

		var acct Account
		if key := strings.TrimSpace(body.APIKey); key != "" {
			if !strings.HasPrefix(key, "ck_") {
				writeAdminError(w, http.StatusBadRequest, "CodeBuddy API key must start with ck_")
				return
			}
			acct = Account{
				Name:         strings.TrimSpace(body.Name),
				Enabled:      true,
				Region:       reg,
				AuthKind:     AuthKindAPIKey,
				APIKey:       key,
				Domain:       NormalizeDomain(body.Domain),
				EnterpriseID: strings.TrimSpace(body.EnterpriseID),
				Proxy:        NormalizeProxyURL(body.Proxy),
				CreatedAt:    time.Now().UTC(),
				UpdatedAt:    time.Now().UTC(),
			}
		} else if tok := strings.TrimSpace(body.AccessToken); tok != "" {
			acct = buildAccountFromTokens(tok, strings.TrimSpace(body.RefreshToken), 0, body.Domain, "", body.EnterpriseID, "", reg)
			acct.Proxy = NormalizeProxyURL(body.Proxy)
			if strings.TrimSpace(body.Name) != "" {
				acct.Name = strings.TrimSpace(body.Name)
			}
		} else {
			writeAdminError(w, http.StatusBadRequest, "api_key or access_token is required")
			return
		}

		saved, _, err := rt.pool.Upsert(acct, false)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errDuplicateAccount) {
				status = http.StatusConflict
			}
			writeAdminError(w, status, err.Error())
			return
		}
		if err := rt.PersistConfig(); err != nil {
			rt.pool.Remove(saved.ID)
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		rt.triggerCatalogRefreshAsync()
		rt.logf("[CodeBuddy] Added account %q (region=%s, auth=%s)", saved.Name, saved.Region, saved.AuthKind)
		writeAdminJSON(w, http.StatusCreated, toAccountView(&saved, time.Now().UTC()))
	}
}

func (rt *Runtime) handleAdminAccountsImport(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content string `json:"content"`
			Region  string `json:"region"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		cfg := rt.ConfigSnapshot()
		defaultRegion := NormalizeRegion(firstNonEmpty(body.Region, cfg.DefaultRegion))
		parsed, err := ParseImportPayload(body.Content, defaultRegion)
		if err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		added, updated := 0, 0
		for _, acct := range parsed {
			_, wasUpdate, err := rt.pool.Upsert(acct, true)
			if err != nil {
				continue
			}
			if wasUpdate {
				updated++
			} else {
				added++
			}
		}
		if err := rt.PersistConfig(); err != nil {
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		if added > 0 || updated > 0 {
			rt.triggerCatalogRefreshAsync()
		}
		rt.logf("[CodeBuddy] Imported credentials (added=%d, updated=%d)", added, updated)
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"added":    added,
			"updated":  updated,
			"accounts": rt.pool.Views(),
		})
	}
}

func (rt *Runtime) handleAdminAccountPatch(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		var body struct {
			Name    *string `json:"name"`
			Enabled *bool   `json:"enabled"`
			Region  *string `json:"region"`
			Proxy   *string `json:"proxy"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if body.Proxy != nil && strings.TrimSpace(*body.Proxy) != "" && !IsMaskedProxyPlaceholder(*body.Proxy) {
			if _, err := parseConfiguredProxy(*body.Proxy); err != nil {
				writeAdminError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		proxyMutated := false
		updated, ok := rt.pool.Update(id, func(a *Account) {
			if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
				a.Name = strings.TrimSpace(*body.Name)
			}
			if body.Enabled != nil {
				a.Enabled = *body.Enabled
				if *body.Enabled {
					a.FailCount = 0
					a.LastError = ""
					a.CooldownUntil = nil
					rt.setInvalidByTest(id, false)
				}
			}
			if body.Region != nil && strings.TrimSpace(*body.Region) != "" {
				a.Region = NormalizeRegion(*body.Region)
			}
			if body.Proxy != nil {
				trimmedProxy := strings.TrimSpace(*body.Proxy)
				if !IsMaskedProxyPlaceholder(trimmedProxy) {
					a.Proxy = NormalizeProxyURL(trimmedProxy)
					proxyMutated = true
				}
			}
		})
		if !ok {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		if err := rt.PersistConfig(); err != nil {
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		rt.logf("[CodeBuddy] Updated account | Account = %s", codeBuddyAccountLabel(updated))
		if proxyMutated {
			rt.notifySecretsChanged()
			if cb.RefreshSecrets != nil {
				cb.RefreshSecrets()
			}
		}
		writeAdminJSON(w, http.StatusOK, toAccountView(&updated, time.Now().UTC()))
	}
}

func (rt *Runtime) handleAdminAccountDelete(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if !rt.pool.Remove(id) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		rt.setInvalidByTest(id, false)
		if err := rt.PersistConfig(); err != nil {
			rt.logErrf("[CodeBuddy] Failed saving config after deleting account %s | Error = %v", id, err)
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		rt.logf("[CodeBuddy] Deleted account | ID = %s", id)
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}

func (rt *Runtime) handleAdminAccountTest(w http.ResponseWriter, r *http.Request) {
	res, err := rt.TestAccount(r.Context(), r.PathValue("id"))
	if err != nil {
		writeAdminError(w, http.StatusNotFound, "account not found")
		return
	}
	writeAdminJSON(w, http.StatusOK, res)
}

func (rt *Runtime) handleAdminAccountsTestAll(w http.ResponseWriter, r *http.Request) {
	writeAdminJSON(w, http.StatusOK, rt.TestAllAccounts(r.Context()))
}

func (rt *Runtime) handleAdminAccountsDeleteInvalid(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		removed, err := rt.DeleteInvalidAccounts()
		if err != nil {
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		if removed > 0 && cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{"removed": removed})
	}
}

func (rt *Runtime) handleAdminAccountsExport(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string   `json:"password"`
			IDs      []string `json:"ids"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if cb.shouldRequireRevealReauth() {
			if cb.VerifyPassword == nil || !cb.VerifyPassword(body.Password) {
				writeAdminError(w, http.StatusForbidden, "invalid admin password")
				return
			}
		}
		filter := make(map[string]struct{}, len(body.IDs))
		for _, rawID := range body.IDs {
			if trimmed := strings.TrimSpace(rawID); trimmed != "" {
				filter[trimmed] = struct{}{}
			}
		}
		accts := rt.pool.SnapshotAccounts()
		out := make([]map[string]any, 0, len(accts))
		for _, a := range accts {
			if len(filter) > 0 {
				if _, ok := filter[a.ID]; !ok {
					continue
				}
			}
			out = append(out, map[string]any{
				"id":            a.ID,
				"name":          a.Name,
				"region":        a.Region,
				"auth_kind":     a.AuthKind,
				"api_key":       a.APIKey,
				"access_token":  a.AccessToken,
				"refresh_token": a.RefreshToken,
				"email":         a.Email,
				"domain":        a.Domain,
			})
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{"accounts": out})
	}
}

func (rt *Runtime) handleAdminProxyTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProxyURL string `json:"proxy_url"`
	}
	_ = decodeAdminBody(r, &body)
	writeAdminJSON(w, http.StatusOK, rt.TestProxyConnection(r.Context(), body.ProxyURL))
}

func (rt *Runtime) handleAdminAccountRefresh(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		acct, ok := rt.pool.Get(strings.TrimSpace(r.PathValue("id")))
		if !ok {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		refreshed, err := rt.oauth.RefreshAccount(r.Context(), acct)
		if err != nil {
			rt.logErrf("[CodeBuddy] OAuth refresh failed | Account = %s | Error = %v", codeBuddyAccountLabel(acct), err)
			writeAdminError(w, http.StatusBadGateway, err.Error())
			return
		}
		updated, applied := rt.pool.ApplyRefreshedAccount(acct, refreshed)
		if !applied {
			writeAdminError(w, http.StatusConflict, "account credentials changed during refresh")
			return
		}
		updated, _ = rt.pool.Update(acct.ID, func(a *Account) {
			a.LastError = ""
			a.FailCount = 0
			a.CooldownUntil = nil
		})
		_ = rt.PersistConfig()
		rt.logf("[CodeBuddy] Refreshed OAuth token | Account = %s", codeBuddyAccountLabel(updated))
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeAdminJSON(w, http.StatusOK, toAccountView(&updated, time.Now().UTC()))
	}
}

func (rt *Runtime) handleAdminAccountQuota(w http.ResponseWriter, r *http.Request) {
	acct, ok := rt.pool.Get(strings.TrimSpace(r.PathValue("id")))
	if !ok {
		writeAdminError(w, http.StatusNotFound, "account not found")
		return
	}
	snap := rt.quotas.FetchQuota(r.Context(), acct)
	updated, _ := rt.pool.Update(acct.ID, func(a *Account) {
		cp := snap
		a.Quota = &cp
	})
	_ = rt.PersistConfig()
	writeAdminJSON(w, http.StatusOK, toAccountView(&updated, time.Now().UTC()))
}

func (rt *Runtime) handleAdminAccountCheckin(w http.ResponseWriter, r *http.Request) {
	acct, ok := rt.pool.Get(strings.TrimSpace(r.PathValue("id")))
	if !ok {
		writeAdminError(w, http.StatusNotFound, "account not found")
		return
	}
	rec := rt.quotas.PerformCheckin(r.Context(), acct)
	updated, _ := rt.pool.Update(acct.ID, func(a *Account) {
		cp := rec
		a.Checkin = &cp
	})
	_ = rt.PersistConfig()
	writeAdminJSON(w, http.StatusOK, toAccountView(&updated, time.Now().UTC()))
}

func (rt *Runtime) handleAdminAccountAppeal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content string `json:"content"`
		Mode    string `json:"mode"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeAdminError(w, http.StatusBadRequest, "read request body: "+err.Error())
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeAdminError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
				return
			}
		}
	}
	linkOnly := strings.EqualFold(strings.TrimSpace(body.Mode), "link_only")
	res, err := rt.SubmitQuickAppeal(r.Context(), r.PathValue("id"), body.Content, linkOnly)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errAccountNotFound) {
			status = http.StatusNotFound
		}
		writeAdminError(w, status, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, res)
}

func (rt *Runtime) handleAdminAccountReveal(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if cb.shouldRequireRevealReauth() {
			if cb.VerifyPassword == nil || !cb.VerifyPassword(body.Password) {
				writeAdminError(w, http.StatusForbidden, "invalid admin password")
				return
			}
		}
		acct, ok := rt.pool.Get(strings.TrimSpace(r.PathValue("id")))
		if !ok {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"id":            acct.ID,
			"name":          acct.Name,
			"auth_kind":     acct.AuthKind,
			"api_key":       acct.APIKey,
			"access_token":  acct.AccessToken,
			"refresh_token": acct.RefreshToken,
		})
	}
}

func (rt *Runtime) handleAdminQuotasRefreshAll(w http.ResponseWriter, r *http.Request) {
	accounts := rt.pool.SnapshotAccounts()
	processed := 0
	for _, acct := range accounts {
		if !acct.Enabled {
			continue
		}
		if processed > 0 && !rt.waitBatchJitter(r.Context()) {
			break
		}
		processed++
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		snap := rt.quotas.FetchQuota(ctx, acct)
		cancel()
		rt.pool.Update(acct.ID, func(a *Account) {
			cp := snap
			a.Quota = &cp
		})
	}
	_ = rt.PersistConfig()
	writeAdminJSON(w, http.StatusOK, map[string]any{"accounts": rt.pool.Views()})
}

func (rt *Runtime) handleAdminCheckinAll(w http.ResponseWriter, r *http.Request) {
	accounts := rt.pool.SnapshotAccounts()
	processed := 0
	for _, acct := range accounts {
		if !acct.Enabled || acct.AuthKind != AuthKindOAuth {
			continue
		}
		if processed > 0 && !rt.waitBatchJitter(r.Context()) {
			break
		}
		processed++
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		rec := rt.quotas.PerformCheckin(ctx, acct)
		cancel()
		rt.pool.Update(acct.ID, func(a *Account) {
			cp := rec
			a.Checkin = &cp
		})
	}
	_ = rt.PersistConfig()
	writeAdminJSON(w, http.StatusOK, map[string]any{"accounts": rt.pool.Views()})
}

func (rt *Runtime) handleAdminOAuthStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Region string `json:"region"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	}
	cfg := rt.ConfigSnapshot()
	region := NormalizeRegion(firstNonEmpty(body.Region, cfg.DefaultRegion))
	sess, err := rt.oauth.StartLogin(r.Context(), region)
	if err != nil {
		rt.logErrf("[CodeBuddy] OAuth login start failed | Region = %s | Error = %v", region, err)
		writeAdminError(w, http.StatusBadGateway, err.Error())
		return
	}
	rt.logf("[CodeBuddy] OAuth login started | Region = %s", region)
	writeAdminJSON(w, http.StatusOK, sess)
}

func (rt *Runtime) handleAdminOAuthPoll(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		state := strings.TrimSpace(r.URL.Query().Get("state"))
		if state == "" && r.Body != nil {
			var body struct {
				State     string `json:"state"`
				AuthState string `json:"auth_state"`
			}
			_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
			state = firstNonEmpty(body.AuthState, body.State)
		}
		sess, err := rt.oauth.PollLoginWithCommit(r.Context(), state, func(acct Account) (Account, error) {
			saved, _, uerr := rt.pool.Upsert(acct, true)
			if uerr != nil {
				rt.logErrf("[CodeBuddy] OAuth upsert failed | Error = %v", uerr)
				return Account{}, fmt.Errorf("save oauth account: %w", uerr)
			}
			if perr := rt.PersistConfig(); perr != nil {
				rt.logErrf("[CodeBuddy] OAuth persist config failed | Account = %s | Error = %v", saved.Name, perr)
				return Account{}, fmt.Errorf("persist oauth account: %w", perr)
			}
			rt.notifySecretsChanged()
			if cb.RefreshSecrets != nil {
				cb.RefreshSecrets()
			}
			rt.triggerCatalogRefreshAsync()
			rt.logf("[CodeBuddy] OAuth login succeeded for %s (region=%s)", saved.Name, saved.Region)
			return saved, nil
		})
		if err != nil {
			if IsTransientOAuthPollError(err) {
				rt.logWarnf("[CodeBuddy] OAuth poll temporary failure | Error = %v", err)
				if sess != nil {
					pending := *sess
					pending.Status = "pending"
					pending.Error = err.Error()
					writeAdminJSON(w, http.StatusOK, &pending)
					return
				}
				writeAdminJSON(w, http.StatusOK, map[string]any{
					"auth_state": state,
					"status":     "pending",
					"error":      err.Error(),
				})
				return
			}
			rt.logWarnf("[CodeBuddy] OAuth poll failed | Error = %v", err)
			if sess != nil {
				failed := *sess
				failed.Status = "error"
				failed.Error = err.Error()
				writeAdminJSON(w, http.StatusOK, &failed)
				return
			}
			writeAdminJSON(w, http.StatusOK, map[string]any{
				"auth_state": state,
				"status":     "error",
				"error":      err.Error(),
			})
			return
		}
		writeAdminJSON(w, http.StatusOK, sess)
	}
}

func (rt *Runtime) handleAdminOAuthCancel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AuthState string `json:"auth_state"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	}
	rt.oauth.Cancel(strings.TrimSpace(body.AuthState))
	rt.logf("[CodeBuddy] OAuth login canceled")
	writeAdminJSON(w, http.StatusOK, map[string]any{"cancelled": true})
}

func (rt *Runtime) handleAdminModelsGet(w http.ResponseWriter, r *http.Request) {
	rt.EnsureCatalogLoaded(r.Context())
	rt.writeAdminModelsResponse(w)
}

func (rt *Runtime) writeAdminModelsResponse(w http.ResponseWriter) {
	cfg := rt.ConfigSnapshot()
	catalog := rt.catalog.Get()
	items := make([]map[string]any, 0, len(catalog))
	for _, m := range catalog {
		items = append(items, map[string]any{
			"id":                 m.ID,
			"name":               m.Name,
			"vendor":             m.Vendor,
			"region":             m.Region,
			"context_window":     m.ContextWindow,
			"max_output_tokens":  m.MaxOutputTokens,
			"supports_reasoning": m.SupportsReasoning,
			"supported_efforts":  m.SupportedEfforts,
			"default_effort":     m.DefaultEffort,
			"supports_images":    m.SupportsImages,
			"supports_tools":     m.SupportsTools,
			"is_free":            m.IsFree,
			"is_enterprise":      m.IsEnterprise,
			"exposed":            IsModelExposed(m.ID, cfg),
		})
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"models":             items,
		"new_models_default": cfg.NewModelsDefault,
		"exclude_models":     cfg.ExcludeModels,
		"expose_models":      cfg.ExposeModels,
		"catalog_error":      rt.catalog.LastError(),
		"dynamic_count":      rt.catalog.DynamicCount(),
	})
}

func (rt *Runtime) handleAdminModelsPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Exposed []string `json:"exposed"`
	}
	if err := decodeAdminBody(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	exposedSet := map[string]bool{}
	for _, id := range body.Exposed {
		if t := strings.TrimSpace(id); t != "" {
			exposedSet[t] = true
		}
	}
	catalog := rt.catalog.Get()
	rt.cfgMu.Lock()
	if rt.cfg.NewModelsDefault == NewModelsHide {
		next := make([]string, 0, len(exposedSet))
		for id := range exposedSet {
			next = append(next, id)
		}
		rt.cfg.ExposeModels = next
	} else {
		excludes := make([]string, 0)
		for _, m := range catalog {
			if !exposedSet[m.ID] {
				excludes = append(excludes, m.ID)
			}
		}
		rt.cfg.ExcludeModels = excludes
	}
	rt.cfgMu.Unlock()

	if err := rt.PersistConfig(); err != nil {
		writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
		return
	}
	rt.logf("[CodeBuddy] Updated model visibility | Exposed = %d", len(exposedSet))
	rt.writeAdminModelsResponse(w)
}

func (rt *Runtime) handleAdminModelsRefresh(w http.ResponseWriter, r *http.Request) {
	count, err := rt.RefreshCatalog(r.Context())
	if err != nil {
		rt.logErrf("[CodeBuddy] Model catalog refresh failed: %v", err)
	} else {
		rt.logf("[CodeBuddy] Model catalog refreshed | Models = %d", count)
	}
	rt.writeAdminModelsResponse(w)
}

func (rt *Runtime) handleAdminSettingsGet(w http.ResponseWriter, _ *http.Request) {
	cfg := rt.ConfigSnapshot()
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"default_region":          cfg.DefaultRegion,
		"auto_checkin":            cfg.AutoCheckin,
		"auto_checkin_hour":       cfg.AutoCheckinHour,
		"server_tools_enabled":    cfg.ServerToolsActive(),
		"sanitize_agent_prompt":   cfg.SanitizeAgentPromptActive(),
		"thinking_ladder_enabled": cfg.ThinkingLadderActive(),
		"prompt_cache_enabled":    cfg.PromptCacheActive(),
		"proxy_url": func() string {
			if strings.TrimSpace(cfg.ProxyURL) == "" {
				return ""
			}
			return security.RedactURL(NormalizeProxyURL(cfg.ProxyURL))
		}(),
		"new_models_default": cfg.NewModelsDefault,
		"debug":              cfg.Debug,
	})
}

func (rt *Runtime) handleAdminSettingsPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DefaultRegion         *string `json:"default_region"`
		AutoCheckin           *bool   `json:"auto_checkin"`
		AutoCheckinHour       *int    `json:"auto_checkin_hour"`
		ServerToolsEnabled    *bool   `json:"server_tools_enabled"`
		SanitizeAgentPrompt   *bool   `json:"sanitize_agent_prompt"`
		ThinkingLadderEnabled *bool   `json:"thinking_ladder_enabled"`
		PromptCacheEnabled    *bool   `json:"prompt_cache_enabled"`
		ProxyURL              *string `json:"proxy_url"`
		NewModelsDefault      *string `json:"new_models_default"`
		Debug                 *bool   `json:"debug"`
	}
	if err := decodeAdminBody(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}

	if body.ProxyURL != nil {
		proxy := strings.TrimSpace(*body.ProxyURL)
		if proxy != "" && !IsMaskedProxyPlaceholder(proxy) {
			if _, err := parseConfiguredProxy(proxy); err != nil {
				writeAdminError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	}

	rt.settingsMu.Lock()
	defer rt.settingsMu.Unlock()
	rt.cfgMu.Lock()
	if body.DefaultRegion != nil {
		rt.cfg.DefaultRegion = NormalizeRegion(*body.DefaultRegion)
	}
	if body.AutoCheckin != nil {
		rt.cfg.AutoCheckin = *body.AutoCheckin
	}
	if body.AutoCheckinHour != nil && *body.AutoCheckinHour >= 0 && *body.AutoCheckinHour <= 23 {
		rt.cfg.AutoCheckinHour = *body.AutoCheckinHour
	}
	if body.ServerToolsEnabled != nil {
		rt.cfg.ServerToolsEnabled = boolPtr(*body.ServerToolsEnabled)
	}
	if body.SanitizeAgentPrompt != nil {
		rt.cfg.SanitizeAgentPrompt = boolPtr(*body.SanitizeAgentPrompt)
	}
	if body.ThinkingLadderEnabled != nil {
		rt.cfg.ThinkingLadderEnabled = boolPtr(*body.ThinkingLadderEnabled)
	}
	if body.PromptCacheEnabled != nil {
		rt.cfg.PromptCacheEnabled = boolPtr(*body.PromptCacheEnabled)
	}
	proxyChanged := false
	if body.ProxyURL != nil {
		trimmed := strings.TrimSpace(*body.ProxyURL)
		if !IsMaskedProxyPlaceholder(trimmed) {
			norm := NormalizeProxyURL(trimmed)
			if norm != rt.cfg.ProxyURL {
				rt.cfg.ProxyURL = norm
				proxyChanged = true
			}
		}
	}
	if body.NewModelsDefault != nil {
		p := strings.ToLower(strings.TrimSpace(*body.NewModelsDefault))
		if p == NewModelsExpose || p == NewModelsHide {
			rt.cfg.NewModelsDefault = p
		}
	}
	if body.Debug != nil {
		rt.cfg.Debug = *body.Debug
	}
	newProxy := rt.cfg.ProxyURL
	rt.cfgMu.Unlock()

	if proxyChanged {
		rt.rebuildClientsLocked(newProxy)
		rt.notifySecretsChanged()
	}
	if err := rt.PersistConfig(); err != nil {
		writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
		return
	}
	rt.logf("[CodeBuddy] Settings updated")
	rt.handleAdminSettingsGet(w, r)
}

func (rt *Runtime) handleAdminLogs(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"logs": rt.ring.Snapshot(),
	})
}
