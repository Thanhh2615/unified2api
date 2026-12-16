package compression

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"unified2api/internal/hub/tokencount"
)

//go:embed rules/*/*.json
var embeddedRuleFS embed.FS

var cavemanCategoryOrder = []string{
	"context",
	"dedup",
	"filler",
	"structural",
	"ultra",
}

var cavemanIntensityRank = map[CavemanIntensity]int{
	CavemanIntensityLite:  0,
	CavemanIntensityFull:  1,
	CavemanIntensityUltra: 2,
}

type cavemanRuleFile struct {
	Language string            `json:"language"`
	Category string            `json:"category"`
	Rules    []cavemanRuleSpec `json:"rules"`
}

type cavemanRuleSpec struct {
	Name             string            `json:"name"`
	Pattern          string            `json:"pattern"`
	Replacement      string            `json:"replacement"`
	ReplacementMap   map[string]string `json:"replacement_map,omitempty"`
	CaseSensitive    bool              `json:"case_sensitive,omitempty"`
	Multiline        bool              `json:"multiline,omitempty"`
	WordBoundary     bool              `json:"word_boundary,omitempty"`
	ExcludePreceding []string          `json:"exclude_preceding,omitempty"`
	Passes           int               `json:"passes,omitempty"`
	Context          string            `json:"context"`
	Category         string            `json:"category,omitempty"`
	MinIntensity     string            `json:"min_intensity"`
	Description      string            `json:"description,omitempty"`
}

type compiledCavemanRule struct {
	language         string
	name             string
	category         string
	context          string
	minIntensity     CavemanIntensity
	description      string
	re               *regexp.Regexp
	replacement      string
	replacementMap   map[string]string
	hasExpandRef     bool
	wordBoundary     bool
	excludePreceding map[string]struct{}
	passes           int
}

type loadedRulePack struct {
	language   string
	categories []string
	rules      []compiledCavemanRule
}

// CavemanRuleMeta describes one compiled Caveman rule exposed to the Admin UI and Studio.
type CavemanRuleMeta struct {
	Language     string   `json:"language"`
	Name         string   `json:"name"`
	Category     string   `json:"category"`
	Context      string   `json:"context"`
	MinIntensity string   `json:"min_intensity"`
	Intensities  []string `json:"intensities"`
	Description  string   `json:"description"`
}

// LanguagePackMeta summarizes one embedded Caveman language pack.
type LanguagePackMeta struct {
	Language   string   `json:"language"`
	Categories []string `json:"categories"`
	RuleCount  int      `json:"rule_count"`
}

// CavemanTextResult captures the single-string compression output and diagnostics for Studio and tests.
type CavemanTextResult struct {
	Text                string   `json:"text"`
	OriginalTokens      int      `json:"original_tokens"`
	CompressedTokens    int      `json:"compressed_tokens"`
	Language            string   `json:"language"`
	RulesApplied        []string `json:"rules_applied,omitempty"`
	ValidationWarnings  []string `json:"validation_warnings,omitempty"`
	ValidationErrors    []string `json:"validation_errors,omitempty"`
	FallbackApplied     bool     `json:"fallback_applied,omitempty"`
	PreservedBlockCount int      `json:"preserved_block_count,omitempty"`
}

var (
	rulePackOnce  sync.Once
	rulePackCache map[string]*loadedRulePack
	rulePackErr   error

	reMultiSpace       = regexp.MustCompile(`[ \t]{2,}`)
	reSpaceBeforePunct = regexp.MustCompile(`[ \t]+([,.;:!?])`)
	reMultiPunct       = regexp.MustCompile(`[.!?]{2,}`)
	reTrailingSpaces   = regexp.MustCompile(`(?m)[ \t]+$`)
	reMultiNewline     = regexp.MustCompile(`\n{3,}`)

	reYAMLKeyHeader  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*:$`)
	reYAMLScalarLine = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*:[ \t]+(?:\S+)$`)
	reJSONKeyLine    = regexp.MustCompile(`^"[^"\r\n]+":[ \t]*`)
	reSQLClauseLine  = regexp.MustCompile(`^(?:SELECT|FROM|WHERE|JOIN|INNER JOIN|LEFT JOIN|RIGHT JOIN|OUTER JOIN|GROUP BY|ORDER BY|HAVING|LIMIT|INSERT INTO|UPDATE|DELETE FROM|CREATE TABLE|ALTER TABLE|DROP TABLE|CREATE INDEX|VALUES|SET|UNION)\b`)
	reSQLMultiWord   = regexp.MustCompile(`(?i)^(?:insert into|delete from|create table|alter table|drop table|group by|order by|inner join|left join|right join|outer join|create index|begin transaction)\b`)
)

func loadEmbeddedRulePacks() (map[string]*loadedRulePack, error) {
	rulePackOnce.Do(func() {
		rulePackCache, rulePackErr = parseEmbeddedRulePacks()
	})
	return rulePackCache, rulePackErr
}

func parseEmbeddedRulePacks() (map[string]*loadedRulePack, error) {
	packs := make(map[string]*loadedRulePack, 2)
	for _, lang := range SupportedCompressionLanguages() {
		pack := &loadedRulePack{
			language: lang,
		}
		for _, category := range cavemanCategoryOrder {
			filePath := path.Join("rules", lang, category+".json")
			raw, err := embeddedRuleFS.ReadFile(filePath)
			if err != nil {
				return nil, fmt.Errorf("read embedded rule pack %s: %w", filePath, err)
			}
			var parsed cavemanRuleFile
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return nil, fmt.Errorf("parse embedded rule pack %s: %w", filePath, err)
			}
			pack.categories = append(pack.categories, category)
			for _, spec := range parsed.Rules {
				compiled, err := compileCavemanRule(lang, category, spec)
				if err != nil {
					return nil, fmt.Errorf("compile rule %s/%s:%s: %w", lang, category, spec.Name, err)
				}
				pack.rules = append(pack.rules, compiled)
			}
		}
		packs[lang] = pack
	}
	return packs, nil
}

func compileCavemanRule(lang, fileCategory string, spec cavemanRuleSpec) (compiledCavemanRule, error) {
	if strings.TrimSpace(spec.Name) == "" {
		return compiledCavemanRule{}, fmt.Errorf("rule name is required")
	}
	if strings.TrimSpace(spec.Pattern) == "" {
		return compiledCavemanRule{}, fmt.Errorf("rule pattern is required")
	}

	flags := ""
	if !spec.CaseSensitive {
		flags += "i"
	}
	if spec.Multiline {
		flags += "m"
	}
	expr := spec.Pattern
	if flags != "" {
		expr = "(?" + flags + ")" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return compiledCavemanRule{}, err
	}

	cat := strings.ToLower(strings.TrimSpace(spec.Category))
	if cat == "" {
		cat = fileCategory
	}
	ctxRole := strings.ToLower(strings.TrimSpace(spec.Context))
	if ctxRole == "" {
		ctxRole = "all"
	}
	minInt := CavemanIntensity(strings.ToLower(strings.TrimSpace(spec.MinIntensity)))
	if _, ok := cavemanIntensityRank[minInt]; !ok {
		minInt = CavemanIntensityLite
	}
	desc := strings.TrimSpace(spec.Description)
	if desc == "" {
		desc = strings.ReplaceAll(spec.Name, "_", " ")
	}
	passes := spec.Passes
	if passes < 1 {
		passes = 1
	}

	var normMap map[string]string
	if len(spec.ReplacementMap) > 0 {
		normMap = make(map[string]string, len(spec.ReplacementMap))
		for k, v := range spec.ReplacementMap {
			normMap[normalizeReplacementKey(k)] = v
		}
	}

	var excl map[string]struct{}
	if len(spec.ExcludePreceding) > 0 {
		excl = make(map[string]struct{}, len(spec.ExcludePreceding))
		for _, w := range spec.ExcludePreceding {
			lw := strings.ToLower(strings.TrimSpace(w))
			if lw != "" {
				excl[lw] = struct{}{}
			}
		}
	}

	return compiledCavemanRule{
		language:         lang,
		name:             spec.Name,
		category:         cat,
		context:          ctxRole,
		minIntensity:     minInt,
		description:      desc,
		re:               re,
		replacement:      spec.Replacement,
		replacementMap:   normMap,
		hasExpandRef:     strings.Contains(spec.Replacement, "$"),
		wordBoundary:     spec.WordBoundary,
		excludePreceding: excl,
		passes:           passes,
	}, nil
}

// ListCavemanRules returns metadata for all compiled rules in lang (or across all packs if lang is empty).
func ListCavemanRules(lang string) []CavemanRuleMeta {
	packs, err := loadEmbeddedRulePacks()
	if err != nil {
		return nil
	}
	normLang := strings.ToLower(strings.TrimSpace(lang))

	var langs []string
	if normLang != "" {
		if _, ok := packs[normLang]; !ok {
			return nil
		}
		langs = []string{normLang}
	} else {
		langs = make([]string, 0, len(packs))
		for l := range packs {
			langs = append(langs, l)
		}
		sort.Strings(langs)
	}

	allLevels := []CavemanIntensity{CavemanIntensityLite, CavemanIntensityFull, CavemanIntensityUltra}
	var out []CavemanRuleMeta
	for _, l := range langs {
		pack := packs[l]
		for _, r := range pack.rules {
			minRank := cavemanIntensityRank[r.minIntensity]
			intensities := make([]string, 0, 3)
			for _, lvl := range allLevels {
				if cavemanIntensityRank[lvl] >= minRank {
					intensities = append(intensities, string(lvl))
				}
			}
			out = append(out, CavemanRuleMeta{
				Language:     r.language,
				Name:         r.name,
				Category:     r.category,
				Context:      r.context,
				MinIntensity: string(r.minIntensity),
				Intensities:  intensities,
				Description:  r.description,
			})
		}
	}
	return out
}

// ListCavemanLanguagePacks returns sorted metadata for every embedded Caveman language pack.
func ListCavemanLanguagePacks() []LanguagePackMeta {
	packs, err := loadEmbeddedRulePacks()
	if err != nil {
		return nil
	}
	langs := make([]string, 0, len(packs))
	for l := range packs {
		langs = append(langs, l)
	}
	sort.Strings(langs)

	out := make([]LanguagePackMeta, 0, len(langs))
	for _, l := range langs {
		p := packs[l]
		out = append(out, LanguagePackMeta{
			Language:   p.language,
			Categories: slices.Clone(p.categories),
			RuleCount:  len(p.rules),
		})
	}
	return out
}

// CavemanEngine implements rule-based EN/VI prompt compression with preservation and rollback guarantees.
type CavemanEngine struct{}

// NewCavemanEngine creates a Caveman compression engine instance.
func NewCavemanEngine() *CavemanEngine {
	return &CavemanEngine{}
}

// ID returns the canonical engine identifier for Caveman.
func (e *CavemanEngine) ID() EngineID {
	return EngineCaveman
}

// Meta returns static registry metadata for Caveman.
func (e *CavemanEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineCaveman,
		Label:         "Caveman",
		StackPriority: 20,
		Levels: []string{
			string(CavemanIntensityLite),
			string(CavemanIntensityFull),
			string(CavemanIntensityUltra),
		},
		Lossy:       true,
		CacheImpact: CacheImpactModerate,
		Description: "Rule-based prompt compressor that strips conversational filler while preserving code, paths, and identifiers.",
	}
}

// Apply runs Caveman prompt compression across eligible prose slots of p while honoring
// LiveStartIndex, cache_control, tool results, PreserveSystemPrompt, and latest-user-turn protection.
func (e *CavemanEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
	if ctx != nil && ctx.Err() != nil {
		return StepStats{}, ctx.Err()
	}
	if p == nil {
		return StepStats{}, nil
	}

	origTokens := p.EstimateTokens()
	stats := StepStats{
		OriginalTokens:   origTokens,
		CompressedTokens: origTokens,
	}

	cfg := resolveEffectiveCavemanConfig(opts)
	allowedRoles := buildAllowedRoleSet(cfg.CompressRoles, opts.PreserveSystemPrompt)
	if len(allowedRoles) == 0 {
		return stats, nil
	}

	var (
		allRules    []string
		allWarnings []string
		allErrors   []string
	)

	processSlot := func(slot *TextSlot) {
		if slot == nil || slot.HasCacheControl || slot.IsToolResult || slot.IsToolError {
			return
		}
		if !allowedRoles[slot.Role] {
			return
		}
		if strings.TrimSpace(slot.Text) == "" {
			return
		}
		res := CompressText(slot.Text, slot.Role, cfg)
		stats.PreservedBlockCount += res.PreservedBlockCount
		if len(res.ValidationWarnings) > 0 {
			allWarnings = append(allWarnings, res.ValidationWarnings...)
		}
		if len(res.ValidationErrors) > 0 {
			allErrors = append(allErrors, res.ValidationErrors...)
		}
		if res.FallbackApplied {
			stats.FallbackApplied = true
			return
		}
		if res.Text != slot.Text {
			slot.Text = res.Text
			allRules = append(allRules, res.RulesApplied...)
		}
	}

	// Top-level system slots (Anthropic system / Responses instructions) are part of the prefix
	// and must not be mutated when LiveStartIndex > 0 or when system prompts are protected.
	if opts.LiveStartIndex <= 0 && allowedRoles["system"] {
		for _, slot := range p.SystemSlots {
			processSlot(slot)
		}
	}

	// Multi-turn latest-user-turn protection: keep the active user prompt verbatim whenever
	// earlier user or assistant turns exist in the payload.
	lastUserIdx, hasEarlierTurn := findProtectedLatestUserTurn(p.Messages)

	for i := range p.Messages {
		if ctx != nil && ctx.Err() != nil {
			return stats, ctx.Err()
		}
		msg := &p.Messages[i]
		if msg.Dropped {
			continue
		}
		if msg.Index < opts.LiveStartIndex {
			continue
		}
		if hasEarlierTurn && i == lastUserIdx {
			continue
		}
		for _, slot := range msg.Slots {
			processSlot(slot)
		}
	}

	stats.CompressedTokens = p.EstimateTokens()
	stats.RulesApplied = uniqueStrings(allRules)
	stats.ValidationWarnings = uniqueStrings(allWarnings)
	stats.ValidationErrors = uniqueStrings(allErrors)
	if len(stats.RulesApplied) > 0 {
		stats.TechniquesUsed = []string{"caveman-rules"}
	}
	return stats, nil
}

// CompressText compresses a single prose string according to role and cfg, preserving
// technical structures and rolling back automatically on validation failure or token inflation.
func CompressText(text, role string, cfg CavemanConfig) CavemanTextResult {
	origTokens := tokencount.Estimate(text)
	res := CavemanTextResult{
		Text:             text,
		OriginalTokens:   origTokens,
		CompressedTokens: origTokens,
		Language:         "en",
	}
	if strings.TrimSpace(text) == "" {
		return res
	}
	if cfg.MinMessageLength > 0 && utf8.RuneCountInString(text) < cfg.MinMessageLength {
		return res
	}

	masked, blocks, preserveWarnings := ExtractPreserved(text, cfg.PreservePatterns)
	res.PreservedBlockCount = len(blocks)

	lang := resolveCavemanLanguage(masked, cfg)
	res.Language = lang

	intensity := cfg.Intensity
	if _, ok := cavemanIntensityRank[intensity]; !ok {
		intensity = CavemanIntensityLite
	}
	normRole := strings.ToLower(strings.TrimSpace(role))
	if normRole == "" {
		normRole = "user"
	}

	rules := selectCavemanRules(lang, normRole, intensity, cfg.SkipRules)
	rulesAppliedText, appliedRuleNames := applyCavemanRules(masked, rules)

	codeDominant := isCodeDominantText(text) || isCodeDominantText(rulesAppliedText)
	normalized := rulesAppliedText
	if !codeDominant {
		normalized = recapitalizeSentences(cleanupArtifacts(rulesAppliedText))
	}

	cleaned := RestorePreserved(normalized, blocks)
	validation := ValidatePreservation(text, cleaned, blocks)

	warnings := make([]string, 0, len(preserveWarnings)+len(validation.Warnings))
	warnings = append(warnings, preserveWarnings...)
	warnings = append(warnings, validation.Warnings...)
	res.ValidationWarnings = uniqueStrings(warnings)

	compTokens := tokencount.Estimate(cleaned)
	if !validation.Valid || CheckInflation(origTokens, compTokens) {
		res.ValidationErrors = uniqueStrings(validation.Errors)
		res.FallbackApplied = true
		res.Text = text
		res.CompressedTokens = origTokens
		return res
	}

	res.Text = cleaned
	res.CompressedTokens = compTokens
	if cleaned != text {
		res.RulesApplied = uniqueStrings(appliedRuleNames)
	}
	return res
}

func resolveEffectiveCavemanConfig(opts ApplyOptions) CavemanConfig {
	cfg := opts.Config.Caveman
	if opts.Intensity != "" {
		cand := CavemanIntensity(strings.ToLower(strings.TrimSpace(opts.Intensity)))
		if _, ok := cavemanIntensityRank[cand]; ok {
			cfg.Intensity = cand
		}
	}
	if _, ok := cavemanIntensityRank[cfg.Intensity]; !ok {
		cfg.Intensity = CavemanIntensityLite
	}
	if len(cfg.CompressRoles) == 0 {
		cfg.CompressRoles = []string{"user"}
	}
	return cfg
}

func buildAllowedRoleSet(roles []string, preserveSystemPrompt bool) map[string]bool {
	allowed := make(map[string]bool, len(roles))
	for _, r := range roles {
		nr := strings.ToLower(strings.TrimSpace(r))
		if nr == "" {
			continue
		}
		if preserveSystemPrompt && nr == "system" {
			continue
		}
		allowed[nr] = true
	}
	return allowed
}

func hasNonToolResultSlot(msg AdaptedMessage) bool {
	for _, s := range msg.Slots {
		if s != nil && !s.IsToolResult {
			return true
		}
	}
	return false
}

func findProtectedLatestUserTurn(messages []AdaptedMessage) (lastUserIdx int, hasEarlierTurn bool) {
	lastUserIdx = -1
	for i := len(messages) - 1; i >= 0; i-- {
		if !messages[i].Dropped && messages[i].Role == "user" && hasNonToolResultSlot(messages[i]) {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx <= 0 {
		return lastUserIdx, false
	}
	for i := 0; i < lastUserIdx; i++ {
		if messages[i].Dropped {
			continue
		}
		if messages[i].Role == "user" || messages[i].Role == "assistant" {
			return lastUserIdx, true
		}
	}
	return lastUserIdx, false
}

func resolveCavemanLanguage(maskedText string, cfg CavemanConfig) string {
	if cfg.AutoDetectLanguage {
		return DetectLanguage(maskedText)
	}
	lang := strings.ToLower(strings.TrimSpace(cfg.Language))
	if lang == "" {
		lang = "en"
	}
	if len(cfg.EnabledLanguagePacks) > 0 {
		if !containsLower(cfg.EnabledLanguagePacks, lang) {
			if containsLower(cfg.EnabledLanguagePacks, "en") {
				return "en"
			}
		}
	}
	if lang != "vi" {
		return "en"
	}
	return "vi"
}

func containsLower(items []string, target string) bool {
	for _, it := range items {
		if strings.ToLower(strings.TrimSpace(it)) == target {
			return true
		}
	}
	return false
}

func selectCavemanRules(lang, role string, intensity CavemanIntensity, skipRules []string) []compiledCavemanRule {
	packs, err := loadEmbeddedRulePacks()
	if err != nil {
		return nil
	}
	pack := packs[lang]
	if pack == nil {
		pack = packs["en"]
	}
	if pack == nil {
		return nil
	}

	skipSet := make(map[string]struct{}, len(skipRules))
	for _, s := range skipRules {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			skipSet[trimmed] = struct{}{}
		}
	}

	maxRank := cavemanIntensityRank[intensity]
	selected := make([]compiledCavemanRule, 0, len(pack.rules))
	for _, rule := range pack.rules {
		if _, skip := skipSet[rule.name]; skip {
			continue
		}
		if rule.context != "all" && rule.context != role {
			continue
		}
		if cavemanIntensityRank[rule.minIntensity] > maxRank {
			continue
		}
		selected = append(selected, rule)
	}
	return selected
}

func applyCavemanRules(text string, rules []compiledCavemanRule) (string, []string) {
	cur := text
	var applied []string
	for _, rule := range rules {
		next, changed := applyCompiledRule(cur, rule)
		if changed {
			cur = next
			applied = append(applied, rule.name)
		}
	}
	return cur, applied
}

func applyCompiledRule(text string, rule compiledCavemanRule) (string, bool) {
	cur := text
	anyChanged := false
	for pass := 0; pass < rule.passes; pass++ {
		next, changed := applyCompiledRuleOnce(cur, rule)
		if !changed {
			break
		}
		cur = next
		anyChanged = true
	}
	return cur, anyChanged
}

func applyCompiledRuleOnce(text string, rule compiledCavemanRule) (string, bool) {
	locs := rule.re.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 {
		return text, false
	}

	var out strings.Builder
	out.Grow(len(text))
	cursor := 0
	changed := false

	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start < cursor || start >= end {
			continue
		}
		if rule.wordBoundary && !hasUnicodeWordBoundaries(text, start, end) {
			continue
		}
		if len(rule.excludePreceding) > 0 && hasExcludedPrecedingWord(text, start, rule.excludePreceding) {
			continue
		}

		matched := text[start:end]
		repl := computeRuleReplacement(text, matched, loc, rule)
		out.WriteString(text[cursor:start])
		out.WriteString(repl)
		cursor = end
		if repl != matched {
			changed = true
		}
	}

	if !changed {
		return text, false
	}
	out.WriteString(text[cursor:])
	return out.String(), true
}

func computeRuleReplacement(fullText, matched string, submatchLoc []int, rule compiledCavemanRule) string {
	if len(rule.replacementMap) > 0 {
		key := normalizeReplacementKey(matched)
		if mapped, ok := rule.replacementMap[key]; ok {
			return mapped
		}
		if rule.replacement != "" {
			return rule.replacement
		}
		return matched
	}
	if rule.hasExpandRef {
		return string(rule.re.ExpandString(nil, rule.replacement, fullText, submatchLoc))
	}
	return rule.replacement
}

func normalizeReplacementKey(value string) string {
	fields := strings.Fields(strings.ToLower(value))
	return strings.Join(fields, " ")
}

func isUnicodeWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_'
}

// hasUnicodeWordBoundaries verifies that [start:end] does not begin or end mid-word in UTF-8 text.
// Trailing/leading non-word characters consumed by the pattern itself (such as punctuation or spaces)
// already satisfy the boundary on that side.
func hasUnicodeWordBoundaries(text string, start, end int) bool {
	if start < 0 || end > len(text) || start >= end {
		return false
	}
	firstR, _ := utf8.DecodeRuneInString(text[start:end])
	if isUnicodeWordRune(firstR) && start > 0 {
		prevR, _ := utf8.DecodeLastRuneInString(text[:start])
		if isUnicodeWordRune(prevR) {
			return false
		}
	}
	lastR, _ := utf8.DecodeLastRuneInString(text[start:end])
	if isUnicodeWordRune(lastR) && end < len(text) {
		nextR, _ := utf8.DecodeRuneInString(text[end:])
		if isUnicodeWordRune(nextR) {
			return false
		}
	}
	return true
}

func hasExcludedPrecedingWord(text string, matchStart int, excluded map[string]struct{}) bool {
	if len(excluded) == 0 || matchStart <= 0 {
		return false
	}
	i := matchStart
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:i])
		if !unicode.IsSpace(r) {
			break
		}
		i -= size
	}
	if i == matchStart || i == 0 {
		return false
	}
	wordEnd := i
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:i])
		if !isUnicodeWordRune(r) {
			break
		}
		i -= size
	}
	if i == wordEnd {
		return false
	}
	prevWord := strings.ToLower(text[i:wordEnd])
	_, ok := excluded[prevWord]
	return ok
}

func cleanupArtifacts(text string) string {
	if text == "" {
		return ""
	}
	s := reMultiSpace.ReplaceAllString(text, " ")
	s = reSpaceBeforePunct.ReplaceAllString(s, "$1")
	s = reMultiPunct.ReplaceAllStringFunc(s, func(m string) string {
		return m[len(m)-1:]
	})
	s = reTrailingSpaces.ReplaceAllString(s, "")
	s = reMultiNewline.ReplaceAllString(s, "\n\n")
	s = strings.Trim(s, "\n")
	s = strings.TrimLeft(s, " \t")
	return s
}

// recapitalizeSentences uppercases the first Unicode lowercase letter (\p{Ll}) at text start,
// after newlines, and after sentence-ending punctuation ([.!?] followed by horizontal whitespace).
// Properly handles Vietnamese diacritic runes (đ, ă, â, ê, ô, ơ, ư and toned variants) while
// preserving opaque sentinels and dotted identifiers like foo.bar.
func recapitalizeSentences(text string) string {
	if text == "" {
		return ""
	}
	const (
		stateStart = iota
		stateMid
		stateAfterPunct
	)

	var out strings.Builder
	out.Grow(len(text))
	state := stateStart

	for i := 0; i < len(text); {
		if text[i] == '\x00' {
			if end := skipSentinelSpan(text, i); end > i {
				out.WriteString(text[i:end])
				state = stateMid
				i = end
				continue
			}
		}

		r, size := utf8.DecodeRuneInString(text[i:])
		i += size

		switch state {
		case stateStart:
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				out.WriteRune(r)
				continue
			}
			if unicode.IsLower(r) {
				out.WriteRune(unicode.ToUpper(r))
			} else {
				out.WriteRune(r)
			}
			state = stateMid

		case stateAfterPunct:
			out.WriteRune(r)
			switch r {
			case ' ', '\t', '\n':
				state = stateStart
			case '.', '!', '?':
				state = stateAfterPunct
			default:
				state = stateMid
			}

		default: // stateMid
			out.WriteRune(r)
			switch r {
			case '.', '!', '?':
				state = stateAfterPunct
			case '\n':
				state = stateStart
			}
		}
	}
	return out.String()
}

// isCodeDominantText detects unfenced multi-line source code or structured data
// (Go, Python, Rust, JS/TS, SQL, Shell, JSON, YAML) so Caveman skips destructive
// prose whitespace collapsing and sentence recapitalization.
func isCodeDominantText(text string) bool {
	if text == "" {
		return false
	}
	lines := strings.Split(text, "\n")
	nonEmpty := 0
	codeLike := 0
	for _, rawLine := range lines {
		if strings.TrimSpace(rawLine) == "" {
			continue
		}
		nonEmpty++
		if isCodeLikeLine(rawLine) {
			codeLike++
		}
	}
	if nonEmpty < 3 {
		return false
	}
	return codeLike*10 >= nonEmpty*3
}

func isCodeLikeLine(rawLine string) bool {
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return false
	}
	indented := strings.HasPrefix(rawLine, "  ") || strings.HasPrefix(rawLine, "\t")

	// Structural delimiters common to C-family, Go, Rust, JS/TS, JSON.
	switch trimmed {
	case "{", "}", "};", "});", "})", "[", "]", "},", "],", "---", "fi", "done", "esac", "then":
		return true
	}

	// Shell shebang and flags.
	if strings.HasPrefix(trimmed, "#!/") ||
		strings.HasPrefix(trimmed, "set -") ||
		strings.HasPrefix(trimmed, "echo ") ||
		strings.HasPrefix(trimmed, "if [") {
		return true
	}

	// Go, Python, Rust, JS/TS statement prefixes.
	codePrefixes := []string{
		// Go
		"package ", "func ", "type ", "defer ", "go ", "chan ", "select {",
		// Python
		"def ", "async def ", "elif ", "except ", "except:", "finally:", "lambda ",
		// Rust
		"fn ", "pub ", "pub(", "let mut ", "impl ", "trait ", "mod ", "use ", "match ", "struct ", "enum ", "#[",
		// JS/TS & shared control flow
		"import ", "export ", "function ", "async function ", "class ", "const ", "let ", "var ",
		"interface ", "return ", "return;", "if(", "if (", "for(", "for (", "while(", "while (",
		"switch(", "switch (", "try {", "catch (", "catch(",
	}
	for _, prefix := range codePrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	if strings.HasPrefix(trimmed, "from ") && strings.Contains(trimmed, " import ") {
		return true
	}
	if strings.Contains(trimmed, " := ") || strings.Contains(trimmed, "=> {") {
		return true
	}

	// SQL clauses and DDL/DML statements.
	if reSQLClauseLine.MatchString(trimmed) || reSQLMultiWord.MatchString(trimmed) {
		return true
	}

	// JSON key-value lines.
	if reJSONKeyLine.MatchString(trimmed) {
		return true
	}

	// YAML section headers and scalar/indented key-value lines.
	if reYAMLKeyHeader.MatchString(trimmed) {
		return true
	}
	if indented && reYAMLScalarLine.MatchString(trimmed) {
		return true
	}
	if reYAMLScalarLine.MatchString(trimmed) && !strings.HasSuffix(trimmed, ".") {
		colonIdx := strings.IndexByte(trimmed, ':')
		if colonIdx > 0 {
			key := trimmed[:colonIdx]
			if isStructuredYAMLKey(key) {
				return true
			}
		}
	}

	return false
}

func isStructuredYAMLKey(key string) bool {
	if strings.ContainsAny(key, "_-.") {
		return true
	}
	for i := 1; i < len(key); i++ {
		if key[i] >= 'A' && key[i] <= 'Z' {
			return true
		}
	}
	switch key {
	case "apiVersion", "kind", "metadata", "spec", "name", "namespace", "image", "ports", "replicas", "version", "services", "enabled":
		return true
	default:
		return false
	}
}
