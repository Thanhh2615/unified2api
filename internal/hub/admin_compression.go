package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"unified2api/internal/compression"
)

const (
	maxCompressionSmallBodyBytes = 256 << 10
	maxCompressionLargeBodyBytes = 1 << 20

	defaultRtkSampleLimit = 500
	maxRtkSampleLimit     = 2000
	maxCompareItems       = 64
)

var reStrictRawOutputID = regexp.MustCompile(`^[a-f0-9]{24}$`)

type compressionSettingsView struct {
	Config            compression.Config            `json:"config"`
	Engines           []compression.EngineMeta      `json:"engines"`
	EffectivePipeline []compression.PipelineStep    `json:"effective_pipeline"`
	OutputStyles      []compression.OutputStyleMeta `json:"output_styles"`
}

type compressionComboActivateResponse struct {
	Combo             compression.Combo          `json:"combo"`
	ActiveComboID     string                     `json:"active_combo_id"`
	EffectivePipeline []compression.PipelineStep `json:"effective_pipeline"`
	Settings          compressionSettingsView    `json:"settings"`
}

func (s *AdminServer) requireCompressionService(w http.ResponseWriter) bool {
	w.Header().Set("Cache-Control", "no-store")
	if s.compression == nil {
		writeAuthError(w, http.StatusServiceUnavailable, "compression_unavailable", "Compression service is not configured.")
		return false
	}
	return true
}

func readBoundedAdminBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request payload exceeds the maximum allowed size.")
			return nil, false
		}
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read request payload.")
		return nil, false
	}
	return body, true
}

func parseOptionalLimitQuery(r *http.Request, defaultVal, minVal, maxVal int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return defaultVal, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal {
		return 0, errors.New("Query parameter 'limit' must be a positive integer.")
	}
	if n > maxVal {
		n = maxVal
	}
	return n, nil
}

func isValidCompressionProtocol(p compression.Protocol) bool {
	switch p {
	case "", compression.ProtocolOpenAIChat, compression.ProtocolAnthropic, compression.ProtocolOpenAIResponses:
		return true
	default:
		return false
	}
}

func normalizeCompressionModeInput(raw compression.Mode) (compression.Mode, bool) {
	norm := compression.Mode(strings.ToLower(strings.TrimSpace(string(raw))))
	switch norm {
	case "", compression.ModeOff, compression.ModeLite, compression.ModeStandard,
		compression.ModeRTK, compression.ModeAggressive, compression.ModeStacked:
		return norm, true
	default:
		return "", false
	}
}

func validatePipelineStepIntensity(eng compression.EngineID, intensity string) bool {
	if intensity == "" {
		return true
	}
	switch eng {
	case compression.EngineCaveman:
		switch compression.CavemanIntensity(intensity) {
		case compression.CavemanIntensityLite, compression.CavemanIntensityFull, compression.CavemanIntensityUltra:
			return true
		default:
			return false
		}
	case compression.EngineRTK:
		switch compression.RtkIntensity(intensity) {
		case compression.RtkIntensityMinimal, compression.RtkIntensityStandard, compression.RtkIntensityAggressive:
			return true
		default:
			return false
		}
	default:
		return true
	}
}

func (s *AdminServer) resolveDryRunCompressionConfig(raw *compression.Config) (compression.Config, error) {
	var cfg compression.Config
	if raw == nil {
		cfg = s.compression.EffectiveConfig()
	} else {
		norm, err := compression.NormalizeConfig(*raw)
		if err != nil {
			return compression.Config{}, err
		}
		cfg = norm
	}
	// Dry-run Studio requests must never persist raw tool outputs to disk.
	cfg.RTK.RawOutputRetention = compression.RtkRawRetentionNever
	return cfg, nil
}

func hasStudioPayload(body json.RawMessage, text string) bool {
	trimmedBody := strings.TrimSpace(string(body))
	if trimmedBody != "" && trimmedBody != "null" {
		return true
	}
	return strings.TrimSpace(text) != ""
}

func normalizeComboSlices(c *compression.Combo) {
	if c.Pipeline == nil {
		c.Pipeline = []compression.PipelineStep{}
	}
	if c.LanguagePacks == nil {
		c.LanguagePacks = []string{}
	}
}

func isComboValidationError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, prefix := range []string{
		"combo name is required",
		"combo name exceeds ",
		"combo id is required",
		"invalid combo id ",
		"combo pipeline must contain at least one engine step",
		"invalid engine id ",
		"invalid caveman intensity ",
		"invalid rtk intensity ",
		"output_styles.styles entry has empty id",
		"invalid output style level ",
	} {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

func (s *AdminServer) writeComboStoreError(w http.ResponseWriter, err error, fallbackMessage string) {
	switch {
	case errors.Is(err, compression.ErrComboNotFound):
		writeAuthError(w, http.StatusNotFound, "combo_not_found", "Compression combo not found.")
	case errors.Is(err, compression.ErrComboAlreadyExists):
		writeAuthError(w, http.StatusConflict, "combo_already_exists", "A compression combo with this ID already exists.")
	case errors.Is(err, compression.ErrComboDeleteProtected):
		writeAuthError(w, http.StatusBadRequest, "combo_protected", "Cannot delete a built-in or currently active default compression combo.")
	case isComboValidationError(err):
		writeAuthError(w, http.StatusBadRequest, "invalid_combo", err.Error())
	default:
		if s.logger != nil {
			s.logger.Warn("compression combo store operation failed", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "compression_store_error", fallbackMessage)
	}
}

func (s *AdminServer) buildCompressionSettingsView() compressionSettingsView {
	cfg := s.compression.EffectiveConfig()
	engines := s.compression.ListEngines()
	if engines == nil {
		engines = []compression.EngineMeta{}
	}
	pipeline := s.compression.EffectivePipeline(cfg)
	if pipeline == nil {
		pipeline = []compression.PipelineStep{}
	}
	styles := s.compression.ListOutputStyles()
	if styles == nil {
		styles = []compression.OutputStyleMeta{}
	}
	return compressionSettingsView{
		Config:            cfg,
		Engines:           engines,
		EffectivePipeline: pipeline,
		OutputStyles:      styles,
	}
}

func (s *AdminServer) currentDefaultComboID() (string, error) {
	combos, err := s.compression.ListCombos()
	if err != nil {
		return "", err
	}
	for _, c := range combos {
		if c.IsDefault {
			return c.ID, nil
		}
	}
	return "", nil
}

func (s *AdminServer) handleGetCompressionSettings(w http.ResponseWriter, _ *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	writeAuthJSON(w, http.StatusOK, s.buildCompressionSettingsView())
}

func (s *AdminServer) handlePutCompressionSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionSmallBodyBytes)
	if !ok {
		return
	}
	var nextCfg compression.Config
	if err := decodeStrictObject(body, &nextCfg); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	normCfg, err := compression.NormalizeConfig(nextCfg)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_compression_config", err.Error())
		return
	}

	s.compressionUpdateMu.Lock()
	defer s.compressionUpdateMu.Unlock()

	if normCfg.ActiveComboID != "" {
		combo, found, err := s.compression.GetCombo(normCfg.ActiveComboID)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("failed to validate active_combo_id", "error", err)
			}
			writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to validate active compression combo.")
			return
		}
		if !found || combo.ID != normCfg.ActiveComboID {
			writeAuthError(w, http.StatusBadRequest, "invalid_combo", "Unknown active_combo_id: "+normCfg.ActiveComboID)
			return
		}
	}

	prevDefaultID, err := s.currentDefaultComboID()
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to read current default compression combo", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to read compression combos.")
		return
	}

	switchedDefault := false
	if normCfg.ActiveComboID != "" && normCfg.ActiveComboID != prevDefaultID {
		if err := s.compression.SetDefaultCombo(normCfg.ActiveComboID); err != nil {
			s.writeComboStoreError(w, err, "Failed to update active compression combo.")
			return
		}
		switchedDefault = true
	}

	_, err = s.store.UpdateHub(func(cfg *HubConfig) error {
		updated := normCfg
		cfg.Compression = compression.CloneConfig(&updated)
		return nil
	})
	if err != nil {
		if switchedDefault && prevDefaultID != "" {
			if rbErr := s.compression.SetDefaultCombo(prevDefaultID); rbErr != nil && s.logger != nil {
				s.logger.Warn("failed to roll back default compression combo after settings save error", "error", rbErr)
			}
		}
		if s.logger != nil {
			s.logger.Warn("failed to save compression settings", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "save_settings_failed", "Failed to save compression settings.")
		return
	}

	writeAuthJSON(w, http.StatusOK, s.buildCompressionSettingsView())
}

func (s *AdminServer) handleListCompressionCombos(w http.ResponseWriter, _ *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	combos, err := s.compression.ListCombos()
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to list compression combos", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to load compression combos.")
		return
	}
	if combos == nil {
		combos = []compression.Combo{}
	}
	for i := range combos {
		normalizeComboSlices(&combos[i])
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"combos":          combos,
		"active_combo_id": s.compression.EffectiveConfig().ActiveComboID,
	})
}

func (s *AdminServer) handleCreateCompressionCombo(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionSmallBodyBytes)
	if !ok {
		return
	}
	var input compression.Combo
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	input.IsBuiltin = false
	input.IsDefault = false

	created, err := s.compression.CreateCombo(input)
	if err != nil {
		s.writeComboStoreError(w, err, "Failed to create compression combo.")
		return
	}
	normalizeComboSlices(&created)
	writeAuthJSON(w, http.StatusCreated, map[string]any{
		"combo": created,
	})
}

func (s *AdminServer) handleUpdateCompressionCombo(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Combo ID is required.")
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionSmallBodyBytes)
	if !ok {
		return
	}
	var input compression.Combo
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if bodyID := strings.TrimSpace(input.ID); bodyID != "" && bodyID != id {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Combo ID in body does not match path.")
		return
	}
	input.ID = id
	// Default promotion is controlled exclusively by /activate and PUT /settings
	// so SQLite is_default and HubConfig.Compression.ActiveComboID stay synchronized.
	input.IsDefault = false

	updated, err := s.compression.UpdateCombo(id, input)
	if err != nil {
		s.writeComboStoreError(w, err, "Failed to update compression combo.")
		return
	}
	normalizeComboSlices(&updated)
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"combo": updated,
	})
}

func (s *AdminServer) handleDeleteCompressionCombo(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Combo ID is required.")
		return
	}

	s.compressionUpdateMu.Lock()
	defer s.compressionUpdateMu.Unlock()

	existing, found, err := s.compression.GetCombo(id)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to look up compression combo for deletion", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to delete compression combo.")
		return
	}
	if !found || existing.ID != id {
		writeAuthError(w, http.StatusNotFound, "combo_not_found", "Compression combo not found.")
		return
	}
	if existing.IsBuiltin || existing.IsDefault || s.compression.EffectiveConfig().ActiveComboID == existing.ID {
		writeAuthError(w, http.StatusBadRequest, "combo_protected", "Cannot delete a built-in or currently active default compression combo.")
		return
	}
	for _, key := range s.store.Snapshot().Hub.APIKeys {
		if key.Compression != nil &&
			strings.EqualFold(strings.TrimSpace(key.Compression.Mode), "combo") &&
			strings.EqualFold(strings.TrimSpace(key.Compression.ComboID), existing.ID) {
			writeAuthError(w, http.StatusBadRequest, "combo_in_use", "cannot delete combo currently assigned to one or more API keys")
			return
		}
	}

	if err := s.compression.DeleteCombo(id); err != nil {
		s.writeComboStoreError(w, err, "Failed to delete compression combo.")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
	})
}

func (s *AdminServer) handleActivateCompressionCombo(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Combo ID is required.")
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionSmallBodyBytes)
	if !ok {
		return
	}
	if len(bytes.TrimSpace(body)) > 0 {
		var empty struct{}
		if err := decodeStrictObject(body, &empty); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}

	s.compressionUpdateMu.Lock()
	defer s.compressionUpdateMu.Unlock()

	combo, found, err := s.compression.GetCombo(id)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to look up compression combo for activation", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to activate compression combo.")
		return
	}
	if !found || combo.ID != id {
		writeAuthError(w, http.StatusNotFound, "combo_not_found", "Compression combo not found.")
		return
	}

	prevDefaultID, err := s.currentDefaultComboID()
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to read previous default compression combo", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to activate compression combo.")
		return
	}

	if err := s.compression.SetDefaultCombo(id); err != nil {
		s.writeComboStoreError(w, err, "Failed to activate compression combo.")
		return
	}

	// Derive nextCfg inside UpdateHub from live Hub.Compression so concurrent writes are not overwritten
	// and default-true guardrails stay intact when Hub.Compression is nil.
	_, err = s.store.UpdateHub(func(cfg *HubConfig) error {
		base := compression.DefaultConfig()
		if cfg.Compression != nil {
			norm, normErr := compression.NormalizeConfig(*cfg.Compression)
			if normErr != nil {
				return normErr
			}
			base = norm
		}
		base.ActiveComboID = id
		cfg.Compression = compression.CloneConfig(&base)
		return nil
	})
	if err != nil {
		if prevDefaultID != "" && prevDefaultID != id {
			if rbErr := s.compression.SetDefaultCombo(prevDefaultID); rbErr != nil && s.logger != nil {
				s.logger.Warn("failed to roll back default compression combo after hub save error", "error", rbErr)
			}
		}
		if s.logger != nil {
			s.logger.Warn("failed to persist active compression combo in hub config", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "activate_combo_failed", "Failed to save active compression combo.")
		return
	}

	updatedCombo := combo
	updatedCombo.IsDefault = true
	if refreshed, ok, err := s.compression.GetCombo(id); err == nil && ok {
		updatedCombo = refreshed
	}
	normalizeComboSlices(&updatedCombo)

	settings := s.buildCompressionSettingsView()
	writeAuthJSON(w, http.StatusOK, compressionComboActivateResponse{
		Combo:             updatedCombo,
		ActiveComboID:     id,
		EffectivePipeline: settings.EffectivePipeline,
		Settings:          settings,
	})
}

func (s *AdminServer) handleGetCompressionCavemanRules(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	lang := strings.TrimSpace(r.URL.Query().Get("lang"))
	view := s.compression.CavemanRules(lang)
	if view.RulesByLang == nil {
		view.RulesByLang = map[string][]compression.CavemanRuleMeta{}
	}
	if view.LanguagePacks == nil {
		view.LanguagePacks = []compression.LanguagePackMeta{}
	}
	if view.OutputStyles == nil {
		view.OutputStyles = []compression.OutputStyleMeta{}
	}
	writeAuthJSON(w, http.StatusOK, view)
}

func (s *AdminServer) handleGetCompressionRtkFilters(w http.ResponseWriter, _ *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	filters, diagnostics := s.compression.RtkFilterCatalog()
	if filters == nil {
		filters = []compression.RtkFilterSummary{}
	}
	if diagnostics == nil {
		diagnostics = []string{}
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"filters":     filters,
		"diagnostics": diagnostics,
	})
}

func (s *AdminServer) handlePostCompressionRtkTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionLargeBodyBytes)
	if !ok {
		return
	}
	var input struct {
		Text    string          `json:"text"`
		Command string          `json:"command,omitempty"`
		Config  json.RawMessage `json:"config,omitempty"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(input.Text) == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Text is required.")
		return
	}

	req := compression.RtkTestRequest{
		Text:    input.Text,
		Command: input.Command,
	}
	trimmedCfg := bytes.TrimSpace(input.Config)
	if len(trimmedCfg) > 0 && !bytes.Equal(trimmedCfg, []byte("null")) {
		rtkCfg := s.compression.EffectiveConfig().RTK
		if err := decodeStrictObject(trimmedCfg, &rtkCfg); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_rtk_config", err.Error())
			return
		}
		probe := s.compression.EffectiveConfig()
		probe.RTK = rtkCfg
		norm, err := compression.NormalizeConfig(probe)
		if err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid_rtk_config", err.Error())
			return
		}
		req.Config = &norm.RTK
	}

	res := s.compression.TestRtk(req)
	if res.Diff.Segments == nil {
		res.Diff.Segments = []compression.DiffSegment{}
	}
	writeAuthJSON(w, http.StatusOK, res)
}

func (s *AdminServer) handlePostCompressionRtkImport(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionLargeBodyBytes)
	if !ok {
		return
	}
	var input struct {
		Action    string `json:"action"`
		Content   string `json:"content"`
		Overwrite bool   `json:"overwrite,omitempty"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action != "validate" && action != "install" {
		writeAuthError(w, http.StatusBadRequest, "invalid_action", "Action must be 'validate' or 'install'.")
		return
	}
	if strings.TrimSpace(input.Content) == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "TOML content is required.")
		return
	}

	raw := []byte(input.Content)
	val, err := s.compression.ValidateRtkToml(raw)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_toml", err.Error())
		return
	}
	if val.FilterIDs == nil {
		val.FilterIDs = []string{}
	}
	if action == "validate" {
		writeAuthJSON(w, http.StatusOK, map[string]any{
			"action":     "validate",
			"validation": val,
		})
		return
	}
	if !val.Passed {
		writeAuthError(w, http.StatusBadRequest, "toml_tests_failed", "One or more inline RTK filter tests failed.")
		return
	}

	s.compressionUpdateMu.Lock()
	defer s.compressionUpdateMu.Unlock()

	res, err := s.compression.InstallRtkToml(raw, input.Overwrite)
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			writeAuthError(w, http.StatusConflict, "filter_file_exists", "Custom filters.toml already exists. Confirm overwrite to replace it.")
			return
		}
		if s.logger != nil {
			s.logger.Warn("failed to install custom RTK filters TOML", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "install_failed", "Failed to install custom RTK filters.")
		return
	}
	if res.Validation.FilterIDs == nil {
		res.Validation.FilterIDs = []string{}
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"action":         "install",
		"installed":      true,
		"installed_path": "compression/rtk/filters.toml",
		"backup_created": res.BackupCreated,
		"validation":     res.Validation,
	})
}

func (s *AdminServer) handleGetCompressionRtkDiscover(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	limit, err := parseOptionalLimitQuery(r, defaultRtkSampleLimit, 1, maxRtkSampleLimit)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_limit", err.Error())
		return
	}
	res, err := s.compression.DiscoverRtkNoise(limit)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to discover RTK noise", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "discover_failed", "Failed to discover RTK noise candidates.")
		return
	}
	if res.Candidates == nil {
		res.Candidates = []compression.NoiseCandidate{}
	}
	writeAuthJSON(w, http.StatusOK, res)
}

func (s *AdminServer) handleGetCompressionRtkLearn(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	command := strings.TrimSpace(r.URL.Query().Get("command"))
	if command == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Query parameter 'command' is required.")
		return
	}
	limit, err := parseOptionalLimitQuery(r, defaultRtkSampleLimit, 1, maxRtkSampleLimit)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_limit", err.Error())
		return
	}
	res, err := s.compression.LearnRtkFilter(command, limit)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to learn RTK filter draft", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "learn_failed", "Failed to synthesize RTK filter draft.")
		return
	}
	writeAuthJSON(w, http.StatusOK, res)
}

func (s *AdminServer) handleGetCompressionRtkRawOutput(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	id := r.PathValue("id")
	if !reStrictRawOutputID.MatchString(id) {
		writeAuthError(w, http.StatusBadRequest, "invalid_raw_output_id", "Raw output ID must be a 24-character lowercase hex string.")
		return
	}
	data, err := s.compression.ReadRtkRawOutput(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeAuthError(w, http.StatusNotFound, "raw_output_not_found", "Raw output not found or expired.")
			return
		}
		if s.logger != nil {
			s.logger.Warn("failed to read RTK raw output", "id", id, "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "raw_output_read_failed", "Failed to read raw output.")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *AdminServer) handlePostCompressionPreview(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionLargeBodyBytes)
	if !ok {
		return
	}
	var req compression.PreviewRequest
	if err := decodeStrictObject(body, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if !hasStudioPayload(req.Body, req.Text) {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Either body or text is required.")
		return
	}
	if !isValidCompressionProtocol(req.Protocol) {
		writeAuthError(w, http.StatusBadRequest, "invalid_protocol", "Unsupported compression protocol.")
		return
	}
	if strings.TrimSpace(string(req.Mode)) != "" {
		normMode, ok := normalizeCompressionModeInput(req.Mode)
		if !ok {
			writeAuthError(w, http.StatusBadRequest, "invalid_mode", "Invalid compression mode: "+strings.TrimSpace(string(req.Mode)))
			return
		}
		req.Mode = normMode
	}
	if comboID := strings.TrimSpace(req.ComboID); comboID != "" {
		combo, found, err := s.compression.GetCombo(comboID)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("failed to validate preview combo_id", "error", err)
			}
			writeAuthError(w, http.StatusInternalServerError, "compression_store_error", "Failed to validate compression combo.")
			return
		}
		if !found || combo.ID != comboID {
			writeAuthError(w, http.StatusBadRequest, "invalid_combo", "Unknown compression combo: "+comboID)
			return
		}
		req.ComboID = combo.ID
	}
	if len(req.Pipeline) > 0 {
		normalizedSteps := make([]compression.PipelineStep, 0, len(req.Pipeline))
		for _, step := range req.Pipeline {
			engID := compression.EngineID(strings.ToLower(strings.TrimSpace(string(step.Engine))))
			if !compression.IsValidEngineID(engID) {
				writeAuthError(w, http.StatusBadRequest, "invalid_pipeline", "Invalid engine in pipeline: "+strings.TrimSpace(string(step.Engine)))
				return
			}
			intensity := strings.ToLower(strings.TrimSpace(step.Intensity))
			if !validatePipelineStepIntensity(engID, intensity) {
				writeAuthError(w, http.StatusBadRequest, "invalid_pipeline", "Invalid intensity for engine "+string(engID)+": "+strings.TrimSpace(step.Intensity))
				return
			}
			normalizedSteps = append(normalizedSteps, compression.PipelineStep{
				Engine:    engID,
				Intensity: intensity,
			})
		}
		req.Pipeline = normalizedSteps
	}
	dryRunCfg, err := s.resolveDryRunCompressionConfig(req.Config)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_compression_config", err.Error())
		return
	}
	req.Config = &dryRunCfg

	resp := s.compression.Preview(r.Context(), req)
	if resp.Error != "" {
		writeAuthError(w, http.StatusBadRequest, "preview_failed", resp.Error)
		return
	}
	if resp.EngineBreakdown == nil {
		resp.EngineBreakdown = []compression.EngineBreakdown{}
	}
	if resp.PreservedBlocks == nil {
		resp.PreservedBlocks = []compression.PreservedBlockSummary{}
	}
	if resp.Diff.Segments == nil {
		resp.Diff.Segments = []compression.DiffSegment{}
	}
	writeAuthJSON(w, http.StatusOK, resp)
}

func (s *AdminServer) handlePostCompressionCompare(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	body, ok := readBoundedAdminBody(w, r, maxCompressionLargeBodyBytes)
	if !ok {
		return
	}
	var req compression.CompareRequest
	if err := decodeStrictObject(body, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if !hasStudioPayload(req.Body, req.Text) {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Either body or text is required.")
		return
	}
	if !isValidCompressionProtocol(req.Protocol) {
		writeAuthError(w, http.StatusBadRequest, "invalid_protocol", "Unsupported compression protocol.")
		return
	}
	if len(req.ComboIDs) > maxCompareItems {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Too many combo_ids requested (maximum 64).")
		return
	}
	if len(req.Engines) > maxCompareItems {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Too many engines requested (maximum 64).")
		return
	}
	dryRunCfg, err := s.resolveDryRunCompressionConfig(req.Config)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_compression_config", err.Error())
		return
	}
	req.Config = &dryRunCfg

	resp := s.compression.Compare(r.Context(), req)
	if resp.Error != "" {
		writeAuthError(w, http.StatusBadRequest, "compare_failed", resp.Error)
		return
	}
	if resp.Rows == nil {
		resp.Rows = []compression.CompareRow{}
	}
	writeAuthJSON(w, http.StatusOK, resp)
}

func (s *AdminServer) handleGetCompressionAnalytics(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	since := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("since")))
	switch since {
	case "", "24h", "7d", "30d", "all":
	default:
		writeAuthError(w, http.StatusBadRequest, "invalid_since", "Query parameter 'since' must be one of 24h, 7d, 30d, or all.")
		return
	}

	snap, err := s.compression.QueryAnalytics(since)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to query compression analytics", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "analytics_failed", "Failed to load compression analytics.")
		return
	}
	if snap.ByEngine == nil {
		snap.ByEngine = []compression.EngineAnalyticsRow{}
	}
	if snap.ByProvider == nil {
		snap.ByProvider = []compression.ProviderAnalyticsRow{}
	}
	if snap.HourlySeries == nil {
		snap.HourlySeries = []compression.HourlyAnalyticsPoint{}
	}
	writeAuthJSON(w, http.StatusOK, snap)
}

func (s *AdminServer) handleGetCompressionLogs(w http.ResponseWriter, r *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	limit, err := parseOptionalLimitQuery(r, compression.DefaultEventLimit, 1, compression.MaxEventLimit)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_limit", err.Error())
		return
	}
	logs, err := s.compression.ListLogs(limit)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to load compression logs", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "logs_failed", "Failed to load compression logs.")
		return
	}
	if logs == nil {
		logs = []compression.EventLogRow{}
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"logs": logs,
	})
}

func (s *AdminServer) handleDeleteCompressionLogs(w http.ResponseWriter, _ *http.Request) {
	if !s.requireCompressionService(w) {
		return
	}
	if err := s.compression.ClearLogs(); err != nil {
		if s.logger != nil {
			s.logger.Warn("failed to clear compression logs", "error", err)
		}
		writeAuthError(w, http.StatusInternalServerError, "clear_logs_failed", "Failed to clear compression logs.")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"cleared": true,
	})
}
