package compression

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxDiffLCSCells caps O(N*M) LCS DP matrix size to prevent OOM on large payloads.
	MaxDiffLCSCells = 1_000_000

	diffTruncatedWarning = "diff omitted: payload exceeds LCS cell budget"
)

// DiffSegment represents one coalesced token run in a PreviewDiff.
type DiffSegment struct {
	Type string `json:"type"` // "equal" | "removed" | "added"
	Text string `json:"text"`
}

// PreviewDiff holds bounded token-level diff segments and summary counters for Studio preview.
type PreviewDiff struct {
	Segments       []DiffSegment `json:"segments"`
	Truncated      bool          `json:"truncated"`
	Warning        string        `json:"warning,omitempty"`
	AddedCount     int           `json:"added_count"`
	RemovedCount   int           `json:"removed_count"`
	UnchangedCount int           `json:"unchanged_count"`
}

// BuildTokenDiff computes a whitespace-preserving token-level LCS diff between original and
// compressed text. When len(a)*len(b) exceeds MaxDiffLCSCells (1_000_000), it returns a
// truncated marker with a concise warning instead of allocating a large DP table.
func BuildTokenDiff(original, compressed string) PreviewDiff {
	a := tokenizeDiffRuns(original)
	b := tokenizeDiffRuns(compressed)

	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return PreviewDiff{Segments: []DiffSegment{}}
	}
	if n > 0 && m > 0 && int64(n)*int64(m) > MaxDiffLCSCells {
		return PreviewDiff{
			Segments:  []DiffSegment{},
			Truncated: true,
			Warning:   diffTruncatedWarning,
		}
	}
	if n == 0 {
		return PreviewDiff{
			Segments:   []DiffSegment{{Type: "added", Text: compressed}},
			AddedCount: m,
		}
	}
	if m == 0 {
		return PreviewDiff{
			Segments:     []DiffSegment{{Type: "removed", Text: original}},
			RemovedCount: n,
		}
	}

	cols := m + 1
	dp := make([]int32, (n+1)*cols)
	for i := n - 1; i >= 0; i-- {
		row := i * cols
		nextRow := (i + 1) * cols
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[row+j] = dp[nextRow+j+1] + 1
				continue
			}
			down := dp[nextRow+j]
			right := dp[row+j+1]
			if down >= right {
				dp[row+j] = down
			} else {
				dp[row+j] = right
			}
		}
	}

	var (
		segments       []DiffSegment
		curType        string
		curBuf         strings.Builder
		addedCount     int
		removedCount   int
		unchangedCount int
	)

	flush := func() {
		if curType == "" || curBuf.Len() == 0 {
			return
		}
		segments = append(segments, DiffSegment{
			Type: curType,
			Text: curBuf.String(),
		})
		curBuf.Reset()
		curType = ""
	}

	push := func(segType, tok string) {
		if tok == "" {
			return
		}
		if curType != "" && curType != segType {
			flush()
		}
		curType = segType
		curBuf.WriteString(tok)
	}

	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			push("equal", a[i])
			unchangedCount++
			i++
			j++
		} else if dp[(i+1)*cols+j] >= dp[i*cols+j+1] {
			push("removed", a[i])
			removedCount++
			i++
		} else {
			push("added", b[j])
			addedCount++
			j++
		}
	}
	for i < n {
		push("removed", a[i])
		removedCount++
		i++
	}
	for j < m {
		push("added", b[j])
		addedCount++
		j++
	}
	flush()

	if segments == nil {
		segments = []DiffSegment{}
	}
	return PreviewDiff{
		Segments:       segments,
		AddedCount:     addedCount,
		RemovedCount:   removedCount,
		UnchangedCount: unchangedCount,
	}
}

// tokenizeDiffRuns splits text into alternating whitespace and non-whitespace runs so
// joining equal+removed reproduces original byte-for-byte and equal+added reproduces compressed.
func tokenizeDiffRuns(text string) []string {
	if text == "" {
		return nil
	}
	var tokens []string
	start := 0
	r0, size0 := utf8.DecodeRuneInString(text)
	inSpace := unicode.IsSpace(r0)

	for i := size0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		isSp := unicode.IsSpace(r)
		if isSp != inSpace {
			tokens = append(tokens, text[start:i])
			start = i
			inSpace = isSp
		}
		i += size
	}
	if start < len(text) {
		tokens = append(tokens, text[start:])
	}
	return tokens
}
