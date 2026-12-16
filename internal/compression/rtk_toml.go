package compression

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"unified2api/internal/fsutil"
)

// MaxRtkTomlBytes caps imported RTK TOML v1 files at 1 MiB.
const MaxRtkTomlBytes = 1 << 20

// TomlTestOutcome captures the execution outcome of one inline TOML filter test.
type TomlTestOutcome struct {
	FilterID string `json:"filter_id"`
	TestName string `json:"test_name"`
	Passed   bool   `json:"passed"`
	Actual   string `json:"actual"`
	Expected string `json:"expected"`
}

// TomlValidationResult reports schema validation, RE2 compilation, and inline test outcomes
// for an RTK TOML schema v1 document.
type TomlValidationResult struct {
	SchemaVersion       int               `json:"schema_version"`
	SHA256              string            `json:"sha256"`
	Filters             []*CompiledFilter `json:"-"`
	FilterIDs           []string          `json:"filter_ids"`
	Outcomes            []TomlTestOutcome `json:"outcomes,omitempty"`
	FiltersWithoutTests []string          `json:"filters_without_tests,omitempty"`
	Warnings            []string          `json:"warnings,omitempty"`
	Passed              bool              `json:"passed"`
}

// TomlInstallResult reports the result of atomically installing a validated global TOML v1 file.
type TomlInstallResult struct {
	Validation    TomlValidationResult `json:"validation"`
	InstalledPath string               `json:"installed_path"`
	BackupCreated bool                 `json:"backup_created"`
}

type rawRtkTomlV1File struct {
	SchemaVersion int                         `toml:"schema_version"`
	Filters       map[string]rawRtkTomlFilter `toml:"filters"`
	Tests         map[string][]RtkInlineTest  `toml:"tests"`
}

type rawRtkTomlFilter struct {
	Description        string               `toml:"description"`
	MatchCommand       string               `toml:"match_command"`
	StripAnsi          bool                 `toml:"strip_ansi"`
	FilterStderr       bool                 `toml:"filter_stderr"`
	StripLinesMatching []string             `toml:"strip_lines_matching"`
	KeepLinesMatching  []string             `toml:"keep_lines_matching"`
	Replace            []RtkReplaceRule     `toml:"replace"`
	MatchOutput        []RtkMatchOutputRule `toml:"match_output"`
	TruncateLinesAt    *int                 `toml:"truncate_lines_at"`
	HeadLines          *int                 `toml:"head_lines"`
	TailLines          *int                 `toml:"tail_lines"`
	MaxLines           *int                 `toml:"max_lines"`
	OnEmpty            string               `toml:"on_empty"`
}

var (
	reTomlCatGit     = regexp.MustCompile(`\b(?:git|gh)\b`)
	reTomlCatTest    = regexp.MustCompile(`\b(?:test|jest|vitest|pytest|cargo test|go test|rspec|playwright)\b`)
	reTomlCatBuild   = regexp.MustCompile(`\b(?:build|tsc|eslint|ruff|clippy|gradle|make|next|vite|webpack)\b`)
	reTomlCatDocker  = regexp.MustCompile(`\b(?:docker|kubectl|podman|compose)\b`)
	reTomlCatPackage = regexp.MustCompile(`\b(?:npm|pnpm|yarn|bun|pip|poetry|uv|bundle|composer)\b`)
	reTomlCatInfra   = regexp.MustCompile(`\b(?:terraform|tofu|ansible|helm|pulumi)\b`)
	reTomlCatCloud   = regexp.MustCompile(`\b(?:aws|gcloud|az|cloudflare)\b`)
	reTomlCatShell   = regexp.MustCompile(`\b(?:ls|find|grep|rg|df|du|ps|systemctl|ssh|rsync)\b`)
)

// ValidateRtkTomlV1 parses, validates, RE2-compiles, and executes all inline tests in an
// RTK TOML schema v1 filter document (capped at 1 MiB).
func ValidateRtkTomlV1(content []byte) (TomlValidationResult, error) {
	if len(content) > MaxRtkTomlBytes {
		return TomlValidationResult{}, fmt.Errorf("file exceeds the %d-byte limit", MaxRtkTomlBytes)
	}

	var doc rawRtkTomlV1File
	dec := toml.NewDecoder(bytes.NewReader(content))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return TomlValidationResult{}, fmt.Errorf("invalid TOML syntax or schema: %w", err)
	}

	if doc.SchemaVersion != 1 {
		return TomlValidationResult{}, fmt.Errorf("schema_version must be 1, got %d", doc.SchemaVersion)
	}
	if len(doc.Filters) == 0 {
		return TomlValidationResult{}, errors.New("document contains no filters")
	}
	if len(doc.Filters) > maxRtkFiltersPerFile {
		return TomlValidationResult{}, fmt.Errorf("document contains %d filters, exceeding max %d", len(doc.Filters), maxRtkFiltersPerFile)
	}

	for testFilterID := range doc.Tests {
		if _, exists := doc.Filters[testFilterID]; !exists {
			return TomlValidationResult{}, fmt.Errorf("tests reference unknown filter %q", testFilterID)
		}
	}

	names := make([]string, 0, len(doc.Filters))
	for name := range doc.Filters {
		names = append(names, name)
	}
	sort.Strings(names)

	filters := make([]*CompiledFilter, 0, len(names))
	var (
		outcomes            []TomlTestOutcome
		filtersWithoutTests []string
		warnings            []string
		allPassed           = true
	)

	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return TomlValidationResult{}, errors.New("filter name must not be empty")
		}
		rawF := doc.Filters[name]
		tests := doc.Tests[name]
		compiled, err := compileTomlFilter(name, rawF, tests)
		if err != nil {
			return TomlValidationResult{}, err
		}
		filters = append(filters, compiled)

		if len(tests) == 0 {
			filtersWithoutTests = append(filtersWithoutTests, name)
			warnings = append(warnings, fmt.Sprintf("Filter '%s' has no inline tests and should be reviewed before installation", name))
		}
		if rawF.FilterStderr {
			warnings = append(warnings, fmt.Sprintf("Filter '%s': filter_stderr is accepted as a no-op because unified2api receives already-captured tool output", name))
		}

		for _, tc := range tests {
			if strings.TrimSpace(tc.Name) == "" {
				return TomlValidationResult{}, fmt.Errorf("filter %q has an inline test with empty name", name)
			}
			actual := strings.TrimRight(ApplyLineFilter(tc.Input, compiled, RtkConfig{}), "\r\n")
			expected := strings.TrimRight(tc.Expected, "\r\n")
			passed := actual == expected
			if !passed {
				allPassed = false
			}
			outcomes = append(outcomes, TomlTestOutcome{
				FilterID: name,
				TestName: tc.Name,
				Passed:   passed,
				Actual:   actual,
				Expected: expected,
			})
		}
	}

	sum := sha256.Sum256(content)
	return TomlValidationResult{
		SchemaVersion:       1,
		SHA256:              hex.EncodeToString(sum[:]),
		Filters:             filters,
		FilterIDs:           names,
		Outcomes:            outcomes,
		FiltersWithoutTests: filtersWithoutTests,
		Warnings:            warnings,
		Passed:              allPassed,
	}, nil
}

func compileTomlFilter(name string, f rawRtkTomlFilter, tests []RtkInlineTest) (*CompiledFilter, error) {
	if strings.TrimSpace(f.MatchCommand) == "" {
		return nil, fmt.Errorf("filter %q: match_command is required", name)
	}
	if len(f.StripLinesMatching) > 0 && len(f.KeepLinesMatching) > 0 {
		return nil, fmt.Errorf("filter %q cannot combine strip_lines_matching with keep_lines_matching", name)
	}
	if len(f.StripLinesMatching) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("filter %q strip_lines_matching exceeds max %d rules", name, maxRtkRulesPerSlice)
	}
	if len(f.KeepLinesMatching) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("filter %q keep_lines_matching exceeds max %d rules", name, maxRtkRulesPerSlice)
	}
	if len(f.Replace) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("filter %q replace exceeds max %d rules", name, maxRtkRulesPerSlice)
	}
	if len(f.MatchOutput) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("filter %q match_output exceeds max %d rules", name, maxRtkRulesPerSlice)
	}
	if len(tests) > maxRtkInlineTestsPerFilter {
		return nil, fmt.Errorf("filter %q has %d inline tests, exceeding max %d", name, len(tests), maxRtkInlineTestsPerFilter)
	}
	if f.TruncateLinesAt != nil && *f.TruncateLinesAt < 0 {
		return nil, fmt.Errorf("filter %q: truncate_lines_at must be >= 0", name)
	}
	if f.HeadLines != nil && *f.HeadLines < 0 {
		return nil, fmt.Errorf("filter %q: head_lines must be >= 0", name)
	}
	if f.TailLines != nil && *f.TailLines < 0 {
		return nil, fmt.Errorf("filter %q: tail_lines must be >= 0", name)
	}
	if f.MaxLines != nil && *f.MaxLines < 0 {
		return nil, fmt.Errorf("filter %q: max_lines must be >= 0", name)
	}

	cmdRe, err := compileRE2Slice([]string{f.MatchCommand}, "(?im)")
	if err != nil {
		return nil, fmt.Errorf("filter %q match_command: %w", name, err)
	}
	stripRe, err := compileRE2Slice(f.StripLinesMatching, "(?i)")
	if err != nil {
		return nil, fmt.Errorf("filter %q strip_lines_matching: %w", name, err)
	}
	keepRe, err := compileRE2Slice(f.KeepLinesMatching, "(?i)")
	if err != nil {
		return nil, fmt.Errorf("filter %q keep_lines_matching: %w", name, err)
	}
	repl, err := compileReplaceRules(f.Replace)
	if err != nil {
		return nil, fmt.Errorf("filter %q replace: %w", name, err)
	}
	matchOut, err := compileMatchOutputRules(f.MatchOutput)
	if err != nil {
		return nil, fmt.Errorf("filter %q match_output: %w", name, err)
	}

	truncAt := 0
	if f.TruncateLinesAt != nil {
		truncAt = *f.TruncateLinesAt
	}
	maxLines := 0
	if f.MaxLines != nil {
		maxLines = *f.MaxLines
	}

	return &CompiledFilter{
		ID:              name,
		Name:            name,
		Description:     f.Description,
		Category:        inferTomlFilterCategory(name, f.MatchCommand),
		Priority:        50,
		Source:          "global",
		SourceFormat:    "rtk-toml-v1",
		CommandPatterns: cmdRe,
		StripPatterns:   stripRe,
		KeepPatterns:    keepRe,
		StripAnsi:       f.StripAnsi,
		FilterStderr:    false,
		Replace:         repl,
		MatchOutput:     matchOut,
		TruncateLineAt:  truncAt,
		MaxLines:        maxLines,
		OnEmpty:         f.OnEmpty,
		TomlHeadLines:   cloneIntPtr(f.HeadLines),
		TomlTailLines:   cloneIntPtr(f.TailLines),
		TomlMaxLines:    cloneIntPtr(f.MaxLines),
		Tests:           append([]RtkInlineTest(nil), tests...),
	}, nil
}

// InstallGlobalRtkTomlV1 validates content, enforces overwrite protection, creates a 0600 `.bak`
// backup when overwriting, and atomically writes `<dataDir>/compression/rtk/filters.toml`.
func InstallGlobalRtkTomlV1(dataDir string, content []byte, overwrite bool) (TomlInstallResult, error) {
	if strings.TrimSpace(dataDir) == "" {
		return TomlInstallResult{}, errors.New("dataDir is required")
	}

	val, err := ValidateRtkTomlV1(content)
	if err != nil {
		return TomlInstallResult{}, err
	}
	if !val.Passed {
		return TomlInstallResult{}, errors.New("one or more inline tests failed")
	}

	target := filepath.Join(dataDir, "compression", "rtk", "filters.toml")
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return TomlInstallResult{}, err
	}
	_ = os.Chmod(dir, 0o700)

	exists := false
	if info, lstatErr := os.Lstat(target); lstatErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return TomlInstallResult{}, errors.New("refusing to install over symlink or non-regular filters.toml")
		}
		exists = true
	} else if !errors.Is(lstatErr, os.ErrNotExist) {
		return TomlInstallResult{}, lstatErr
	}

	if exists && !overwrite {
		return TomlInstallResult{}, errors.New("filters.toml already exists; confirm overwrite to replace it")
	}

	bakPath := target + ".bak"
	if bakInfo, bakErr := os.Lstat(bakPath); bakErr == nil {
		if bakInfo.Mode()&os.ModeSymlink != 0 || !bakInfo.Mode().IsRegular() {
			return TomlInstallResult{}, errors.New("refusing to write backup over symlink or non-regular filters.toml.bak")
		}
	} else if !errors.Is(bakErr, os.ErrNotExist) {
		return TomlInstallResult{}, bakErr
	}

	if err := fsutil.WriteFileAtomic(target, content, exists); err != nil {
		return TomlInstallResult{}, err
	}
	_ = os.Chmod(target, 0o600)
	if exists {
		_ = os.Chmod(bakPath, 0o600)
	}

	return TomlInstallResult{
		Validation:    val,
		InstalledPath: target,
		BackupCreated: exists,
	}, nil
}

func inferTomlFilterCategory(name, cmdPattern string) string {
	val := strings.ToLower(name + " " + cmdPattern)
	switch {
	case reTomlCatGit.MatchString(val):
		return "git"
	case reTomlCatTest.MatchString(val):
		return "test"
	case reTomlCatBuild.MatchString(val):
		return "build"
	case reTomlCatDocker.MatchString(val):
		return "docker"
	case reTomlCatPackage.MatchString(val):
		return "package"
	case reTomlCatInfra.MatchString(val):
		return "infra"
	case reTomlCatCloud.MatchString(val):
		return "cloud"
	case reTomlCatShell.MatchString(val):
		return "shell"
	default:
		return "generic"
	}
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
