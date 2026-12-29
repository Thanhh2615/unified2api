package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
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

type adminOverviewUsage struct {
	TotalRequests    int64 `json:"total_requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

type adminModelsSummary struct {
	Loaded    int `json:"loaded"`
	Available int `json:"available"`
}

type QuotaSummary struct {
	Synced        int        `json:"synced"`
	Exceeded      int        `json:"exceeded"`
	LowBalance    int        `json:"low_balance"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
}

type adminOverview struct {
	Version                string             `json:"version"`
	UptimeSeconds          int64              `json:"uptime_seconds"`
	Enabled                bool               `json:"enabled"`
	BaseURL                string             `json:"base_url"`
	ZDR                    string             `json:"zdr"`
	DisableSessionIdentity bool               `json:"disable_session_identity"`
	NewModelsDefault       string             `json:"new_models_default"`
	Usage                  adminOverviewUsage `json:"usage"`
	Accounts               PoolStats          `json:"accounts"`
	Models                 adminModelsSummary `json:"models"`
	Quotas                 QuotaSummary       `json:"quotas"`
}

type AdminAccount struct {
	AccountView
	UsageSnapshotEntry
	BillingCycles       *AccountCyclesSnapshot `json:"billing_cycles,omitempty"`
	Quota               *AdminQuotaView        `json:"quota"`
	Boosted             *BoostedView           `json:"boosted"`
	AvailableModels     []string               `json:"available_models"`
	AvailableModelCount int                    `json:"available_model_count"`
}

type adminModel struct {
	ID                 string `json:"id"`
	Name               string `json:"name,omitempty"`
	Exposed            bool   `json:"exposed"`
	Category           string `json:"category,omitempty"`
	MinimumPlan        string `json:"minimum_plan,omitempty"`
	MaxOutputTokens    int    `json:"max_output_tokens,omitempty"`
	ContextWindow      int    `json:"context_window,omitempty"`
	Vision             bool   `json:"vision"`
	Thinking           bool   `json:"thinking"`
	ZDR                *bool  `json:"zdr,omitempty"`
	Hidden             bool   `json:"hidden"`
	InPlanIntersection bool   `json:"in_plan_intersection"`
}

type adminSettings struct {
	BaseURL                string   `json:"base_url"`
	ZDR                    string   `json:"zdr"`
	MoatCredits            string   `json:"moat_credits"`
	DisableSessionIdentity bool     `json:"disable_session_identity"`
	Debug                  bool     `json:"debug"`
	NewModelsDefault       string   `json:"new_models_default"`
	ExcludeModels          []string `json:"exclude_models"`
	ExposeModels           []string `json:"expose_models"`
}

type accountTestResult struct {
	OK        bool   `json:"ok"`
	Status    int    `json:"status,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
	Models    int    `json:"models,omitempty"`
	Error     string `json:"error,omitempty"`
}

// QuotaSummaryStats aggregates cached quota status across the pool.
func (rt *Runtime) QuotaSummaryStats() QuotaSummary {
	var summary QuotaSummary
	var latest time.Time
	for _, view := range rt.pool.Views() {
		snap := rt.usage.Quota(view.ID)
		if snap == nil {
			continue
		}
		summary.Synced++
		if snap.Blocked() {
			summary.Exceeded++
		}
		if snap.BelowThreshold {
			summary.LowBalance++
		}
		if snap.LastChecked != nil && snap.LastChecked.After(latest) {
			latest = *snap.LastChecked
		}
	}
	if !latest.IsZero() {
		summary.LastCheckedAt = &latest
	}
	return summary
}

// AdminHandler returns the complete provider Admin HTTP mux mounted under /api/providers/cmdcode/*.
func (rt *Runtime) AdminHandler(cb AdminCallbacks) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /overview", rt.handleAdminOverview)
	mux.HandleFunc("GET /accounts", rt.handleAdminAccountsList)
	mux.HandleFunc("POST /accounts", rt.handleAdminAccountAdd(cb))
	mux.HandleFunc("PATCH /accounts/{id}", rt.handleAdminAccountPatch(cb))
	mux.HandleFunc("DELETE /accounts/{id}", rt.handleAdminAccountDelete(cb))
	mux.HandleFunc("POST /accounts/{id}/test", rt.handleAdminAccountTest)
	mux.HandleFunc("POST /accounts/{id}/quota/refresh", rt.handleAdminAccountQuotaRefresh)
	mux.HandleFunc("POST /accounts/{id}/reveal", rt.handleAdminAccountReveal(cb))
	mux.HandleFunc("POST /quotas/refresh", rt.handleAdminQuotaRefreshAll)
	mux.HandleFunc("GET /models", rt.handleAdminModelsGet)
	mux.HandleFunc("PUT /models", rt.handleAdminModelsPut)
	mux.HandleFunc("POST /models/refresh", rt.handleAdminModelsRefresh)
	mux.HandleFunc("GET /settings", rt.handleAdminSettingsGet)
	mux.HandleFunc("PUT /settings", rt.handleAdminSettingsPut)
	mux.HandleFunc("POST /oauth/start", rt.handleAdminOAuthStart)
	mux.HandleFunc("GET /oauth/status", rt.handleAdminOAuthStatus)
	mux.HandleFunc("POST /oauth/complete", rt.handleAdminOAuthComplete(cb))
	mux.HandleFunc("POST /oauth/cancel", rt.handleAdminOAuthCancel)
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
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return errors.New("request body is required")
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func (rt *Runtime) buildAdminAccount(v AccountView, catalog []ModelInfo) AdminAccount {
	rawSnap := rt.usage.Quota(v.ID)
	avail := AccountAvailableModels(rawSnap, catalog)
	if avail == nil {
		avail = []string{}
	}
	return AdminAccount{
		AccountView:         v,
		UsageSnapshotEntry:  rt.usage.AccountUsage(v.ID),
		BillingCycles:       rt.usage.AccountCycles(v.ID),
		Quota:               rawSnap.ToAdminView(),
		Boosted:             BoostedFor(rawSnap),
		AvailableModels:     avail,
		AvailableModelCount: len(avail),
	}
}

func (rt *Runtime) adminAccountViews() []AdminAccount {
	views := rt.pool.Views()
	catalog := rt.catalog.Get()
	out := make([]AdminAccount, 0, len(views))
	for _, v := range views {
		out = append(out, rt.buildAdminAccount(v, catalog))
	}
	return out
}

func (rt *Runtime) handleAdminOverview(w http.ResponseWriter, _ *http.Request) {
	catalog := rt.catalog.Get()
	available := len(rt.Models(AccountScope{}))
	u := rt.usage.Snapshot()
	overview := adminOverview{
		Version:                Version,
		UptimeSeconds:          rt.UptimeSeconds(),
		Enabled:                rt.Enabled(),
		BaseURL:                rt.cfg.UpstreamBaseURL(),
		ZDR:                    rt.cfg.ZDRMode(),
		DisableSessionIdentity: rt.cfg.SessionIdentityDisabled(),
		NewModelsDefault:       rt.cfg.NewModelsPolicy(),
		Usage: adminOverviewUsage{
			TotalRequests:    u.TotalRequests,
			PromptTokens:     u.PromptTokens,
			CompletionTokens: u.CompletionTokens,
			CacheReadTokens:  u.CacheReadTokens,
			CacheWriteTokens: u.CacheWriteTokens,
		},
		Accounts: rt.pool.DetailedStats(),
		Models:   adminModelsSummary{Loaded: len(catalog), Available: available},
		Quotas:   rt.QuotaSummaryStats(),
	}
	writeAdminJSON(w, http.StatusOK, overview)
}

func (rt *Runtime) handleAdminAccountsList(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, map[string]any{"accounts": rt.adminAccountViews()})
}

func (rt *Runtime) handleAdminAccountAdd(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name              string   `json:"name"`
			APIKey            string   `json:"api_key"`
			PauseBelowCredits *float64 `json:"pause_below_credits"`
			ZDR               *string  `json:"zdr"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		apiKey := strings.TrimSpace(body.APIKey)
		if apiKey == "" {
			writeAdminError(w, http.StatusBadRequest, "api_key is required")
			return
		}
		if body.PauseBelowCredits != nil && *body.PauseBelowCredits < 0 {
			writeAdminError(w, http.StatusBadRequest, "pause_below_credits cannot be negative")
			return
		}
		zdrMode := ZDRInherit
		if body.ZDR != nil {
			norm, ok := normalizeZDRMode(*body.ZDR)
			if !ok {
				writeAdminError(w, http.StatusBadRequest, "zdr must be \"inherit\", \"on\", or \"off\"")
				return
			}
			zdrMode = norm
		}

		name := strings.TrimSpace(body.Name)
		if name == "" {
			name = fmt.Sprintf("account-%d", rt.pool.Len()+1)
		}
		acct, err := rt.pool.Add(name, apiKey, true)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errDuplicateAccount) {
				status = http.StatusConflict
			}
			writeAdminError(w, status, err.Error())
			return
		}
		if body.PauseBelowCredits != nil {
			acct.SetPauseThreshold(*body.PauseBelowCredits)
		}
		if zdrMode != ZDRInherit {
			acct.SetZDRMode(zdrMode)
		}
		if err := rt.PersistConfig(); err != nil {
			rt.pool.Remove(acct.IDValue())
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		if len(rt.catalog.Get()) == 0 && acct.IsEnabled() {
			rt.catalog.Fetch(r.Context(), rt.cfg.UpstreamBaseURL(), acct.KeyValue())
		}
		rt.quotas.RefreshAsync(acct)
		rt.logf("[CmdCode] Account %q added", sanitizeLogField(acct.NameValue()))
		writeAdminJSON(w, http.StatusCreated, rt.buildAdminAccount(acct.View(), rt.catalog.Get()))
	}
}

func (rt *Runtime) handleAdminAccountPatch(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origID := strings.TrimSpace(r.PathValue("id"))
		orig := rt.pool.Get(origID)
		if orig == nil {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		var body struct {
			Enabled           *bool    `json:"enabled"`
			Name              *string  `json:"name"`
			APIKey            *string  `json:"api_key"`
			PauseBelowCredits *float64 `json:"pause_below_credits"`
			ZDR               *string  `json:"zdr"`
			MoatCredits       *string  `json:"moat_credits"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		if body.PauseBelowCredits != nil && *body.PauseBelowCredits < 0 {
			writeAdminError(w, http.StatusBadRequest, "pause_below_credits cannot be negative")
			return
		}
		var normalizedZDR string
		if body.ZDR != nil {
			norm, ok := normalizeZDRMode(*body.ZDR)
			if !ok {
				writeAdminError(w, http.StatusBadRequest, "zdr must be \"inherit\", \"on\", or \"off\"")
				return
			}
			normalizedZDR = norm
		}
		var normalizedMoatCredits string
		if body.MoatCredits != nil {
			norm, ok := normalizeMoatCreditsMode(*body.MoatCredits)
			if !ok {
				writeAdminError(w, http.StatusBadRequest, "moat_credits must be \"inherit\", \"on\", or \"off\"")
				return
			}
			normalizedMoatCredits = norm
		}

		oldName := orig.NameValue()
		wasEnabled := orig.IsEnabled()
		oldPause := orig.PauseThreshold()
		oldZDR := orig.ZDRMode()
		oldMoatCredits := orig.MoatCreditsMode()
		oldKey := orig.KeyValue()
		oldQuota := rt.usage.Quota(origID)

		id := origID
		if body.PauseBelowCredits != nil {
			rt.pool.SetPauseBelowCredits(id, *body.PauseBelowCredits)
		}
		if body.ZDR != nil {
			rt.pool.SetZDR(id, normalizedZDR)
		}
		if body.MoatCredits != nil {
			rt.pool.SetMoatCredits(id, normalizedMoatCredits)
		}
		if body.Enabled != nil {
			rt.pool.SetEnabled(id, *body.Enabled)
		}
		if body.Name != nil {
			rt.pool.Rename(id, strings.TrimSpace(*body.Name))
		}
		keyChanged := false
		if body.APIKey != nil {
			newID, err := rt.pool.SetKey(id, *body.APIKey)
			if err != nil {
				rt.pool.SetPauseBelowCredits(id, oldPause)
				rt.pool.SetZDR(id, oldZDR)
				rt.pool.SetMoatCredits(id, oldMoatCredits)
				rt.pool.SetEnabled(id, wasEnabled)
				rt.pool.Rename(id, oldName)
				status := http.StatusBadRequest
				if errors.Is(err, errDuplicateAccount) {
					status = http.StatusConflict
				}
				writeAdminError(w, status, err.Error())
				return
			}
			rt.usage.MoveAccount(id, newID)
			rt.usage.DropQuota(id)
			id = newID
			keyChanged = true
		}

		if err := rt.PersistConfig(); err != nil {
			if keyChanged && id != origID {
				_, _ = rt.pool.SetKey(id, oldKey)
				rt.usage.MoveAccount(id, origID)
				if oldQuota != nil {
					rt.usage.SetQuota(origID, oldQuota)
				}
			}
			rt.pool.SetPauseBelowCredits(origID, oldPause)
			rt.pool.SetZDR(origID, oldZDR)
			rt.pool.SetMoatCredits(origID, oldMoatCredits)
			rt.pool.SetEnabled(origID, wasEnabled)
			rt.pool.Rename(origID, oldName)
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		if keyChanged {
			_ = rt.usage.Save()
			rt.notifySecretsChanged()
			if cb.RefreshSecrets != nil {
				cb.RefreshSecrets()
			}
		}
		acct := rt.pool.Get(id)
		if acct == nil {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		if rt.Enabled() && acct.IsEnabled() && (!wasEnabled || keyChanged) {
			rt.quotas.RefreshAsync(acct)
			go rt.RefreshCatalog(rt.ctx)
		}
		writeAdminJSON(w, http.StatusOK, rt.buildAdminAccount(acct.View(), rt.catalog.Get()))
	}
}

func (rt *Runtime) handleAdminAccountDelete(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if !rt.pool.Remove(id) {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		rt.usage.DropAccount(id)
		_ = rt.usage.Save()
		if err := rt.PersistConfig(); err != nil {
			writeAdminError(w, http.StatusInternalServerError, "saving config failed: "+err.Error())
			return
		}
		rt.notifySecretsChanged()
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}

func (rt *Runtime) handleAdminAccountTest(w http.ResponseWriter, r *http.Request) {
	acct := rt.pool.Get(strings.TrimSpace(r.PathValue("id")))
	if acct == nil {
		writeAdminError(w, http.StatusNotFound, "account not found")
		return
	}
	res := rt.testAccountKey(r, acct.KeyValue())
	writeAdminJSON(w, http.StatusOK, res)
}

func (rt *Runtime) testAccountKey(r *http.Request, apiKey string) accountTestResult {
	result := accountTestResult{}
	client := rt.catalog.client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	base := strings.TrimRight(rt.cc.BaseURLValue(), "/")
	start := time.Now()
	resp, _, err := doProviderModelsRequest(r.Context(), client, base+"/provider/v1/models?view=client", apiKey, "")
	if err == nil && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound) {
		_ = resp.Body.Close()
		resp, _, err = doProviderModelsRequest(r.Context(), client, base+"/provider/v1/models", apiKey, "")
	}
	result.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		result.Error = scrubQuotaErrorText(err.Error(), apiKey)
		return result
	}
	defer resp.Body.Close()
	result.Status = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024))
		result.Error = scrubQuotaErrorText(strings.TrimSpace(string(body)), apiKey)
		return result
	}
	var list CCProviderModelList
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		result.Error = scrubQuotaErrorText("decode response: "+err.Error(), apiKey)
		return result
	}
	result.OK = true
	// Fixed upstream bug: count list.Items() instead of list.Data so ?view=client models[] is counted.
	result.Models = len(list.Items())
	return result
}

func (rt *Runtime) handleAdminAccountQuotaRefresh(w http.ResponseWriter, r *http.Request) {
	acct := rt.pool.Get(strings.TrimSpace(r.PathValue("id")))
	if acct == nil {
		writeAdminError(w, http.StatusNotFound, "account not found")
		return
	}
	rt.quotas.RefreshAccount(r.Context(), acct)
	writeAdminJSON(w, http.StatusOK, rt.buildAdminAccount(acct.View(), rt.catalog.Get()))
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
			if len(body.Password) > 4096 {
				writeAdminError(w, http.StatusBadRequest, "password is too long")
				return
			}
			if cb.VerifyPassword == nil || !cb.VerifyPassword(body.Password) {
				writeAdminError(w, http.StatusForbidden, "invalid admin password")
				return
			}
		}
		acct := rt.pool.Get(strings.TrimSpace(r.PathValue("id")))
		if acct == nil {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"id":      acct.IDValue(),
			"name":    acct.NameValue(),
			"api_key": acct.KeyValue(),
		})
	}
}

func (rt *Runtime) handleAdminQuotaRefreshAll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	}
	if id := strings.TrimSpace(body.ID); id != "" {
		acct := rt.pool.Get(id)
		if acct == nil {
			writeAdminError(w, http.StatusNotFound, "account not found")
			return
		}
		rt.quotas.RefreshAccount(r.Context(), acct)
		writeAdminJSON(w, http.StatusOK, map[string]any{"accounts": rt.adminAccountViews()})
		return
	}
	queued := rt.quotas.RefreshAllAsync()
	writeAdminJSON(w, http.StatusAccepted, map[string]any{"started": true, "accounts": queued})
}

func hasVision(m ModelInfo) bool {
	for _, mod := range m.InputModalities {
		if strings.EqualFold(strings.TrimSpace(mod), "image") {
			return true
		}
	}
	return false
}

func (rt *Runtime) buildAdminModelsPayload() map[string]any {
	catalog := rt.catalog.Get()
	allowed, _ := rt.poolAllowedModelsScoped(AccountScope{}, catalog)
	models := make([]adminModel, 0, len(catalog))
	for _, m := range catalog {
		var zdr *bool
		if m.ZDR != nil {
			v := *m.ZDR
			zdr = &v
		}
		models = append(models, adminModel{
			ID:                 m.ID,
			Name:               m.Name,
			Exposed:            rt.cfg.IsModelExposed(m.ID),
			Category:           m.Category,
			MinimumPlan:        ModelMinimumPlanLabel(m),
			MaxOutputTokens:    m.MaxOutputTokens,
			ContextWindow:      m.ContextWindow,
			Vision:             hasVision(m),
			Thinking:           len(m.ReasoningEfforts) > 0,
			ZDR:                zdr,
			Hidden:             m.Hidden,
			InPlanIntersection: allowed == nil || allowed[m.ID],
		})
	}
	payload := map[string]any{
		"models":                   models,
		"exclude_models":           rt.cfg.Excludes(),
		"expose_models":            rt.cfg.Exposed(),
		"new_models_default":       rt.cfg.NewModelsPolicy(),
		"plan_intersection_active": allowed != nil,
		"plan_intersection_count":  len(allowed),
	}
	if len(catalog) == 0 {
		if errMsg := strings.TrimSpace(rt.scrubSecret(rt.catalog.LastError())); errMsg != "" {
			payload["catalog_error"] = errMsg
		}
	}
	return payload
}

func (rt *Runtime) handleAdminModelsGet(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, rt.buildAdminModelsPayload())
}

func (rt *Runtime) handleAdminModelsRefresh(w http.ResponseWriter, r *http.Request) {
	count, err := rt.RefreshCatalogWithErr(r.Context())
	if err != nil && count == 0 {
		writeAdminError(w, http.StatusBadGateway, rt.scrubSecret(err.Error()))
		return
	}
	payload := rt.buildAdminModelsPayload()
	payload["refreshed"] = err == nil
	if err != nil {
		payload["refresh_error"] = rt.scrubSecret(err.Error())
	}
	writeAdminJSON(w, http.StatusOK, payload)
}

func (rt *Runtime) handleAdminModelsPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Exposed []string `json:"exposed"`
	}
	if err := decodeAdminBody(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	exposed := make(map[string]bool, len(body.Exposed))
	for _, id := range body.Exposed {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			exposed[trimmed] = true
		}
	}

	catalog := rt.catalog.Get()
	policy := rt.cfg.NewModelsPolicy()
	if policy == NewModelsHide {
		nextExposed := make([]string, 0, len(body.Exposed))
		known := make(map[string]bool, len(catalog))
		seen := make(map[string]bool, len(body.Exposed))
		if len(catalog) > 0 {
			for _, m := range catalog {
				known[m.ID] = true
				if exposed[m.ID] && !seen[m.ID] {
					nextExposed = append(nextExposed, m.ID)
					seen[m.ID] = true
				}
			}
			for _, e := range rt.cfg.Exposed() {
				if !known[e] && !seen[e] {
					nextExposed = append(nextExposed, e)
					seen[e] = true
				}
			}
		} else {
			for _, id := range body.Exposed {
				id = strings.TrimSpace(id)
				if id != "" && !seen[id] {
					nextExposed = append(nextExposed, id)
					seen[id] = true
				}
			}
		}
		rt.cfg.SetExposed(nextExposed)
	} else {
		excludes := make([]string, 0, len(catalog))
		known := make(map[string]bool, len(catalog))
		for _, m := range catalog {
			known[m.ID] = true
			if !exposed[m.ID] {
				excludes = append(excludes, m.ID)
			}
		}
		for _, e := range rt.cfg.Excludes() {
			if known[e] {
				continue
			}
			matchesCatalog := false
			for id := range known {
				if isModelExcluded(id, []string{e}) {
					matchesCatalog = true
					break
				}
			}
			if !matchesCatalog {
				excludes = append(excludes, e)
			}
		}
		rt.cfg.SetExcludes(excludes)
	}

	if err := rt.PersistConfig(); err != nil {
		writeAdminError(w, http.StatusInternalServerError, "applied but saving config failed: "+err.Error())
		return
	}
	rt.logf("[CmdCode] Model exposure updated (policy=%s, exposed=%d)", policy, len(exposed))
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"new_models_default": policy,
		"exclude_models":     rt.cfg.Excludes(),
		"expose_models":      rt.cfg.Exposed(),
	})
}

func (rt *Runtime) settingsView() adminSettings {
	return adminSettings{
		BaseURL:                rt.cfg.UpstreamBaseURL(),
		ZDR:                    rt.cfg.ZDRMode(),
		MoatCredits:            rt.cfg.MoatCreditsMode(),
		DisableSessionIdentity: rt.cfg.SessionIdentityDisabled(),
		Debug:                  rt.cfg.DebugEnabled(),
		NewModelsDefault:       rt.cfg.NewModelsPolicy(),
		ExcludeModels:          rt.cfg.Excludes(),
		ExposeModels:           rt.cfg.Exposed(),
	}
}

func (rt *Runtime) handleAdminSettingsGet(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, rt.settingsView())
}

func (rt *Runtime) handleAdminSettingsPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BaseURL                *string   `json:"base_url"`
		ZDR                    *string   `json:"zdr"`
		MoatCredits            *string   `json:"moat_credits"`
		DisableSessionIdentity *bool     `json:"disable_session_identity"`
		Debug                  *bool     `json:"debug"`
		NewModelsDefault       *string   `json:"new_models_default"`
		ExcludeModels          *[]string `json:"exclude_models"`
		ExposeModels           *[]string `json:"expose_models"`
	}
	if err := decodeAdminBody(r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}

	var validatedBaseURL string
	if body.BaseURL != nil {
		cleaned, err := ValidateBaseURL(*body.BaseURL)
		if err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		validatedBaseURL = cleaned
	}
	var normZDR string
	if body.ZDR != nil {
		var ok bool
		normZDR, ok = normalizeGlobalZDRMode(*body.ZDR)
		if !ok {
			writeAdminError(w, http.StatusBadRequest, "zdr must be \"off\", \"on\", or \"passthrough\"")
			return
		}
	}
	var normPolicy string
	if body.NewModelsDefault != nil {
		p := strings.ToLower(strings.TrimSpace(*body.NewModelsDefault))
		if p != NewModelsExpose && p != NewModelsHide {
			writeAdminError(w, http.StatusBadRequest, "new_models_default must be \"expose\" or \"hide\"")
			return
		}
		normPolicy = p
	}
	var normMoatCredits string
	if body.MoatCredits != nil {
		var ok bool
		normMoatCredits, ok = normalizeGlobalMoatCreditsMode(*body.MoatCredits)
		if !ok {
			writeAdminError(w, http.StatusBadRequest, "moat_credits must be \"off\", \"on\", or \"passthrough\"")
			return
		}
	}

	if body.NewModelsDefault != nil {
		rt.cfg.SwitchNewModelsPolicy(normPolicy, rt.catalog.Get())
	}
	if body.ExcludeModels != nil {
		rt.cfg.SetExcludes(normalizeExcludeModels(*body.ExcludeModels))
	}
	if body.ExposeModels != nil {
		rt.cfg.SetExposed(normalizeExcludeModels(*body.ExposeModels))
	}
	if body.BaseURL != nil {
		rt.cfg.SetUpstreamBaseURL(validatedBaseURL)
		rt.cc.SetBaseURL(validatedBaseURL)
	}
	if body.ZDR != nil {
		rt.cfg.SetZDRMode(normZDR)
		rt.cc.SetZDRMode(normZDR)
	}
	if body.MoatCredits != nil {
		rt.cfg.SetMoatCreditsMode(normMoatCredits)
		rt.cc.SetMoatCreditsMode(normMoatCredits)
	}
	if body.DisableSessionIdentity != nil {
		rt.cfg.SetSessionIdentityDisabled(*body.DisableSessionIdentity)
		rt.cc.SetSessionIDDisabled(*body.DisableSessionIdentity)
	}
	if body.Debug != nil {
		rt.cfg.SetDebug(*body.Debug)
	}

	if err := rt.PersistConfig(); err != nil {
		writeAdminError(w, http.StatusInternalServerError, "applied but saving config failed: "+err.Error())
		return
	}
	rt.logf("[CmdCode] Settings updated")
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"settings": rt.settingsView(),
	})
}

func (rt *Runtime) handleAdminOAuthStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CallbackURL string `json:"callback_url"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	}
	authURL, alreadyRunning, err := rt.StartOAuth(body.CallbackURL)
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "callback url") {
			status = http.StatusBadRequest
		}
		writeAdminError(w, status, err.Error())
		return
	}
	resp := map[string]any{
		"state":    "pending",
		"auth_url": authURL,
	}
	if alreadyRunning {
		resp["already_running"] = true
	}
	writeAdminJSON(w, http.StatusOK, resp)
}

func (rt *Runtime) handleAdminOAuthStatus(w http.ResponseWriter, _ *http.Request) {
	writeAdminJSON(w, http.StatusOK, rt.OAuthStatus())
}

func (rt *Runtime) handleAdminOAuthComplete(cb AdminCallbacks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			CallbackURL string `json:"callback_url"`
		}
		if err := decodeAdminBody(r, &body); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		acct, err := rt.CompleteOAuth(body.CallbackURL)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errOAuthPersist) {
				status = http.StatusInternalServerError
			}
			writeAdminError(w, status, err.Error())
			return
		}
		if cb.RefreshSecrets != nil {
			cb.RefreshSecrets()
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"state":        "success",
			"account_id":   acct.IDValue(),
			"account_name": acct.NameValue(),
		})
	}
}

func (rt *Runtime) handleAdminOAuthCancel(w http.ResponseWriter, _ *http.Request) {
	rt.CancelOAuth()
	writeAdminJSON(w, http.StatusOK, map[string]any{"canceled": true})
}

func (rt *Runtime) handleAdminLogs(w http.ResponseWriter, r *http.Request) {
	var after int64
	if raw := strings.TrimSpace(r.URL.Query().Get("after")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			after = parsed
		}
	}
	entries, last := rt.ring.After(after)
	if entries == nil {
		entries = []LogEntry{}
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"entries":  entries,
		"last_seq": last,
	})
}
