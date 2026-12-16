package compression

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"unified2api/internal/hub/tokencount"
)

const (
	sessionDedupDefaultMinBlockChars = 80
	sessionDedupDefaultMinLines      = 3
	sessionDedupMaxSuffixStarts      = 2000
	sessionDedupMaxTotalBlockBytes   = 8 << 20 // 8 MiB
)

// SessionDedupEngine implements two-pass exact content-addressed suffix-block deduplication
// with collision-safe SHA-256 verification and hard OOM bounds.
type SessionDedupEngine struct{}

// NewSessionDedupEngine creates a Session Dedup compression engine instance.
func NewSessionDedupEngine() *SessionDedupEngine {
	return &SessionDedupEngine{}
}

// ID returns the canonical engine identifier for Session Dedup.
func (e *SessionDedupEngine) ID() EngineID {
	return EngineSessionDedup
}

// Meta returns static registry metadata for Session Dedup.
func (e *SessionDedupEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineSessionDedup,
		Label:         "Session Dedup",
		StackPriority: 3,
		Lossy:         false,
		CacheImpact:   CacheImpactLow,
		Description:   "Two-pass content-addressed suffix-block deduplication replacing repeated multi-line blocks with short SHA-256 reference markers.",
	}
}

type sessionDedupSuffixBlock struct {
	block     string
	startLine int
}

type sessionDedupSlotRef struct {
	order    int
	msgIndex int
	slot     *TextSlot
}

type sessionDedupOwner struct {
	order int
	block string
}

// Apply runs two-pass exact content-addressed suffix-block deduplication strictly before
// currentTurnStart and at or after LiveStartIndex, skipping system, cached, error, and
// sentinel-containing slots.
func (e *SessionDedupEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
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

	minBlockChars := opts.Config.SessionDedup.MinBlockChars
	if minBlockChars <= 0 {
		minBlockChars = sessionDedupDefaultMinBlockChars
	}
	minLines := opts.Config.SessionDedup.MinLines
	if minLines <= 0 {
		minLines = sessionDedupDefaultMinLines
	}

	currentTurnStart := computeCurrentTurnStart(p)
	refs := make([]sessionDedupSlotRef, 0, len(p.Messages))
	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped || msg.HasCacheControl || msg.Index >= currentTurnStart {
			continue
		}
		for _, slot := range msg.Slots {
			if slot == nil || slot.IsSystem || slot.HasCacheControl || slot.IsToolError {
				continue
			}
			if slot.Text == "" || containsOpaqueSentinel(slot.Text) {
				continue
			}
			refs = append(refs, sessionDedupSlotRef{
				order:    len(refs),
				msgIndex: msg.Index,
				slot:     slot,
			})
		}
	}

	if len(refs) == 0 {
		return stats, nil
	}

	dedupCount := 0

	if len(refs) == 1 {
		ref := refs[0]
		if ref.msgIndex >= opts.LiveStartIndex {
			if next, changed := dedupWithinSingleSlot(ref.slot.Text, minBlockChars, minLines); changed {
				if len(next) < len(ref.slot.Text) && tokencount.Estimate(next) < tokencount.Estimate(ref.slot.Text) {
					ref.slot.Text = next
					dedupCount = 1
				}
			}
		}
	} else {
		// Pass 1: record first occurrence of every eligible suffix block across turns before currentTurnStart.
		firstSeen := make(map[string][]sessionDedupOwner)
		for _, ref := range refs {
			if ctx != nil && ctx.Err() != nil {
				return stats, ctx.Err()
			}
			blocks := findSessionDedupSuffixBlocks(ref.slot.Text, minBlockChars, minLines)
			for _, b := range blocks {
				sha := hashSessionDedupBlock(b.block)
				owners := firstSeen[sha]
				exists := false
				for _, o := range owners {
					if o.block == b.block {
						exists = true
						break
					}
				}
				if !exists {
					firstSeen[sha] = append(owners, sessionDedupOwner{
						order: ref.order,
						block: b.block,
					})
				}
			}
		}

		// Pass 2: replace ONLY the longest duplicate suffix block in strictly later live slots.
		for _, ref := range refs {
			if ctx != nil && ctx.Err() != nil {
				return stats, ctx.Err()
			}
			if ref.msgIndex < opts.LiveStartIndex {
				continue
			}
			blocks := findSessionDedupSuffixBlocks(ref.slot.Text, minBlockChars, minLines)
			if len(blocks) == 0 {
				continue
			}

			type dupCandidate struct {
				block string
				sha   string
			}
			var dups []dupCandidate
			for _, b := range blocks {
				sha := hashSessionDedupBlock(b.block)
				for _, owner := range firstSeen[sha] {
					if owner.order < ref.order && owner.block == b.block {
						dups = append(dups, dupCandidate{block: b.block, sha: sha})
						break
					}
				}
			}
			if len(dups) == 0 {
				continue
			}

			sort.Slice(dups, func(i, j int) bool {
				return len(dups[i].block) > len(dups[j].block)
			})

			origText := ref.slot.Text
			origTok := tokencount.Estimate(origText)
			for _, dup := range dups {
				idx := strings.Index(origText, dup.block)
				if idx == -1 {
					continue
				}
				marker := "[dedup:ref sha=" + dup.sha + "]"
				if len(marker) >= len(dup.block) {
					continue
				}
				candidate := origText[:idx] + marker + origText[idx+len(dup.block):]
				if len(candidate) < len(origText) && tokencount.Estimate(candidate) < origTok {
					ref.slot.Text = candidate
					dedupCount++
					break
				}
			}
		}
	}

	stats.CompressedTokens = p.EstimateTokens()
	if dedupCount > 0 {
		stats.TechniquesUsed = []string{"session-dedup"}
		stats.RulesApplied = []string{fmt.Sprintf("deduplicated-%d-blocks", dedupCount)}
	}
	return stats, nil
}

func hashSessionDedupBlock(block string) string {
	sum := sha256.Sum256([]byte(block))
	return hex.EncodeToString(sum[:12])
}

func findSessionDedupSuffixBlocks(text string, minBlockChars, minLines int) []sessionDedupSuffixBlock {
	if text == "" {
		return nil
	}
	if minBlockChars <= 0 {
		minBlockChars = sessionDedupDefaultMinBlockChars
	}
	if minLines <= 0 {
		minLines = sessionDedupDefaultMinLines
	}

	// Collect byte offsets of each line start in one O(N) pass to slice suffixes zero-copy.
	lineStarts := make([]int, 1, 16)
	lineStarts[0] = 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			lineStarts = append(lineStarts, i+1)
		}
	}

	n := len(lineStarts)
	if n < minLines {
		return nil
	}

	maxStarts := min(n-minLines+1, sessionDedupMaxSuffixStarts)
	results := make([]sessionDedupSuffixBlock, 0, min(maxStarts, 64))
	totalBlockBytes := 0

	for start := 0; start < maxStarts; start++ {
		block := text[lineStarts[start]:]
		if len(block) < minBlockChars {
			break
		}
		if utf8.RuneCountInString(block) < minBlockChars {
			break
		}
		if totalBlockBytes+len(block) > sessionDedupMaxTotalBlockBytes {
			break
		}
		results = append(results, sessionDedupSuffixBlock{
			block:     block,
			startLine: start,
		})
		totalBlockBytes += len(block)
	}

	return results
}

func dedupWithinSingleSlot(text string, minBlockChars, minLines int) (string, bool) {
	blocks := findSessionDedupSuffixBlocks(text, minBlockChars, minLines)
	if len(blocks) == 0 {
		return text, false
	}

	result := text
	changed := false
	for _, b := range blocks {
		first := strings.Index(result, b.block)
		if first == -1 {
			continue
		}
		secondRel := strings.Index(result[first+len(b.block):], b.block)
		if secondRel == -1 {
			continue
		}
		marker := "[dedup:ref sha=" + hashSessionDedupBlock(b.block) + "]"
		if len(marker) >= len(b.block) {
			continue
		}
		// Keep first occurrence verbatim; replace subsequent literal occurrences.
		tail := strings.ReplaceAll(result[first+len(b.block):], b.block, marker)
		result = result[:first+len(b.block)] + tail
		changed = true
		break
	}
	return result, changed
}
