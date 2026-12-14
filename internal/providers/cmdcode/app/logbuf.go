package app

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// logRingCapacity bounds the in-memory log tail exposed to the WebUI.
const logRingCapacity = 500

// LogEntry is a single structured line stored in the per-instance LogRing.
type LogEntry struct {
	Seq  int64     `json:"seq"`
	Time time.Time `json:"time"`
	Line string    `json:"line"`
}

// LogRing keeps the most recent log lines in memory for one Runtime instance.
// Lines are plain English without ANSI escape sequences or emojis.
type LogRing struct {
	mu      sync.Mutex
	entries []LogEntry
	next    int
	filled  int
	seq     int64
}

func NewLogRing() *LogRing {
	return &LogRing{entries: make([]LogEntry, logRingCapacity)}
}

func (r *LogRing) Append(line string) {
	if r == nil {
		return
	}
	line = strings.TrimRight(stripANSI(line), "\r\n")
	if strings.TrimSpace(line) == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	r.entries[r.next] = LogEntry{Seq: r.seq, Time: time.Now().UTC(), Line: line}
	r.next = (r.next + 1) % len(r.entries)
	if r.filled < len(r.entries) {
		r.filled++
	}
}

func (r *LogRing) Write(p []byte) (int, error) {
	r.Append(string(p))
	return len(p), nil
}

// After returns entries with sequence number greater than seq, oldest first,
// together with the latest sequence number.
func (r *LogRing) After(seq int64) ([]LogEntry, int64) {
	if r == nil {
		return []LogEntry{}, 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	last := r.seq
	out := make([]LogEntry, 0, r.filled)
	for i := 0; i < r.filled; i++ {
		idx := (r.next - r.filled + i + len(r.entries)) % len(r.entries)
		if r.entries[idx].Seq > seq {
			out = append(out, r.entries[idx])
		}
	}
	return out, last
}

func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z')) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func sanitizeLogField(value string) string {
	if value == "" {
		return value
	}
	quoted := strconv.QuoteToASCII(value)
	return strings.Trim(quoted, "\"")
}

func reasoningEffortLogValue(requested, forwarded string) string {
	if forwarded == "" {
		return "default"
	}
	requested = strings.TrimSpace(requested)
	if requested == "" || strings.EqualFold(requested, forwarded) {
		return forwarded
	}
	return fmt.Sprintf("%s (requested %s)", forwarded, sanitizeLogField(requested))
}
