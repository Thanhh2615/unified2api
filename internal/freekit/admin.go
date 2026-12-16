package freekit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

const (
	maxAdminBodyBytes       int64 = 1 << 20
	maxAdminImportBodyBytes int64 = 2 << 20
)

// AdminHandler returns the complete REST & SSE admin mux mounted under /api/providers/<id>/*.
func (rt *Runtime) AdminHandler(deps hub.AdminDeps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /overview", rt.handleAdminOverview)
	mux.HandleFunc("GET /config", rt.handleAdminConfigGet)
	mux.HandleFunc("PUT /config", rt.handleAdminConfigPut(deps))

	mux.HandleFunc("GET /keys", rt.handleAdminKeysList)
	mux.HandleFunc("POST /keys", rt.handleAdminKeyAdd(deps))
	mux.HandleFunc("POST /keys/batch", rt.handleAdminKeysBatch(deps))
	mux.HandleFunc("POST /keys/import", rt.handleAdminKeysImport(deps))
	mux.HandleFunc("POST /keys/delete-invalid", rt.handleAdminKeysDeleteInvalid(deps))
	mux.HandleFunc("POST /keys/test-all", rt.handleAdminKeysTestAll)
	mux.HandleFunc("POST /keys/export", rt.handleAdminKeysExport(deps))
	mux.HandleFunc("PATCH /keys/{keyID}", rt.handleAdminKeyPatch(deps))
	mux.HandleFunc("DELETE /keys/{keyID}", rt.handleAdminKeyDelete(deps))
	mux.HandleFunc("POST /keys/{keyID}/test", rt.handleAdminKeyTest)
	mux.HandleFunc("POST /keys/{keyID}/reveal", rt.handleAdminKeyReveal(deps))

	mux.HandleFunc("GET /cooldowns", rt.handleAdminCooldownsList)
	mux.HandleFunc("POST /cooldowns/clear", rt.handleAdminCooldownsClear)

	mux.HandleFunc("GET /models", rt.handleAdminModelsList)
	mux.HandleFunc("POST /models/refresh", rt.handleAdminModelsRefresh)
	mux.HandleFunc("PUT /models/visibility", rt.handleAdminModelsVisibility)

	mux.HandleFunc("GET /logs", rt.handleAdminLogs)
	mux.HandleFunc("GET /logs/stream", rt.handleAdminLogsStream)

	if rt.opts.ExtraAdminRoutes != nil {
		rt.opts.ExtraAdminRoutes(mux, deps)
	}
	return mux
}

func (rt *Runtime) handleAdminOverview(w http.ResponseWriter, _ *http.Request) {
	now := rt.nowFn()
	ov := rt.OverviewSnapshot()
	buckets, _, _, _, _, _, _, _, avgLatency := rt.snapshotTrafficLocked(now)

	uiBuckets := make([]map[string]any, 0, len(buckets))
	for _, b := range buckets {
		uiBuckets = append(uiBuckets, map[string]any{
			"minute":            b.Minute,
			"time":              b.Minute.UTC().Format(time.RFC3339),
			"label":             b.Minute.UTC().Format("15:04"),
			"requests":          b.Requests,
			"failovers":         b.Failovers,
			"errors":            b.Errors,
			"prompt_tokens":     b.PromptTokens,
			"completion_tokens": b.CompletionTokens,
		})
	}

	quotaSummary := ""
	if ov.DailyLimit > 0 {
		quotaSummary = fmt.Sprintf("%d / %d", ov.DailyUsed, ov.DailyLimit)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"provider_id":                 ov.ProviderID,
		"display_name":                ov.DisplayName,
		"enabled":                     ov.Enabled,
		"status":                      ov.Status,
		"base_url":                    ov.BaseURL,
		"strategy":                    ov.Strategy,
		"proxy_mode":                  ov.ProxyMode,
		"free_only":                   ov.FreeOnly,
		"default_rpm":                 ov.DefaultRPM,
		"max_concurrency":             ov.MaxConcurrency,
		"keys_total":                  ov.KeysTotal,
		"keys_enabled":                ov.KeysEnabled,
		"keys_active":                 ov.KeysActive,
		"keys_cooldown":               ov.KeysCooldown,
		"keys_cooling":                ov.KeysCooldown,
		"keys_auth_error":             ov.KeysAuthError,
		"models_count":                ov.ModelsCount,
		"requests_last_hour":          ov.RequestsLastHour,
		"requests_60m":                ov.RequestsLastHour,
		"success_last_hour":           ov.SuccessLastHour,
		"errors_last_hour":            ov.ErrorsLastHour,
		"errors_60m":                  ov.ErrorsLastHour,
		"failovers_last_hour":         ov.FailoversLastHour,
		"failovers_60m":               ov.FailoversLastHour,
		"prompt_tokens_last_hour":     ov.PromptTokensLastHour,
		"completion_tokens_last_hour": ov.CompletionTokensLastHour,
		"daily_used":                  ov.DailyUsed,
		"daily_limit":                 ov.DailyLimit,
		"quota_summary":               quotaSummary,
		"avg_latency_ms":              avgLatency,
		"cooldowns":                   ov.Cooldowns,
		"buckets":                     uiBuckets,
		"updated_at":                  ov.UpdatedAt,
	})
}

func (rt *Runtime) configViewMap(cfg ProviderConfig) map[string]any {
	aliases := cfg.Aliases
	if aliases == nil {
		aliases = map[string]string{}
	}
	exposed := cfg.ExposedModels
	if exposed == nil {
		exposed = []string{}
	}
	hidden := cfg.HiddenModels
	if hidden == nil {
		hidden = []string{}
	}
	return map[string]any{
		"enabled":         rt.Enabled(),
		"base_url":        cfg.BaseURL,
		"strategy":        cfg.Strategy,
		"proxy_mode":      cfg.ProxyMode,
		"free_only":       cfg.FreeOnly,
		"referer":         cfg.Referer,
		"title":           cfg.Title,
		"default_rpm":     cfg.DefaultRPM,
		"max_concurrency": cfg.MaxConcurrency,
		"max_body_bytes":  rt.MaxBodyBytes(),
		"exposed_models":  exposed,
		"hidden_models":   hidden,
		"aliases":         aliases,
	}
}

func (rt *Runtime) handleAdminConfigGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"config": rt.configViewMap(rt.Config()),
	})
}

func (rt *Runtime) handleAdminConfigPut(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var patch struct {
			Enabled        *bool              `json:"enabled"`
			BaseURL        *string            `json:"base_url"`
			Strategy       *string            `json:"strategy"`
			ProxyMode      *string            `json:"proxy_mode"`
			FreeOnly       *bool              `json:"free_only"`
			Referer        *string            `json:"referer"`
			Title          *string            `json:"title"`
			DefaultRPM     *int               `json:"default_rpm"`
			MaxConcurrency *int               `json:"max_concurrency"`
			MaxBodyBytes   *int64             `json:"max_body_bytes"`
			ExposedModels  *[]string          `json:"exposed_models"`
			HiddenModels   *[]string          `json:"hidden_models"`
			Aliases        *map[string]string `json:"aliases"`
			Extra          map[string]any     `json:"extra"`
		}
		if !decodeStrictAdminBody(w, r, maxAdminBodyBytes, &patch) {
			return
		}

		rt.configSyncMu.Lock()
		rt.mu.Lock()
		next := CloneConfig(rt.cfg)
		if patch.BaseURL != nil {
			next.BaseURL = *patch.BaseURL
		}
		if patch.Strategy != nil {
			next.Strategy = *patch.Strategy
		}
		if patch.ProxyMode != nil {
			next.ProxyMode = *patch.ProxyMode
		}
		if patch.FreeOnly != nil {
			next.FreeOnly = *patch.FreeOnly
		}
		if patch.Referer != nil {
			next.Referer = *patch.Referer
		}
		if patch.Title != nil {
			next.Title = *patch.Title
		}
		if patch.DefaultRPM != nil {
			next.DefaultRPM = *patch.DefaultRPM
		}
		if patch.MaxConcurrency != nil {
			next.MaxConcurrency = *patch.MaxConcurrency
		}
		if patch.MaxBodyBytes != nil {
			next.MaxBodyBytes = *patch.MaxBodyBytes
		}
		if patch.ExposedModels != nil {
			next.ExposedModels = slices.Clone(*patch.ExposedModels)
		}
		if patch.HiddenModels != nil {
			next.HiddenModels = slices.Clone(*patch.HiddenModels)
		}
		if patch.Aliases != nil {
			aliases := make(map[string]string, len(*patch.Aliases))
			for k, v := range *patch.Aliases {
				aliases[k] = v
			}
			next.Aliases = aliases
		}
		next = next.Normalized(rt.spec)
		if err := next.Validate(rt.spec); err != nil {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSONError(w, http.StatusBadRequest, "invalid_config", err.Error())
			return
		}
		allCatalog := rt.catalog.All()
		knownIDs := make([]string, 0, len(allCatalog))
		for _, m := range allCatalog {
			knownIDs = append(knownIDs, m.ID)
		}
		if err := ValidateAliasesWithCatalog(next.Aliases, knownIDs); err != nil {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSONError(w, http.StatusBadRequest, "invalid_aliases", err.Error())
			return
		}
		if rt.opts.OnSave != nil {
			if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "save_failed", err.Error())
				return
			}
		}
		rt.cfg = next
		rt.forceDisabled = false
		rt.mu.Unlock()

		rt.pool.UpdateConfig(next)
		rt.configSyncMu.Unlock()
		if patch.Enabled != nil {
			if rt.opts.SetEnabled != nil {
				if err := rt.opts.SetEnabled(*patch.Enabled); err != nil {
					writeJSONError(w, http.StatusBadRequest, "enable_failed", err.Error())
					return
				}
			}
			if *patch.Enabled {
				rt.EnsureStarted()
			}
		}
		if deps.RefreshSecrets != nil {
			deps.RefreshSecrets()
		}
		rt.notifySecretsChanged()
		writeJSON(w, http.StatusOK, map[string]any{
			"config": rt.configViewMap(next),
		})
	}
}

func (rt *Runtime) buildKeyViews() []map[string]any {
	snaps := rt.pool.KeySnapshots()
	cfg := rt.Config()

	rt.mu.RLock()
	metaCopy := make(map[string]keyMetaStats, len(rt.keyMeta))
	for k, v := range rt.keyMeta {
		metaCopy[k] = *v
	}
	rt.mu.RUnlock()

	out := make([]map[string]any, 0, len(snaps))
	for _, s := range snaps {
		var cdUntil *time.Time
		var cdRem int
		var cdReason string
		scrubbedCooldowns := make([]CooldownItem, 0, len(s.ActiveCooldowns))
		for _, cd := range s.ActiveCooldowns {
			cd.Reason = SanitizeLogText(cd.Reason, rt.redactor)
			scrubbedCooldowns = append(scrubbedCooldowns, cd)
			if cd.RemainingSec > cdRem {
				cdRem = cd.RemainingSec
				cdUntil = cd.ResetsAt
				cdReason = cd.Reason
			}
		}
		meta := metaCopy[s.ID]
		item := map[string]any{
			"id":               s.ID,
			"provider_id":      rt.spec.ID,
			"name":             s.Name,
			"masked_key":       s.MaskedKey,
			"quota_group":      s.QuotaGroup,
			"account_id":       s.AccountID,
			"auth_type":        s.AuthType,
			"email":            s.Email,
			"note":             s.Note,
			"weight":           s.Weight,
			"enabled":          s.Enabled,
			"proxy_id":         s.ProxyID,
			"status":           s.Status,
			"active_cooldowns": scrubbedCooldowns,
			"daily_used":       s.DailyUsed,
			"daily_limit":      s.DailyLimit,
			"rpm_used":         s.RPMUsed,
			"rpm_limit":        s.RPMLimit,
			"max_concurrency":  cfg.MaxConcurrency,
			"last_error":       SanitizeLogText(s.LastError, rt.redactor),
			"requests":         meta.Requests,
			"errors":           meta.Errors,
			"auth_failures":    meta.AuthFailures,
		}
		if cdUntil != nil {
			item["cooldown_until"] = cdUntil.UTC().Format(time.RFC3339)
			item["cooldown_remaining_sec"] = cdRem
			item["cooldown_reason"] = cdReason
		}
		if !meta.LastUsedAt.IsZero() {
			item["last_used_at"] = meta.LastUsedAt.UTC().Format(time.RFC3339)
		}
		if meta.TierInfo != "" {
			item["tier_info"] = meta.TierInfo
		}
		if meta.CreditsUSD != nil {
			item["credits_usd"] = *meta.CreditsUSD
		}
		out = append(out, item)
	}
	return out
}

func (rt *Runtime) handleAdminKeysList(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"keys": rt.buildKeyViews(),
	})
}

type adminKeyInput struct {
	Name       string `json:"name"`
	APIKey     string `json:"api_key"`
	AccountID  string `json:"account_id"`
	QuotaGroup string `json:"quota_group"`
	AuthType   string `json:"auth_type"`
	Email      string `json:"email"`
	Note       string `json:"note"`
	Weight     int    `json:"weight"`
	Enabled    *bool  `json:"enabled"`
	ProxyID    string `json:"proxy_id"`
}

func (rt *Runtime) handleAdminKeyAdd(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in adminKeyInput
		if !decodeStrictAdminBody(w, r, maxAdminBodyBytes, &in) {
			return
		}
		in.APIKey = strings.TrimSpace(in.APIKey)
		if in.APIKey == "" {
			writeJSONError(w, http.StatusBadRequest, "invalid_request", "api_key is required")
			return
		}
		key := KeyConfig{
			ID:         security.Fingerprint(in.APIKey),
			Name:       strings.TrimSpace(in.Name),
			APIKey:     in.APIKey,
			AccountID:  strings.TrimSpace(in.AccountID),
			QuotaGroup: strings.TrimSpace(in.QuotaGroup),
			AuthType:   strings.TrimSpace(in.AuthType),
			Email:      strings.TrimSpace(in.Email),
			Note:       strings.TrimSpace(in.Note),
			Weight:     in.Weight,
			Enabled:    in.Enabled,
			ProxyID:    strings.TrimSpace(in.ProxyID),
		}
		if key.Name == "" {
			key.Name = rt.spec.ID + "-" + security.KeyDisplayID(key.APIKey)
		}

		rt.configSyncMu.Lock()
		rt.mu.Lock()
		next := CloneConfig(rt.cfg)
		fp := security.Fingerprint(key.APIKey)
		for _, existing := range next.Keys {
			if security.Fingerprint(existing.APIKey) == fp {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				writeJSONError(w, http.StatusConflict, "duplicate_key", "API key already exists")
				return
			}
		}
		next.Keys = append(next.Keys, key)
		next = next.Normalized(rt.spec)
		if err := next.Validate(rt.spec); err != nil {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSONError(w, http.StatusBadRequest, "invalid_key", err.Error())
			return
		}
		if rt.opts.OnSave != nil {
			if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "save_failed", err.Error())
				return
			}
		}
		rt.cfg = next
		rt.mu.Unlock()

		rt.pool.UpdateConfig(next)
		rt.configSyncMu.Unlock()
		if deps.RefreshSecrets != nil {
			deps.RefreshSecrets()
		}
		rt.notifySecretsChanged()
		rt.TriggerRefreshModelsAsync()

		for _, view := range rt.buildKeyViews() {
			if view["id"] == key.ID {
				writeJSON(w, http.StatusCreated, map[string]any{"key": view})
				return
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{"key": map[string]any{"id": key.ID, "name": key.Name}})
	}
}

func (rt *Runtime) handleAdminKeysBatch(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Keys []adminKeyInput `json:"keys"`
		}
		if !decodeStrictAdminBody(w, r, maxAdminImportBodyBytes, &body) {
			return
		}
		if len(body.Keys) == 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid_request", "keys list must not be empty")
			return
		}

		rt.configSyncMu.Lock()
		rt.mu.Lock()
		next := CloneConfig(rt.cfg)
		seen := make(map[string]struct{}, len(next.Keys))
		for _, k := range next.Keys {
			seen[security.Fingerprint(k.APIKey)] = struct{}{}
		}
		added, skipped := 0, 0
		var addedIDs []string
		for _, in := range body.Keys {
			apiKey := strings.TrimSpace(in.APIKey)
			if apiKey == "" {
				skipped++
				continue
			}
			fp := security.Fingerprint(apiKey)
			if _, dup := seen[fp]; dup {
				skipped++
				continue
			}
			name := strings.TrimSpace(in.Name)
			if name == "" {
				name = rt.spec.ID + "-" + security.KeyDisplayID(apiKey)
			}
			k := KeyConfig{
				ID:         fp,
				Name:       name,
				APIKey:     apiKey,
				AccountID:  strings.TrimSpace(in.AccountID),
				QuotaGroup: strings.TrimSpace(in.QuotaGroup),
				AuthType:   strings.TrimSpace(in.AuthType),
				Email:      strings.TrimSpace(in.Email),
				Note:       strings.TrimSpace(in.Note),
				Weight:     in.Weight,
				Enabled:    in.Enabled,
				ProxyID:    strings.TrimSpace(in.ProxyID),
			}
			seen[fp] = struct{}{}
			next.Keys = append(next.Keys, k)
			addedIDs = append(addedIDs, fp)
			added++
		}
		next = next.Normalized(rt.spec)
		if err := next.Validate(rt.spec); err != nil {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSONError(w, http.StatusBadRequest, "invalid_key", err.Error())
			return
		}
		if rt.opts.OnSave != nil {
			if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "save_failed", err.Error())
				return
			}
		}
		rt.cfg = next
		rt.mu.Unlock()

		rt.pool.UpdateConfig(next)
		rt.configSyncMu.Unlock()
		if deps.RefreshSecrets != nil {
			deps.RefreshSecrets()
		}
		rt.notifySecretsChanged()
		if added > 0 {
			rt.TriggerRefreshModelsAsync()
		}

		addedSet := make(map[string]struct{}, len(addedIDs))
		for _, id := range addedIDs {
			addedSet[id] = struct{}{}
		}
		var addedViews []map[string]any
		for _, v := range rt.buildKeyViews() {
			if id, _ := v["id"].(string); id != "" {
				if _, ok := addedSet[id]; ok {
					addedViews = append(addedViews, v)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"added":   added,
			"skipped": skipped,
			"keys":    addedViews,
		})
	}
}

func (rt *Runtime) handleAdminKeysImport(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Raw         string          `json:"raw"`
			SessionKeys string          `json:"session_keys"`
			Keys        []adminKeyInput `json:"keys"`
			Validate    *bool           `json:"validate"`
		}
		if !decodeStrictAdminBody(w, r, maxAdminImportBodyBytes, &body) {
			return
		}

		rawText := body.Raw
		if strings.TrimSpace(rawText) == "" {
			rawText = body.SessionKeys
		}

		var candidates []KeyConfig
		if strings.TrimSpace(rawText) != "" {
			candidates = append(candidates, parseBatchImportInput(rawText, rt.spec.ID)...)
		}
		for _, in := range body.Keys {
			apiKey := strings.TrimSpace(in.APIKey)
			if apiKey == "" {
				continue
			}
			name := strings.TrimSpace(in.Name)
			if name == "" {
				name = rt.spec.ID + "-" + security.KeyDisplayID(apiKey)
			}
			candidates = append(candidates, KeyConfig{
				ID:         security.Fingerprint(apiKey),
				Name:       name,
				APIKey:     apiKey,
				AccountID:  strings.TrimSpace(in.AccountID),
				QuotaGroup: strings.TrimSpace(in.QuotaGroup),
				AuthType:   strings.TrimSpace(in.AuthType),
				Email:      strings.TrimSpace(in.Email),
				Note:       strings.TrimSpace(in.Note),
				Weight:     in.Weight,
				Enabled:    in.Enabled,
				ProxyID:    strings.TrimSpace(in.ProxyID),
			})
		}

		if len(candidates) == 0 {
			writeJSONError(w, http.StatusBadRequest, "empty_import", "no valid keys found in import payload")
			return
		}

		validateLive := body.Validate == nil || *body.Validate
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSONError(w, http.StatusInternalServerError, "stream_unsupported", "streaming not supported")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store")
		w.Header().Set("X-Accel-Buffering", "no")

		sendSSE := func(eventName string, payload any) {
			b, _ := json.Marshal(payload)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, b)
			flusher.Flush()
		}

		sendSSE("start", map[string]any{
			"type":  "start",
			"total": len(candidates),
		})

		existingCfg := rt.Config()
		existingFPs := make(map[string]struct{}, len(existingCfg.Keys))
		for _, k := range existingCfg.Keys {
			existingFPs[security.Fingerprint(k.APIKey)] = struct{}{}
		}

		type importOutcome struct {
			index     int
			key       KeyConfig
			ok        bool
			skipped   bool
			invalid   bool
			status    any
			message   string
			tierInfo  string
			credits   *float64
			dailyCap  int
			latencyMS int64
		}

		outcomes := make([]importOutcome, len(candidates))
		seenBatch := make(map[string]struct{}, len(candidates))
		var toValidate []int

		for i, c := range candidates {
			if c.ID == "" {
				c.ID = security.Fingerprint(c.APIKey)
			}
			if c.Name == "" {
				c.Name = rt.spec.ID + "-" + security.KeyDisplayID(c.APIKey)
			}
			candidates[i] = c

			fp := security.Fingerprint(c.APIKey)
			if _, dupExisting := existingFPs[fp]; dupExisting {
				outcomes[i] = importOutcome{index: i, key: c, skipped: true, status: "skipped", message: "duplicate key"}
				continue
			}
			if _, dupBatch := seenBatch[fp]; dupBatch {
				outcomes[i] = importOutcome{index: i, key: c, skipped: true, status: "skipped", message: "duplicate key in batch"}
				continue
			}
			seenBatch[fp] = struct{}{}
			toValidate = append(toValidate, i)
		}

		// Spawn at most 8 validation workers at a time: the batch arrives as a
		// pasted import, so one live goroutine per key would let a large paste
		// balloon memory instead of applying backpressure to the dispatcher.
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for _, idx := range toValidate {
			sem <- struct{}{}
			wg.Add(1)
			go func(pos int) {
				defer wg.Done()
				defer func() { <-sem }()

				k := candidates[pos]
				// Auto-resolve missing Cloudflare account_id before validation when possible.
				if rt.spec.RequiresAccountID && k.AccountID == "" && rt.opts.ResolveAccountID != nil {
					client, _, err := rt.proxyClient(r.Context(), existingCfg.ProxyMode, k.ProxyID, k.ID)
					if err == nil {
						if acctID, rErr := rt.opts.ResolveAccountID(r.Context(), client, existingCfg.BaseURL, k); rErr == nil && strings.TrimSpace(acctID) != "" {
							k.AccountID = strings.TrimSpace(acctID)
						}
					}
				}
				k = KeyConfig{
					ID:         k.ID,
					Name:       k.Name,
					APIKey:     k.APIKey,
					AccountID:  k.AccountID,
					QuotaGroup: k.QuotaGroup,
					AuthType:   k.AuthType,
					Email:      k.Email,
					Note:       k.Note,
					Weight:     k.Weight,
					Enabled:    k.Enabled,
					ProxyID:    k.ProxyID,
				}
				if k.QuotaGroup == "" {
					if k.AccountID != "" {
						k.QuotaGroup = k.AccountID
					} else if k.Email != "" {
						k.QuotaGroup = k.Email
					}
				}

				if rt.spec.RequiresAccountID && k.AccountID == "" {
					outcomes[pos] = importOutcome{
						index:   pos,
						key:     k,
						invalid: true,
						status:  http.StatusBadRequest,
						message: "account_id is required",
					}
					return
				}

				if !validateLive {
					outcomes[pos] = importOutcome{
						index:   pos,
						key:     k,
						ok:      true,
						status:  http.StatusOK,
						message: "added",
					}
					return
				}

				res := rt.testKeyConfig(r.Context(), existingCfg, k)
				if res.OK {
					outcomes[pos] = importOutcome{
						index:     pos,
						key:       k,
						ok:        true,
						status:    res.Status,
						message:   "validated",
						tierInfo:  res.TierInfo,
						credits:   res.Credits,
						dailyCap:  res.DailyCap,
						latencyMS: res.LatencyMS,
					}
					return
				}
				outcomes[pos] = importOutcome{
					index:     pos,
					key:       k,
					invalid:   true,
					status:    res.Status,
					message:   SanitizeLogText(strings.ReplaceAll(res.Error, k.APIKey, "***"), rt.redactor),
					latencyMS: res.LatencyMS,
				}
			}(idx)
		}
		wg.Wait()

		added, skipped, invalid := 0, 0, 0
		var addedKeys []KeyConfig
		for _, out := range outcomes {
			if out.skipped {
				skipped++
			} else if out.invalid {
				invalid++
			} else if out.ok {
				added++
				addedKeys = append(addedKeys, out.key)
			}
			sendSSE("progress", map[string]any{
				"type":       "progress",
				"index":      out.index + 1,
				"name":       out.key.Name,
				"ok":         out.ok,
				"status":     out.status,
				"message":    SanitizeLogText(strings.ReplaceAll(out.message, out.key.APIKey, "***"), rt.redactor),
				"tier_info":  out.tierInfo,
				"latency_ms": out.latencyMS,
			})
		}

		if len(addedKeys) > 0 {
			rt.configSyncMu.Lock()
			rt.mu.Lock()
			next := CloneConfig(rt.cfg)
			next.Keys = append(next.Keys, addedKeys...)
			next = next.Normalized(rt.spec)
			if err := next.Validate(rt.spec); err != nil {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				sendSSE("error", map[string]any{"type": "error", "message": err.Error()})
				return
			}
			if rt.opts.OnSave != nil {
				if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
					rt.mu.Unlock()
					rt.configSyncMu.Unlock()
					sendSSE("error", map[string]any{"type": "error", "message": err.Error()})
					return
				}
			}
			rt.cfg = next
			rt.mu.Unlock()

			rt.pool.UpdateConfig(next)
			rt.configSyncMu.Unlock()
			for _, out := range outcomes {
				if out.ok && (out.tierInfo != "" || out.credits != nil || out.dailyCap > 0) {
					rt.recordKeyTestResult(out.key.ID, out.key, KeyTestResult{
						OK:       true,
						TierInfo: out.tierInfo,
						Credits:  out.credits,
						DailyCap: out.dailyCap,
					})
				}
			}
			if deps.RefreshSecrets != nil {
				deps.RefreshSecrets()
			}
			rt.notifySecretsChanged()
			rt.TriggerRefreshModelsAsync()
		}

		sendSSE("done", map[string]any{
			"type":    "done",
			"added":   added,
			"skipped": skipped,
			"invalid": invalid,
		})
	}
}

func (rt *Runtime) handleAdminKeyPatch(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		keyID := strings.TrimSpace(r.PathValue("keyID"))
		if keyID == "" {
			writeJSONError(w, http.StatusBadRequest, "invalid_request", "keyID is required")
			return
		}
		var patch struct {
			Name       *string `json:"name"`
			AccountID  *string `json:"account_id"`
			QuotaGroup *string `json:"quota_group"`
			AuthType   *string `json:"auth_type"`
			Email      *string `json:"email"`
			Note       *string `json:"note"`
			Weight     *int    `json:"weight"`
			Enabled    *bool   `json:"enabled"`
			ProxyID    *string `json:"proxy_id"`
		}
		if !decodeStrictAdminBody(w, r, maxAdminBodyBytes, &patch) {
			return
		}

		rt.configSyncMu.Lock()
		rt.mu.Lock()
		next := CloneConfig(rt.cfg)
		idx := slices.IndexFunc(next.Keys, func(k KeyConfig) bool { return k.ID == keyID })
		if idx < 0 {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSONError(w, http.StatusNotFound, "not_found", "key not found")
			return
		}
		k := &next.Keys[idx]
		if patch.Name != nil {
			k.Name = strings.TrimSpace(*patch.Name)
		}
		if patch.AccountID != nil {
			k.AccountID = strings.TrimSpace(*patch.AccountID)
		}
		if patch.QuotaGroup != nil {
			k.QuotaGroup = strings.TrimSpace(*patch.QuotaGroup)
		}
		if patch.AuthType != nil {
			k.AuthType = strings.TrimSpace(*patch.AuthType)
		}
		if patch.Email != nil {
			k.Email = strings.TrimSpace(*patch.Email)
		}
		if patch.Note != nil {
			k.Note = strings.TrimSpace(*patch.Note)
		}
		if patch.Weight != nil {
			k.Weight = *patch.Weight
		}
		if patch.Enabled != nil {
			v := *patch.Enabled
			k.Enabled = &v
		}
		if patch.ProxyID != nil {
			k.ProxyID = strings.TrimSpace(*patch.ProxyID)
		}
		next = next.Normalized(rt.spec)
		if err := next.Validate(rt.spec); err != nil {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSONError(w, http.StatusBadRequest, "invalid_key", err.Error())
			return
		}
		if rt.opts.OnSave != nil {
			if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "save_failed", err.Error())
				return
			}
		}
		rt.cfg = next
		rt.mu.Unlock()

		rt.pool.UpdateConfig(next)
		rt.configSyncMu.Unlock()
		if patch.Enabled != nil && *patch.Enabled {
			rt.pool.ReenableKey(keyID)
		}
		if deps.RefreshSecrets != nil {
			deps.RefreshSecrets()
		}
		rt.notifySecretsChanged()
		rt.TriggerRefreshModelsAsync()

		for _, view := range rt.buildKeyViews() {
			if view["id"] == keyID {
				writeJSON(w, http.StatusOK, map[string]any{"key": view})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"key": map[string]any{"id": keyID}})
	}
}

func (rt *Runtime) handleAdminKeyDelete(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		keyID := strings.TrimSpace(r.PathValue("keyID"))
		rt.configSyncMu.Lock()
		rt.mu.Lock()
		next := CloneConfig(rt.cfg)
		idx := slices.IndexFunc(next.Keys, func(k KeyConfig) bool { return k.ID == keyID })
		if idx < 0 {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSONError(w, http.StatusNotFound, "not_found", "key not found")
			return
		}
		next.Keys = slices.Delete(next.Keys, idx, idx+1)
		if rt.opts.OnSave != nil {
			if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "save_failed", err.Error())
				return
			}
		}
		rt.cfg = next
		delete(rt.keyMeta, keyID)
		rt.mu.Unlock()

		rt.pool.UpdateConfig(next)
		rt.configSyncMu.Unlock()
		if deps.RefreshSecrets != nil {
			deps.RefreshSecrets()
		}
		rt.notifySecretsChanged()
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}

func (rt *Runtime) handleAdminKeysDeleteInvalid(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		snaps := rt.pool.KeySnapshots()
		invalidIDs := make(map[string]struct{})
		for _, s := range snaps {
			if s.Status == "auth_error" {
				invalidIDs[s.ID] = struct{}{}
			}
		}
		rt.configSyncMu.Lock()
		rt.mu.Lock()
		for id, meta := range rt.keyMeta {
			if meta.InvalidByTest {
				invalidIDs[id] = struct{}{}
			}
		}
		if len(invalidIDs) == 0 {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"removed": 0})
			return
		}
		next := CloneConfig(rt.cfg)
		kept := make([]KeyConfig, 0, len(next.Keys))
		removed := 0
		for _, k := range next.Keys {
			if _, drop := invalidIDs[k.ID]; drop {
				removed++
				delete(rt.keyMeta, k.ID)
				continue
			}
			kept = append(kept, k)
		}
		next.Keys = kept
		if rt.opts.OnSave != nil {
			if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
				rt.mu.Unlock()
				rt.configSyncMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "save_failed", err.Error())
				return
			}
		}
		rt.cfg = next
		rt.mu.Unlock()

		rt.pool.UpdateConfig(next)
		rt.configSyncMu.Unlock()
		if deps.RefreshSecrets != nil {
			deps.RefreshSecrets()
		}
		rt.notifySecretsChanged()
		writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
	}
}

func (rt *Runtime) handleAdminKeyTest(w http.ResponseWriter, r *http.Request) {
	keyID := strings.TrimSpace(r.PathValue("keyID"))
	res, err := rt.TestKey(r.Context(), keyID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (rt *Runtime) handleAdminKeysTestAll(w http.ResponseWriter, r *http.Request) {
	results := rt.TestAllKeys(r.Context())
	healthy := 0
	for _, res := range results {
		if res.OK {
			healthy++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":   len(results),
		"healthy": healthy,
		"results": results,
	})
}

func (rt *Runtime) handleAdminKeyReveal(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string `json:"password"`
		}
		if !decodeStrictAdminBody(w, r, 64<<10, &body) {
			return
		}
		if deps.ShouldRequireRevealReauth() {
			if len(body.Password) > 4096 || deps.VerifyPassword == nil || !deps.VerifyPassword(body.Password) {
				writeJSONError(w, http.StatusForbidden, "verification_failed", "invalid admin password")
				return
			}
		}
		keyID := strings.TrimSpace(r.PathValue("keyID"))
		cfg := rt.Config()
		for _, k := range cfg.Keys {
			if k.ID == keyID {
				writeJSON(w, http.StatusOK, map[string]any{
					"id":         k.ID,
					"name":       k.Name,
					"api_key":    k.APIKey,
					"account_id": k.AccountID,
				})
				return
			}
		}
		writeJSONError(w, http.StatusNotFound, "not_found", "key not found")
	}
}

func (rt *Runtime) handleAdminKeysExport(deps hub.AdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string   `json:"password"`
			IDs      []string `json:"ids"`
		}
		if !decodeStrictAdminBody(w, r, 256<<10, &body) {
			return
		}
		if deps.ShouldRequireRevealReauth() {
			if len(body.Password) > 4096 || deps.VerifyPassword == nil || !deps.VerifyPassword(body.Password) {
				writeJSONError(w, http.StatusForbidden, "verification_failed", "invalid admin password")
				return
			}
		}
		cfg := rt.Config()
		filter := make(map[string]struct{}, len(body.IDs))
		for _, id := range body.IDs {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				filter[trimmed] = struct{}{}
			}
		}
		out := make([]map[string]any, 0, len(cfg.Keys))
		for _, k := range cfg.Keys {
			if len(filter) > 0 {
				if _, ok := filter[k.ID]; !ok {
					continue
				}
			}
			item := map[string]any{
				"name":    k.Name,
				"api_key": k.APIKey,
			}
			if k.AccountID != "" {
				item["account_id"] = k.AccountID
			}
			if k.Note != "" {
				item["note"] = k.Note
			}
			out = append(out, item)
		}
		writeJSON(w, http.StatusOK, map[string]any{"keys": out})
	}
}

func (rt *Runtime) handleAdminCooldownsList(w http.ResponseWriter, _ *http.Request) {
	items := rt.pool.CooldownSnapshot()
	if items == nil {
		items = []CooldownItem{}
	}
	for i := range items {
		items[i].Reason = SanitizeLogText(items[i].Reason, rt.redactor)
	}
	writeJSON(w, http.StatusOK, map[string]any{"cooldowns": items})
}

func (rt *Runtime) handleAdminCooldownsClear(w http.ResponseWriter, r *http.Request) {
	var body struct {
		KeyID      string `json:"key_id"`
		QuotaGroup string `json:"quota_group"`
		Model      string `json:"model"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_request", "could not read body")
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := decodeStrictInto(raw, &body); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
		}
	}

	cleared := 0
	if qg := strings.TrimSpace(body.QuotaGroup); qg != "" && strings.TrimSpace(body.KeyID) == "" {
		for _, k := range rt.Config().Keys {
			if k.EffectiveQuotaGroup() == qg {
				cleared += rt.pool.ClearCooldown(k.ID, body.Model)
			}
		}
	} else {
		cleared = rt.pool.ClearCooldown(body.KeyID, body.Model)
	}
	writeJSON(w, http.StatusOK, map[string]any{"cleared": cleared})
}

func (rt *Runtime) buildAdminModelsPayload(cfg ProviderConfig) []map[string]any {
	all := rt.catalog.All()
	reverseAliases := make(map[string]string, len(cfg.Aliases))
	for alias, target := range cfg.Aliases {
		reverseAliases[target] = alias
	}
	out := make([]map[string]any, 0, len(all))
	for _, m := range all {
		vis := isModelVisible(m, cfg)
		item := map[string]any{
			"id":                 m.ID,
			"provider_id":        rt.spec.ID,
			"name":               m.Name,
			"context_window":     m.ContextWindow,
			"max_output":         m.MaxOutput,
			"modalities":         m.Modalities,
			"free":               m.Free,
			"rate_limit_hint":    m.RateLimitHint,
			"supports_reasoning": m.SupportsReasoning,
			"supports_tools":     m.SupportsTools,
			"source":             m.Source,
			"visible":            vis,
			"exposed":            vis,
		}
		if alias := reverseAliases[m.ID]; alias != "" {
			item["alias"] = alias
		}
		out = append(out, item)
	}
	return out
}

func (rt *Runtime) handleAdminModelsList(w http.ResponseWriter, _ *http.Request) {
	cfg := rt.Config()
	writeJSON(w, http.StatusOK, map[string]any{
		"models":         rt.buildAdminModelsPayload(cfg),
		"exposed_models": cfg.ExposedModels,
		"hidden_models":  cfg.HiddenModels,
	})
}

func (rt *Runtime) handleAdminModelsRefresh(w http.ResponseWriter, r *http.Request) {
	_, _ = rt.RefreshModels(r.Context())
	cfg := rt.Config()
	writeJSON(w, http.StatusOK, map[string]any{
		"models":    rt.buildAdminModelsPayload(cfg),
		"refreshed": true,
	})
}

func (rt *Runtime) handleAdminModelsVisibility(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ExposedModels *[]string `json:"exposed_models"`
		HiddenModels  *[]string `json:"hidden_models"`
		ModelID       string    `json:"model_id"`
		Visible       *bool     `json:"visible"`
	}
	if !decodeStrictAdminBody(w, r, maxAdminBodyBytes, &body) {
		return
	}

	rt.mu.Lock()
	next := CloneConfig(rt.cfg)
	if body.ExposedModels != nil {
		next.ExposedModels = cleanStringList(*body.ExposedModels)
	}
	if body.HiddenModels != nil {
		next.HiddenModels = cleanStringList(*body.HiddenModels)
	}
	if mid := strings.TrimSpace(body.ModelID); mid != "" && body.Visible != nil {
		if *body.Visible {
			next.HiddenModels = removeString(next.HiddenModels, mid)
			if len(next.ExposedModels) > 0 && !slices.Contains(next.ExposedModels, mid) {
				next.ExposedModels = append(next.ExposedModels, mid)
			}
		} else {
			if !slices.Contains(next.HiddenModels, mid) {
				next.HiddenModels = append(next.HiddenModels, mid)
			}
			if len(next.ExposedModels) > 0 {
				next.ExposedModels = removeString(next.ExposedModels, mid)
			}
		}
	}
	next = next.Normalized(rt.spec)
	if rt.opts.OnSave != nil {
		if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
			rt.mu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "save_failed", err.Error())
			return
		}
	}
	rt.cfg = next
	rt.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"exposed_models": next.ExposedModels,
		"hidden_models":  next.HiddenModels,
	})
}

func (rt *Runtime) handleAdminLogs(w http.ResponseWriter, _ *http.Request) {
	entries, last := rt.logs.Recent(0, 500)
	if entries == nil {
		entries = []LogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"logs":     entries,
		"entries":  entries,
		"last_seq": last,
	})
}

func (rt *Runtime) handleAdminLogsStream(w http.ResponseWriter, r *http.Request) {
	rt.logs.serveSSE(w, r)
}

func decodeStrictAdminBody(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	if r.Body == nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "request body is required")
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds size limit")
			return false
		}
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "could not read request body")
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "request body is required")
		return false
	}
	if err := decodeStrictInto(raw, target); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return false
	}
	return true
}

func decodeStrictInto(raw []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return fmt.Errorf("invalid JSON payload: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing data after JSON object")
	}
	return nil
}

func removeString(items []string, target string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}

func parseBatchImportInput(raw, providerID string) []KeyConfig {
	cleaned := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if cleaned == "" {
		return nil
	}

	if strings.HasPrefix(cleaned, "[") {
		var items []json.RawMessage
		if err := json.Unmarshal([]byte(cleaned), &items); err == nil {
			var out []KeyConfig
			for _, item := range items {
				var str string
				if json.Unmarshal(item, &str) == nil {
					str = strings.TrimSpace(str)
					if str == "" {
						continue
					}
					out = append(out, KeyConfig{
						ID:     security.Fingerprint(str),
						Name:   providerID + "-" + security.KeyDisplayID(str),
						APIKey: str,
					})
					continue
				}
				var obj struct {
					Name       string `json:"name"`
					APIKey     string `json:"api_key"`
					Key        string `json:"key"`
					AccountID  string `json:"account_id"`
					QuotaGroup string `json:"quota_group"`
					AuthType   string `json:"auth_type"`
					Email      string `json:"email"`
					Note       string `json:"note"`
					Weight     int    `json:"weight"`
				}
				if json.Unmarshal(item, &obj) == nil {
					apiKey := strings.TrimSpace(obj.APIKey)
					if apiKey == "" {
						apiKey = strings.TrimSpace(obj.Key)
					}
					if apiKey == "" {
						continue
					}
					name := strings.TrimSpace(obj.Name)
					if name == "" {
						name = providerID + "-" + security.KeyDisplayID(apiKey)
					}
					out = append(out, KeyConfig{
						ID:         security.Fingerprint(apiKey),
						Name:       name,
						APIKey:     apiKey,
						AccountID:  strings.TrimSpace(obj.AccountID),
						QuotaGroup: strings.TrimSpace(obj.QuotaGroup),
						AuthType:   strings.TrimSpace(obj.AuthType),
						Email:      strings.TrimSpace(obj.Email),
						Note:       strings.TrimSpace(obj.Note),
						Weight:     obj.Weight,
					})
				}
			}
			return out
		}
	}

	normalized := strings.ReplaceAll(cleaned, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var entries []KeyConfig

	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if !strings.Contains(line, "|") {
			for _, tok := range strings.Fields(line) {
				entries = append(entries, KeyConfig{
					ID:     security.Fingerprint(tok),
					Name:   providerID + "-" + security.KeyDisplayID(tok),
					APIKey: tok,
				})
			}
			continue
		}
		parts := strings.Split(line, "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		switch len(parts) {
		case 2:
			p0, p1 := parts[0], parts[1]
			if p1 == "" {
				continue
			}
			if providerID == ProviderCloudflare && isLikelyHexAccountID(p0) {
				entries = append(entries, KeyConfig{
					ID:        security.Fingerprint(p1),
					Name:      "cf-" + p0[:min(8, len(p0))],
					AccountID: p0,
					APIKey:    p1,
				})
			} else {
				name := p0
				if name == "" {
					name = providerID + "-" + security.KeyDisplayID(p1)
				}
				entries = append(entries, KeyConfig{
					ID:     security.Fingerprint(p1),
					Name:   name,
					APIKey: p1,
				})
			}
		default:
			p0, p1, p2 := parts[0], parts[1], parts[2]
			var p3 string
			if len(parts) > 3 {
				p3 = parts[3]
			}
			if providerID == ProviderCloudflare && p2 != "" && (isLikelyHexAccountID(p1) || strings.HasPrefix(p2, "cfat_") || p3 != "") {
				name := p0
				if name == "" {
					name = "cf-" + p1[:min(8, len(p1))]
				}
				entries = append(entries, KeyConfig{
					ID:        security.Fingerprint(p2),
					Name:      name,
					AccountID: p1,
					APIKey:    p2,
					Note:      p3,
				})
			} else {
				apiKey := p1
				if apiKey == "" {
					apiKey = p2
				}
				if apiKey == "" {
					continue
				}
				name := p0
				if name == "" {
					name = providerID + "-" + security.KeyDisplayID(apiKey)
				}
				note := ""
				if p1 != "" {
					note = p2
				}
				entries = append(entries, KeyConfig{
					ID:     security.Fingerprint(apiKey),
					Name:   name,
					APIKey: apiKey,
					Note:   note,
				})
			}
		}
	}
	return entries
}

func isLikelyHexAccountID(s string) bool {
	if len(s) < 16 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
