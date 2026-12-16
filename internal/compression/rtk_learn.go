package compression

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

const (
	discoverMaxCandidates = 20
	learnDropThreshold    = 0.5
)

// NoiseCandidate represents one recurring boilerplate line template discovered across samples.
type NoiseCandidate struct {
	Template string `json:"template"`
	Pattern  string `json:"pattern"`
	Hits     int    `json:"hits"`
}

// SuggestedFilter is a canonical RTK filter draft generated from captured command samples.
type SuggestedFilter struct {
	ID             string             `json:"id"`
	Label          string             `json:"label"`
	Description    string             `json:"description"`
	Category       string             `json:"category"`
	Priority       int                `json:"priority"`
	Match          RtkFilterMatchSpec `json:"match"`
	Rules          RtkFilterRulesSpec `json:"rules"`
	Preserve       RtkFilterPreserve  `json:"preserve"`
	DropPatterns   []string           `json:"drop_patterns,omitempty"`
	KeepPatterns   []string           `json:"keep_patterns,omitempty"`
	LearnedSamples int                `json:"learned_from_samples"`
	DropThreshold  float64            `json:"drop_threshold"`
}

var (
	reDiscoverPkgVer     = regexp.MustCompile(`[\w][\w.-]{0,128}@(?:<N>|\d[\w.-]{0,64})`)
	reDiscoverErrCode    = regexp.MustCompile(`\bE[A-Z0-9]{2,}\b`)
	reDiscoverUnitNum    = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?(?:ms|[smhd]|[kmg]b?)\b`)
	reDiscoverUnitSuffix = regexp.MustCompile(`(?i)<N>(?:ms|[smhd]|[kmg]b?)\b`)

	reLearnErrorLine   = regexp.MustCompile(`(?i)(?:\bERR!|\berror\s*[:/]|\bfailed?\b|\bfailure\b|\bcritical\b|\bexception\b|\bfatal\b|\bpanic\b)`)
	reLearnSummaryLine = regexp.MustCompile(`(?i)(?:\bsuccess(?:ful(?:ly)?)?\b|\bdone\b|\bcomplete(?:d)?\b|\bbuilt\b|\badded\b|\binstalled\b|\bfinished?\b|\bpassed?\b)`)
	reLearnSlugNonAln  = regexp.MustCompile(`[^a-z0-9]+`)
)

func discoverNormalizeLine(line string) string {
	s := normalizeLineForGrouping(line)
	s = reDiscoverPkgVer.ReplaceAllString(s, "<PKG>@<N>")
	s = reDiscoverErrCode.ReplaceAllString(s, "<CODE>")
	s = reDiscoverUnitNum.ReplaceAllString(s, "<N>")
	s = reDiscoverUnitSuffix.ReplaceAllString(s, "<N>")
	s = reGroupWhitespace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func normalizedTemplateToRegex(norm string, anchored bool) string {
	escaped := regexp.QuoteMeta(norm)
	escaped = strings.ReplaceAll(escaped, "<N>", `[\S]+`)
	escaped = strings.ReplaceAll(escaped, "<PKG>", `[\S]+`)
	escaped = strings.ReplaceAll(escaped, "<CODE>", `[A-Z][A-Z0-9]+`)
	if anchored {
		return "^" + escaped
	}
	return escaped
}

// DiscoverRepeatedNoise mines up to the top 20 recurring boilerplate line templates appearing
// across at least 2 samples, returning each template with an anchored RE2 regex and hit count.
func DiscoverRepeatedNoise(samples []RtkRawSample) []NoiseCandidate {
	if len(samples) < 2 {
		return nil
	}

	hitsByTemplate := make(map[string]int)
	for _, sample := range samples {
		seenInSample := make(map[string]struct{})
		for _, raw := range splitLinesCRLF(sample.Output) {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			norm := discoverNormalizeLine(trimmed)
			if norm == "" {
				continue
			}
			if _, dup := seenInSample[norm]; dup {
				continue
			}
			seenInSample[norm] = struct{}{}
			hitsByTemplate[norm]++
		}
	}

	candidates := make([]NoiseCandidate, 0, len(hitsByTemplate))
	for norm, hits := range hitsByTemplate {
		if hits < 2 {
			continue
		}
		pat := normalizedTemplateToRegex(norm, true)
		if _, err := regexp.Compile(pat); err != nil {
			continue
		}
		candidates = append(candidates, NoiseCandidate{
			Template: norm,
			Pattern:  pat,
			Hits:     hits,
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Hits != candidates[j].Hits {
			return candidates[i].Hits > candidates[j].Hits
		}
		return candidates[i].Pattern < candidates[j].Pattern
	})
	if len(candidates) > discoverMaxCandidates {
		candidates = candidates[:discoverMaxCandidates]
	}
	return candidates
}

// SuggestFilterDraft synthesizes a candidate filter draft (dropPatterns + keepPatterns) for
// command from captured samples, enforcing a preserve-vs-drop conflict guard so error and
// summary lines are never dropped.
func SuggestFilterDraft(command string, samples []RtkRawSample) SuggestedFilter {
	slug := commandToSlug(command)
	if slug == "" {
		slug = "unknown"
	}
	cmdPattern := commandToAnchoredPattern(command)
	head := 30
	tail := 40

	if len(samples) == 0 {
		return SuggestedFilter{
			ID:          "suggested-" + slug,
			Label:       command,
			Description: fmt.Sprintf("Auto-suggested filter for '%s' (0 samples - no rules derived).", command),
			Category:    "generic",
			Priority:    50,
			Match: RtkFilterMatchSpec{
				Commands: []string{cmdPattern},
			},
			Rules: RtkFilterRulesSpec{
				StripAnsi:   true,
				Deduplicate: true,
				MaxLines:    200,
				HeadLines:   &head,
				TailLines:   &tail,
				OnEmpty:     slug + ": ok",
			},
			LearnedSamples: 0,
			DropThreshold:  learnDropThreshold,
		}
	}

	noiseCandidates := DiscoverRepeatedNoise(samples)
	dropThresholdHits := max(2, int(math.Ceil(float64(len(samples))*learnDropThreshold)))

	errorNormSet := make(map[string]struct{})
	summaryNormSet := make(map[string]struct{})
	var allRawLines []string

	for _, sample := range samples {
		for _, raw := range splitLinesCRLF(sample.Output) {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			allRawLines = append(allRawLines, trimmed)
			norm := discoverNormalizeLine(trimmed)
			if norm == "" {
				continue
			}
			if reLearnErrorLine.MatchString(trimmed) {
				errorNormSet[norm] = struct{}{}
			} else if reLearnSummaryLine.MatchString(trimmed) {
				summaryNormSet[norm] = struct{}{}
			}
		}
	}

	errorPatterns := sortedTemplatesToPatterns(errorNormSet)
	summaryPatterns := sortedTemplatesToPatterns(summaryNormSet)
	keepPatterns := append(append([]string(nil), errorPatterns...), summaryPatterns...)

	compiledPreserve := make([]*regexp.Regexp, 0, len(keepPatterns))
	for _, pat := range keepPatterns {
		if re, err := regexp.Compile("(?i)" + pat); err == nil {
			compiledPreserve = append(compiledPreserve, re)
		}
	}

	var preservedRawLines []string
	for _, line := range allRawLines {
		if matchesAnyRE(line, compiledPreserve) {
			preservedRawLines = append(preservedRawLines, line)
		}
	}

	var dropPatterns []string
	for _, cand := range noiseCandidates {
		if cand.Hits < dropThresholdHits {
			continue
		}
		re, err := regexp.Compile("(?i)" + cand.Pattern)
		if err != nil {
			continue
		}
		conflicts := false
		for _, pLine := range preservedRawLines {
			if re.MatchString(pLine) {
				conflicts = true
				break
			}
		}
		if conflicts {
			continue
		}
		dropPatterns = append(dropPatterns, cand.Pattern)
	}

	return SuggestedFilter{
		ID:          "suggested-" + slug,
		Label:       command,
		Description: fmt.Sprintf("Auto-suggested filter for '%s' learned from %d sample(s).", command, len(samples)),
		Category:    "generic",
		Priority:    50,
		Match: RtkFilterMatchSpec{
			Commands: []string{cmdPattern},
		},
		Rules: RtkFilterRulesSpec{
			StripAnsi:       true,
			DropPatterns:    dropPatterns,
			IncludePatterns: keepPatterns,
			Deduplicate:     true,
			MaxLines:        200,
			HeadLines:       &head,
			TailLines:       &tail,
			OnEmpty:         slug + ": ok",
		},
		Preserve: RtkFilterPreserve{
			ErrorPatterns:   errorPatterns,
			SummaryPatterns: summaryPatterns,
		},
		DropPatterns:   dropPatterns,
		KeepPatterns:   keepPatterns,
		LearnedSamples: len(samples),
		DropThreshold:  learnDropThreshold,
	}
}

func sortedTemplatesToPatterns(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	norms := make([]string, 0, len(set))
	for n := range set {
		norms = append(norms, n)
	}
	sort.Strings(norms)

	out := make([]string, 0, len(norms))
	for _, n := range norms {
		pat := normalizedTemplateToRegex(n, false)
		if _, err := regexp.Compile("(?i)" + pat); err == nil {
			out = append(out, pat)
		}
	}
	return out
}

func commandToSlug(cmd string) string {
	s := strings.ToLower(strings.TrimSpace(cmd))
	s = reLearnSlugNonAln.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func commandToAnchoredPattern(cmd string) string {
	parts := strings.Fields(strings.TrimSpace(cmd))
	if len(parts) == 0 {
		return `^\S+\b`
	}
	escaped := make([]string, len(parts))
	for i, p := range parts {
		escaped[i] = regexp.QuoteMeta(p)
	}
	return "^" + strings.Join(escaped, `\s+`) + `\b`
}
