package compression

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	_ "github.com/glebarez/go-sqlite"
)

const (
	// MaxStoredEvents caps retained compression telemetry rows in SQLite.
	MaxStoredEvents = 50_000
	// DefaultEventLimit is used by ListEvents when limit <= 0.
	DefaultEventLimit = 50
	// MaxEventLimit clamps ListEvents upper bound.
	MaxEventLimit = 200

	defaultPruneInterval = 100
	maxComboIDLen        = 64
	maxComboNameLen      = 120
)

var (
	// ErrComboNotFound is returned when a combo ID/name lookup finds no match.
	ErrComboNotFound = errors.New("compression combo not found")
	// ErrComboAlreadyExists is returned when creating a combo with an existing ID.
	ErrComboAlreadyExists = errors.New("compression combo already exists")
	// ErrComboDeleteProtected is returned when attempting to delete a built-in or default combo.
	ErrComboDeleteProtected = errors.New("cannot delete built-in or currently default compression combo")

	reComboSlugUnsafe = regexp.MustCompile(`[^a-z0-9_-]+`)
	reValidComboID    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// EventRecord captures one compression attempt persisted asynchronously to telemetry.db.
type EventRecord struct {
	TimestampMs         int64              `json:"timestamp_ms"`
	Provider            string             `json:"provider"`
	Model               string             `json:"model"`
	APIKeyID            string             `json:"api_key_id,omitempty"`
	Mode                Mode               `json:"mode"`
	Source              string             `json:"source"`
	ComboID             string             `json:"combo_id,omitempty"`
	OriginalTokens      int                `json:"original_tokens"`
	CompressedTokens    int                `json:"compressed_tokens"`
	TokensSaved         int                `json:"tokens_saved"`
	SavingsPercent      float64            `json:"savings_pct"`
	DurationMs          int64              `json:"duration_ms"`
	EngineBreakdown     []EngineBreakdown  `json:"engine_breakdown,omitempty"`
	OutputStylesApplied []string           `json:"output_styles_applied,omitempty"`
	FallbackApplied     bool               `json:"fallback_applied"`
	SkipReason          string             `json:"skip_reason,omitempty"`
	RawOutputPointers   []RawOutputPointer `json:"raw_output_pointers,omitempty"`
}

// EventLogRow represents one stored compression_events row returned by ListEvents.
type EventLogRow struct {
	ID                  int64              `json:"id"`
	TimestampMs         int64              `json:"timestamp_ms"`
	Provider            string             `json:"provider"`
	Model               string             `json:"model"`
	APIKeyID            string             `json:"api_key_id,omitempty"`
	Mode                Mode               `json:"mode"`
	Source              string             `json:"source"`
	ComboID             string             `json:"combo_id,omitempty"`
	OriginalTokens      int                `json:"original_tokens"`
	CompressedTokens    int                `json:"compressed_tokens"`
	TokensSaved         int                `json:"tokens_saved"`
	SavingsPercent      float64            `json:"savings_pct"`
	DurationMs          int64              `json:"duration_ms"`
	EngineBreakdown     []EngineBreakdown  `json:"engine_breakdown,omitempty"`
	OutputStylesApplied []string           `json:"output_styles_applied,omitempty"`
	FallbackApplied     bool               `json:"fallback_applied"`
	SkipReason          string             `json:"skip_reason,omitempty"`
	RawOutputPointers   []RawOutputPointer `json:"raw_output_pointers,omitempty"`
}

// EngineAnalyticsRow summarizes per-engine token savings and latency in AnalyticsSnapshot.
type EngineAnalyticsRow struct {
	Engine         EngineID `json:"engine"`
	Calls          int64    `json:"calls"`
	TokensSaved    int64    `json:"tokens_saved"`
	OriginalTokens int64    `json:"original_tokens"`
	AvgSavingsPct  float64  `json:"avg_savings_pct"`
	AvgDurationMs  float64  `json:"avg_duration_ms"`
	RejectedCount  int64    `json:"rejected_count"`
}

// ProviderAnalyticsRow summarizes per-provider compression effectiveness.
type ProviderAnalyticsRow struct {
	Provider        string  `json:"provider"`
	Requests        int64   `json:"requests"`
	CompressedCount int64   `json:"compressed_count"`
	TokensSaved     int64   `json:"tokens_saved"`
	OriginalTokens  int64   `json:"original_tokens"`
	AvgSavingsPct   float64 `json:"avg_savings_pct"`
}

// HourlyAnalyticsPoint aggregates compression volume and savings for one UTC hour bucket.
type HourlyAnalyticsPoint struct {
	HourBucketMs    int64   `json:"hour_bucket_ms"`
	HourISO         string  `json:"hour_iso"`
	Requests        int64   `json:"requests"`
	CompressedCount int64   `json:"compressed_count"`
	TokensSaved     int64   `json:"tokens_saved"`
	OriginalTokens  int64   `json:"original_tokens"`
	AvgSavingsPct   float64 `json:"avg_savings_pct"`
}

// AnalyticsSnapshot summarizes compression telemetry for a requested lookback window.
type AnalyticsSnapshot struct {
	Since               string                 `json:"since"`
	TotalAttempts       int64                  `json:"total_attempts"`
	CompressedRequests  int64                  `json:"compressed_requests"`
	SkippedRequests     int64                  `json:"skipped_requests"`
	OriginalTokens      int64                  `json:"original_tokens"`
	CompressedTokens    int64                  `json:"compressed_tokens"`
	TokensSaved         int64                  `json:"tokens_saved"`
	AvgSavingsPct       float64                `json:"avg_savings_pct"`
	AvgDurationMs       float64                `json:"avg_duration_ms"`
	ValidationFallbacks int64                  `json:"validation_fallbacks"`
	ByEngine            []EngineAnalyticsRow   `json:"by_engine"`
	ByProvider          []ProviderAnalyticsRow `json:"by_provider"`
	HourlySeries        []HourlyAnalyticsPoint `json:"hourly_series"`
}

// Store persists compression combos and bounded telemetry events in SQLite WAL mode.
type Store struct {
	db            *sql.DB
	dbPath        string
	mu            sync.Mutex
	closed        bool
	writeCount    int
	maxEvents     int
	pruneInterval int

	comboMu     sync.RWMutex
	combosCache []Combo
	comboClosed bool
}

// DefaultTelemetryDBPath returns the canonical SQLite database path under dataDir.
func DefaultTelemetryDBPath(dataDir string) string {
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return ":memory:"
	}
	return filepath.Join(trimmed, "compression", "telemetry.db")
}

// NewStore opens or creates the SQLite compression store, enables WAL mode and busy_timeout,
// migrates the schema, and idempotently seeds the 3 built-in combos.
func NewStore(dbPath string) (*Store, error) {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		trimmed = ":memory:"
	}
	if trimmed != ":memory:" && !strings.HasPrefix(trimmed, "file:") {
		dir := filepath.Dir(trimmed)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create compression store dir: %w", err)
		}
		_ = os.Chmod(dir, 0o700)
	}

	dsn := buildSQLiteDSN(trimmed)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open compression sqlite db: %w", err)
	}
	// Single connection eliminates intra-process SQLITE_BUSY under pure-Go sqlite while
	// keeping WAL mode active for concurrent readers and external inspection.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &Store{
		db:            db,
		dbPath:        trimmed,
		maxEvents:     MaxStoredEvents,
		pruneInterval: defaultPruneInterval,
	}

	if err := s.initSchemaAndSeed(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func buildSQLiteDSN(dbPath string) string {
	const pragmas = "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	if strings.Contains(dbPath, "?") {
		return dbPath + "&" + pragmas
	}
	return dbPath + "?" + pragmas
}

func (s *Store) initSchemaAndSeed() error {
	pragmas := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA busy_timeout=5000;`,
		`PRAGMA synchronous=NORMAL;`,
	}
	for _, stmt := range pragmas {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("apply sqlite pragma %q: %w", stmt, err)
		}
	}

	const schemaSQL = `
CREATE TABLE IF NOT EXISTS compression_combos (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	pipeline_json TEXT NOT NULL,
	language_packs_json TEXT NOT NULL DEFAULT '["en","vi"]',
	output_styles_json TEXT NOT NULL DEFAULT '{}',
	is_default INTEGER NOT NULL DEFAULT 0,
	is_builtin INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS compression_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp_ms INTEGER NOT NULL,
	provider TEXT NOT NULL,
	model TEXT NOT NULL,
	api_key_id TEXT NOT NULL DEFAULT '',
	mode TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	combo_id TEXT NOT NULL DEFAULT '',
	original_tokens INTEGER NOT NULL,
	compressed_tokens INTEGER NOT NULL,
	tokens_saved INTEGER NOT NULL,
	savings_pct REAL NOT NULL,
	duration_ms INTEGER NOT NULL,
	engine_breakdown_json TEXT NOT NULL DEFAULT '[]',
	output_styles_json TEXT NOT NULL DEFAULT '[]',
	fallback_applied INTEGER NOT NULL DEFAULT 0,
	skip_reason TEXT NOT NULL DEFAULT '',
	raw_pointers_json TEXT NOT NULL DEFAULT '[]'
);

CREATE INDEX IF NOT EXISTS idx_compression_events_timestamp_ms
	ON compression_events (timestamp_ms DESC);
`
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("initialize compression sqlite schema: %w", err)
	}

	if err := s.seedBuiltinCombos(); err != nil {
		return err
	}
	return s.reloadCombosCacheLocked()
}

func cloneCombo(c Combo) Combo {
	out := c
	out.Pipeline = slices.Clone(c.Pipeline)
	out.LanguagePacks = slices.Clone(c.LanguagePacks)
	out.OutputStyles.Styles = slices.Clone(c.OutputStyles.Styles)
	return out
}

func (s *Store) reloadCombosCacheLocked() error {
	rows, err := s.db.Query(`
		SELECT id, name, description, pipeline_json, language_packs_json, output_styles_json,
		       is_default, is_builtin, created_at, updated_at
		FROM compression_combos
		ORDER BY is_default DESC, is_builtin DESC, LOWER(name) ASC, id ASC
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	combos := make([]Combo, 0, 8)
	for rows.Next() {
		c, err := scanComboRow(rows)
		if err != nil {
			return err
		}
		combos = append(combos, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.comboMu.Lock()
	s.combosCache = combos
	s.comboMu.Unlock()
	return nil
}

func builtinComboSeeds(nowISO string) []Combo {
	return []Combo{
		{
			ID:            "safe-lossless",
			Name:          "Safe Lossless",
			Description:   "Lossless compression preserving exact semantics, code blocks, and tool output integrity.",
			Pipeline:      SafeLosslessPipeline(),
			LanguagePacks: []string{"en", "vi"},
			OutputStyles:  OutputStylesConfig{Enabled: false, AutoClarity: true},
			IsDefault:     true,
			IsBuiltin:     true,
			CreatedAt:     nowISO,
			UpdatedAt:     nowISO,
		},
		{
			ID:          "coding-agent",
			Name:        "Coding Agent (RTK + Caveman)",
			Description: "Balanced coding-agent pipeline combining RTK tool-output filtering and Caveman prompt compression.",
			Pipeline: []PipelineStep{
				{Engine: EngineSessionDedup},
				{Engine: EngineReadLifecycle},
				{Engine: EngineRTK, Intensity: string(RtkIntensityStandard)},
				{Engine: EngineHeadroom},
				{Engine: EngineCaveman, Intensity: string(CavemanIntensityFull)},
			},
			LanguagePacks: []string{"en", "vi"},
			OutputStyles:  OutputStylesConfig{Enabled: false, AutoClarity: true},
			IsDefault:     false,
			IsBuiltin:     true,
			CreatedAt:     nowISO,
			UpdatedAt:     nowISO,
		},
		{
			ID:          "maximum-savings",
			Name:        "Maximum Savings",
			Description: "High-ratio compression for long sessions using aggressive RTK, ultra Caveman, and turn aging.",
			Pipeline: []PipelineStep{
				{Engine: EngineSessionDedup},
				{Engine: EngineReadLifecycle},
				{Engine: EngineRTK, Intensity: string(RtkIntensityAggressive)},
				{Engine: EngineHeadroom},
				{Engine: EngineCaveman, Intensity: string(CavemanIntensityUltra)},
				{Engine: EngineAggressive},
			},
			LanguagePacks: []string{"en", "vi"},
			OutputStyles:  OutputStylesConfig{Enabled: false, AutoClarity: true},
			IsDefault:     false,
			IsBuiltin:     true,
			CreatedAt:     nowISO,
			UpdatedAt:     nowISO,
		},
	}
}

func (s *Store) seedBuiltinCombos() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var hasDefault int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM compression_combos WHERE is_default = 1`).Scan(&hasDefault); err != nil {
		return err
	}

	nowISO := time.Now().UTC().Format(time.RFC3339)
	for _, seed := range builtinComboSeeds(nowISO) {
		isDefault := 0
		if seed.IsDefault && hasDefault == 0 {
			isDefault = 1
		}
		pipeJSON, err := json.Marshal(seed.Pipeline)
		if err != nil {
			return err
		}
		langJSON, err := json.Marshal(seed.LanguagePacks)
		if err != nil {
			return err
		}
		styleJSON, err := json.Marshal(seed.OutputStyles)
		if err != nil {
			return err
		}

		_, err = tx.Exec(`
			INSERT OR IGNORE INTO compression_combos (
				id, name, description, pipeline_json, language_packs_json, output_styles_json,
				is_default, is_builtin, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			seed.ID,
			seed.Name,
			seed.Description,
			string(pipeJSON),
			string(langJSON),
			string(styleJSON),
			isDefault,
			1,
			seed.CreatedAt,
			seed.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf("seed builtin combo %q: %w", seed.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return s.reloadCombosCacheLocked()
}

// Close closes the underlying SQLite connection idempotently.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.comboMu.Lock()
	s.comboClosed = true
	s.comboMu.Unlock()
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// ListCombos returns all saved combos ordered by is_default DESC, is_builtin DESC, name ASC.
// Reads from the in-memory combo cache under comboMu so callers never contend with analytics/event I/O.
func (s *Store) ListCombos() ([]Combo, error) {
	if s == nil {
		return nil, errors.New("compression store is nil")
	}
	s.comboMu.RLock()
	defer s.comboMu.RUnlock()
	if s.comboClosed {
		return nil, errors.New("compression store is closed")
	}
	out := make([]Combo, len(s.combosCache))
	for i, c := range s.combosCache {
		out[i] = cloneCombo(c)
	}
	return out, nil
}

// GetCombo looks up a combo by exact ID first, then by case-insensitive name.
// Reads from the in-memory combo cache under comboMu without contending with SQLite analytics/event locks.
func (s *Store) GetCombo(idOrName string) (Combo, bool, error) {
	if s == nil {
		return Combo{}, false, errors.New("compression store is nil")
	}
	key := strings.TrimSpace(idOrName)
	if key == "" {
		return Combo{}, false, nil
	}

	s.comboMu.RLock()
	defer s.comboMu.RUnlock()
	if s.comboClosed {
		return Combo{}, false, errors.New("compression store is closed")
	}
	for _, c := range s.combosCache {
		if c.ID == key {
			return cloneCombo(c), true, nil
		}
	}
	for _, c := range s.combosCache {
		if strings.EqualFold(c.Name, key) {
			return cloneCombo(c), true, nil
		}
	}
	return Combo{}, false, nil
}

// CreateCombo validates and inserts a new custom compression combo.
func (s *Store) CreateCombo(c Combo) (Combo, error) {
	if s == nil {
		return Combo{}, errors.New("compression store is nil")
	}
	norm, err := normalizeComboInput(c, true)
	if err != nil {
		return Combo{}, err
	}
	norm.IsBuiltin = false

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Combo{}, errors.New("compression store is closed")
	}

	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM compression_combos WHERE id = ?`, norm.ID).Scan(&exists); err != nil {
		return Combo{}, err
	}
	if exists > 0 {
		return Combo{}, fmt.Errorf("%w: %s", ErrComboAlreadyExists, norm.ID)
	}

	nowISO := time.Now().UTC().Format(time.RFC3339)
	norm.CreatedAt = nowISO
	norm.UpdatedAt = nowISO

	pipeJSON, err := json.Marshal(norm.Pipeline)
	if err != nil {
		return Combo{}, err
	}
	langJSON, err := json.Marshal(norm.LanguagePacks)
	if err != nil {
		return Combo{}, err
	}
	styleJSON, err := json.Marshal(norm.OutputStyles)
	if err != nil {
		return Combo{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Combo{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if norm.IsDefault {
		if _, err := tx.Exec(`UPDATE compression_combos SET is_default = 0 WHERE is_default = 1`); err != nil {
			return Combo{}, err
		}
	}

	_, err = tx.Exec(`
		INSERT INTO compression_combos (
			id, name, description, pipeline_json, language_packs_json, output_styles_json,
			is_default, is_builtin, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		norm.ID,
		norm.Name,
		norm.Description,
		string(pipeJSON),
		string(langJSON),
		string(styleJSON),
		boolToInt(norm.IsDefault),
		0,
		norm.CreatedAt,
		norm.UpdatedAt,
	)
	if err != nil {
		return Combo{}, err
	}
	if err := tx.Commit(); err != nil {
		return Combo{}, err
	}
	if err := s.reloadCombosCacheLocked(); err != nil {
		return Combo{}, err
	}
	return norm, nil
}

// UpdateCombo updates an existing combo's name, description, pipeline, language packs, and
// output styles while preserving its ID, built-in status, and creation timestamp.
func (s *Store) UpdateCombo(id string, c Combo) (Combo, error) {
	if s == nil {
		return Combo{}, errors.New("compression store is nil")
	}
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return Combo{}, ErrComboNotFound
	}

	c.ID = targetID
	norm, err := normalizeComboInput(c, false)
	if err != nil {
		return Combo{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Combo{}, errors.New("compression store is closed")
	}

	existing, found, err := s.getComboByExactIDLocked(targetID)
	if err != nil {
		return Combo{}, err
	}
	if !found {
		return Combo{}, fmt.Errorf("%w: %s", ErrComboNotFound, targetID)
	}

	norm.ID = existing.ID
	norm.IsBuiltin = existing.IsBuiltin
	norm.CreatedAt = existing.CreatedAt
	norm.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	// Preserve active default status so an update never leaves zero default combos.
	if existing.IsDefault {
		norm.IsDefault = true
	}

	pipeJSON, err := json.Marshal(norm.Pipeline)
	if err != nil {
		return Combo{}, err
	}
	langJSON, err := json.Marshal(norm.LanguagePacks)
	if err != nil {
		return Combo{}, err
	}
	styleJSON, err := json.Marshal(norm.OutputStyles)
	if err != nil {
		return Combo{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Combo{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if norm.IsDefault && !existing.IsDefault {
		if _, err := tx.Exec(`UPDATE compression_combos SET is_default = 0 WHERE is_default = 1`); err != nil {
			return Combo{}, err
		}
	}

	_, err = tx.Exec(`
		UPDATE compression_combos
		SET name = ?, description = ?, pipeline_json = ?, language_packs_json = ?,
		    output_styles_json = ?, is_default = ?, updated_at = ?
		WHERE id = ?`,
		norm.Name,
		norm.Description,
		string(pipeJSON),
		string(langJSON),
		string(styleJSON),
		boolToInt(norm.IsDefault),
		norm.UpdatedAt,
		norm.ID,
	)
	if err != nil {
		return Combo{}, err
	}
	if err := tx.Commit(); err != nil {
		return Combo{}, err
	}
	if err := s.reloadCombosCacheLocked(); err != nil {
		return Combo{}, err
	}
	return norm, nil
}

// DeleteCombo removes a custom non-default combo. Refuses built-in and active default combos.
func (s *Store) DeleteCombo(id string) error {
	if s == nil {
		return errors.New("compression store is nil")
	}
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return ErrComboNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("compression store is closed")
	}

	existing, found, err := s.getComboByExactIDLocked(targetID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: %s", ErrComboNotFound, targetID)
	}
	if existing.IsBuiltin || existing.IsDefault {
		return fmt.Errorf("%w: %s", ErrComboDeleteProtected, targetID)
	}

	if _, err = s.db.Exec(`DELETE FROM compression_combos WHERE id = ?`, targetID); err != nil {
		return err
	}
	return s.reloadCombosCacheLocked()
}

// SetDefaultCombo atomically clears the previous default combo and marks id as default.
func (s *Store) SetDefaultCombo(id string) error {
	if s == nil {
		return errors.New("compression store is nil")
	}
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return ErrComboNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("compression store is closed")
	}

	_, found, err := s.getComboByExactIDLocked(targetID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: %s", ErrComboNotFound, targetID)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`UPDATE compression_combos SET is_default = 0 WHERE is_default = 1`); err != nil {
		return err
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.Exec(`UPDATE compression_combos SET is_default = 1, updated_at = ? WHERE id = ?`, nowISO, targetID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.reloadCombosCacheLocked()
}

func (s *Store) getComboByExactIDLocked(id string) (Combo, bool, error) {
	row := s.db.QueryRow(`
		SELECT id, name, description, pipeline_json, language_packs_json, output_styles_json,
		       is_default, is_builtin, created_at, updated_at
		FROM compression_combos
		WHERE id = ?
		LIMIT 1
	`, id)
	c, err := scanComboRow(row)
	if err == nil {
		return c, true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Combo{}, false, nil
	}
	return Combo{}, false, err
}

// RecordEvent appends a compression telemetry event and periodically trims rows above MaxStoredEvents.
func (s *Store) RecordEvent(ev EventRecord) error {
	if s == nil {
		return errors.New("compression store is nil")
	}

	if ev.TimestampMs <= 0 {
		ev.TimestampMs = time.Now().UnixMilli()
	}
	breakdownJSON, err := marshalJSONOrDefault(ev.EngineBreakdown, "[]")
	if err != nil {
		return err
	}
	stylesJSON, err := marshalJSONOrDefault(ev.OutputStylesApplied, "[]")
	if err != nil {
		return err
	}
	pointersJSON, err := marshalJSONOrDefault(ev.RawOutputPointers, "[]")
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("compression store is closed")
	}

	_, err = s.db.Exec(`
		INSERT INTO compression_events (
			timestamp_ms, provider, model, api_key_id, mode, source, combo_id,
			original_tokens, compressed_tokens, tokens_saved, savings_pct, duration_ms,
			engine_breakdown_json, output_styles_json, fallback_applied, skip_reason, raw_pointers_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.TimestampMs,
		strings.TrimSpace(ev.Provider),
		strings.TrimSpace(ev.Model),
		strings.TrimSpace(ev.APIKeyID),
		string(ev.Mode),
		strings.TrimSpace(ev.Source),
		strings.TrimSpace(ev.ComboID),
		ev.OriginalTokens,
		ev.CompressedTokens,
		ev.TokensSaved,
		sanitizeFloat(ev.SavingsPercent),
		ev.DurationMs,
		breakdownJSON,
		stylesJSON,
		boolToInt(ev.FallbackApplied),
		strings.TrimSpace(ev.SkipReason),
		pointersJSON,
	)
	if err != nil {
		return err
	}

	s.writeCount++
	interval := s.pruneInterval
	if interval <= 0 {
		interval = defaultPruneInterval
	}
	maxRows := s.maxEvents
	if maxRows <= 0 {
		maxRows = MaxStoredEvents
	}
	if s.writeCount%interval == 0 {
		_ = s.pruneExcessEventsLocked(maxRows)
	}
	return nil
}

func (s *Store) pruneExcessEventsLocked(maxRows int) error {
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM compression_events`).Scan(&total); err != nil {
		return err
	}
	if total <= maxRows {
		return nil
	}
	_, err := s.db.Exec(`
		DELETE FROM compression_events
		WHERE id <= (
			SELECT id FROM compression_events
			ORDER BY id DESC
			LIMIT 1 OFFSET ?
		)
	`, maxRows)
	return err
}

// QueryAnalytics aggregates telemetry metrics over since ("24h", "7d", "30d", or "all").
func (s *Store) QueryAnalytics(since string) (AnalyticsSnapshot, error) {
	if s == nil {
		return AnalyticsSnapshot{}, errors.New("compression store is nil")
	}
	window, cutoffMs, err := resolveAnalyticsWindow(since, time.Now())
	if err != nil {
		return AnalyticsSnapshot{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return AnalyticsSnapshot{}, errors.New("compression store is closed")
	}

	var rows *sql.Rows
	if cutoffMs > 0 {
		rows, err = s.db.Query(`
			SELECT timestamp_ms, provider, original_tokens, compressed_tokens, tokens_saved,
			       savings_pct, duration_ms, engine_breakdown_json, output_styles_json,
			       fallback_applied, skip_reason
			FROM compression_events
			WHERE timestamp_ms >= ?
			ORDER BY timestamp_ms ASC
		`, cutoffMs)
	} else {
		rows, err = s.db.Query(`
			SELECT timestamp_ms, provider, original_tokens, compressed_tokens, tokens_saved,
			       savings_pct, duration_ms, engine_breakdown_json, output_styles_json,
			       fallback_applied, skip_reason
			FROM compression_events
			ORDER BY timestamp_ms ASC
		`)
	}
	if err != nil {
		return AnalyticsSnapshot{}, err
	}
	defer rows.Close()

	type engineAgg struct {
		calls       int64
		tokensSaved int64
		origTokens  int64
		savingsSum  float64
		durationSum int64
		rejectedCnt int64
	}
	type providerAgg struct {
		requests        int64
		compressedCount int64
		tokensSaved     int64
		origTokens      int64
		savingsSum      float64
	}
	type hourAgg struct {
		bucketMs        int64
		requests        int64
		compressedCount int64
		tokensSaved     int64
		origTokens      int64
		savingsSum      float64
	}

	snap := AnalyticsSnapshot{
		Since:        window,
		ByEngine:     []EngineAnalyticsRow{},
		ByProvider:   []ProviderAnalyticsRow{},
		HourlySeries: []HourlyAnalyticsPoint{},
	}

	enginesMap := make(map[EngineID]*engineAgg)
	providersMap := make(map[string]*providerAgg)
	hoursMap := make(map[int64]*hourAgg)

	var (
		totalDurationMs  int64
		compressedPctSum float64
	)

	const hourMs = int64(time.Hour / time.Millisecond)

	for rows.Next() {
		var (
			tsMs         int64
			provider     string
			origTok      int64
			compTok      int64
			savedTok     int64
			savingsPct   float64
			durationMs   int64
			breakdownStr string
			stylesStr    string
			fallbackInt  int
			skipReason   string
		)
		if err := rows.Scan(
			&tsMs, &provider, &origTok, &compTok, &savedTok,
			&savingsPct, &durationMs, &breakdownStr, &stylesStr,
			&fallbackInt, &skipReason,
		); err != nil {
			return AnalyticsSnapshot{}, err
		}

		snap.TotalAttempts++
		snap.OriginalTokens += origTok
		snap.CompressedTokens += compTok
		snap.TokensSaved += savedTok
		totalDurationMs += durationMs

		fallback := fallbackInt != 0
		if fallback {
			snap.ValidationFallbacks++
		}

		var styles []string
		_ = json.Unmarshal([]byte(stylesStr), &styles)

		// Partial fallbacks that still produced net token savings or applied styles remain
		// counted as compressed; ValidationFallbacks tracks fallbacks independently.
		isCompressed := skipReason == "" && (savedTok > 0 || len(styles) > 0)
		if isCompressed {
			snap.CompressedRequests++
			compressedPctSum += savingsPct
		} else {
			snap.SkippedRequests++
		}

		provKey := strings.TrimSpace(provider)
		if provKey == "" {
			provKey = "unknown"
		}
		pa := providersMap[provKey]
		if pa == nil {
			pa = &providerAgg{}
			providersMap[provKey] = pa
		}
		pa.requests++
		pa.origTokens += origTok
		pa.tokensSaved += savedTok
		if isCompressed {
			pa.compressedCount++
			pa.savingsSum += savingsPct
		}

		bucketMs := (tsMs / hourMs) * hourMs
		ha := hoursMap[bucketMs]
		if ha == nil {
			ha = &hourAgg{bucketMs: bucketMs}
			hoursMap[bucketMs] = ha
		}
		ha.requests++
		ha.origTokens += origTok
		ha.tokensSaved += savedTok
		if isCompressed {
			ha.compressedCount++
			ha.savingsSum += savingsPct
		}

		var breakdown []EngineBreakdown
		if err := json.Unmarshal([]byte(breakdownStr), &breakdown); err == nil {
			for _, eb := range breakdown {
				if eb.Engine == "" {
					continue
				}
				ea := enginesMap[eb.Engine]
				if ea == nil {
					ea = &engineAgg{}
					enginesMap[eb.Engine] = ea
				}
				ea.calls++
				ea.origTokens += int64(eb.OriginalTokens)
				saved := int64(eb.OriginalTokens - eb.CompressedTokens)
				if saved > 0 {
					ea.tokensSaved += saved
				}
				ea.savingsSum += eb.SavingsPercent
				ea.durationSum += eb.DurationMs
				if eb.Rejected {
					ea.rejectedCnt++
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return AnalyticsSnapshot{}, err
	}

	if snap.TotalAttempts > 0 {
		snap.AvgDurationMs = round2(float64(totalDurationMs) / float64(snap.TotalAttempts))
	}
	if snap.CompressedRequests > 0 {
		snap.AvgSavingsPct = round2(compressedPctSum / float64(snap.CompressedRequests))
	}

	for engID, ea := range enginesMap {
		avgPct := 0.0
		avgDur := 0.0
		if ea.calls > 0 {
			avgPct = round2(ea.savingsSum / float64(ea.calls))
			avgDur = round2(float64(ea.durationSum) / float64(ea.calls))
		}
		snap.ByEngine = append(snap.ByEngine, EngineAnalyticsRow{
			Engine:         engID,
			Calls:          ea.calls,
			TokensSaved:    ea.tokensSaved,
			OriginalTokens: ea.origTokens,
			AvgSavingsPct:  avgPct,
			AvgDurationMs:  avgDur,
			RejectedCount:  ea.rejectedCnt,
		})
	}
	sort.Slice(snap.ByEngine, func(i, j int) bool {
		if snap.ByEngine[i].TokensSaved != snap.ByEngine[j].TokensSaved {
			return snap.ByEngine[i].TokensSaved > snap.ByEngine[j].TokensSaved
		}
		return snap.ByEngine[i].Engine < snap.ByEngine[j].Engine
	})

	for prov, pa := range providersMap {
		avgPct := 0.0
		if pa.compressedCount > 0 {
			avgPct = round2(pa.savingsSum / float64(pa.compressedCount))
		}
		snap.ByProvider = append(snap.ByProvider, ProviderAnalyticsRow{
			Provider:        prov,
			Requests:        pa.requests,
			CompressedCount: pa.compressedCount,
			TokensSaved:     pa.tokensSaved,
			OriginalTokens:  pa.origTokens,
			AvgSavingsPct:   avgPct,
		})
	}
	sort.Slice(snap.ByProvider, func(i, j int) bool {
		if snap.ByProvider[i].TokensSaved != snap.ByProvider[j].TokensSaved {
			return snap.ByProvider[i].TokensSaved > snap.ByProvider[j].TokensSaved
		}
		return snap.ByProvider[i].Provider < snap.ByProvider[j].Provider
	})

	for _, ha := range hoursMap {
		avgPct := 0.0
		if ha.compressedCount > 0 {
			avgPct = round2(ha.savingsSum / float64(ha.compressedCount))
		}
		snap.HourlySeries = append(snap.HourlySeries, HourlyAnalyticsPoint{
			HourBucketMs:    ha.bucketMs,
			HourISO:         time.UnixMilli(ha.bucketMs).UTC().Format(time.RFC3339),
			Requests:        ha.requests,
			CompressedCount: ha.compressedCount,
			TokensSaved:     ha.tokensSaved,
			OriginalTokens:  ha.origTokens,
			AvgSavingsPct:   avgPct,
		})
	}
	sort.Slice(snap.HourlySeries, func(i, j int) bool {
		return snap.HourlySeries[i].HourBucketMs < snap.HourlySeries[j].HourBucketMs
	})

	return snap, nil
}

// ListEvents returns the most recent compression telemetry events, clamped to 1..200 (default 50).
func (s *Store) ListEvents(limit int) ([]EventLogRow, error) {
	if s == nil {
		return nil, errors.New("compression store is nil")
	}
	if limit <= 0 {
		limit = DefaultEventLimit
	}
	if limit > MaxEventLimit {
		limit = MaxEventLimit
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("compression store is closed")
	}

	rows, err := s.db.Query(`
		SELECT id, timestamp_ms, provider, model, api_key_id, mode, source, combo_id,
		       original_tokens, compressed_tokens, tokens_saved, savings_pct, duration_ms,
		       engine_breakdown_json, output_styles_json, fallback_applied, skip_reason, raw_pointers_json
		FROM compression_events
		ORDER BY timestamp_ms DESC, id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]EventLogRow, 0, min(limit, 64))
	for rows.Next() {
		var (
			r            EventLogRow
			modeStr      string
			breakdownStr string
			stylesStr    string
			fallbackInt  int
			pointersStr  string
		)
		if err := rows.Scan(
			&r.ID, &r.TimestampMs, &r.Provider, &r.Model, &r.APIKeyID, &modeStr, &r.Source, &r.ComboID,
			&r.OriginalTokens, &r.CompressedTokens, &r.TokensSaved, &r.SavingsPercent, &r.DurationMs,
			&breakdownStr, &stylesStr, &fallbackInt, &r.SkipReason, &pointersStr,
		); err != nil {
			return nil, err
		}
		r.Mode = Mode(modeStr)
		r.FallbackApplied = fallbackInt != 0
		_ = json.Unmarshal([]byte(breakdownStr), &r.EngineBreakdown)
		_ = json.Unmarshal([]byte(stylesStr), &r.OutputStylesApplied)
		_ = json.Unmarshal([]byte(pointersStr), &r.RawOutputPointers)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ClearEvents deletes all stored compression telemetry events.
func (s *Store) ClearEvents() error {
	if s == nil {
		return errors.New("compression store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("compression store is closed")
	}
	_, err := s.db.Exec(`DELETE FROM compression_events`)
	return err
}

type comboScanner interface {
	Scan(dest ...any) error
}

func scanComboRow(row comboScanner) (Combo, error) {
	var (
		c          Combo
		pipeStr    string
		langStr    string
		stylesStr  string
		isDefInt   int
		isBuiltInt int
	)
	if err := row.Scan(
		&c.ID, &c.Name, &c.Description, &pipeStr, &langStr, &stylesStr,
		&isDefInt, &isBuiltInt, &c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return Combo{}, err
	}
	if err := json.Unmarshal([]byte(pipeStr), &c.Pipeline); err != nil {
		return Combo{}, fmt.Errorf("decode combo %q pipeline_json: %w", c.ID, err)
	}
	_ = json.Unmarshal([]byte(langStr), &c.LanguagePacks)
	_ = json.Unmarshal([]byte(stylesStr), &c.OutputStyles)
	c.IsDefault = isDefInt != 0
	c.IsBuiltin = isBuiltInt != 0
	return c, nil
}

func normalizeComboInput(c Combo, allowGenerateID bool) (Combo, error) {
	out := Combo{
		ID:            strings.ToLower(strings.TrimSpace(c.ID)),
		Name:          strings.TrimSpace(c.Name),
		Description:   strings.TrimSpace(c.Description),
		LanguagePacks: slices.Clone(c.LanguagePacks),
		OutputStyles: OutputStylesConfig{
			Enabled:     c.OutputStyles.Enabled,
			AutoClarity: c.OutputStyles.AutoClarity,
			Styles:      slices.Clone(c.OutputStyles.Styles),
		},
		IsDefault: c.IsDefault,
		IsBuiltin: c.IsBuiltin,
	}

	if out.Name == "" {
		return Combo{}, errors.New("combo name is required")
	}
	if len(out.Name) > maxComboNameLen {
		return Combo{}, fmt.Errorf("combo name exceeds %d characters", maxComboNameLen)
	}

	if out.ID == "" {
		if !allowGenerateID {
			return Combo{}, errors.New("combo id is required")
		}
		out.ID = slugifyComboID(out.Name)
	}
	if len(out.ID) > maxComboIDLen || !reValidComboID.MatchString(out.ID) {
		return Combo{}, fmt.Errorf("invalid combo id %q: must match ^[a-z0-9][a-z0-9_-]{0,63}$", out.ID)
	}

	if len(c.Pipeline) == 0 {
		return Combo{}, errors.New("combo pipeline must contain at least one engine step")
	}
	cleanedPipeline := make([]PipelineStep, 0, len(c.Pipeline))
	for _, step := range c.Pipeline {
		engID := EngineID(strings.ToLower(strings.TrimSpace(string(step.Engine))))
		if !IsValidEngineID(engID) {
			return Combo{}, fmt.Errorf("invalid engine id %q in combo pipeline", step.Engine)
		}
		intensity := strings.ToLower(strings.TrimSpace(step.Intensity))
		if err := validateEngineLevel(engID, intensity); err != nil {
			return Combo{}, err
		}
		cleanedPipeline = append(cleanedPipeline, PipelineStep{
			Engine:    engID,
			Intensity: intensity,
		})
	}
	out.Pipeline = cleanedPipeline

	packs := dedupeLowerTrim(out.LanguagePacks)
	if len(packs) == 0 {
		packs = []string{"en", "vi"}
	}
	out.LanguagePacks = packs

	if err := normalizeOutputStylesConfig(&out.OutputStyles); err != nil {
		return Combo{}, err
	}
	return out, nil
}

func slugifyComboID(name string) string {
	slug := strings.ToLower(strings.TrimSpace(name))
	slug = reComboSlugUnsafe.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-_")
	if len(slug) > 48 {
		slug = strings.TrimRight(slug[:48], "-_")
	}
	if slug == "" || !reValidComboID.MatchString(slug) {
		var buf [4]byte
		_, _ = rand.Read(buf[:])
		return "combo-" + hex.EncodeToString(buf[:])
	}
	return slug
}

func resolveAnalyticsWindow(since string, now time.Time) (window string, cutoffMs int64, err error) {
	norm := strings.ToLower(strings.TrimSpace(since))
	if norm == "" {
		norm = "24h"
	}
	switch norm {
	case "24h":
		return "24h", now.Add(-24 * time.Hour).UnixMilli(), nil
	case "7d":
		return "7d", now.Add(-7 * 24 * time.Hour).UnixMilli(), nil
	case "30d":
		return "30d", now.Add(-30 * 24 * time.Hour).UnixMilli(), nil
	case "all":
		return "all", 0, nil
	default:
		return "", 0, fmt.Errorf("invalid analytics window %q: expected 24h, 7d, 30d, or all", since)
	}
}

func marshalJSONOrDefault(v any, fallback string) (string, error) {
	if v == nil {
		return fallback, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if string(b) == "null" {
		return fallback, nil
	}
	return string(b), nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func sanitizeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}
