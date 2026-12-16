package compression

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

//go:embed rtk_filters/*.json
var embeddedRtkFiltersFS embed.FS

const (
	maxRtkFiltersPerFile       = 128
	maxRtkRulesPerSlice        = 32
	maxRtkReplacementBytes     = 512
	maxRtkInlineTestsPerFilter = 32
	minRtkReplaceOutputBudget  = 64 << 10
	maxRtkReplaceOutputHardCap = 1 << 20
)

// RtkReplaceRule defines a single regex replacement within a filter.
type RtkReplaceRule struct {
	Pattern     string `json:"pattern" toml:"pattern"`
	Replacement string `json:"replacement" toml:"replacement"`
}

// RtkMatchOutputRule defines a short-circuit whole-output rule with optional veto pattern.
type RtkMatchOutputRule struct {
	Pattern string `json:"pattern" toml:"pattern"`
	Message string `json:"message" toml:"message"`
	Unless  string `json:"unless,omitempty" toml:"unless"`
}

// RtkInlineTest represents a self-contained regression test bundled inside a filter definition.
type RtkInlineTest struct {
	Name     string `json:"name" toml:"name"`
	Input    string `json:"input" toml:"input"`
	Expected string `json:"expected" toml:"expected"`
	Command  string `json:"command,omitempty" toml:"command"`
}

// RtkFilterMatchSpec describes how a canonical JSON filter matches commands and output.
type RtkFilterMatchSpec struct {
	OutputTypes     []string `json:"outputTypes,omitempty"`
	Commands        []string `json:"commands,omitempty"`
	ExcludeCommands []string `json:"exclude_commands,omitempty"`
	Patterns        []string `json:"patterns,omitempty"`
}

// RtkFilterRulesSpec describes the line transformation rules for a canonical JSON filter.
type RtkFilterRulesSpec struct {
	StripAnsi        bool                 `json:"stripAnsi,omitempty"`
	FilterStderr     bool                 `json:"filterStderr,omitempty"`
	Replace          []RtkReplaceRule     `json:"replace,omitempty"`
	MatchOutput      []RtkMatchOutputRule `json:"matchOutput,omitempty"`
	IncludePatterns  []string             `json:"includePatterns,omitempty"`
	DropPatterns     []string             `json:"dropPatterns,omitempty"`
	CollapsePatterns []string             `json:"collapsePatterns,omitempty"`
	Deduplicate      bool                 `json:"deduplicate,omitempty"`
	TruncateLineAt   int                  `json:"truncateLineAt,omitempty"`
	MaxLines         int                  `json:"maxLines,omitempty"`
	HeadLines        *int                 `json:"headLines,omitempty"`
	TailLines        *int                 `json:"tailLines,omitempty"`
	OnEmpty          string               `json:"onEmpty,omitempty"`
}

// RtkFilterPreserve holds priority patterns that must survive truncation.
type RtkFilterPreserve struct {
	ErrorPatterns   []string `json:"errorPatterns,omitempty"`
	SummaryPatterns []string `json:"summaryPatterns,omitempty"`
}

type rawRtkFilterFile struct {
	ID          string              `json:"id"`
	Label       string              `json:"label"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Category    string              `json:"category"`
	Priority    *int                `json:"priority"`
	Match       *RtkFilterMatchSpec `json:"match"`
	Rules       *RtkFilterRulesSpec `json:"rules"`
	Preserve    *RtkFilterPreserve  `json:"preserve"`
	Tests       []RtkInlineTest     `json:"tests"`

	// Legacy flat custom JSON schema compatibility fields.
	CommandTypes     []string             `json:"commandTypes"`
	StripPatterns    []string             `json:"stripPatterns"`
	KeepPatterns     []string             `json:"keepPatterns"`
	PriorityPatterns []string             `json:"priorityPatterns"`
	CollapsePatterns []string             `json:"collapsePatterns"`
	StripAnsi        bool                 `json:"stripAnsi"`
	Replace          []RtkReplaceRule     `json:"replace"`
	MatchOutput      []RtkMatchOutputRule `json:"matchOutput"`
	TruncateLineAt   int                  `json:"truncateLineAt"`
	OnEmpty          string               `json:"onEmpty"`
	FilterStderr     bool                 `json:"filterStderr"`
	MaxLines         int                  `json:"maxLines"`
	PreserveHead     *int                 `json:"preserveHead"`
	PreserveTail     *int                 `json:"preserveTail"`
}

// CompiledReplaceRule holds a precompiled RE2 replacement rule.
type CompiledReplaceRule struct {
	Pattern     *regexp.Regexp
	Replacement string
}

// CompiledMatchOutputRule holds a precompiled RE2 whole-output short-circuit rule.
type CompiledMatchOutputRule struct {
	Pattern *regexp.Regexp
	Message string
	Unless  *regexp.Regexp
}

// CompiledFilter is a validated, RE2-compiled RTK command-output filter.
type CompiledFilter struct {
	ID               string
	Name             string
	Description      string
	Category         string
	Priority         int
	Source           string // "global" | "builtin"
	SourceFormat     string // "rtk-toml-v1" | "omniroute-json"
	CommandTypes     []string
	CommandPatterns  []*regexp.Regexp
	ExcludeCommands  []*regexp.Regexp
	MatchPatterns    []*regexp.Regexp
	StripPatterns    []*regexp.Regexp
	KeepPatterns     []*regexp.Regexp
	CollapsePatterns []*regexp.Regexp
	PriorityPatterns []*regexp.Regexp
	StripAnsi        bool
	FilterStderr     bool
	Replace          []CompiledReplaceRule
	MatchOutput      []CompiledMatchOutputRule
	Deduplicate      bool
	TruncateLineAt   int
	MaxLines         int
	PreserveHead     int
	PreserveTail     int
	OnEmpty          string
	TomlHeadLines    *int
	TomlTailLines    *int
	TomlMaxLines     *int
	Tests            []RtkInlineTest
}

type lineFilterResult struct {
	text          string
	strippedLines int
	keptByRule    bool
	appliedRules  []string
}

var (
	rtkSeverityWordTokens = []string{
		"error",
		"failed",
		"failure",
		"exception",
		"traceback",
		"fail",
		`ts\d{4}`,
		"panic",
		"fatal",
		"critical",
		"severe",
		"oomkilled",
		"out of memory",
		"denied",
		"timeout",
		"timed out",
		"unreachable",
		"refused",
		"aborted",
		"rollback",
		"corrupt",
		"deadlock",
	}

	rtkSeverityWords = append(slices.Clone(rtkSeverityWordTokens), "✖")

	// SeverityPattern matches diagnostic severity words case-insensitively (pure Go RE2).
	SeverityPattern = regexp.MustCompile(`(?i)` + strings.Join(rtkSeverityWords, `|`))

	// SeverityWordPattern matches word-bounded severity words plus non-word failure symbols
	// (such as "✖") for failure-retention checks.
	SeverityWordPattern = regexp.MustCompile(`(?i)(?:\b(?:` + strings.Join(rtkSeverityWordTokens, `|`) + `)\b|✖)`)

	reRtkOutcomeToken = regexp.MustCompile(`^[ \t]*[A-Z][A-Z0-9_]*(?:[ \t]*[=:][ \t]*\S+)?[ \t]*$`)
	reRtkStatusWords  = regexp.MustCompile(
		`(?i)(?:^|[^A-Za-z0-9])(?:success|succeeded|no errors|0 errors|0 failures|0 failed)(?:[^A-Za-z0-9]|$)` +
			`|(?:^|[^A-Za-z0-9])exit(?:ed)?(?:\s*code)?(?:\s*[:=])?\s*0(?:[^A-Za-z0-9]|$)` +
			`|^\s*\[(?:rtk|dedup|ccr|compressed)(?:[^A-Za-z0-9]|$)` +
			`|(?:^|[^A-Za-z0-9])(?:elided|omitted|truncated)(?:[^A-Za-z0-9]|$)` +
			`|\[\s*\.\.\.`,
	)

	reRtkANSI            = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	reRtkStderrPrefix    = regexp.MustCompile(`(?i)^\s*(?:stderr|err)\s*(?:\||:)\s*`)
	reRtkFileHeader      = regexp.MustCompile(`^(?:-{3}[ \t]+\S.*-{3}|={3}[ \t]+\S.*={3}|<file[ \t][^>]*>)[ \t]*$`)
	reRtkTruncLineMarker = regexp.MustCompile(`\[rtk: truncated \d+ lines\]`)

	reGroupISOTimestamp = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)
	reGroupBracketDate  = regexp.MustCompile(`\[\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\]`)
	reGroupHexID        = regexp.MustCompile(`\b[0-9a-fA-F]{6,40}\b`)
	reGroupSemver       = regexp.MustCompile(`\bv?\d+\.\d+\.\d+(?:\.\d+)*\b`)
	reGroupUnitNum      = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?(?:ms|[smhd]|[kmg]b?)\b`)
	reGroupInt          = regexp.MustCompile(`\b\d+\b`)
	reGroupWhitespace   = regexp.MustCompile(`\s+`)

	embeddedFiltersOnce  sync.Once
	embeddedFiltersCache []*CompiledFilter
	embeddedFiltersErr   error
)

// IsOutcomeLine reports whether line carries a green-run outcome token or pipeline marker.
func IsOutcomeLine(line string) bool {
	return reRtkOutcomeToken.MatchString(line) || reRtkStatusWords.MatchString(line)
}

// LoadEmbeddedRtkFilters returns all 56 built-in embedded RTK filters compiled with Go RE2.
func LoadEmbeddedRtkFilters() ([]*CompiledFilter, error) {
	embeddedFiltersOnce.Do(func() {
		embeddedFiltersCache, embeddedFiltersErr = parseEmbeddedRtkFilters()
	})
	if embeddedFiltersErr != nil {
		return nil, embeddedFiltersErr
	}
	return slices.Clone(embeddedFiltersCache), nil
}

func parseEmbeddedRtkFilters() ([]*CompiledFilter, error) {
	entries, err := embeddedRtkFiltersFS.ReadDir("rtk_filters")
	if err != nil {
		return nil, fmt.Errorf("read embedded rtk_filters dir: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)

	filters := make([]*CompiledFilter, 0, len(names))
	for _, name := range names {
		raw, err := embeddedRtkFiltersFS.ReadFile(path.Join("rtk_filters", name))
		if err != nil {
			return nil, fmt.Errorf("read embedded filter %s: %w", name, err)
		}
		compiled, err := compileRtkFilterJSON(raw, "builtin", "omniroute-json")
		if err != nil {
			return nil, fmt.Errorf("compile embedded filter %s: %w", name, err)
		}
		filters = append(filters, compiled...)
	}
	sortCompiledFilters(filters)
	return filters, nil
}

// loadCustomRtkFilters loads custom filters strictly from <dataDir>/compression/rtk/
// (never from untrusted <cwd>/.rtk/). Invalid custom files are skipped with diagnostics.
func loadCustomRtkFilters(dataDir string) ([]*CompiledFilter, []string) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, nil
	}
	rtkDir := filepath.Join(dataDir, "compression", "rtk")
	var (
		out         []*CompiledFilter
		diagnostics []string
	)

	tomlPath := filepath.Join(rtkDir, "filters.toml")
	if raw, err := readFileBounded(tomlPath, MaxRtkTomlBytes); err == nil {
		res, valErr := ValidateRtkTomlV1(raw)
		if valErr != nil {
			diagnostics = append(diagnostics, fmt.Sprintf("Skipped invalid custom filters.toml: %v", valErr))
		} else if !res.Passed {
			diagnostics = append(diagnostics, "Skipped custom filters.toml: one or more inline tests failed")
		} else {
			for _, f := range res.Filters {
				f.Source = "global"
				f.SourceFormat = "rtk-toml-v1"
				out = append(out, f)
			}
			diagnostics = append(diagnostics, res.Warnings...)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		diagnostics = append(diagnostics, fmt.Sprintf("Skipped invalid custom filters.toml: %v", err))
	}

	jsonPath := filepath.Join(rtkDir, "filters.json")
	if raw, err := readFileBounded(jsonPath, MaxRtkTomlBytes); err == nil {
		parsed, parseErr := compileRtkFilterJSON(raw, "global", "omniroute-json")
		if parseErr != nil {
			diagnostics = append(diagnostics, fmt.Sprintf("Skipped invalid custom filters.json: %v", parseErr))
		} else {
			out = append(out, parsed...)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		diagnostics = append(diagnostics, fmt.Sprintf("Skipped invalid custom filters.json: %v", err))
	}

	sortCompiledFilters(out)
	return out, diagnostics
}

func readFileBounded(filePath string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("refusing to read symlink or non-regular filter file")
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds the %d-byte limit", maxBytes)
	}
	return data, nil
}

func compileRtkFilterJSON(raw []byte, source, sourceFormat string) ([]*CompiledFilter, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("empty filter JSON")
	}
	var specs []rawRtkFilterFile
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &specs); err != nil {
			return nil, err
		}
	} else {
		var single rawRtkFilterFile
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		specs = []rawRtkFilterFile{single}
	}

	if len(specs) > maxRtkFiltersPerFile {
		return nil, fmt.Errorf("filter file contains %d filters, exceeding max %d", len(specs), maxRtkFiltersPerFile)
	}

	out := make([]*CompiledFilter, 0, len(specs))
	for _, spec := range specs {
		f, err := compileFilterSpec(spec, source, sourceFormat)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func compileFilterSpec(spec rawRtkFilterFile, source, sourceFormat string) (*CompiledFilter, error) {
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		return nil, fmt.Errorf("filter id is required")
	}
	if len(spec.Tests) > maxRtkInlineTestsPerFilter {
		return nil, fmt.Errorf("filter %q has %d inline tests, exceeding max %d", id, len(spec.Tests), maxRtkInlineTestsPerFilter)
	}

	priority := 50
	if spec.Priority != nil {
		priority = *spec.Priority
	}
	category := strings.TrimSpace(spec.Category)
	if category == "" {
		category = "generic"
	}

	isCanonical := spec.Match != nil || spec.Rules != nil || spec.Label != ""
	if !isCanonical {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			name = id
		}
		head := 20
		if spec.PreserveHead != nil {
			head = max(0, *spec.PreserveHead)
		}
		tail := 20
		if spec.PreserveTail != nil {
			tail = max(0, *spec.PreserveTail)
		}
		if len(spec.StripPatterns) > maxRtkRulesPerSlice {
			return nil, fmt.Errorf("filter %q stripPatterns exceeds max %d rules", id, maxRtkRulesPerSlice)
		}
		if len(spec.KeepPatterns) > maxRtkRulesPerSlice {
			return nil, fmt.Errorf("filter %q keepPatterns exceeds max %d rules", id, maxRtkRulesPerSlice)
		}
		stripRe, err := compileRE2Slice(spec.StripPatterns, "(?i)")
		if err != nil {
			return nil, fmt.Errorf("filter %q stripPatterns: %w", id, err)
		}
		keepRe, err := compileRE2Slice(spec.KeepPatterns, "(?i)")
		if err != nil {
			return nil, fmt.Errorf("filter %q keepPatterns: %w", id, err)
		}
		collapseRe, err := compileRE2Slice(spec.CollapsePatterns, "(?i)")
		if err != nil {
			return nil, fmt.Errorf("filter %q collapsePatterns: %w", id, err)
		}
		prioRe, err := compileRE2Slice(spec.PriorityPatterns, "(?i)")
		if err != nil {
			return nil, fmt.Errorf("filter %q priorityPatterns: %w", id, err)
		}
		repl, err := compileReplaceRules(spec.Replace)
		if err != nil {
			return nil, fmt.Errorf("filter %q replace: %w", id, err)
		}
		matchOut, err := compileMatchOutputRules(spec.MatchOutput)
		if err != nil {
			return nil, fmt.Errorf("filter %q matchOutput: %w", id, err)
		}
		return &CompiledFilter{
			ID:               id,
			Name:             name,
			Description:      spec.Description,
			Category:         category,
			Priority:         priority,
			Source:           source,
			SourceFormat:     sourceFormat,
			CommandTypes:     slices.Clone(spec.CommandTypes),
			StripPatterns:    stripRe,
			KeepPatterns:     keepRe,
			CollapsePatterns: collapseRe,
			PriorityPatterns: prioRe,
			StripAnsi:        spec.StripAnsi,
			FilterStderr:     spec.FilterStderr,
			Replace:          repl,
			MatchOutput:      matchOut,
			Deduplicate:      len(collapseRe) > 0,
			TruncateLineAt:   max(0, spec.TruncateLineAt),
			MaxLines:         max(0, spec.MaxLines),
			PreserveHead:     head,
			PreserveTail:     tail,
			OnEmpty:          spec.OnEmpty,
			Tests:            slices.Clone(spec.Tests),
		}, nil
	}

	name := strings.TrimSpace(spec.Label)
	if name == "" {
		name = strings.TrimSpace(spec.Name)
	}
	if name == "" {
		name = id
	}

	matchSpec := RtkFilterMatchSpec{}
	if spec.Match != nil {
		matchSpec = *spec.Match
	}
	rulesSpec := RtkFilterRulesSpec{}
	if spec.Rules != nil {
		rulesSpec = *spec.Rules
	}
	preserveSpec := RtkFilterPreserve{}
	if spec.Preserve != nil {
		preserveSpec = *spec.Preserve
	}

	head := 20
	if rulesSpec.HeadLines != nil {
		head = max(0, *rulesSpec.HeadLines)
	}
	tail := 20
	if rulesSpec.TailLines != nil {
		tail = max(0, *rulesSpec.TailLines)
	}

	cmdRe, err := compileRE2Slice(matchSpec.Commands, "(?im)")
	if err != nil {
		return nil, fmt.Errorf("filter %q match.commands: %w", id, err)
	}
	exclRe, err := compileRE2Slice(matchSpec.ExcludeCommands, "(?im)")
	if err != nil {
		return nil, fmt.Errorf("filter %q match.exclude_commands: %w", id, err)
	}
	patRe, err := compileRE2Slice(matchSpec.Patterns, "(?im)")
	if err != nil {
		return nil, fmt.Errorf("filter %q match.patterns: %w", id, err)
	}
	if len(rulesSpec.DropPatterns) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("filter %q rules.dropPatterns exceeds max %d rules", id, maxRtkRulesPerSlice)
	}
	if len(rulesSpec.IncludePatterns) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("filter %q rules.includePatterns exceeds max %d rules", id, maxRtkRulesPerSlice)
	}
	stripRe, err := compileRE2Slice(rulesSpec.DropPatterns, "(?i)")
	if err != nil {
		return nil, fmt.Errorf("filter %q rules.dropPatterns: %w", id, err)
	}
	keepRe, err := compileRE2Slice(rulesSpec.IncludePatterns, "(?i)")
	if err != nil {
		return nil, fmt.Errorf("filter %q rules.includePatterns: %w", id, err)
	}
	collapseRe, err := compileRE2Slice(rulesSpec.CollapsePatterns, "(?i)")
	if err != nil {
		return nil, fmt.Errorf("filter %q rules.collapsePatterns: %w", id, err)
	}
	repl, err := compileReplaceRules(rulesSpec.Replace)
	if err != nil {
		return nil, fmt.Errorf("filter %q rules.replace: %w", id, err)
	}
	matchOut, err := compileMatchOutputRules(rulesSpec.MatchOutput)
	if err != nil {
		return nil, fmt.Errorf("filter %q rules.matchOutput: %w", id, err)
	}

	priorityRaw := make([]string, 0, len(preserveSpec.ErrorPatterns)+len(preserveSpec.SummaryPatterns)+len(rtkSeverityWords))
	priorityRaw = append(priorityRaw, preserveSpec.ErrorPatterns...)
	priorityRaw = append(priorityRaw, preserveSpec.SummaryPatterns...)
	priorityRaw = append(priorityRaw, rtkSeverityWords...)
	prioRe, err := compileRE2Slice(priorityRaw, "(?i)")
	if err != nil {
		return nil, fmt.Errorf("filter %q preserve: %w", id, err)
	}

	return &CompiledFilter{
		ID:               id,
		Name:             name,
		Description:      spec.Description,
		Category:         category,
		Priority:         priority,
		Source:           source,
		SourceFormat:     sourceFormat,
		CommandTypes:     slices.Clone(matchSpec.OutputTypes),
		CommandPatterns:  cmdRe,
		ExcludeCommands:  exclRe,
		MatchPatterns:    patRe,
		StripPatterns:    stripRe,
		KeepPatterns:     keepRe,
		CollapsePatterns: collapseRe,
		PriorityPatterns: prioRe,
		StripAnsi:        rulesSpec.StripAnsi,
		FilterStderr:     rulesSpec.FilterStderr,
		Replace:          repl,
		MatchOutput:      matchOut,
		Deduplicate:      rulesSpec.Deduplicate,
		TruncateLineAt:   max(0, rulesSpec.TruncateLineAt),
		MaxLines:         max(0, rulesSpec.MaxLines),
		PreserveHead:     head,
		PreserveTail:     tail,
		OnEmpty:          rulesSpec.OnEmpty,
		Tests:            slices.Clone(spec.Tests),
	}, nil
}

func compileRE2Slice(patterns []string, prefix string) ([]*regexp.Regexp, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, pat := range patterns {
		if pat == "" {
			continue
		}
		re, err := regexp.Compile(prefix + pat)
		if err != nil {
			return nil, fmt.Errorf("invalid RE2 pattern %q: %w", pat, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func compileReplaceRules(rules []RtkReplaceRule) ([]CompiledReplaceRule, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if len(rules) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("replace contains %d rules, exceeding max %d", len(rules), maxRtkRulesPerSlice)
	}
	out := make([]CompiledReplaceRule, 0, len(rules))
	for _, r := range rules {
		if strings.TrimSpace(r.Pattern) == "" {
			return nil, fmt.Errorf("replace pattern must not be empty")
		}
		if len(r.Replacement) > maxRtkReplacementBytes {
			return nil, fmt.Errorf("replace replacement exceeds max %d bytes", maxRtkReplacementBytes)
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid RE2 replace pattern %q: %w", r.Pattern, err)
		}
		out = append(out, CompiledReplaceRule{Pattern: re, Replacement: r.Replacement})
	}
	return out, nil
}

func compileMatchOutputRules(rules []RtkMatchOutputRule) ([]CompiledMatchOutputRule, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if len(rules) > maxRtkRulesPerSlice {
		return nil, fmt.Errorf("matchOutput contains %d rules, exceeding max %d", len(rules), maxRtkRulesPerSlice)
	}
	out := make([]CompiledMatchOutputRule, 0, len(rules))
	for _, r := range rules {
		if strings.TrimSpace(r.Pattern) == "" {
			return nil, fmt.Errorf("matchOutput pattern must not be empty")
		}
		re, err := regexp.Compile("(?im)" + r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid RE2 matchOutput pattern %q: %w", r.Pattern, err)
		}
		var unlessRe *regexp.Regexp
		if r.Unless != "" {
			unlessRe, err = regexp.Compile("(?im)" + r.Unless)
			if err != nil {
				return nil, fmt.Errorf("invalid RE2 matchOutput unless %q: %w", r.Unless, err)
			}
		}
		out = append(out, CompiledMatchOutputRule{
			Pattern: re,
			Message: r.Message,
			Unless:  unlessRe,
		})
	}
	return out, nil
}

func filterTierRank(f *CompiledFilter) int {
	if f == nil {
		return 0
	}
	if f.Source == "global" {
		if f.SourceFormat == "rtk-toml-v1" {
			return 3
		}
		return 2
	}
	return 1
}

func sortCompiledFilters(filters []*CompiledFilter) {
	sort.SliceStable(filters, func(i, j int) bool {
		ri, rj := filterTierRank(filters[i]), filterTierRank(filters[j])
		if ri != rj {
			return ri > rj
		}
		if filters[i].Priority != filters[j].Priority {
			return filters[i].Priority > filters[j].Priority
		}
		return filters[i].ID < filters[j].ID
	})
}

func filterExcludesCommand(f *CompiledFilter, cmd string) bool {
	if f == nil || cmd == "" || len(f.ExcludeCommands) == 0 {
		return false
	}
	for _, re := range f.ExcludeCommands {
		if re.MatchString(cmd) {
			return true
		}
	}
	return false
}

// FilterMatchesCommand reports whether f matches cmd via match.commands while honoring
// match.exclude_commands.
func FilterMatchesCommand(f *CompiledFilter, cmd string) bool {
	if f == nil {
		return false
	}
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" || filterExcludesCommand(f, trimmed) {
		return false
	}
	for _, re := range f.CommandPatterns {
		if re.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// matchCompiledFilter selects the best filter respecting tier precedence
// (global-toml > global-json > builtin) and per-tier match order:
// 1. explicit command matching match.commands (excluding match.exclude_commands)
// 2. det.Type matching match.outputTypes (excluding match.exclude_commands)
// 3. content matching match.patterns (excluding match.exclude_commands)
// 4. fallback generic-output
func matchCompiledFilter(filters []*CompiledFilter, text, explicitCommand string, det CommandDetection) *CompiledFilter {
	detectedCmd := det.Command
	if detectedCmd == "" {
		detectedCmd = SplitCompositeCommand(strings.TrimSpace(explicitCommand))
	}

	for _, tier := range []int{3, 2, 1} {
		// Pass 1: command match.
		if detectedCmd != "" {
			for _, f := range filters {
				if filterTierRank(f) != tier {
					continue
				}
				if FilterMatchesCommand(f, detectedCmd) {
					return f
				}
			}
		}

		// Pass 2: detected output type match.
		if det.Type != "" && det.Type != "unknown" {
			for _, f := range filters {
				if filterTierRank(f) != tier {
					continue
				}
				if filterExcludesCommand(f, detectedCmd) {
					continue
				}
				if slices.Contains(f.CommandTypes, det.Type) {
					return f
				}
			}
		}

		// Pass 3: content pattern match (skip generic-output until fallback pass 4).
		for _, f := range filters {
			if filterTierRank(f) != tier || f.ID == "generic-output" {
				continue
			}
			if filterExcludesCommand(f, detectedCmd) {
				continue
			}
			for _, re := range f.MatchPatterns {
				if re.MatchString(text) {
					return f
				}
			}
		}
	}

	// Pass 4: fallback generic-output.
	for _, f := range filters {
		if f.ID == "generic-output" || slices.Contains(f.CommandTypes, "generic-output") {
			return f
		}
	}
	return nil
}

// EffectiveMaxLines scales base according to intensity. Zero or negative base returns 0
// (unlimited) across all intensities.
func EffectiveMaxLines(base int, intensity RtkIntensity) int {
	if base <= 0 {
		return 0
	}
	switch intensity {
	case RtkIntensityMinimal:
		return max(1, int(math.Round(float64(base)*1.5)))
	case RtkIntensityAggressive:
		return max(1, int(math.Round(float64(base)*0.5)))
	default:
		return base
	}
}

// ApplyLineFilter runs all line-level stages of f against text using cfg.
func ApplyLineFilter(text string, f *CompiledFilter, cfg RtkConfig) string {
	return applyLineFilterDetailed(text, f, cfg, true).text
}

func applyLineFilterDetailed(text string, f *CompiledFilter, cfg RtkConfig, allowDestructive bool) lineFilterResult {
	if f == nil {
		return lineFilterResult{text: text}
	}

	var appliedRules []string
	lines := splitLinesCRLF(text)
	if f.SourceFormat == "rtk-toml-v1" && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	origLineCount := len(lines)

	if f.StripAnsi {
		changed := false
		for i, line := range lines {
			cleaned := reRtkANSI.ReplaceAllString(line, "")
			if cleaned != line {
				lines[i] = cleaned
				changed = true
			}
		}
		if changed {
			appliedRules = append(appliedRules, f.ID+":strip-ansi")
		}
	}

	if f.FilterStderr {
		changed := false
		for i, line := range lines {
			cleaned := reRtkStderrPrefix.ReplaceAllString(line, "")
			if cleaned != line {
				lines[i] = cleaned
				changed = true
			}
		}
		if changed {
			appliedRules = append(appliedRules, f.ID+":filter-stderr")
		}
	}

	if len(f.Replace) > 0 {
		maxAllowed := max(len(text)*2, minRtkReplaceOutputBudget)
		if maxAllowed > maxRtkReplaceOutputHardCap {
			maxAllowed = maxRtkReplaceOutputHardCap
		}
		for _, rule := range f.Replace {
			changed := false
			totalBytes := 0
			for i, line := range lines {
				next := rule.Pattern.ReplaceAllString(line, rule.Replacement)
				if len(next) > maxAllowed {
					return lineFilterResult{text: text}
				}
				totalBytes += len(next)
				if i > 0 {
					totalBytes++
				}
				if totalBytes > maxAllowed {
					return lineFilterResult{text: text}
				}
				if next != line {
					lines[i] = next
					changed = true
				}
			}
			if changed {
				appliedRules = append(appliedRules, f.ID+":replace")
			}
		}
	}

	if len(f.MatchOutput) > 0 {
		blob := strings.Join(lines, "\n")
		for _, rule := range f.MatchOutput {
			if !rule.Pattern.MatchString(blob) {
				continue
			}
			if rule.Unless != nil && rule.Unless.MatchString(blob) {
				continue
			}
			appliedRules = append(appliedRules, f.ID+":match-output")
			return lineFilterResult{
				text:          rule.Message,
				strippedLines: max(0, origLineCount-1),
				keptByRule:    false,
				appliedRules:  appliedRules,
			}
		}
	}

	if allowDestructive && len(f.StripPatterns) > 0 {
		kept := make([]string, 0, len(lines))
		for _, line := range lines {
			if IsOutcomeLine(line) || !matchesAnyRE(line, f.StripPatterns) {
				kept = append(kept, line)
			}
		}
		if len(kept) != len(lines) {
			appliedRules = append(appliedRules, f.ID+":strip")
		}
		lines = kept
	}

	if allowDestructive && len(f.KeepPatterns) > 0 {
		hasKeepMatch := false
		for _, line := range lines {
			if matchesAnyRE(line, f.KeepPatterns) || SeverityPattern.MatchString(line) {
				hasKeepMatch = true
				break
			}
		}
		if hasKeepMatch {
			kept := make([]string, 0, len(lines))
			for _, line := range lines {
				if matchesAnyRE(line, f.KeepPatterns) || SeverityPattern.MatchString(line) || IsOutcomeLine(line) {
					kept = append(kept, line)
				}
			}
			lines = kept
			appliedRules = append(appliedRules, f.ID+":keep")
		}
	}

	if allowDestructive && len(f.CollapsePatterns) > 0 {
		seen := make(map[string]struct{})
		kept := make([]string, 0, len(lines))
		for _, line := range lines {
			if IsOutcomeLine(line) || !matchesAnyRE(line, f.CollapsePatterns) {
				kept = append(kept, line)
				continue
			}
			key := strings.TrimSpace(line)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			kept = append(kept, line)
		}
		if len(kept) != len(lines) {
			appliedRules = append(appliedRules, f.ID+":collapse")
		}
		lines = kept
	}

	if f.TruncateLineAt > 0 {
		changed := false
		for i, line := range lines {
			trunc := truncateRunes(line, f.TruncateLineAt)
			if trunc != line {
				lines[i] = trunc
				changed = true
			}
		}
		if changed {
			appliedRules = append(appliedRules, f.ID+":truncate-line")
		}
	}

	if f.Deduplicate {
		deduped, collapsed := DeduplicateRepeatedLines(strings.Join(lines, "\n"), 3)
		if collapsed > 0 {
			lines = splitLinesCRLF(deduped)
			appliedRules = append(appliedRules, f.ID+":deduplicate")
		}
	}

	if f.SourceFormat == "rtk-toml-v1" {
		lines = applyTomlLineLimits(lines, f, &appliedRules)
		out := strings.Join(lines, "\n")
		if strings.TrimSpace(out) == "" && f.OnEmpty != "" {
			out = f.OnEmpty
		}
		return lineFilterResult{
			text:          out,
			strippedLines: max(0, origLineCount-countLines(out)),
			keptByRule:    len(f.KeepPatterns) > 0,
			appliedRules:  appliedRules,
		}
	}

	baseMax := f.MaxLines
	if baseMax == 0 {
		baseMax = cfg.MaxLinesPerResult
	}
	limit := EffectiveMaxLines(baseMax, cfg.Intensity)
	joined := strings.Join(lines, "\n")
	out := SmartTruncate(joined, limit, 0, f.PreserveHead, f.PreserveTail, f.PriorityPatterns)
	if out != joined {
		appliedRules = append(appliedRules, f.ID+":truncate")
	}
	if strings.TrimSpace(out) == "" && f.OnEmpty != "" {
		out = f.OnEmpty
	}

	return lineFilterResult{
		text:          out,
		strippedLines: max(0, origLineCount-countLines(out)),
		keptByRule:    len(f.KeepPatterns) > 0,
		appliedRules:  appliedRules,
	}
}

func applyTomlLineLimits(lines []string, f *CompiledFilter, appliedRules *[]string) []string {
	total := len(lines)
	if f.TomlHeadLines != nil && f.TomlTailLines != nil {
		head, tail := *f.TomlHeadLines, *f.TomlTailLines
		if total > head+tail {
			next := make([]string, 0, head+tail+1)
			next = append(next, lines[:head]...)
			next = append(next, fmt.Sprintf("... (%d lines omitted)", total-head-tail))
			if tail > 0 {
				next = append(next, lines[total-tail:]...)
			}
			lines = next
			*appliedRules = append(*appliedRules, f.ID+":rtk-head-tail")
		}
	} else if f.TomlHeadLines != nil && total > *f.TomlHeadLines {
		head := *f.TomlHeadLines
		next := make([]string, 0, head+1)
		next = append(next, lines[:head]...)
		next = append(next, fmt.Sprintf("... (%d lines omitted)", total-head))
		lines = next
		*appliedRules = append(*appliedRules, f.ID+":rtk-head")
	} else if f.TomlTailLines != nil && total > *f.TomlTailLines {
		tail := *f.TomlTailLines
		next := make([]string, 0, tail+1)
		next = append(next, fmt.Sprintf("... (%d lines omitted)", total-tail))
		if tail > 0 {
			next = append(next, lines[total-tail:]...)
		}
		lines = next
		*appliedRules = append(*appliedRules, f.ID+":rtk-tail")
	}

	if f.TomlMaxLines != nil && *f.TomlMaxLines > 0 && len(lines) > *f.TomlMaxLines {
		maxL := *f.TomlMaxLines
		dropped := len(lines) - maxL
		next := make([]string, 0, maxL+1)
		next = append(next, lines[:maxL]...)
		next = append(next, fmt.Sprintf("... (%d lines truncated)", dropped))
		lines = next
		*appliedRules = append(*appliedRules, f.ID+":rtk-max-lines")
	}
	return lines
}

// DeduplicateRepeatedLines collapses consecutive runs of >= max(2, threshold) identical
// non-blank lines into `<line>\n[rtk: N repeated lines omitted]`.
func DeduplicateRepeatedLines(text string, threshold int) (string, int) {
	if threshold <= 0 {
		threshold = 3
	} else if threshold < 2 {
		threshold = 2
	}

	lines := splitLinesCRLF(text)
	out := make([]string, 0, len(lines))
	collapsed := 0

	for i := 0; i < len(lines); {
		line := lines[i]
		run := identicalRunLen(lines, i)
		if strings.TrimSpace(line) != "" && run >= threshold {
			omitted := run - 1
			out = append(out, line)
			out = append(out, fmt.Sprintf("[rtk: %d repeated lines omitted]", omitted))
			collapsed += omitted
			i += run
			continue
		}
		out = append(out, line)
		i++
	}
	return strings.Join(out, "\n"), collapsed
}

func identicalRunLen(lines []string, start int) int {
	run := 1
	for start+run < len(lines) && lines[start+run] == lines[start] {
		run++
	}
	return run
}

// normalizeLineForGrouping replaces volatile tokens (timestamps, hex IDs, semver, units, integers)
// with a stable placeholder so structurally identical lines can be grouped.
func normalizeLineForGrouping(line string) string {
	s := reGroupISOTimestamp.ReplaceAllString(line, "<N>")
	s = reGroupBracketDate.ReplaceAllString(s, "[<N>]")
	s = reGroupHexID.ReplaceAllString(s, "<N>")
	s = reGroupSemver.ReplaceAllString(s, "<N>")
	s = reGroupUnitNum.ReplaceAllString(s, "<N>")
	s = reGroupInt.ReplaceAllString(s, "<N>")
	s = reGroupWhitespace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// GroupSimilarLines collapses consecutive runs of >= max(2, threshold) non-blank lines that
// share the same normalized template into `<firstLine> [rtk: grouped xN]`.
func GroupSimilarLines(text string, threshold int) (string, int) {
	if threshold <= 0 {
		threshold = 3
	} else if threshold < 2 {
		threshold = 2
	}

	lines := splitLinesCRLF(text)
	out := make([]string, 0, len(lines))
	grouped := 0

	for i := 0; i < len(lines); {
		line := lines[i]
		norm := normalizeLineForGrouping(line)
		if norm == "" {
			out = append(out, line)
			i++
			continue
		}
		run := 1
		for i+run < len(lines) && normalizeLineForGrouping(lines[i+run]) == norm {
			run++
		}
		if run >= threshold {
			out = append(out, fmt.Sprintf("%s [rtk: grouped x%d]", line, run))
			grouped += run - 1
			i += run
			continue
		}
		out = append(out, line)
		i++
	}
	return strings.Join(out, "\n"), grouped
}

// SmartTruncate enforces maxLines and maxChars limits while preserving head, tail, and
// selective priority lines (ignoring patterns that match >50% of lines).
func SmartTruncate(
	text string,
	maxLines, maxChars, preserveHead, preserveTail int,
	priority []*regexp.Regexp,
) string {
	out, _ := smartTruncateInternal(text, maxLines, maxChars, preserveHead, preserveTail, priority, true)
	return out
}

func smartTruncateInternal(
	text string,
	maxLines, maxChars, preserveHead, preserveTail int,
	priority []*regexp.Regexp,
	allowSplit bool,
) (string, int) {
	if maxLines < 0 {
		maxLines = 0
	}
	if maxChars < 0 {
		maxChars = 0
	}
	lines := splitLinesCRLF(text)
	overLines := maxLines > 0 && len(lines) > maxLines
	overChars := maxChars > 0 && len(text) > maxChars
	if !overLines && !overChars {
		return text, 0
	}

	if preserveHead < 0 {
		preserveHead = 0
	}
	if preserveTail < 0 {
		preserveTail = 0
	}

	// Selectivity filter: ignore priority patterns matching > 50% of lines.
	selective := make([]*regexp.Regexp, 0, len(priority))
	for _, re := range priority {
		if re == nil {
			continue
		}
		hits := 0
		for _, l := range lines {
			if re.MatchString(l) {
				hits++
			}
		}
		if hits > 0 && hits*2 <= len(lines) {
			selective = append(selective, re)
		}
	}

	sourceLineCount := len(lines)
	droppedLines := 0
	result := text

	if overLines {
		if allowSplit {
			if segments := splitMultiFileSegments(lines); segments != nil {
				budget := max(3, maxLines/len(segments))
				keep := max(1, budget/3)
				parts := make([]string, 0, len(segments))
				for _, seg := range segments {
					part, partDropped := smartTruncateInternal(
						strings.Join(seg, "\n"),
						budget,
						0,
						keep,
						keep,
						priority,
						false,
					)
					parts = append(parts, part)
					droppedLines += partDropped
				}
				result = strings.Join(parts, "\n")
				goto charPass
			}
		}

		headCount := min(preserveHead, len(lines))
		tailCount := min(preserveTail, len(lines))
		head := lines[:headCount]
		tailStart := len(lines) - tailCount

		selectedSet := make(map[string]struct{}, headCount+tailCount)
		selected := make([]string, 0, headCount+tailCount)
		for _, l := range head {
			selected = append(selected, l)
			selectedSet[l] = struct{}{}
		}
		for _, l := range lines {
			if _, exists := selectedSet[l]; exists {
				continue
			}
			if matchesAnyRE(l, selective) {
				selected = append(selected, l)
				selectedSet[l] = struct{}{}
			}
		}
		for idx := tailStart; idx < len(lines); idx++ {
			if idx < headCount {
				continue
			}
			l := lines[idx]
			if _, exists := selectedSet[l]; exists {
				continue
			}
			selected = append(selected, l)
			selectedSet[l] = struct{}{}
		}

		droppedLines = max(0, sourceLineCount-len(selected))
		if droppedLines > 0 {
			assembled := make([]string, 0, len(selected)+1)
			assembled = append(assembled, selected[:headCount]...)
			assembled = append(assembled, fmt.Sprintf("[rtk: truncated %d lines]", droppedLines))
			assembled = append(assembled, selected[headCount:]...)
			result = strings.Join(assembled, "\n")
		} else {
			result = strings.Join(selected, "\n")
		}
	}

charPass:
	if maxChars > 0 && len(result) > maxChars {
		const marker = "\n[rtk: truncated by chars]\n"
		budget := maxChars - len(marker)
		if budget <= 0 {
			return sliceUTF8Prefix(marker, maxChars), droppedLines
		}

		resLines := splitLinesCRLF(result)
		type rankedPat struct {
			re   *regexp.Regexp
			hits int
		}
		var ranked []rankedPat
		for _, re := range selective {
			hits := 0
			for _, l := range resLines {
				if re.MatchString(l) {
					hits++
				}
			}
			if hits > 0 && hits*2 <= len(resLines) {
				ranked = append(ranked, rankedPat{re: re, hits: hits})
			}
		}
		sort.SliceStable(ranked, func(i, j int) bool {
			return ranked[i].hits < ranked[j].hits
		})

		forcedCap := budget / 2
		seen := make(map[string]struct{})
		var forced []string
		forcedLen := 0
		for _, entry := range ranked {
			for _, l := range resLines {
				if _, dup := seen[l]; dup {
					continue
				}
				if !entry.re.MatchString(l) {
					continue
				}
				cost := len(l) + 1
				if cost > forcedCap-forcedLen {
					continue
				}
				seen[l] = struct{}{}
				forced = append(forced, l)
				forcedLen += cost
			}
		}

		rest := max(0, budget-forcedLen)
		headChars := int(math.Ceil(float64(rest) * 0.55))
		tailChars := max(0, rest-headChars)

		headText := ""
		if headChars > 0 {
			headRaw := sliceUTF8Prefix(result, headChars)
			if brk := strings.LastIndexByte(headRaw, '\n'); brk != -1 {
				headText = headRaw[:brk+1]
			} else {
				headText = headRaw
			}
		}

		tailText := ""
		if tailChars > 0 {
			tailRaw := sliceUTF8Suffix(result, tailChars)
			if brk := strings.IndexByte(tailRaw, '\n'); brk != -1 {
				tailText = tailRaw[brk+1:]
			} else {
				tailText = tailRaw
			}
		}

		var dedupForced []string
		for _, l := range forced {
			if !strings.Contains(headText, l) && !strings.Contains(tailText, l) {
				dedupForced = append(dedupForced, l)
			}
		}
		forcedBlock := ""
		if len(dedupForced) > 0 {
			forcedBlock = strings.Join(dedupForced, "\n") + "\n"
		}

		result = headText + marker + forcedBlock + tailText
		if len(result) > maxChars {
			result = sliceUTF8Prefix(result, maxChars)
		}

		kept := 0
		for _, l := range splitLinesCRLF(result) {
			if !strings.HasPrefix(l, "[rtk:") {
				kept++
			}
		}
		droppedLines = max(0, sourceLineCount-kept)
		result = reRtkTruncLineMarker.ReplaceAllString(result, fmt.Sprintf("[rtk: truncated %d lines]", droppedLines))
	}

	return result, droppedLines
}

func splitMultiFileSegments(lines []string) [][]string {
	var starts []int
	for i, l := range lines {
		if reRtkFileHeader.MatchString(strings.TrimSpace(l)) {
			starts = append(starts, i)
		}
	}
	if len(starts) < 2 {
		return nil
	}
	segments := make([][]string, 0, len(starts)+1)
	if starts[0] > 0 {
		segments = append(segments, lines[:starts[0]])
	}
	for i, st := range starts {
		end := len(lines)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		segments = append(segments, lines[st:end])
	}
	return segments
}

// StripFencedCodeWhitespace removes blank lines and trailing spaces/tabs inside Markdown
// fenced code blocks while leaving surrounding prose untouched.
func StripFencedCodeWhitespace(text string) string {
	return transformFencedCodeBlocks(text, func(lang, body string) string {
		return stripCodeBlockBody(body)
	})
}

func stripCodeBlockBody(body string) string {
	if body == "" {
		return ""
	}
	lines := splitLinesCRLF(body)
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmedRight := strings.TrimRight(line, " \t\r")
		if strings.TrimSpace(trimmedRight) == "" {
			continue
		}
		kept = append(kept, trimmedRight)
	}
	return strings.Join(kept, "\n")
}

// transformFencedCodeBlocks linearly visits every closed fenced code block (``` or ~~~),
// invokes fn(langHint, innerBody) for each block body, and leaves all surrounding prose verbatim.
func transformFencedCodeBlocks(text string, fn func(lang, body string) string) string {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") {
		return text
	}
	lines := splitLinesPreserveNewline(text)
	if len(lines) == 0 {
		return text
	}

	var out strings.Builder
	out.Grow(len(text))

	var minUnclosedBacktick, minUnclosedTilde int
	for i := 0; i < len(lines); {
		fenceChar, openLen, ok := parseOpeningFence(lines[i])
		if !ok {
			out.WriteString(lines[i])
			i++
			continue
		}

		minUnclosed := minUnclosedBacktick
		if fenceChar == '~' {
			minUnclosed = minUnclosedTilde
		}
		if minUnclosed > 0 && openLen >= minUnclosed {
			out.WriteString(lines[i])
			i++
			continue
		}

		j := i + 1
		closed := false
		for j < len(lines) {
			if isClosingFence(lines[j], fenceChar, openLen) {
				closed = true
				break
			}
			j++
		}
		if !closed {
			if fenceChar == '`' {
				if minUnclosedBacktick == 0 || openLen < minUnclosedBacktick {
					minUnclosedBacktick = openLen
				}
			} else if minUnclosedTilde == 0 || openLen < minUnclosedTilde {
				minUnclosedTilde = openLen
			}
			out.WriteString(lines[i])
			i++
			continue
		}

		openLine := lines[i]
		closeLine := lines[j]
		lang := extractFenceLanguage(openLine, fenceChar, openLen)

		var bodyBuf strings.Builder
		for k := i + 1; k < j; k++ {
			bodyBuf.WriteString(lines[k])
		}
		rawBody := strings.TrimSuffix(strings.TrimSuffix(bodyBuf.String(), "\n"), "\r")
		newBody := fn(lang, rawBody)

		out.WriteString(openLine)
		if newBody != "" {
			out.WriteString(newBody)
			if !strings.HasSuffix(newBody, "\n") {
				out.WriteByte('\n')
			}
		}
		out.WriteString(closeLine)
		i = j + 1
	}

	return out.String()
}

func extractFenceLanguage(openLine string, fenceChar byte, fenceLen int) string {
	trimmed := strings.TrimLeft(openLine, " \t")
	if len(trimmed) < fenceLen {
		return ""
	}
	info := strings.TrimSpace(trimmed[fenceLen:])
	if sp := strings.IndexAny(info, " \t"); sp != -1 {
		return info[:sp]
	}
	return info
}

func matchesAnyRE(line string, patterns []*regexp.Regexp) bool {
	for _, re := range patterns {
		if re != nil && re.MatchString(line) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, maxChars int) string {
	if maxChars <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	if maxChars <= 3 {
		return string(runes[:maxChars])
	}
	return string(runes[:maxChars-3]) + "..."
}

func splitLinesCRLF(text string) []string {
	raw := strings.Split(text, "\n")
	for i := range raw {
		raw[i] = strings.TrimSuffix(raw[i], "\r")
	}
	return raw
}

func countLines(text string) int {
	if text == "" {
		return 0
	}
	return strings.Count(text, "\n") + 1
}

func sliceUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	// Advance cut if the rune starting at cut still fits within maxBytes.
	if cut < len(s) {
		next := cut + 1
		for next < len(s) && (s[next]&0xC0) == 0x80 {
			next++
		}
		if next <= maxBytes {
			cut = next
		}
	}
	return s[:cut]
}

func sliceUTF8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && (s[start]&0xC0) == 0x80 {
		start++
	}
	return s[start:]
}
