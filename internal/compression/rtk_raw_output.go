package compression

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"unified2api/internal/security"
)

const (
	rawOutputBucketLen     = 2
	rawOutputPurgeThrottle = time.Minute
	defaultRawOutputBytes  = 1 << 20
	maxRawOutputReadBytes  = 2 << 20
	maxRawMetaReadBytes    = 64 << 10
	defaultRawOutputFiles  = 5000
	defaultRawOutputAge    = 14
	defaultSampleLimit     = 500
)

// RtkRawSample represents one persisted command-output capture used by Learn & Discover.
type RtkRawSample struct {
	ID        string `json:"id,omitempty"`
	Command   string `json:"command"`
	Output    string `json:"output"`
	Timestamp int64  `json:"timestamp,omitempty"`
}

// RawOutputPersistOptions controls bounded, redacted raw-output retention.
type RawOutputPersistOptions struct {
	Retention RtkRawOutputRetention
	Command   string
	MaxBytes  int
	Failure   *bool
}

// RawOutputPurgeResult reports the outcome of a retention purge pass.
type RawOutputPurgeResult struct {
	Skipped bool
	Scanned int
	Deleted int
	Errors  int
}

type rawOutputMeta struct {
	Command   string `json:"command,omitempty"`
	Timestamp int64  `json:"timestamp"`
	Failure   bool   `json:"failure"`
	Redacted  bool   `json:"redacted"`
	Bytes     int    `json:"bytes"`
}

// RawOutputStore persists redacted raw tool outputs under <dataDir>/compression/rtk/raw-output/.
type RawOutputStore struct {
	rootDir   string
	mu        sync.Mutex
	lastPurge time.Time
	wg        sync.WaitGroup
}

type secretRedactionRule struct {
	re          *regexp.Regexp
	replacement string
}

var (
	reRawOutputID      = regexp.MustCompile(`^[a-f0-9]{24}$`)
	reRawSlugNonWord   = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
	reSlugLeadingTS    = regexp.MustCompile(`^\d+-`)
	reSlugTrailingID   = regexp.MustCompile(`(?i)-[0-9a-f]{24}\.log$`)
	reSlugMultiUnder   = regexp.MustCompile(`_+`)
	reRawLogEntryLeadN = regexp.MustCompile(`^(\d+)-`)

	rawSecretRules = []secretRedactionRule{
		{
			re:          regexp.MustCompile("\x00U2A_RISK_[^\x00]+\x00"),
			replacement: "[REDACTED_SECRET]",
		},
		{
			re:          regexp.MustCompile(`-----BEGIN [A-Z0-9 ]{0,40}PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]{0,40}PRIVATE KEY-----`),
			replacement: "[REDACTED_PRIVATE_KEY]",
		},
		{
			re:          regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{16,})\b`),
			replacement: "[REDACTED_OPENAI_KEY]",
		},
		{
			re:          regexp.MustCompile(`\b(xox[baprs]-[A-Za-z0-9-]{16,})\b`),
			replacement: "[REDACTED_SLACK_TOKEN]",
		},
		{
			re:          regexp.MustCompile(`\b(AKIA[0-9A-Z]{16})\b`),
			replacement: "[REDACTED_AWS_KEY]",
		},
		{
			re:          regexp.MustCompile(`\b(ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
			replacement: "[REDACTED_GITHUB_TOKEN]",
		},
		{
			re:          regexp.MustCompile(`AIza[0-9A-Za-z_-]{35}`),
			replacement: "[REDACTED_GOOGLE_KEY]",
		},
		{
			re:          regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
			replacement: "[REDACTED_JWT]",
		},
		{
			re:          regexp.MustCompile(`(?i)((?:Proxy-)?Authorization:\s*(?:Bearer|Basic)\s+)[A-Za-z0-9._~+/-]+=*`),
			replacement: "${1}[REDACTED]",
		},
		{
			re:          regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/-]{16,}=*`),
			replacement: "${1}[REDACTED]",
		},
		{
			re:          regexp.MustCompile(`(?im)^(cookie|set-cookie)\s*:\s*[^\r\n]+`),
			replacement: "${1}: [REDACTED]",
		},
		{
			re:          regexp.MustCompile(`(?i)((?:--user|-u)(?:\s+|=))\S+:\S+`),
			replacement: "${1}[REDACTED]",
		},
		{
			re:          regexp.MustCompile(`(?i)((?:api[_-]?key|api[_-]?token|access[_-]?key|access[_-]?token|client[_-]?secret|auth[_-]?token|private[_-]?key|secret[_-]?key|credentials?|token|secret|password)\s*[:=]\s*)("[^"\r\n]+"|'[^'\r\n]+'|[^\s'"]+)`),
			replacement: "${1}[REDACTED]",
		},
	}
)

// NewRawOutputStore constructs a RawOutputStore rooted at <dataDir>/compression/rtk/raw-output.
func NewRawOutputStore(dataDir string) *RawOutputStore {
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return &RawOutputStore{}
	}
	return &RawOutputStore{
		rootDir: filepath.Join(trimmed, "compression", "rtk", "raw-output"),
	}
}

// RootDir returns the canonical store root directory.
func (s *RawOutputStore) RootDir() string {
	if s == nil {
		return ""
	}
	return s.rootDir
}

// RedactSecrets masks known API keys, bearer/basic tokens, private keys, and credential
// assignments using linear Go RE2 patterns.
func RedactSecrets(s string) string {
	out, _ := redactSecretsWithFlag(s)
	return out
}

func redactSecretsWithFlag(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	redacted := false
	cur := s
	if scrubbed := security.ScrubURLCredentials(cur); scrubbed != cur {
		redacted = true
		cur = scrubbed
	}
	for _, rule := range rawSecretRules {
		next := rule.re.ReplaceAllString(cur, rule.replacement)
		if next != cur {
			redacted = true
			cur = next
		}
	}
	return cur, redacted
}

// SafeUTF8Slice truncates s to at most maxBytes without splitting multi-byte UTF-8 runes,
// appending a clear truncation footer when truncated.
func SafeUTF8Slice(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	if cut < len(s) {
		_, size := utf8.DecodeRuneInString(s[cut:])
		if cut+size <= maxBytes {
			cut += size
		}
	}
	return s[:cut] + fmt.Sprintf("\n\n--- truncated at %d bytes ---", maxBytes)
}

// IsLikelyFailureOutput reports whether raw contains word-bounded diagnostic severity terms.
func IsLikelyFailureOutput(raw string) bool {
	return SeverityWordPattern.MatchString(raw)
}

// Persist writes a redacted, bounded raw output log and redacted .meta.json sidecar.
// Secrets are strictly redacted BEFORE UTF-8 byte truncation and BEFORE command metadata/slug writes.
func (s *RawOutputStore) Persist(raw string, opts RawOutputPersistOptions) (*RawOutputPointer, error) {
	if s == nil || s.rootDir == "" {
		return nil, nil
	}
	if opts.Retention == "" || opts.Retention == RtkRawRetentionNever {
		return nil, nil
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	isFailure := IsLikelyFailureOutput(raw)
	if opts.Failure != nil {
		isFailure = *opts.Failure
	}
	if opts.Retention == RtkRawRetentionFailures && !isFailure {
		return nil, nil
	}

	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultRawOutputBytes
	} else if maxBytes < 1024 {
		maxBytes = 1024
	}

	// SECURITY: Redact secrets BEFORE truncating so secrets straddling maxBytes never leak prefixes.
	redactedBody, bodyRedacted := redactSecretsWithFlag(raw)
	finalBody := SafeUTF8Slice(redactedBody, maxBytes)

	// SECURITY: Redact command BEFORE building filename slug, writing .meta.json, or returning pointer.
	redactedCmd, cmdRedacted := redactSecretsWithFlag(strings.TrimSpace(opts.Command))
	anyRedacted := bodyRedacted || cmdRedacted

	nowMs := time.Now().UnixMilli()
	slug := sanitizeCommandSlug(redactedCmd)
	idSeed := fmt.Sprintf("%d:%s:%d:%s", nowMs, slug, len(raw), finalBody)
	idSum := sha256.Sum256([]byte(idSeed))
	id := hex.EncodeToString(idSum[:])[:24]

	bucketDir := filepath.Join(s.rootDir, id[:rawOutputBucketLen])
	if err := os.MkdirAll(bucketDir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(bucketDir, 0o700)

	fileName := fmt.Sprintf("%d-%s-%s.log", nowMs, slug, id)
	logPath := filepath.Join(bucketDir, fileName)
	if err := os.WriteFile(logPath, []byte(finalBody), 0o600); err != nil {
		return nil, err
	}
	_ = os.Chmod(logPath, 0o600)

	meta := rawOutputMeta{
		Command:   redactedCmd,
		Timestamp: nowMs,
		Failure:   isFailure,
		Redacted:  anyRedacted,
		Bytes:     len(finalBody),
	}
	if metaBytes, err := json.Marshal(meta); err == nil {
		metaPath := strings.TrimSuffix(logPath, ".log") + ".meta.json"
		if err := os.WriteFile(metaPath, metaBytes, 0o600); err == nil {
			_ = os.Chmod(metaPath, 0o600)
		}
	}

	bodySum := sha256.Sum256([]byte(finalBody))
	return &RawOutputPointer{
		ID:       id,
		Command:  redactedCmd,
		Bytes:    len(finalBody),
		SHA256:   hex.EncodeToString(bodySum[:]),
		Redacted: anyRedacted,
	}, nil
}

// ReadByID strictly validates id against ^[a-f0-9]{24}$, ensures the resolved path resides
// inside the store root directory (refusing symlinks and non-regular files), and returns the
// bounded persisted raw log bytes.
func (s *RawOutputStore) ReadByID(id string) ([]byte, error) {
	if s == nil || s.rootDir == "" {
		return nil, errors.New("raw output store is not configured")
	}
	if !reRawOutputID.MatchString(id) {
		return nil, fmt.Errorf("invalid raw output id %q", id)
	}

	realRoot, err := resolveCanonicalRoot(s.rootDir)
	if err != nil {
		return nil, err
	}
	bucket := filepath.Join(filepath.Clean(s.rootDir), id[:rawOutputBucketLen])
	bucketInfo, err := os.Lstat(bucket)
	if err != nil {
		return nil, err
	}
	if bucketInfo.Mode()&os.ModeSymlink != 0 || !bucketInfo.IsDir() {
		return nil, os.ErrNotExist
	}
	realBucket, err := filepath.EvalSymlinks(bucket)
	if err != nil || !isPathWithinRoot(realRoot, realBucket) {
		return nil, errors.New("resolved path escapes raw output root")
	}
	entries, err := os.ReadDir(bucket)
	if err != nil {
		return nil, err
	}

	suffix := "-" + id + ".log"
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), suffix) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			continue
		}
		candidate := filepath.Clean(filepath.Join(bucket, entry.Name()))
		return readRegularFileWithinRoot(realRoot, candidate, maxRawOutputReadBytes)
	}
	return nil, os.ErrNotExist
}

// ListSamples loads the newest persisted raw-output samples (up to limit, default 500) for
// DiscoverRepeatedNoise and SuggestFilterDraft.
func (s *RawOutputStore) ListSamples(limit int) ([]RtkRawSample, error) {
	if s == nil || s.rootDir == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSampleLimit
	}

	entries := s.collectLogEntries()
	if len(entries) == 0 {
		return nil, nil
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].timestamp != entries[j].timestamp {
			return entries[i].timestamp > entries[j].timestamp
		}
		return entries[i].name > entries[j].name
	})

	realRoot, err := resolveCanonicalRoot(s.rootDir)
	if err != nil {
		return nil, nil
	}

	samples := make([]RtkRawSample, 0, min(limit, len(entries)))
	for _, entry := range entries {
		if len(samples) >= limit {
			break
		}
		rawBytes, err := readRegularFileWithinRoot(realRoot, entry.logPath, maxRawOutputReadBytes)
		if err != nil {
			continue
		}
		output := string(rawBytes)
		if strings.TrimSpace(output) == "" {
			continue
		}
		cmd := ""
		if metaBytes, err := readRegularFileWithinRoot(realRoot, entry.metaPath, maxRawMetaReadBytes); err == nil {
			var meta rawOutputMeta
			if json.Unmarshal(metaBytes, &meta) == nil && strings.TrimSpace(meta.Command) != "" {
				cmd = strings.TrimSpace(meta.Command)
			}
		}
		if cmd == "" {
			cmd = commandFromLogSlug(entry.name)
		}
		samples = append(samples, RtkRawSample{
			ID:        entry.id,
			Command:   cmd,
			Output:    output,
			Timestamp: entry.timestamp,
		})
	}
	return samples, nil
}

// Purge enforces maxFiles and maxAgeDays retention bounds, throttled to at most once per minute.
func (s *RawOutputStore) Purge(maxFiles, maxAgeDays int) (RawOutputPurgeResult, error) {
	if s == nil || s.rootDir == "" {
		return RawOutputPurgeResult{Skipped: true}, nil
	}

	now := time.Now()
	s.mu.Lock()
	if !s.lastPurge.IsZero() && now.Sub(s.lastPurge) < rawOutputPurgeThrottle {
		s.mu.Unlock()
		return RawOutputPurgeResult{Skipped: true}, nil
	}
	s.lastPurge = now
	s.mu.Unlock()

	return s.runPurge(now, maxFiles, maxAgeDays), nil
}

// SchedulePurge launches a throttled background purge off the request hot path.
func (s *RawOutputStore) SchedulePurge(maxFiles, maxAgeDays int) {
	if s == nil || s.rootDir == "" {
		return
	}
	now := time.Now()
	s.mu.Lock()
	if !s.lastPurge.IsZero() && now.Sub(s.lastPurge) < rawOutputPurgeThrottle {
		s.mu.Unlock()
		return
	}
	s.lastPurge = now
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = s.runPurge(now, maxFiles, maxAgeDays)
	}()
}

// WaitForPurge waits for any active background purge goroutine to complete.
func (s *RawOutputStore) WaitForPurge() {
	if s == nil {
		return
	}
	s.wg.Wait()
}

// ResetPurgeThrottle clears the 1-minute purge throttle window (useful for tests and admin triggers).
func (s *RawOutputStore) ResetPurgeThrottle() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.lastPurge = time.Time{}
	s.mu.Unlock()
}

type rawLogEntry struct {
	name      string
	id        string
	logPath   string
	metaPath  string
	timestamp int64
}

func (s *RawOutputStore) runPurge(now time.Time, maxFiles, maxAgeDays int) RawOutputPurgeResult {
	if maxFiles <= 0 {
		maxFiles = defaultRawOutputFiles
	}
	if maxAgeDays <= 0 {
		maxAgeDays = defaultRawOutputAge
	}
	maxAgeMs := int64(maxAgeDays) * 24 * int64(time.Hour/time.Millisecond)
	nowMs := now.UnixMilli()

	entries := s.collectLogEntries()
	res := RawOutputPurgeResult{Scanned: len(entries)}
	if len(entries) == 0 {
		return res
	}

	var (
		toDelete  []rawLogEntry
		remaining []rawLogEntry
	)
	for _, entry := range entries {
		if entry.timestamp > 0 && nowMs-entry.timestamp > maxAgeMs {
			toDelete = append(toDelete, entry)
		} else {
			remaining = append(remaining, entry)
		}
	}

	sort.Slice(remaining, func(i, j int) bool {
		if remaining[i].timestamp != remaining[j].timestamp {
			return remaining[i].timestamp > remaining[j].timestamp
		}
		return remaining[i].name > remaining[j].name
	})
	if len(remaining) > maxFiles {
		toDelete = append(toDelete, remaining[maxFiles:]...)
	}

	for _, item := range toDelete {
		if err := os.Remove(item.logPath); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				res.Errors++
			}
		} else {
			res.Deleted++
		}
		_ = os.Remove(item.metaPath)
	}
	return res
}

func (s *RawOutputStore) collectLogEntries() []rawLogEntry {
	realRoot, err := resolveCanonicalRoot(s.rootDir)
	if err != nil {
		return nil
	}
	rootEntries, err := os.ReadDir(s.rootDir)
	if err != nil {
		return nil
	}
	var out []rawLogEntry
	for _, dirEntry := range rootEntries {
		if dirEntry.Type()&os.ModeSymlink != 0 || !dirEntry.IsDir() || len(dirEntry.Name()) != rawOutputBucketLen {
			continue
		}
		bucketPath := filepath.Join(s.rootDir, dirEntry.Name())
		realBucket, err := filepath.EvalSymlinks(bucketPath)
		if err != nil || !isPathWithinRoot(realRoot, realBucket) {
			continue
		}
		subEntries, err := os.ReadDir(bucketPath)
		if err != nil {
			continue
		}
		for _, sub := range subEntries {
			if sub.IsDir() || sub.Type()&os.ModeSymlink != 0 || !sub.Type().IsRegular() || !strings.HasSuffix(sub.Name(), ".log") {
				continue
			}
			fullLog := filepath.Join(bucketPath, sub.Name())
			realLog, err := filepath.EvalSymlinks(fullLog)
			if err != nil || !isPathWithinRoot(realRoot, realLog) {
				continue
			}
			metaPath := strings.TrimSuffix(fullLog, ".log") + ".meta.json"
			out = append(out, rawLogEntry{
				name:      sub.Name(),
				id:        extractIDFromLogName(sub.Name()),
				logPath:   fullLog,
				metaPath:  metaPath,
				timestamp: extractTimestampFromLogName(sub.Name()),
			})
		}
	}
	return out
}

func resolveCanonicalRoot(rootDir string) (string, error) {
	cleanRoot := filepath.Clean(rootDir)
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cleanRoot, os.ErrNotExist
		}
		return "", err
	}
	return filepath.Clean(realRoot), nil
}

func readRegularFileWithinRoot(realRoot, targetPath string, maxBytes int64) ([]byte, error) {
	linfo, err := os.Lstat(targetPath)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, errors.New("refusing to read symlink or non-regular file")
	}
	realTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return nil, err
	}
	if !isPathWithinRoot(realRoot, filepath.Clean(realTarget)) {
		return nil, errors.New("resolved path escapes raw output root")
	}
	f, err := os.Open(realTarget)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.Mode().IsRegular() {
		return nil, errors.New("refusing to read non-regular file")
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func sanitizeCommandSlug(cmd string) string {
	if cmd == "" {
		return "tool-output"
	}
	norm := reRawSlugNonWord.ReplaceAllString(cmd, "_")
	norm = strings.Trim(norm, "_")
	if norm == "" {
		return "tool-output"
	}
	if len(norm) > 48 {
		norm = strings.TrimRight(norm[:48], "_")
		if norm == "" {
			return "tool-output"
		}
	}
	return norm
}

func commandFromLogSlug(fileName string) string {
	s := reSlugLeadingTS.ReplaceAllString(fileName, "")
	s = reSlugTrailingID.ReplaceAllString(s, "")
	s = strings.TrimSuffix(s, ".log")
	s = reSlugMultiUnder.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	if s == "" {
		return "tool-output"
	}
	return s
}

func extractTimestampFromLogName(name string) int64 {
	m := reRawLogEntryLeadN.FindStringSubmatch(name)
	if len(m) < 2 {
		return 0
	}
	ts, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0
	}
	return ts
}

func extractIDFromLogName(name string) string {
	trimmed := strings.TrimSuffix(name, ".log")
	if len(trimmed) < 25 || trimmed[len(trimmed)-25] != '-' {
		return ""
	}
	id := trimmed[len(trimmed)-24:]
	if !reRawOutputID.MatchString(id) {
		return ""
	}
	return id
}

func isPathWithinRoot(cleanRoot, cleanTarget string) bool {
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
