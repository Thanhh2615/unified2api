package freekit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"unified2api/internal/security"
)

const (
	defaultLogRingCapacity = 500
	logSubBuffer           = 64
)

// LogEntry represents one redacted gateway request/failover log item matching
// FreeKitLogEntry in web/src/providers/_shared/freekit/types.ts.
type LogEntry struct {
	ID         string   `json:"id"`
	Seq        int64    `json:"seq"`
	Time       string   `json:"time"`
	ProviderID string   `json:"provider_id"`
	Protocol   string   `json:"protocol,omitempty"`
	Model      string   `json:"model"`
	Status     int      `json:"status"`
	LatencyMS  int64    `json:"latency_ms"`
	Hops       int      `json:"hops"`
	KeyName    string   `json:"key_name,omitempty"`
	QuotaGroup string   `json:"quota_group,omitempty"`
	Error      string   `json:"error,omitempty"`
	Detail     string   `json:"detail,omitempty"`
	Trace      []string `json:"trace,omitempty"`
}

// LogBuffer is a bounded thread-safe ring buffer with multi-subscriber SSE broadcast.
// All entries are sanitized of ANSI/emojis and scrubbed via Redactor before storage/emission.
type LogBuffer struct {
	mu         sync.Mutex
	providerID string
	entries    []LogEntry
	next       int
	filled     int
	seq        int64
	redactor   *security.Redactor
	subs       map[uint64]chan LogEntry
	nextSubID  uint64
	done       chan struct{}
	closed     bool
}

// NewLogBuffer creates a bounded LogBuffer with capacity cap (defaults to 500).
func NewLogBuffer(providerID string, cap int, redactor *security.Redactor) *LogBuffer {
	if cap <= 0 {
		cap = defaultLogRingCapacity
	}
	return &LogBuffer{
		providerID: providerID,
		entries:    make([]LogEntry, cap),
		redactor:   redactor,
		subs:       make(map[uint64]chan LogEntry),
		done:       make(chan struct{}),
	}
}

// Append sanitizes, scrubs secrets, stores entry in the ring buffer, and broadcasts to subscribers.
func (b *LogBuffer) Append(entry LogEntry) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.seq++
	entry.Seq = b.seq
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("%s-%d", b.providerID, entry.Seq)
	}
	if entry.ProviderID == "" {
		entry.ProviderID = b.providerID
	}
	if entry.Time == "" {
		entry.Time = time.Now().UTC().Format(time.RFC3339)
	}
	entry.Model = SanitizeLogText(entry.Model, b.redactor)
	entry.KeyName = SanitizeLogText(entry.KeyName, b.redactor)
	entry.QuotaGroup = SanitizeLogText(entry.QuotaGroup, b.redactor)
	entry.Error = SanitizeLogText(entry.Error, b.redactor)
	entry.Detail = SanitizeLogText(entry.Detail, b.redactor)
	if len(entry.Trace) > 0 {
		cleaned := make([]string, len(entry.Trace))
		for i, t := range entry.Trace {
			cleaned[i] = SanitizeLogText(t, b.redactor)
		}
		entry.Trace = cleaned
	}

	b.entries[b.next] = entry
	b.next = (b.next + 1) % len(b.entries)
	if b.filled < len(b.entries) {
		b.filled++
	}

	for _, ch := range b.subs {
		select {
		case ch <- entry:
		default:
			// Drop oldest queued message if subscriber fell behind so gateway never blocks.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- entry:
			default:
			}
		}
	}
	b.mu.Unlock()
}

// Recent returns entries with Seq > after in oldest-first order (up to limit when limit > 0).
func (b *LogBuffer) Recent(after int64, limit int) ([]LogEntry, int64) {
	if b == nil {
		return []LogEntry{}, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	last := b.seq
	out := make([]LogEntry, 0, b.filled)
	for i := 0; i < b.filled; i++ {
		idx := (b.next - b.filled + i + len(b.entries)) % len(b.entries)
		item := b.entries[idx]
		if item.Seq > after {
			out = append(out, item)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, last
}

// Subscribe registers a live log stream channel and returns its unsubscribe callback.
func (b *LogBuffer) Subscribe() (<-chan LogEntry, func()) {
	ch := make(chan LogEntry, logSubBuffer)
	if b == nil {
		return ch, func() {}
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ch, func() {}
	}
	b.nextSubID++
	id := b.nextSubID
	b.subs[id] = ch
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

// Done returns a channel closed when LogBuffer is shut down.
func (b *LogBuffer) Done() <-chan struct{} {
	if b == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return b.done
}

// Close closes the done signal and clears subscribers without closing send channels.
func (b *LogBuffer) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	clear(b.subs)
	close(b.done)
	b.mu.Unlock()
}

// SanitizeLogText scrubs secrets and strips ANSI escape sequences, control characters, and emojis.
func SanitizeLogText(s string, redactor *security.Redactor) string {
	if s == "" {
		return ""
	}
	if redactor != nil {
		s = redactor.Scrub(s)
	}
	s = stripANSISequences(s)
	var out strings.Builder
	out.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			out.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) || isEmojiOrSymbolRune(r) {
			continue
		}
		out.WriteRune(r)
	}
	return strings.TrimSpace(out.String())
}

func stripANSISequences(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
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

func isEmojiOrSymbolRune(r rune) bool {
	if unicode.Is(unicode.So, r) {
		return true
	}
	return (r >= 0x1F000 && r <= 0x1FFFF) ||
		(r >= 0x2600 && r <= 0x27BF) ||
		(r >= 0xFE00 && r <= 0xFE0F) ||
		r == 0x200D
}

func (b *LogBuffer) serveSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "stream_unsupported", "streaming not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsubscribe := b.Subscribe()
	defer unsubscribe()

	recent, _ := b.Recent(0, 100)
	var lastSeq int64
	for _, item := range recent {
		if err := writeLogSSEEvent(w, item); err != nil {
			return
		}
		lastSeq = item.Seq
	}
	flusher.Flush()

	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-b.Done():
			return
		case item := <-ch:
			if item.Seq <= lastSeq {
				continue
			}
			if err := writeLogSSEEvent(w, item); err != nil {
				return
			}
			lastSeq = item.Seq
			flusher.Flush()
		case <-keepAlive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeLogSSEEvent(w http.ResponseWriter, item LogEntry) error {
	payload, err := json.Marshal(item)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: log\nid: %d\ndata: %s\n\n", item.Seq, payload)
	return err
}
