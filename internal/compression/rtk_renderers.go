package compression

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"unified2api/internal/hub/tokencount"
)

const (
	rtkStructuralMaxBytes     = 512 * 1024
	rtkStructuralMaxLines     = 8192
	rtkStructuralMaxLineBytes = 16 * 1024

	structuredTableMaxRows = 200
	structuredTableMaxCols = 5
	searchSamplesPerFile   = 5
	statusNamesPerDir      = 3
	minGroupedListingDir   = 3
	repeatedLogsMinRun     = 3
)

// RenderResult captures the output of an RTK structural or semantic renderer.
type RenderResult struct {
	Text     string
	Changed  bool
	Renderer string
}

type structuralDecisionKind int

const (
	structuralLegacy structuralDecisionKind = iota
	structuralPreserve
	structuralRendered
)

type structuralDecision struct {
	kind       structuralDecisionKind
	text       string
	renderer   string
	overBudget bool
}

type structuralRoute struct {
	routeType string
	aliases   []string
	command   string
	render    func(text string, det CommandDetection) RenderResult
}

var (
	reUnifiedHunkHeader = regexp.MustCompile(`^@@ -(\d{1,9})(?:,(\d{1,9}))? \+(\d{1,9})(?:,(\d{1,9}))? @@(?: .*)?$`)
	reBlobIndex         = regexp.MustCompile(`^index [0-9a-f]{4,64}\.\.[0-9a-f]{4,64}(?: [0-7]{6})?$`)
	reDiffFileMeta      = regexp.MustCompile(`^(old mode|new mode|deleted file mode|new file mode|copy from|copy to|rename from|rename to|similarity index|dissimilarity index) \S`)
	reDiffCommand       = regexp.MustCompile(`(?i)^git\s+(?:diff|show)\b`)
	reDiffFileHeader    = regexp.MustCompile(`(?m)^diff --(?:git|cc|combined) `)
	reDiffStrongStart   = regexp.MustCompile(`^diff --(?:git|cc|combined) `)
	reSearchCommand     = regexp.MustCompile(`(?i)^(?:rg|grep|ag)\b`)
	reGitStatusCommand  = regexp.MustCompile(`(?i)^git\s+status\b`)
	reCatCommand        = regexp.MustCompile(`(?i)^cat\s`)
	reJSONFileExt       = regexp.MustCompile(`(?i)\.json\b`)
	reJQCommand         = regexp.MustCompile(`(?i)^jq\b`)
	reAWSCommand        = regexp.MustCompile(`(?i)^aws\b`)
	reAWSOutputFlag     = regexp.MustCompile(`(?i)(?:^|\s)--output(?:=|\s+)(\S+)`)

	reTreeUnsupportedShort = regexp.MustCompile(`^-[A-Za-z]*[fFshpugDQiJXHS]`)
	reShortOptionCluster   = regexp.MustCompile(`^-[A-Za-z0-9]+$`)
	reSearchMatchShape     = regexp.MustCompile(`:\d+:`)
	reFoundFilesHeader     = regexp.MustCompile(`^Found (\d{1,9}) files?$`)
	reLsTotal              = regexp.MustCompile(`^total \d{1,12}[KMGTPE]?$`)
	reLsMode               = regexp.MustCompile(`^[-bcdlps][-rwxsStT]{9}[.+@]?$`)
	reLsCount              = regexp.MustCompile(`^\d{1,10}$`)
	reLsSize               = regexp.MustCompile(`^\d{1,15}(?:\.\d)?[KMGTPE]?$`)
	reLsMonth              = regexp.MustCompile(`^\p{L}{3,5}\.?$`)
	reLsDay                = regexp.MustCompile(`^\d{1,2}$`)
	reLsTimeOrYear         = regexp.MustCompile(`^(?:\d{2}:\d{2}|\d{4})$`)
	reLsISODate            = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reLsISOTime            = regexp.MustCompile(`^\d{2}:\d{2}$`)
	reTreeFooter           = regexp.MustCompile(`^(\d{1,9}) director(?:y|ies)(?:, (\d{1,9}) files?)?$`)

	reComposePrefix       = regexp.MustCompile(`^[\w.-]{1,64} {1,32}\| ?`)
	reLogTimestamp        = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d{1,9})?(?:Z|[+-]\d{2}:?\d{2})?[ \t]{1,8}`)
	reLogLevel            = regexp.MustCompile(`(?i)^\[?(TRACE|DEBUG|INFO|NOTICE|WARNING|WARN|ERROR|ERR|FATAL|CRITICAL|PANIC|SEVERE)\]?(?:[\s:|-]|$)`)
	reRepeatedLogsMarker  = regexp.MustCompile(`^\[rtk: \d{1,9} repeated lines omitted\]$`)
	reLogResultWord       = regexp.MustCompile(`(?i)\b(?:result|started|starting|listening|ready|completed?|finished|succe(?:ss|eded|ssful(?:ly)?)|done|exit(?:ed|ing)?|stopped|shutdown|shutting down|passed|summary|total)\b`)
	reSearchEnvHeader     = regexp.MustCompile(`^Found \d{1,9} (?:matching )?(?:lines?|matches|match)\b.*$`)
	reSearchEnvFooter     = regexp.MustCompile(`^\[Showing results with pagination = [^\]]*\]$`)
	reShortFlagPrefix     = regexp.MustCompile(`^-[A-Za-z]`)
	reTerraformNoChanges  = regexp.MustCompile(`(?m)^No changes\.`)
	reTerraformPlanLine   = regexp.MustCompile(`Plan:\s+(\d+)\s+to add,\s+(\d+)\s+to change,\s+(\d+)\s+to destroy`)
	reTerraformResLine    = regexp.MustCompile(`^\s+#\s+(\S+)\s+will\s+be\s+(.+)$`)
	reTestFailWord        = regexp.MustCompile(`\bFAIL\b`)
	reTestFailedCountPre  = regexp.MustCompile(`(?i)(\d{1,9})\s{1,8}failed`)
	reTestFailedCountPost = regexp.MustCompile(`(?i)failed[:\s]{1,8}(\d{1,9})`)
	reTestErrorsCountPre  = regexp.MustCompile(`(?i)(\d{1,9})\s{1,8}errors?\b`)
	reTestPytestSummary   = regexp.MustCompile(`={3,}\s+\d+\s+passed`)
	reTestJestSummary     = regexp.MustCompile(`Tests:\s+\d+\s+passed`)
	reTestVitestSummary   = regexp.MustCompile(`(?i)(?:^|\s)Tests\s+\d+\s+passed|\d+\s+tests?\s+passed`)
	reTestGoOKLine        = regexp.MustCompile(`^ok\s+\S+`)
	reTestGoProgress      = regexp.MustCompile(`^(?:=== RUN|--- PASS:|PASS$)`)
	reTestCargoSummary    = regexp.MustCompile(`(?i)^test result:\s+ok\.\s+\d+\s+passed`)
	reTestCargoProgress   = regexp.MustCompile(`^(?:running \d+ tests?|test\s+\S+\s+\.\.\.\s+ok)$`)
	reANSIOsc             = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	reANSICsi             = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	reDigits1to9          = regexp.MustCompile(`^\d{1,9}$`)
	reCountPart           = regexp.MustCompile(`^(\d{1,9}) ([a-z]{2,12})$`)
	reVitestRun           = regexp.MustCompile(`^RUN\s+v\d+(?:\.\d+)+\S*(?:\s.*)?$`)
	reVitestSummary       = regexp.MustCompile(`^(Test Files|Tests|Snapshots|Start at|Duration)\s+(\S.*)$`)
	reVitestFileTail      = regexp.MustCompile(`^\(\d{1,6} tests?(?: \| \d{1,6} (?:skipped|todo))*\)(?: \S+)?$`)
	reVitestFileTailStart = regexp.MustCompile(`^\(\d{1,6} tests?\b`)
	reVitestFailedTail    = regexp.MustCompile(`^\(\d{1,6} failed\b`)
	reVitestPassLine      = regexp.MustCompile(`^[✓✔√↓]\s`)
	reJestSummary         = regexp.MustCompile(`^(Test Suites|Tests|Snapshots|Time):\s+(\S.*)$`)
	reJestRanAll          = regexp.MustCompile(`^Ran all test suites(?: .*)?\.$`)
	reJestPassLine        = regexp.MustCompile(`^(?:PASS\s|[✓✔√○✎]\s)`)
	rePytestMeta          = regexp.MustCompile(`^(?:=+ test session starts =+|(?:platform|rootdir:|configfile:|plugins:|cachedir:|testpaths:|inifile:)\s?.*)$`)
	rePytestCollected     = regexp.MustCompile(`^collected \d{1,9} items?(?: / \d{1,9} (?:deselected|selected))*$`)
	rePytestVerbose       = regexp.MustCompile(`^\S+::\S.* (PASSED|SKIPPED|XFAIL|XPASS)(?: \(.*\))?(?: \[\s*\d{1,3}%\])?$`)
	rePytestFinal         = regexp.MustCompile(`^(.+) in (\d+(?:\.\d+)?)s(?: \(\d{1,3}:\d{2}:\d{2}\))?$`)
	rePytestPct           = regexp.MustCompile(`^\d{1,3}%$`)
	rePytestMarks         = regexp.MustCompile(`^[.sxX]+$`)
	rePytestColTotal      = regexp.MustCompile(`^collected (\d+)`)
	rePytestColDeselected = regexp.MustCompile(`/ (\d+) deselected`)
	rePytestColSelected   = regexp.MustCompile(`/ (\d+) selected`)
	reTestRunnerVitest    = regexp.MustCompile(`(?i)^(?:[A-Za-z_]\w*=\S+\s+)*(?:(?:npx|bunx|pnpx)\s+|(?:pnpm|yarn|npm|bun)\s+(?:exec\s+|dlx\s+)?)?vitest\b`)
	reTestRunnerJest      = regexp.MustCompile(`(?i)^(?:[A-Za-z_]\w*=\S+\s+)*(?:(?:npx|bunx|pnpx)\s+|(?:pnpm|yarn|npm|bun)\s+(?:exec\s+|dlx\s+)?)?jest\b`)
	reTestRunnerPytest    = regexp.MustCompile(`(?i)^(?:(?:uv|poetry|pipenv)\s+run\s+)?(?:python[\d.]*\s+-m\s+)?(?:pytest|py\.test)\b`)
	reTestScriptCmd       = regexp.MustCompile(`(?i)^(?:[A-Za-z_]\w*=\S+\s+)*(?:npm|pnpm|yarn|bun)\s+(?:run\s+)?test(?::\S+)?(?:\s|$)`)

	nativeListingToolNames = map[string]struct{}{
		"glob":             {},
		"glob_file_search": {},
		"ls":               {},
		"list":             {},
		"list_dir":         {},
		"list_directory":   {},
		"listfiles":        {},
		"list_files":       {},
		"find_files":       {},
		"file_search":      {},
		"dir":              {},
	}

	composeValueOptions = map[string]struct{}{
		"-f": {}, "--file": {}, "-p": {}, "--project-name": {}, "--project-directory": {},
		"--profile": {}, "--env-file": {}, "--ansi": {}, "--progress": {}, "--parallel": {},
	}

	passThroughPipeStages = map[string]struct{}{
		"head": {}, "tail": {}, "sort": {}, "uniq": {}, "cat": {},
	}

	findUnsafeArgs = map[string]struct{}{
		"-ls": {}, "-fls": {}, "-printf": {}, "-fprintf": {}, "-print0": {},
		"-fprint0": {}, "-exec": {}, "-execdir": {}, "-ok": {}, "-okdir": {}, "-delete": {},
	}

	treeUnsupportedLong = map[string]struct{}{
		"--json": {}, "--xml": {}, "--html": {}, "--du": {}, "--inodes": {},
		"--device": {}, "--si": {}, "--fromfile": {}, "--timefmt": {}, "--fflinks": {},
	}

	treeContinuations = map[string]struct{}{
		"│   ": {}, "    ": {}, "|   ": {},
	}
	treeConnectors = map[string]struct{}{
		"├── ": {}, "└── ": {}, "|-- ": {}, "`-- ": {},
	}

	routineLogLevels = map[string]struct{}{
		"TRACE": {}, "DEBUG": {}, "INFO": {}, "NOTICE": {},
	}

	unmergedGitStatusCodes = map[string]struct{}{
		"DD": {}, "AU": {}, "UD": {}, "UA": {}, "DU": {}, "AA": {}, "UU": {},
	}

	structuredPriorityKeys = []string{"name", "id", "status", "type", "kind"}

	testCountLabels = map[string]struct{}{
		"passed": {}, "failed": {}, "skipped": {}, "todo": {}, "pending": {},
		"total": {}, "obsolete": {}, "written": {}, "updated": {}, "removed": {},
		"unchecked": {}, "xfailed": {}, "xpassed": {}, "deselected": {},
		"errors": {}, "error": {},
	}
)

func noRender(text string) RenderResult {
	return RenderResult{Text: text, Changed: false}
}

func withinStructuralBudget(text string) bool {
	if len(text) > rtkStructuralMaxBytes {
		return false
	}
	lines := 0
	from := 0
	for from < len(text) {
		rel := strings.IndexByte(text[from:], '\n')
		end := len(text)
		if rel != -1 {
			end = from + rel
		}
		if end-from > rtkStructuralMaxLineBytes {
			return false
		}
		lines++
		if lines > rtkStructuralMaxLines {
			return false
		}
		if rel == -1 {
			break
		}
		from = end + 1
	}
	return true
}

func fitsRtkLimits(summary string, cfg RtkConfig) bool {
	if cfg.MaxCharsPerResult > 0 && len(summary) > cfg.MaxCharsPerResult {
		return false
	}
	limit := EffectiveMaxLines(cfg.MaxLinesPerResult, cfg.Intensity)
	if limit > 0 && countLines(summary) > limit {
		return false
	}
	return true
}

func rendererAllowed(cfg RtkConfig, names ...string) bool {
	if len(cfg.Renderers) == 0 {
		return true
	}
	for _, allowed := range cfg.Renderers {
		norm := strings.ToLower(strings.TrimSpace(allowed))
		if norm == "" {
			continue
		}
		for _, candidate := range names {
			if candidate != "" && norm == strings.ToLower(candidate) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 1 & 2. Git Diff (Semantic + Strict Structural Unified Diff)
// ---------------------------------------------------------------------------

// RenderGitDiff keeps file headers, hunk headers, and single +/- change lines using pure
// prefix checks (zero lookahead).
func RenderGitDiff(text string, _ CommandDetection) RenderResult {
	if !strings.Contains(text, "@@ ") {
		return noRender(text)
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "@@ ") {
			kept = append(kept, line)
			continue
		}
		if isSingleDiffChangeLine(line) {
			kept = append(kept, line)
		}
	}
	out := strings.Join(kept, "\n")
	if out == text || len(kept) == 0 {
		return noRender(text)
	}
	return RenderResult{Text: out, Changed: true, Renderer: "git-diff"}
}

func isSingleDiffChangeLine(line string) bool {
	if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "++") {
		return true
	}
	if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "--") {
		return true
	}
	return false
}

type unifiedHunkState struct {
	oldLeft     int
	newLeft     int
	adds        int
	dels        int
	afterChange bool
	kept        []string
}

// RenderUnifiedDiff validates a complete `diff --git` listing and strips context and blob
// index lines while adding per-file `# +N -M` counts. Fails open on malformed/binary/word diffs.
func RenderUnifiedDiff(text string, det CommandDetection) RenderResult {
	if commandRequestsWordDiff(det.Command) {
		return noRender(text)
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return noRender(text)
	}
	var out []string
	for i := 0; i < len(lines); {
		kept, next, ok := readUnifiedFileSection(lines, i)
		if !ok {
			return noRender(text)
		}
		out = append(out, kept...)
		i = next
	}
	rendered := strings.Join(out, "\n")
	if rendered == text {
		return noRender(text)
	}
	return RenderResult{Text: rendered, Changed: true, Renderer: "unified-diff"}
}

func commandRequestsWordDiff(cmd string) bool {
	if cmd == "" {
		return false
	}
	for _, tok := range strings.Fields(cmd) {
		if !strings.HasPrefix(tok, "--") {
			continue
		}
		name, val, hasEq := strings.Cut(tok, "=")
		switch {
		case len(name) >= len("--word-d") && strings.HasPrefix("--word-diff", name):
			if !hasEq || val != "none" {
				return true
			}
		case len(name) >= len("--word-diff-r") && strings.HasPrefix("--word-diff-regex", name):
			return true
		case len(name) >= len("--color-w") && strings.HasPrefix("--color-words", name):
			return true
		}
	}
	return false
}

func readUnifiedFileSection(lines []string, start int) ([]string, int, bool) {
	header := stripTrailingCR(lines[start])
	if !strings.HasPrefix(header, "diff --git ") {
		return nil, 0, false
	}
	kept := []string{lines[start]}
	kinds := make(map[string]bool)

	i := start + 1
	for i < len(lines) {
		line := stripTrailingCR(lines[i])
		if reBlobIndex.MatchString(line) {
			i++
			continue
		}
		if m := reDiffFileMeta.FindStringSubmatch(line); m != nil {
			kinds[m[1]] = true
			kept = append(kept, lines[i])
			i++
			continue
		}
		break
	}

	afterMeta := i
	if i < len(lines) && strings.HasPrefix(lines[i], "--- ") {
		if i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "+++ ") {
			return nil, 0, false
		}
		oldPath := stripTrailingCR(lines[i])[4:]
		newPath := stripTrailingCR(lines[i+1])[4:]
		redundant := strings.HasPrefix(oldPath, "a/") &&
			strings.HasPrefix(newPath, "b/") &&
			header == "diff --git "+oldPath+" "+newPath
		if !redundant {
			kept = append(kept, lines[i], lines[i+1])
		}
		i += 2
	}
	afterPaths := i

	var body []string
	totalAdds, totalDels, hunkCount := 0, 0, 0
	for i < len(lines) && strings.HasPrefix(lines[i], "@@") {
		hunkKept, adds, dels, nextIdx, ok := readUnifiedHunk(lines, i)
		if !ok {
			return nil, 0, false
		}
		body = append(body, hunkKept...)
		totalAdds += adds
		totalDels += dels
		hunkCount++
		i = nextIdx
	}

	if i < len(lines) && !strings.HasPrefix(lines[i], "diff --git ") {
		return nil, 0, false
	}
	if hunkCount == 0 && (afterPaths > afterMeta || !isCompleteHunklessDiff(kinds)) {
		return nil, 0, false
	}
	if hunkCount > 0 {
		kept = append(kept, fmt.Sprintf("# +%d -%d", totalAdds, totalDels))
	}
	kept = append(kept, body...)
	return kept, i, true
}

func readUnifiedHunk(lines []string, start int) ([]string, int, int, int, bool) {
	m := reUnifiedHunkHeader.FindStringSubmatch(stripTrailingCR(lines[start]))
	if m == nil {
		return nil, 0, 0, 0, false
	}
	oldCount := 1
	if m[2] != "" {
		v, err := strconv.Atoi(m[2])
		if err != nil {
			return nil, 0, 0, 0, false
		}
		oldCount = v
	}
	newCount := 1
	if m[4] != "" {
		v, err := strconv.Atoi(m[4])
		if err != nil {
			return nil, 0, 0, 0, false
		}
		newCount = v
	}

	st := unifiedHunkState{
		oldLeft: oldCount,
		newLeft: newCount,
		kept:    []string{lines[start]},
	}
	i := start + 1
	for i < len(lines) && (st.oldLeft > 0 || st.newLeft > 0 || strings.HasPrefix(lines[i], `\`)) {
		if i == start+1 && strings.HasPrefix(lines[i], `\`) {
			return nil, 0, 0, 0, false
		}
		raw := lines[i]
		txt := stripTrailingCR(raw)
		tag := byte(' ')
		if len(txt) > 0 {
			tag = txt[0]
		}
		switch tag {
		case '\\':
			if txt != `\ No newline at end of file` {
				return nil, 0, 0, 0, false
			}
			if st.afterChange {
				st.kept = append(st.kept, raw)
			}
		case ' ':
			if st.oldLeft <= 0 || st.newLeft <= 0 {
				return nil, 0, 0, 0, false
			}
			if len(txt) > 1 && (strings.HasPrefix(txt[1:], "<<<<<<<") || strings.HasPrefix(txt[1:], ">>>>>>>")) {
				return nil, 0, 0, 0, false
			}
			st.oldLeft--
			st.newLeft--
			st.afterChange = false
		case '-':
			if st.oldLeft <= 0 {
				return nil, 0, 0, 0, false
			}
			if len(txt) > 1 && (strings.HasPrefix(txt[1:], "<<<<<<<") || strings.HasPrefix(txt[1:], ">>>>>>>")) {
				return nil, 0, 0, 0, false
			}
			st.oldLeft--
			st.dels++
			st.kept = append(st.kept, raw)
			st.afterChange = true
		case '+':
			if st.newLeft <= 0 {
				return nil, 0, 0, 0, false
			}
			if len(txt) > 1 && (strings.HasPrefix(txt[1:], "<<<<<<<") || strings.HasPrefix(txt[1:], ">>>>>>>")) {
				return nil, 0, 0, 0, false
			}
			st.newLeft--
			st.adds++
			st.kept = append(st.kept, raw)
			st.afterChange = true
		default:
			return nil, 0, 0, 0, false
		}
		i++
	}
	if st.oldLeft > 0 || st.newLeft > 0 || st.adds+st.dels == 0 {
		return nil, 0, 0, 0, false
	}
	return st.kept, st.adds, st.dels, i, true
}

func isCompleteHunklessDiff(kinds map[string]bool) bool {
	pairs := [][2]string{
		{"old mode", "new mode"},
		{"rename from", "rename to"},
		{"copy from", "copy to"},
	}
	for _, pair := range pairs {
		if kinds[pair[0]] != kinds[pair[1]] {
			return false
		}
	}
	if kinds["new file mode"] || kinds["deleted file mode"] {
		return true
	}
	for _, pair := range pairs {
		if kinds[pair[0]] {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 3. Git Status (porcelain v1 / --short; strictly skips -z and porcelain=v2)
// ---------------------------------------------------------------------------

type gitStatusEntry struct {
	x    byte
	y    byte
	path string
}

// RenderGitStatus compacts porcelain-v1 / --short git status into grouped counts,
// declining machine formats (-z, porcelain=v2) and unrecognized output.
func RenderGitStatus(text string, det CommandDetection) RenderResult {
	if gitStatusCommandKind(det.Command) == "integral" || strings.ContainsRune(text, '\x00') {
		return noRender(text)
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return noRender(text)
	}

	branch := ""
	from := 0
	if strings.HasPrefix(lines[0], "## ") {
		branch = stripTrailingCR(lines[0])
		if len(branch) <= 3 {
			return noRender(text)
		}
		from = 1
	}

	var staged, unstaged, unmerged, untracked, ignored []string
	count := 0
	for i := from; i < len(lines); i++ {
		entry, ok := parseGitStatusEntry(lines[i])
		if !ok {
			return noRender(text)
		}
		code := string([]byte{entry.x, entry.y})
		switch {
		case code == "??":
			untracked = append(untracked, entry.path)
		case code == "!!":
			ignored = append(ignored, entry.path)
		case isUnmergedCode(code):
			unmerged = append(unmerged, code+" "+entry.path)
		default:
			if entry.x != ' ' {
				staged = append(staged, string(entry.x)+" "+entry.path)
			}
			if entry.y != ' ' {
				unstaged = append(unstaged, string(entry.y)+" "+entry.path)
			}
		}
		count++
	}
	if count == 0 {
		return noRender(text)
	}

	var out []string
	if branch != "" {
		out = append(out, branch)
	}
	out = append(out, renderStatusSection("staged", staged, nil)...)
	out = append(out, renderStatusSection("unstaged", unstaged, nil)...)
	out = append(out, renderStatusSection("unmerged", unmerged, nil)...)
	out = append(out, renderStatusSection("untracked", untracked, renderStatusByDir(untracked))...)
	out = append(out, renderStatusSection("ignored", ignored, renderStatusByDir(ignored))...)

	rendered := strings.Join(out, "\n")
	if rendered == text {
		return noRender(text)
	}
	return RenderResult{Text: rendered, Changed: true, Renderer: "git-status"}
}

func parseGitStatusEntry(raw string) (gitStatusEntry, bool) {
	line := stripTrailingCR(raw)
	if len(line) < 4 || line[2] != ' ' {
		return gitStatusEntry{}, false
	}
	x, y := line[0], line[1]
	code := string([]byte{x, y})
	const validLetters = " MTADRCU"
	tracked := strings.IndexByte(validLetters, x) >= 0 && strings.IndexByte(validLetters, y) >= 0 && code != "  "
	if !tracked && code != "??" && code != "!!" {
		return gitStatusEntry{}, false
	}
	p := line[3:]
	if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
		idx := strings.Index(p, " -> ")
		if idx <= 0 || strings.Contains(p[idx+4:], " -> ") || idx+4 >= len(p) {
			return gitStatusEntry{}, false
		}
	}
	return gitStatusEntry{x: x, y: y, path: p}, true
}

func isUnmergedCode(code string) bool {
	_, ok := unmergedGitStatusCodes[code]
	return ok
}

func startsLikePorcelainV1(text string) bool {
	first, _, _ := strings.Cut(text, "\n")
	if strings.HasPrefix(first, "## ") && len(stripTrailingCR(first)) > 3 {
		return true
	}
	_, ok := parseGitStatusEntry(first)
	return ok
}

func renderStatusByDir(paths []string) []string {
	var dirOrder []string
	byDir := make(map[string][]string)
	var loose []string
	for _, p := range paths {
		if strings.HasPrefix(p, `"`) {
			loose = append(loose, p)
			continue
		}
		slash := strings.LastIndexByte(p, '/')
		if slash == -1 {
			loose = append(loose, p)
			continue
		}
		dir := p[:slash+1]
		if _, exists := byDir[dir]; !exists {
			dirOrder = append(dirOrder, dir)
		}
		byDir[dir] = append(byDir[dir], p[slash+1:])
	}

	var out []string
	for _, dir := range dirOrder {
		names := byDir[dir]
		if len(names) <= statusNamesPerDir {
			for _, name := range names {
				out = append(out, "  "+dir+name)
			}
			continue
		}
		shown := strings.Join(names[:statusNamesPerDir], " ")
		out = append(out, fmt.Sprintf("  %s (%d): %s (+%d more)", dir, len(names), shown, len(names)-statusNamesPerDir))
	}
	for _, p := range loose {
		out = append(out, "  "+p)
	}
	return out
}

func renderStatusSection(label string, entries, nested []string) []string {
	if len(entries) == 0 {
		return nil
	}
	out := make([]string, 0, len(entries)+1)
	out = append(out, fmt.Sprintf("%s: %d", label, len(entries)))
	if nested != nil {
		return append(out, nested...)
	}
	for _, e := range entries {
		out = append(out, "  "+e)
	}
	return out
}

func gitStatusCommandKind(cmd string) string {
	if !reGitStatusCommand.MatchString(cmd) {
		return ""
	}
	tokens := strings.Fields(cmd)
	kind := ""
	for _, tok := range tokens[2:] {
		if tok == "--" || tok == "|" {
			break
		}
		if strings.HasPrefix(tok, "--") {
			name, val, _ := strings.Cut(tok[2:], "=")
			if name == "porcelain" && (val == "v2" || val == "2") {
				return "integral"
			}
			if name == "porcelain" || name == "short" {
				kind = "v1"
			}
		} else if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			if strings.ContainsRune(tok[1:], 'z') {
				return "integral"
			}
			if strings.ContainsRune(tok[1:], 's') {
				kind = "v1"
			}
		}
	}
	return kind
}

// ---------------------------------------------------------------------------
// 4, 5, 6, 7. File Listings (ls -l, find, tree, native path-list)
// ---------------------------------------------------------------------------

// RenderFileListing compacts `ls -l`, `find`, and `tree` command outputs.
func RenderFileListing(text string, det CommandDetection) RenderResult {
	dialect := listingDialectForCommand(det.Command)
	if dialect == "" && hasTreeSignature(text) {
		dialect = "tree"
	}
	if dialect == "" {
		return noRender(text)
	}
	lines, ok := splitStrictListingLines(text)
	if !ok {
		return noRender(text)
	}

	var (
		out      []string
		renderer string
	)
	switch dialect {
	case "ls":
		out, ok = renderLsLongLines(lines)
		renderer = "ls-long"
	case "find":
		out, ok = renderPathListLines(lines, false)
		renderer = "find-paths"
	case "tree":
		out, ok = renderTreeLines(lines)
		renderer = "tree"
	default:
		return noRender(text)
	}
	if !ok {
		return noRender(text)
	}
	return finishListingRender(text, out, renderer)
}

// RenderNativeListing compacts native Glob / directory listing outputs.
func RenderNativeListing(text string, _ CommandDetection) RenderResult {
	lines, ok := splitStrictListingLines(text)
	if !ok {
		return noRender(text)
	}
	headerMatch := reFoundFilesHeader.FindStringSubmatch(lines[0])
	paths := lines
	if headerMatch != nil {
		paths = lines[1:]
		declared, err := strconv.Atoi(headerMatch[1])
		if err != nil || declared != len(paths) {
			return noRender(text)
		}
	}
	grouped, ok := renderPathListLines(paths, true)
	if !ok {
		return noRender(text)
	}
	if headerMatch != nil {
		grouped = append([]string{lines[0]}, grouped...)
	}
	return finishListingRender(text, grouped, "path-list")
}

func finishListingRender(orig string, lines []string, renderer string) RenderResult {
	out := strings.Join(lines, "\n")
	if strings.HasSuffix(orig, "\n") {
		out += "\n"
	}
	if out == orig {
		return noRender(orig)
	}
	return RenderResult{Text: out, Changed: true, Renderer: renderer}
}

func splitStrictListingLines(text string) ([]string, bool) {
	parts := strings.Split(text, "\n")
	last := parts[len(parts)-1]
	parts = parts[:len(parts)-1]
	crCount := 0
	for _, line := range parts {
		if strings.HasSuffix(line, "\r") {
			crCount++
		}
	}
	if (crCount != 0 && crCount != len(parts)) || strings.HasSuffix(last, "\r") {
		return nil, false
	}
	lines := make([]string, 0, len(parts)+1)
	for _, line := range parts {
		if crCount > 0 {
			lines = append(lines, line[:len(line)-1])
		} else {
			lines = append(lines, line)
		}
	}
	if last != "" {
		lines = append(lines, last)
	}
	return lines, len(lines) > 0
}

func listingDialectForCommand(cmd string) string {
	stage, ok := producerPipeStage(cmd)
	if !ok {
		return ""
	}
	tokens := strings.Fields(stage)
	if len(tokens) == 0 {
		return ""
	}
	prog := baseProgramName(tokens[0])
	args := tokens[1:]
	switch prog {
	case "ls":
		hasL := false
		for _, arg := range args {
			if reShortOptionCluster.MatchString(arg) && strings.ContainsRune(arg, 'l') {
				hasL = true
				break
			}
		}
		if !hasL {
			return ""
		}
		style, hasStyle := lsTimeStyle(args)
		if hasStyle && style != "long-iso" {
			return ""
		}
		return "ls"
	case "find":
		for _, arg := range args {
			if _, unsafe := findUnsafeArgs[arg]; unsafe {
				return ""
			}
		}
		return "find"
	case "tree":
		for _, arg := range args {
			if strings.HasPrefix(arg, "--") {
				flag, _, _ := strings.Cut(arg, "=")
				if _, bad := treeUnsupportedLong[flag]; bad {
					return ""
				}
			} else if reTreeUnsupportedShort.MatchString(arg) {
				return ""
			}
		}
		return "tree"
	default:
		return ""
	}
}

func producerPipeStage(cmd string) (string, bool) {
	var stages []string
	var quote byte
	start := 0
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else if ch == '\\' && quote == '"' && i+1 < len(cmd) {
				i++
			}
		} else if ch == '\'' || ch == '"' {
			quote = ch
		} else if ch == '\\' && i+1 < len(cmd) {
			i++
		} else if ch == '|' && i+1 < len(cmd) && cmd[i+1] == '|' {
			i++
		} else if ch == '|' {
			stages = append(stages, cmd[start:i])
			start = i + 1
		}
	}
	stages = append(stages, cmd[start:])
	if len(stages) == 0 {
		return "", false
	}
	for _, later := range stages[1:] {
		toks := strings.Fields(later)
		if len(toks) == 0 {
			return "", false
		}
		if _, ok := passThroughPipeStages[baseProgramName(toks[0])]; !ok {
			return "", false
		}
	}
	return stages[0], true
}

func lsTimeStyle(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		name, val, hasEq := strings.Cut(args[i], "=")
		if !strings.HasPrefix(name, "--time-") || !strings.HasPrefix("--time-style", name) {
			continue
		}
		if hasEq {
			return val, true
		}
		if i+1 < len(args) {
			return args[i+1], true
		}
		return "", true
	}
	return "", false
}

func isPathListingLine(line string) bool {
	if line == "" || len(line) > 4096 || strings.TrimSpace(line) != line {
		return false
	}
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.Contains(line, ": ") {
		return false
	}
	if reSearchMatchShape.MatchString(line) {
		return false
	}
	if strings.ContainsAny(line, `/\`) {
		return true
	}
	return strings.ContainsRune(line, '.') && !strings.ContainsAny(line, " \t")
}

func looksLikeNativeListing(text string) bool {
	first, _, _ := strings.Cut(text, "\n")
	first = stripTrailingCR(first)
	return reFoundFilesHeader.MatchString(first) || isPathListingLine(first)
}

type pathListingGroup struct {
	dir   string
	names []string
}

func renderPathListLines(lines []string, keepOrder bool) ([]string, bool) {
	if len(lines) == 0 {
		return nil, false
	}
	for _, line := range lines {
		if !isPathListingLine(line) {
			return nil, false
		}
	}

	var groups []*pathListingGroup
	byDir := make(map[string]*pathListingGroup)
	for _, p := range lines {
		cut := max(strings.LastIndexByte(p, '/'), strings.LastIndexByte(p, '\\')) + 1
		dir, name := p[:cut], p[cut:]
		if name == "" {
			dir, name = "", p
		}
		var grp *pathListingGroup
		if keepOrder {
			if len(groups) > 0 && groups[len(groups)-1].dir == dir {
				grp = groups[len(groups)-1]
			}
		} else {
			grp = byDir[dir]
		}
		if grp == nil {
			grp = &pathListingGroup{dir: dir}
			groups = append(groups, grp)
			byDir[dir] = grp
		}
		grp.names = append(grp.names, name)
	}

	out := make([]string, 0, len(lines))
	for _, g := range groups {
		if g.dir == "" || len(g.names) < minGroupedListingDir {
			for _, name := range g.names {
				out = append(out, g.dir+name)
			}
			continue
		}
		out = append(out, fmt.Sprintf("%s (%d)", g.dir, len(g.names)))
		for _, name := range g.names {
			out = append(out, "  "+name)
		}
	}
	return out, true
}

type lsEntry struct {
	mode  string
	owner string
	group string
	size  string
	name  string
}

func takeSpaceTokens(line string, from, count int) ([]string, int, bool) {
	toks := make([]string, 0, count)
	pos := from
	for range count {
		for pos < len(line) && line[pos] == ' ' {
			pos++
		}
		start := pos
		for pos < len(line) && line[pos] != ' ' {
			pos++
		}
		if pos == start {
			return nil, 0, false
		}
		toks = append(toks, line[start:pos])
	}
	return toks, pos, true
}

func parseLsLongLine(line string) (lsEntry, bool) {
	head, pos, ok := takeSpaceTokens(line, 0, 5)
	if !ok {
		return lsEntry{}, false
	}
	mode, links, owner, group, size := head[0], head[1], head[2], head[3], head[4]
	if !reLsMode.MatchString(mode) || !reLsCount.MatchString(links) || !reLsSize.MatchString(size) {
		return lsEntry{}, false
	}
	nameStart := -1
	if iso, endPos, ok := takeSpaceTokens(line, pos, 2); ok && reLsISODate.MatchString(iso[0]) && reLsISOTime.MatchString(iso[1]) {
		if endPos < len(line) && line[endPos] == ' ' {
			nameStart = endPos + 1
		}
	} else if classic, endPos, ok := takeSpaceTokens(line, pos, 3); ok &&
		reLsMonth.MatchString(classic[0]) && reLsDay.MatchString(classic[1]) && reLsTimeOrYear.MatchString(classic[2]) {
		if endPos < len(line) && line[endPos] == ' ' {
			nameStart = endPos + 1
		}
	}
	if nameStart < 0 || nameStart >= len(line) {
		return lsEntry{}, false
	}
	return lsEntry{mode: mode, owner: owner, group: group, size: size, name: line[nameStart:]}, true
}

func renderLsLongLines(lines []string) ([]string, bool) {
	hasTotal := reLsTotal.MatchString(lines[0])
	start := 0
	if hasTotal {
		start = 1
	}
	entries := make([]lsEntry, 0, len(lines)-start)
	for _, line := range lines[start:] {
		e, ok := parseLsLongLine(line)
		if !ok {
			return nil, false
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		return nil, false
	}

	firstOwner, firstGroup := entries[0].owner, entries[0].group
	uniform := true
	for _, e := range entries[1:] {
		if e.owner != firstOwner || e.group != firstGroup {
			uniform = false
			break
		}
	}

	var out []string
	if hasTotal {
		out = append(out, lines[0])
	}
	if uniform {
		out = append(out, fmt.Sprintf("owner:group %s:%s", firstOwner, firstGroup))
	}
	for _, e := range entries {
		if uniform {
			out = append(out, fmt.Sprintf("%s %s %s", e.mode, e.size, e.name))
		} else {
			out = append(out, fmt.Sprintf("%s %s:%s %s %s", e.mode, e.owner, e.group, e.size, e.name))
		}
	}
	return out, true
}

type treeNode struct {
	name     string
	children []*treeNode
}

func parseTreeEntryLine(line string) (int, string, bool) {
	runes := []rune(line)
	for at, depth := 0, 0; at+4 <= len(runes); at, depth = at+4, depth+1 {
		unit := strings.ReplaceAll(string(runes[at:at+4]), "\u00a0", " ")
		if _, isConn := treeConnectors[unit]; isConn {
			name := string(runes[at+4:])
			if name != "" && !strings.ContainsRune(name, '/') && strings.TrimLeft(name, " \t") == name {
				return depth, name, true
			}
			return 0, "", false
		}
		if _, isCont := treeContinuations[unit]; !isCont {
			return 0, "", false
		}
	}
	return 0, "", false
}

func parseTreeStructure(lines []string) (*treeNode, string, bool) {
	if len(lines) < 2 || lines[0] == "" {
		return nil, "", false
	}
	root := &treeNode{name: lines[0]}
	chain := []*treeNode{root}
	at := 1
	for ; at < len(lines) && lines[at] != ""; at++ {
		depth, name, ok := parseTreeEntryLine(lines[at])
		if !ok || depth >= len(chain) {
			return nil, "", false
		}
		node := &treeNode{name: name}
		chain[depth].children = append(chain[depth].children, node)
		chain = append(chain[:depth+1], node)
	}
	entries := at - 1
	if entries <= 0 {
		return nil, "", false
	}

	rest := lines[at:]
	footer := ""
	if len(rest) > 0 {
		if len(rest) != 2 || rest[0] != "" {
			return nil, "", false
		}
		m := reTreeFooter.FindStringSubmatch(rest[1])
		if m == nil {
			return nil, "", false
		}
		dirs, _ := strconv.Atoi(m[1])
		files := 0
		if m[2] != "" {
			files, _ = strconv.Atoi(m[2])
		}
		if entries != dirs+files {
			return nil, "", false
		}
		footer = rest[1]
	}
	return root, footer, true
}

func renderTreeLines(lines []string) ([]string, bool) {
	root, footer, ok := parseTreeStructure(lines)
	if !ok {
		return nil, false
	}
	out := []string{root.name}
	var walk func(n *treeNode, depth int)
	walk = func(n *treeNode, depth int) {
		for _, child := range n.children {
			suffix := ""
			if len(child.children) > 0 {
				suffix = "/"
			}
			out = append(out, strings.Repeat("  ", depth)+child.name+suffix)
			walk(child, depth+1)
		}
	}
	walk(root, 1)
	if footer != "" {
		out = append(out, footer)
	}
	return out, true
}

func hasTreeSignature(text string) bool {
	firstEnd := strings.IndexByte(text, '\n')
	if firstEnd < 0 || firstEnd+1 >= len(text) {
		return false
	}
	secondRunes := []rune(text[firstEnd+1:])
	if len(secondRunes) < 4 {
		return false
	}
	head := strings.ReplaceAll(string(secondRunes[:4]), "\u00a0", " ")
	if _, ok := treeConnectors[head]; !ok {
		return false
	}
	lines, ok := splitStrictListingLines(text)
	if !ok {
		return false
	}
	_, footer, ok := parseTreeStructure(lines)
	return ok && footer != ""
}

// ---------------------------------------------------------------------------
// 8. JSON Output (Valid JSON whitespace compaction preserving exact lexemes)
// ---------------------------------------------------------------------------

// RenderJsonOutput validates JSON and strips only structural whitespace outside strings,
// preserving exact key order, duplicate keys, number lexemes, and escapes.
func RenderJsonOutput(text string, _ CommandDetection) RenderResult {
	if !json.Valid([]byte(text)) {
		return noRender(text)
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		b := text[i]
		if b == '"' {
			start := i
			i++
			for i < len(text) {
				if text[i] == '"' {
					i++
					break
				}
				if text[i] == '\\' {
					i += 2
				} else {
					i++
				}
			}
			out.WriteString(text[start:min(i, len(text))])
			continue
		}
		if b == ' ' || b == '\n' || b == '\r' || b == '\t' {
			i++
			continue
		}
		out.WriteByte(b)
		i++
	}
	compact := out.String()
	if len(compact) >= len(text) {
		return noRender(text)
	}
	return RenderResult{Text: compact, Changed: true, Renderer: "json-compact"}
}

func jsonCommandType(cmd string) string {
	if reJQCommand.MatchString(cmd) || (reCatCommand.MatchString(cmd) && reJSONFileExt.MatchString(cmd[4:])) {
		return "json-output"
	}
	if !reAWSCommand.MatchString(cmd) {
		return ""
	}
	if m := reAWSOutputFlag.FindStringSubmatch(cmd); m != nil {
		fmtVal := strings.Trim(m[1], `"'`)
		if !strings.EqualFold(fmtVal, "json") {
			return ""
		}
	}
	return "aws"
}

func startsLikeJSONContainer(text string) bool {
	trimmed := strings.TrimLeft(text, " \t\r\n")
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')
}

// ---------------------------------------------------------------------------
// 9. Repeated Logs (100% English marker, zero lookahead, preserves errors)
// ---------------------------------------------------------------------------

// RenderRepeatedLogs collapses consecutive runs of routine log records (TRACE/DEBUG/INFO/NOTICE)
// into `<firstLine>\n[rtk: N repeated lines omitted]` while strictly preserving diagnostic
// levels, severity lines, result lines, and multi-line records.
func RenderRepeatedLogs(text string, _ CommandDetection) RenderResult {
	hasTrailingNewline := strings.HasSuffix(text, "\n")
	body := text
	if hasTrailingNewline {
		body = text[:len(text)-1]
	}
	lines := strings.Split(body, "\n")
	for _, line := range lines {
		if reRepeatedLogsMarker.MatchString(stripTrailingCR(line)) {
			return noRender(text)
		}
	}

	out := make([]string, 0, len(lines))
	changed := false
	for i := 0; i < len(lines); {
		line := lines[i]
		key, ok := routineLogCompareKey(line)
		if !ok {
			out = append(out, line)
			i++
			continue
		}
		run := 1
		for i+run < len(lines) {
			nextKey, nextOK := routineLogCompareKey(lines[i+run])
			if !nextOK || nextKey != key {
				break
			}
			run++
		}
		// If the final record in the run owns a continuation line, leave it outside the run.
		after := i + run
		if after < len(lines) && logRecordLevel(lines[after]) == "" {
			run--
		}
		if run < repeatedLogsMinRun {
			out = append(out, line)
			i++
			continue
		}
		out = append(out, line, fmt.Sprintf("[rtk: %d repeated lines omitted]", run-1))
		changed = true
		i += run
	}
	if !changed {
		return noRender(text)
	}
	rendered := strings.Join(out, "\n")
	if hasTrailingNewline {
		rendered += "\n"
	}
	return RenderResult{Text: rendered, Changed: true, Renderer: "repeated-logs"}
}

func logRecordLevel(line string) string {
	rest := stripTrailingCR(line)
	if loc := reComposePrefix.FindStringIndex(rest); loc != nil {
		rest = rest[loc[1]:]
	}
	if loc := reLogTimestamp.FindStringIndex(rest); loc != nil {
		rest = rest[loc[1]:]
	}
	m := reLogLevel.FindStringSubmatch(rest)
	if m == nil {
		return ""
	}
	return strings.ToUpper(m[1])
}

// routineLogCompareKey returns a timestamp-normalized key when line is a collapsible routine
// log line (TRACE/DEBUG/INFO/NOTICE with neither severity words nor result markers).
func routineLogCompareKey(line string) (string, bool) {
	rest := stripTrailingCR(line)
	compose := ""
	if loc := reComposePrefix.FindStringIndex(rest); loc != nil {
		compose = rest[:loc[1]]
		rest = rest[loc[1]:]
	}
	if loc := reLogTimestamp.FindStringIndex(rest); loc != nil {
		rest = rest[loc[1]:]
	}
	m := reLogLevel.FindStringSubmatch(rest)
	if m == nil {
		return "", false
	}
	lvl := strings.ToUpper(m[1])
	if _, routine := routineLogLevels[lvl]; !routine {
		return "", false
	}
	if SeverityPattern.MatchString(line) || reLogResultWord.MatchString(line) {
		return "", false
	}
	return compose + rest, true
}

// ---------------------------------------------------------------------------
// 10. Search Matches (rg / grep / native Grep grouped by file path)
// ---------------------------------------------------------------------------

// RenderSearchMatches groups `path:line:text` search output by file path with capped samples.
func RenderSearchMatches(text string, det CommandDetection) RenderResult {
	if numbered, known := searchCommandNumbersLines(det.Command); known && !numbered {
		return noRender(text)
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	from, to := 0, len(lines)
	header, footer := "", ""
	if to > 0 && reSearchEnvHeader.MatchString(stripTrailingCR(lines[0])) {
		header = stripTrailingCR(lines[0])
		from = 1
	}
	if to > from && reSearchEnvFooter.MatchString(stripTrailingCR(lines[to-1])) {
		footer = stripTrailingCR(lines[to-1])
		to--
		if to > from && stripTrailingCR(lines[to-1]) == "" {
			to--
		}
	}

	type searchGroup struct {
		total   int
		samples []string
	}
	var fileOrder []string
	groups := make(map[string]*searchGroup)
	total := 0
	for i := from; i < to; i++ {
		filePath, rest, ok := parseSearchMatchLine(lines[i])
		if !ok {
			return noRender(text)
		}
		g := groups[filePath]
		if g == nil {
			g = &searchGroup{}
			groups[filePath] = g
			fileOrder = append(fileOrder, filePath)
		}
		g.total++
		total++
		if len(g.samples) < searchSamplesPerFile {
			g.samples = append(g.samples, rest)
		}
	}
	if total == 0 {
		return noRender(text)
	}

	var out []string
	if header != "" {
		out = append(out, header)
	} else {
		out = append(out, fmt.Sprintf("%d matches in %d files", total, len(fileOrder)))
	}
	for _, filePath := range fileOrder {
		g := groups[filePath]
		out = append(out, fmt.Sprintf("%s (%d)", filePath, g.total))
		for _, sample := range g.samples {
			out = append(out, "  "+sample)
		}
		if omitted := g.total - len(g.samples); omitted > 0 {
			out = append(out, fmt.Sprintf("  (+%d omitted)", omitted))
		}
	}
	if footer != "" {
		out = append(out, footer)
	}

	rendered := strings.Join(out, "\n")
	if rendered == text {
		return noRender(text)
	}
	return RenderResult{Text: rendered, Changed: true, Renderer: "search-matches"}
}

func parseSearchMatchLine(raw string) (string, string, bool) {
	line := stripTrailingCR(raw)
	first := strings.IndexByte(line, ':')
	if first <= 0 {
		return "", "", false
	}
	i := first + 1
	limit := min(len(line), first+11)
	for i < limit && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	digits := i - first - 1
	if digits < 1 || digits > 9 || i >= len(line) || line[i] != ':' {
		return "", "", false
	}
	return line[:first], line[first+1:], true
}

func startsLikeSearchMatches(text string) bool {
	first, rest, hasSecond := strings.Cut(text, "\n")
	if _, _, ok := parseSearchMatchLine(first); ok {
		return true
	}
	if !hasSecond || !reSearchEnvHeader.MatchString(stripTrailingCR(first)) {
		return false
	}
	second, _, _ := strings.Cut(rest, "\n")
	_, _, ok := parseSearchMatchLine(second)
	return ok
}

func searchCommandNumbersLines(cmd string) (numbered bool, known bool) {
	tokens := strings.Fields(cmd)
	if len(tokens) == 0 {
		return false, false
	}
	prog := strings.ToLower(baseProgramName(tokens[0]))
	var valOpts string
	switch prog {
	case "rg":
		valOpts = "efgmABCjMrtTEd"
	case "grep", "egrep", "fgrep":
		valOpts = "efmABCdD"
	default:
		return false, false
	}
	numbered = false
	for _, tok := range tokens[1:] {
		if tok == "--" || tok == "|" || tok == "||" || tok == "&&" || tok == ";" || tok == "&" {
			break
		}
		if strings.HasPrefix(tok, "--") {
			name, _, _ := strings.Cut(tok, "=")
			if name == "--line-number" || name == "--vimgrep" {
				numbered = true
			} else if name == "--no-line-number" {
				numbered = false
			}
		} else if reShortFlagPrefix.MatchString(tok) {
			for i := 1; i < len(tok); i++ {
				ch := tok[i]
				if ch == 'n' {
					numbered = true
				} else if ch == 'N' {
					numbered = false
				} else if strings.IndexByte(valOpts, ch) >= 0 {
					break
				}
			}
		}
	}
	return numbered, true
}

// ---------------------------------------------------------------------------
// 11. Structured Table (JSON array >= 2 homogeneous objects -> compact TSV)
// ---------------------------------------------------------------------------

// RenderStructuredTable converts homogeneous JSON object arrays (>= 2 items) into compact TSV.
func RenderStructuredTable(text string, _ CommandDetection) RenderResult {
	items, ok := decodeJSONArray(strings.TrimSpace(text))
	if !ok || len(items) < 2 {
		return noRender(text)
	}

	objects := make([]map[string]any, 0, len(items))
	for _, item := range items {
		obj, isObj := item.(map[string]any)
		if !isObj || obj == nil {
			return noRender(text)
		}
		objects = append(objects, obj)
	}

	keyCount := make(map[string]int)
	for _, obj := range objects {
		for k, v := range obj {
			switch v.(type) {
			case map[string]any, []any:
				continue
			default:
				keyCount[k]++
			}
		}
	}
	if len(keyCount) == 0 {
		return noRender(text)
	}

	threshold := len(objects) / 2
	var candidates []string
	for k, count := range keyCount {
		if count >= threshold {
			candidates = append(candidates, k)
		}
	}

	var columns []string
	chosen := make(map[string]bool)
	for _, pk := range structuredPriorityKeys {
		if slices.Contains(candidates, pk) {
			columns = append(columns, pk)
			chosen[pk] = true
		}
	}

	var rest []string
	for _, k := range candidates {
		if !chosen[k] {
			rest = append(rest, k)
		}
	}
	sort.Slice(rest, func(i, j int) bool {
		if keyCount[rest[i]] != keyCount[rest[j]] {
			return keyCount[rest[i]] > keyCount[rest[j]]
		}
		return rest[i] < rest[j]
	})
	columns = append(columns, rest...)
	if len(columns) == 0 {
		return noRender(text)
	}
	if len(columns) > structuredTableMaxCols {
		columns = columns[:structuredTableMaxCols]
	}

	rowLimit := min(len(objects), structuredTableMaxRows)
	lines := make([]string, 0, rowLimit+2)
	lines = append(lines, strings.Join(columns, "\t"))
	for i := 0; i < rowLimit; i++ {
		vals := make([]string, len(columns))
		for c, col := range columns {
			vals[c] = formatScalarCell(objects[i][col])
		}
		lines = append(lines, strings.Join(vals, "\t"))
	}
	if len(objects) > structuredTableMaxRows {
		lines = append(lines, fmt.Sprintf("... (+%d more)", len(objects)-structuredTableMaxRows))
	}

	out := strings.Join(lines, "\n")
	if out == text {
		return noRender(text)
	}
	return RenderResult{Text: out, Changed: true, Renderer: "structured-table"}
}

func decodeJSONArray(trimmed string) ([]any, bool) {
	if arr, ok := unmarshalArrayUseNumber([]byte(trimmed)); ok {
		return arr, true
	}
	start := strings.IndexByte(trimmed, '[')
	end := strings.LastIndexByte(trimmed, ']')
	if start != -1 && end > start {
		return unmarshalArrayUseNumber([]byte(trimmed[start : end+1]))
	}
	return nil, false
}

func unmarshalArrayUseNumber(raw []byte) ([]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var arr []any
	if err := dec.Decode(&arr); err != nil || arr == nil {
		return nil, false
	}
	return arr, true
}

func formatScalarCell(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.ReplaceAll(strings.ReplaceAll(val, "\t", " "), "\n", " ")
	case json.Number:
		return val.String()
	case bool:
		return strconv.FormatBool(val)
	default:
		return fmt.Sprint(val)
	}
}

// ---------------------------------------------------------------------------
// 12. Terraform / OpenTofu Plan
// ---------------------------------------------------------------------------

// RenderTerraformPlan extracts `Plan: +N ~M -K` and `# <addr> will be <verb>` resource lines.
func RenderTerraformPlan(text string, _ CommandDetection) RenderResult {
	if reTerraformNoChanges.MatchString(text) {
		return noRender(text)
	}
	m := reTerraformPlanLine.FindStringSubmatch(text)
	if m == nil {
		return noRender(text)
	}

	out := []string{fmt.Sprintf("Plan: +%s ~%s -%s", m[1], m[2], m[3])}
	for _, line := range splitLinesCRLF(text) {
		if rm := reTerraformResLine.FindStringSubmatch(line); rm != nil {
			out = append(out, fmt.Sprintf("  # %s will be %s", rm[1], strings.TrimSpace(rm[2])))
		}
	}
	rendered := strings.Join(out, "\n")
	if rendered == text {
		return noRender(text)
	}
	return RenderResult{Text: rendered, Changed: true, Renderer: "terraform-plan"}
}

// ---------------------------------------------------------------------------
// 13. Test Green & Strict Test Summary (pytest/jest/vitest/go test/cargo test)
// ---------------------------------------------------------------------------

// HasTestFailureSignal strictly guards test renderers against collapsing any failing output.
func HasTestFailureSignal(stripped string) bool {
	if reTestFailWord.MatchString(stripped) {
		return true
	}
	if strings.Contains(stripped, "✖") || strings.Contains(stripped, "✘") {
		return true
	}
	if strings.Contains(stripped, "Error") ||
		strings.Contains(stripped, "Traceback") ||
		strings.Contains(stripped, "AssertionError") ||
		strings.Contains(stripped, "panic:") ||
		strings.Contains(stripped, "panicked at") {
		return true
	}
	for _, m := range reTestFailedCountPre.FindAllStringSubmatch(stripped, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return true
		}
	}
	for _, m := range reTestFailedCountPost.FindAllStringSubmatch(stripped, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return true
		}
	}
	for _, m := range reTestErrorsCountPre.FindAllStringSubmatch(stripped, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return true
		}
	}
	return false
}

// RenderTestGreen collapses all-green test output (pytest, jest, vitest, go test, cargo test,
// eslint) to a concise summary line. Any failure signal immediately forces a no-op.
func RenderTestGreen(text string, det CommandDetection) RenderResult {
	stripped := reRtkANSI.ReplaceAllString(text, "")
	if HasTestFailureSignal(stripped) {
		return noRender(text)
	}

	lines := splitLinesCRLF(stripped)
	summary := extractGreenTestSummary(lines, det.Type)
	if summary == "" || summary == text {
		return noRender(text)
	}
	return RenderResult{Text: summary, Changed: true, Renderer: "test-green"}
}

func extractGreenTestSummary(lines []string, detType string) string {
	// 1. pytest: === N passed in X.Xs ===
	for _, l := range lines {
		if reTestPytestSummary.MatchString(l) {
			return strings.TrimSpace(l)
		}
	}
	// 2. jest / vitest: Tests: N passed, N total
	for _, l := range lines {
		if reTestJestSummary.MatchString(l) {
			return strings.TrimSpace(l)
		}
	}
	// 3. vitest summary line: "Tests  N passed (N)" or "N tests passed"
	for _, l := range lines {
		if reTestVitestSummary.MatchString(l) {
			return strings.TrimSpace(l)
		}
	}
	// 4. go test: verbose === RUN / --- PASS collapsed to `ok <pkg>` summary lines.
	var goOK []string
	hasGoProgress := false
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if reTestGoProgress.MatchString(trimmed) {
			hasGoProgress = true
		}
		if reTestGoOKLine.MatchString(trimmed) {
			goOK = append(goOK, trimmed)
		}
	}
	if len(goOK) > 0 && (hasGoProgress || len(lines) > len(goOK)+1) {
		if len(goOK) <= 3 {
			return strings.Join(goOK, "\n")
		}
		return fmt.Sprintf("go test: ok (%d packages passed)", len(goOK))
	}
	// 5. cargo test: test result: ok. N passed; 0 failed...
	var cargoOK []string
	hasCargoProgress := false
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if reTestCargoProgress.MatchString(trimmed) {
			hasCargoProgress = true
		}
		if reTestCargoSummary.MatchString(trimmed) {
			cargoOK = append(cargoOK, trimmed)
		}
	}
	if len(cargoOK) > 0 && (hasCargoProgress || len(lines) > len(cargoOK)+1) {
		return strings.Join(cargoOK, "\n")
	}
	// 6. eslint clean output
	if detType == "build-eslint" && strings.TrimSpace(strings.Join(lines, "\n")) == "" {
		return "ESLint: 0 problems found"
	}
	return ""
}

// RenderTestSummary strictly validates an entire Vitest, Jest, or pytest passing transcript
// before replacing verbose progress lines with `[N progress lines omitted]` + runner summary.
func RenderTestSummary(text string, det CommandDetection) RenderResult {
	var runner string
	switch det.Type {
	case "test-vitest":
		runner = "vitest"
	case "test-jest":
		runner = "jest"
	case "test-pytest":
		runner = "pytest"
	default:
		return noRender(text)
	}
	lines, ok := classifiableTestLines(text)
	if !ok {
		return noRender(text)
	}
	var kept []string
	var omitted int
	switch runner {
	case "vitest":
		kept, omitted, ok = parseStrictVitest(lines)
	case "jest":
		kept, omitted, ok = parseStrictJest(lines)
	case "pytest":
		kept, omitted, ok = parseStrictPytest(lines)
	}
	if !ok || omitted == 0 {
		return noRender(text)
	}
	if HasTestFailureSignal(strings.Join(kept, "\n")) {
		return noRender(text)
	}
	note := fmt.Sprintf("[%d progress lines omitted]", omitted)
	out := strings.Join(append([]string{note}, kept...), "\n")
	return RenderResult{Text: out, Changed: true, Renderer: "test-summary"}
}

func classifiableTestLines(text string) ([]string, bool) {
	bare := reANSIOsc.ReplaceAllString(text, "")
	redraw := false
	bare = reANSICsi.ReplaceAllStringFunc(bare, func(seq string) string {
		if !strings.HasSuffix(seq, "m") {
			redraw = true
		}
		return ""
	})
	if redraw || strings.ContainsRune(bare, '\x1b') {
		return nil, false
	}
	raw := strings.Split(bare, "\n")
	out := make([]string, len(raw))
	for i, l := range raw {
		l = stripTrailingCR(l)
		if strings.ContainsRune(l, '\r') {
			return nil, false
		}
		out[i] = l
	}
	return out, true
}

func parseTestCounts(segment string) (map[string]int, int, bool, bool) {
	body := strings.TrimSpace(segment)
	hasParenTotal := false
	parenTotal := 0
	if strings.HasSuffix(body, ")") {
		open := strings.LastIndexByte(body, '(')
		if open < 0 {
			return nil, 0, false, false
		}
		inner := body[open+1 : len(body)-1]
		if !reDigits1to9.MatchString(inner) {
			return nil, 0, false, false
		}
		parenTotal, _ = strconv.Atoi(inner)
		hasParenTotal = true
		body = strings.TrimRight(body[:open], " \t")
	}
	counts := make(map[string]int)
	for _, part := range strings.FieldsFunc(body, func(r rune) bool { return r == '|' || r == ',' }) {
		m := reCountPart.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			return nil, 0, false, false
		}
		if _, valid := testCountLabels[m[2]]; !valid {
			return nil, 0, false, false
		}
		if _, dup := counts[m[2]]; dup {
			return nil, 0, false, false
		}
		counts[m[2]], _ = strconv.Atoi(m[1])
	}
	if counts["failed"] > 0 || counts["errors"] > 0 || counts["error"] > 0 {
		return nil, 0, false, false
	}
	if hasParenTotal {
		return counts, parenTotal, true, true
	}
	if tot, ok := counts["total"]; ok {
		return counts, tot, true, true
	}
	return counts, 0, false, true
}

func parseTestTotals(val string) (map[string]int, bool) {
	counts, total, hasTotal, ok := parseTestCounts(val)
	if !ok || !hasTotal {
		return nil, false
	}
	sum := counts["passed"] + counts["failed"] + counts["skipped"] + counts["todo"] + counts["pending"]
	return counts, sum == total
}

func validTestSnapshots(val string) bool {
	counts, total, hasTotal, ok := parseTestCounts(val)
	if !ok {
		return false
	}
	if !hasTotal {
		return true
	}
	sum := counts["passed"] + counts["failed"] + counts["skipped"] + counts["written"] + counts["updated"]
	return sum == total
}

func scanTestLines(lines []string, classify func(string) string) (pass, meta, summary []string, ok bool) {
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		kind := classify(line)
		if kind == "" {
			return nil, nil, nil, false
		}
		if len(summary) > 0 && kind != "summary" {
			return nil, nil, nil, false
		}
		switch kind {
		case "pass":
			pass = append(pass, line)
		case "meta":
			meta = append(meta, line)
		case "summary":
			summary = append(summary, line)
		}
	}
	return pass, meta, summary, true
}

func buildTestSummaryMap(summary []string, keyed *regexp.Regexp) (map[string]string, bool) {
	m := make(map[string]string)
	for _, line := range summary {
		sub := keyed.FindStringSubmatch(line)
		if sub == nil {
			continue
		}
		if _, dup := m[sub[1]]; dup {
			return nil, false
		}
		m[sub[1]] = sub[2]
	}
	return m, true
}

func parseStrictVitest(lines []string) ([]string, int, bool) {
	pass, meta, summary, ok := scanTestLines(lines, func(line string) string {
		if reVitestRun.MatchString(line) {
			return "meta"
		}
		if reVitestPassLine.MatchString(line) {
			return "pass"
		}
		if reVitestSummary.MatchString(line) {
			return "summary"
		}
		return ""
	})
	if !ok {
		return nil, 0, false
	}
	vals, ok := buildTestSummaryMap(summary, reVitestSummary)
	if !ok || vals["Duration"] == "" {
		return nil, 0, false
	}
	files, okF := parseTestTotals(vals["Test Files"])
	tests, okT := parseTestTotals(vals["Tests"])
	if !okF || !okT || tests["passed"] < 1 {
		return nil, 0, false
	}
	if snap, has := vals["Snapshots"]; has && !validTestSnapshots(snap) {
		return nil, 0, false
	}
	done, skipped := 0, 0
	for _, line := range pass {
		cut := strings.LastIndex(line, " (")
		if cut < 0 {
			continue
		}
		tail := line[cut+1:]
		if !reVitestFileTail.MatchString(tail) {
			if reVitestFileTailStart.MatchString(tail) || reVitestFailedTail.MatchString(tail) {
				return nil, 0, false
			}
			continue
		}
		if strings.HasPrefix(line, "↓") {
			skipped++
		} else {
			done++
		}
	}
	if done+skipped > 0 && (done != files["passed"] || skipped != files["skipped"]) {
		return nil, 0, false
	}
	return summary, len(pass) + len(meta), true
}

func parseStrictJest(lines []string) ([]string, int, bool) {
	pass, meta, summary, ok := scanTestLines(lines, func(line string) string {
		if reJestPassLine.MatchString(line) {
			return "pass"
		}
		if reJestSummary.MatchString(line) || reJestRanAll.MatchString(line) {
			return "summary"
		}
		return ""
	})
	if !ok {
		return nil, 0, false
	}
	vals, ok := buildTestSummaryMap(summary, reJestSummary)
	if !ok || vals["Time"] == "" {
		return nil, 0, false
	}
	suites, okS := parseTestTotals(vals["Test Suites"])
	tests, okT := parseTestTotals(vals["Tests"])
	if !okS || !okT || tests["passed"] < 1 {
		return nil, 0, false
	}
	if snap, has := vals["Snapshots"]; has && !validTestSnapshots(snap) {
		return nil, 0, false
	}
	passLines := 0
	for _, line := range pass {
		if strings.HasPrefix(line, "PASS") {
			passLines++
		}
	}
	if passLines != 0 && passLines != suites["passed"] {
		return nil, 0, false
	}
	return summary, len(pass) + len(meta), true
}

func pytestProgressMarks(line string) (string, bool) {
	body := line
	if strings.HasSuffix(body, "]") {
		open := strings.LastIndexByte(body, '[')
		if open < 0 || !rePytestPct.MatchString(strings.TrimSpace(body[open+1:len(body)-1])) {
			return "", false
		}
		body = strings.TrimRight(body[:open], " \t")
	}
	cut := strings.LastIndexByte(body, ' ')
	marks := body[cut+1:]
	name := ""
	if cut >= 0 {
		name = strings.TrimRight(body[:cut], " \t")
	}
	if !rePytestMarks.MatchString(marks) || len(name) > 1024 || strings.ContainsAny(name, " \t") {
		return "", false
	}
	return marks, true
}

func pytestFinalCounts(line string) (map[string]int, bool) {
	trimmed := strings.TrimSpace(strings.Trim(line, "="))
	m := rePytestFinal.FindStringSubmatch(trimmed)
	if m == nil {
		return nil, false
	}
	counts, _, _, ok := parseTestCounts(m[1])
	if !ok || counts["passed"] < 1 {
		return nil, false
	}
	return counts, true
}

func parseStrictPytest(lines []string) ([]string, int, bool) {
	pass, meta, summary, ok := scanTestLines(lines, func(line string) string {
		if rePytestMeta.MatchString(line) || rePytestCollected.MatchString(line) {
			return "meta"
		}
		if _, isMarks := pytestProgressMarks(line); isMarks || rePytestVerbose.MatchString(line) {
			return "pass"
		}
		if _, isFinal := pytestFinalCounts(line); isFinal {
			return "summary"
		}
		return ""
	})
	if !ok || len(summary) != 1 {
		return nil, 0, false
	}
	counts, ok := pytestFinalCounts(summary[0])
	if !ok {
		return nil, 0, false
	}

	tallies := make(map[string]int)
	tallied := 0
	for _, line := range pass {
		if marks, ok := pytestProgressMarks(line); ok {
			for i := 0; i < len(marks); i++ {
				switch marks[i] {
				case '.':
					tallies["passed"]++
				case 's':
					tallies["skipped"]++
				case 'x':
					tallies["xfailed"]++
				case 'X':
					tallies["xpassed"]++
				}
				tallied++
			}
		} else if m := rePytestVerbose.FindStringSubmatch(line); m != nil {
			switch m[1] {
			case "PASSED":
				tallies["passed"]++
			case "SKIPPED":
				tallies["skipped"]++
			case "XFAIL":
				tallies["xfailed"]++
			case "XPASS":
				tallies["xpassed"]++
			}
			tallied++
		}
	}
	if tallied > 0 {
		for _, k := range []string{"passed", "skipped", "xfailed", "xpassed"} {
			if tallies[k] != counts[k] {
				return nil, 0, false
			}
		}
	}

	var collected []string
	for _, m := range meta {
		if strings.HasPrefix(m, "collected") {
			collected = append(collected, m)
		}
	}
	outcomes := counts["passed"] + counts["failed"] + counts["skipped"] + counts["xfailed"] + counts["xpassed"]
	for _, colLine := range collected {
		tm := rePytestColTotal.FindStringSubmatch(colLine)
		if tm == nil {
			return nil, 0, false
		}
		total, _ := strconv.Atoi(tm[1])
		deselected := counts["deselected"]
		if dm := rePytestColDeselected.FindStringSubmatch(colLine); dm != nil {
			inLine, _ := strconv.Atoi(dm[1])
			if counts["deselected"] > 0 && counts["deselected"] != inLine {
				return nil, 0, false
			}
			deselected = inLine
		}
		if sm := rePytestColSelected.FindStringSubmatch(colLine); sm != nil {
			sel, _ := strconv.Atoi(sm[1])
			if sel != total-deselected {
				return nil, 0, false
			}
		}
		if outcomes != total-deselected {
			return nil, 0, false
		}
	}

	kept := append(collected, summary[0])
	omitted := len(pass) + len(meta) - len(collected)
	return kept, omitted, true
}

// ---------------------------------------------------------------------------
// Structural & Semantic Dispatcher
// ---------------------------------------------------------------------------

func isDockerLogsCommand(cmd string) bool {
	tokens := strings.Fields(cmd)
	if len(tokens) < 2 || !strings.EqualFold(tokens[0], "docker") {
		return false
	}
	if strings.EqualFold(tokens[1], "logs") {
		return true
	}
	if !strings.EqualFold(tokens[1], "compose") {
		return false
	}
	at := 2
	for at < len(tokens) && strings.HasPrefix(tokens[at], "-") {
		if _, takesVal := composeValueOptions[tokens[at]]; takesVal {
			at += 2
		} else {
			at++
		}
	}
	return at < len(tokens) && strings.EqualFold(tokens[at], "logs")
}

func listingRouteAliases(dialect string) []string {
	switch dialect {
	case "ls":
		return []string{"file-listing", "ls-long"}
	case "find":
		return []string{"file-listing", "find-paths"}
	case "tree":
		return []string{"file-listing", "tree"}
	default:
		return []string{"file-listing"}
	}
}

func selectStructuralRoute(text string, opts RtkTextOptions, full bool) *structuralRoute {
	if opts.SkipFilters {
		name := strings.ToLower(strings.TrimSpace(opts.ToolName))
		if name == "grep" {
			if !full || startsLikeSearchMatches(text) {
				return &structuralRoute{
					routeType: "shell-grep",
					aliases:   []string{"search-matches"},
					render:    RenderSearchMatches,
				}
			}
			return nil
		}
		if _, isListing := nativeListingToolNames[name]; isListing {
			if !full || looksLikeNativeListing(text) {
				return &structuralRoute{
					routeType: "native-listing",
					aliases:   []string{"file-listing", "path-list"},
					render:    RenderNativeListing,
				}
			}
		}
		return nil
	}

	cmd := SplitCompositeCommand(strings.TrimSpace(opts.Command))
	if cmd != "" {
		if isDockerLogsCommand(cmd) {
			return &structuralRoute{
				routeType: "docker-logs",
				aliases:   []string{"repeated-logs"},
				command:   cmd,
				render:    RenderRepeatedLogs,
			}
		}
		if reDiffCommand.MatchString(cmd) {
			if !full || reDiffFileHeader.MatchString(text) {
				return &structuralRoute{
					routeType: "git-diff",
					aliases:   []string{"unified-diff"},
					command:   cmd,
					render:    RenderUnifiedDiff,
				}
			}
			return nil
		}
		if reSearchCommand.MatchString(cmd) {
			if !full || startsLikeSearchMatches(text) {
				return &structuralRoute{
					routeType: "shell-grep",
					aliases:   []string{"search-matches"},
					command:   cmd,
					render:    RenderSearchMatches,
				}
			}
			return nil
		}
		if statusKind := gitStatusCommandKind(cmd); statusKind != "" {
			if statusKind == "integral" || !full || startsLikePorcelainV1(text) {
				return &structuralRoute{
					routeType: "git-status",
					aliases:   []string{"git-status"},
					command:   cmd,
					render:    RenderGitStatus,
				}
			}
			return nil
		}
		if tr := selectStructuralTestRoute(text, cmd, full); tr != nil {
			return tr
		}
		if jType := jsonCommandType(cmd); jType != "" && (!full || startsLikeJSONContainer(text)) {
			return &structuralRoute{
				routeType: jType,
				aliases:   []string{"json-output", "json-compact"},
				command:   cmd,
				render:    RenderJsonOutput,
			}
		}
		if dialect := listingDialectForCommand(cmd); dialect != "" {
			return &structuralRoute{
				routeType: "shell-" + dialect,
				aliases:   listingRouteAliases(dialect),
				command:   cmd,
				render:    RenderFileListing,
			}
		}
		return nil
	}

	head := text
	if !full && len(head) > 16 {
		head = head[:16]
	}
	if reDiffStrongStart.MatchString(head) {
		return &structuralRoute{
			routeType: "git-diff",
			aliases:   []string{"unified-diff"},
			render:    RenderUnifiedDiff,
		}
	}
	if full && hasTreeSignature(text) {
		return &structuralRoute{
			routeType: "shell-tree",
			aliases:   listingRouteAliases("tree"),
			render:    RenderFileListing,
		}
	}
	return nil
}

func selectStructuralTestRoute(text, cmd string, full bool) *structuralRoute {
	switch {
	case reTestRunnerVitest.MatchString(cmd):
		return &structuralRoute{routeType: "test-vitest", aliases: []string{"test-summary", "test-green"}, command: cmd, render: RenderTestSummary}
	case reTestRunnerJest.MatchString(cmd):
		return &structuralRoute{routeType: "test-jest", aliases: []string{"test-summary", "test-green"}, command: cmd, render: RenderTestSummary}
	case reTestRunnerPytest.MatchString(cmd):
		return &structuralRoute{routeType: "test-pytest", aliases: []string{"test-summary", "test-green"}, command: cmd, render: RenderTestSummary}
	}
	if !full || !reTestScriptCmd.MatchString(cmd) {
		return nil
	}
	det := DetectCommandType(text, "")
	if det.Confidence >= 0.5 && (det.Type == "test-vitest" || det.Type == "test-jest" || det.Type == "test-pytest") {
		return &structuralRoute{routeType: det.Type, aliases: []string{"test-summary", "test-green"}, command: cmd, render: RenderTestSummary}
	}
	return nil
}

func tryStructuralRender(
	text string,
	cfg RtkConfig,
	opts RtkTextOptions,
	customFilterOwns bool,
) structuralDecision {
	if !cfg.EnableRenderers || !cfg.ApplyToToolResults || !opts.ToolResult {
		return structuralDecision{kind: structuralLegacy}
	}
	if !withinStructuralBudget(text) {
		over := selectStructuralRoute(text, opts, false) != nil
		return structuralDecision{kind: structuralLegacy, overBudget: over}
	}
	route := selectStructuralRoute(text, opts, true)
	if route == nil {
		return structuralDecision{kind: structuralLegacy}
	}
	if !opts.SkipFilters && customFilterOwns {
		return structuralDecision{kind: structuralLegacy}
	}
	routeNames := make([]string, 0, 1+len(route.aliases)+1)
	routeNames = append(routeNames, route.routeType)
	routeNames = append(routeNames, route.aliases...)
	if !rendererAllowed(cfg, routeNames...) {
		return structuralDecision{kind: structuralLegacy}
	}

	// Preserve machine-readable git status formats (-z, porcelain=v2) intact without falling into
	// a destructive legacy filter.
	if route.routeType == "git-status" && gitStatusCommandKind(route.command) == "integral" {
		return structuralDecision{kind: structuralPreserve}
	}

	det := DetectCommandType(text, route.command)
	if strings.HasPrefix(route.routeType, "test-") {
		det.Type = route.routeType
	}
	rendered := route.render(text, det)
	if !rendered.Changed {
		return structuralDecision{kind: structuralLegacy}
	}
	if !rendererAllowed(cfg, append(routeNames, rendered.Renderer)...) {
		return structuralDecision{kind: structuralLegacy}
	}
	if !fitsRtkLimits(rendered.Text, cfg) {
		return structuralDecision{kind: structuralLegacy}
	}
	if tokencount.Estimate(rendered.Text) >= tokencount.Estimate(text) {
		return structuralDecision{kind: structuralLegacy}
	}
	return structuralDecision{
		kind:     structuralRendered,
		text:     rendered.Text,
		renderer: rendered.Renderer,
	}
}

// ApplySemanticRenderer applies opt-in semantic renderers (git-diff, test-green,
// terraform-plan, structured-table, json-output, repeated-logs) respecting cfg.EnableRenderers,
// cfg.Renderers allowlist, and the structural analysis budget.
func ApplySemanticRenderer(text string, det CommandDetection, cfg RtkConfig) RenderResult {
	if !cfg.EnableRenderers || !withinStructuralBudget(text) {
		return noRender(text)
	}

	var candidate RenderResult
	switch det.Type {
	case "git-diff":
		if !rendererAllowed(cfg, det.Type, "git-diff") {
			return noRender(text)
		}
		candidate = RenderGitDiff(text, det)
	case "test-pytest", "test-jest", "test-vitest", "test-go", "test-cargo", "build-eslint":
		if !rendererAllowed(cfg, det.Type, "test-green") {
			return noRender(text)
		}
		candidate = RenderTestGreen(text, det)
	case "terraform-plan", "tofu-plan":
		if !rendererAllowed(cfg, det.Type, "terraform-plan") {
			return noRender(text)
		}
		candidate = RenderTerraformPlan(text, det)
	case "aws", "json-output":
		if rendererAllowed(cfg, det.Type, "structured-table") {
			candidate = RenderStructuredTable(text, det)
		}
		if !candidate.Changed && rendererAllowed(cfg, det.Type, "json-output", "json-compact") {
			candidate = RenderJsonOutput(text, det)
		}
	case "docker-logs":
		if !rendererAllowed(cfg, det.Type, "repeated-logs") {
			return noRender(text)
		}
		candidate = RenderRepeatedLogs(text, det)
	default:
		return noRender(text)
	}

	if !candidate.Changed {
		return noRender(text)
	}
	return candidate
}

func stripTrailingCR(s string) string {
	return strings.TrimSuffix(s, "\r")
}

func baseProgramName(tok string) string {
	if idx := strings.LastIndexByte(tok, '/'); idx != -1 {
		return tok[idx+1:]
	}
	return tok
}
