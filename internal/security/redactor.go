package security

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
)

// MaskValue hides a secret for display: "••••" followed by its last five
// runes, or "••••" alone when the value has five runes or fewer.
func MaskValue(value string) string {
	runes := []rune(value)
	if len(runes) <= 5 {
		return "••••"
	}
	return "••••" + string(runes[len(runes)-5:])
}

// Fingerprint returns the first 16 lowercase hex digits of the SHA-256 of value.
func Fingerprint(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:16]
}

// KeyDisplayID returns the last five runes of value, or its Fingerprint when
// it has five runes or fewer so a short key is never disclosed in full.
func KeyDisplayID(value string) string {
	runes := []rune(value)
	if len(runes) <= 5 {
		return Fingerprint(value)
	}
	return string(runes[len(runes)-5:])
}

// RedactURL renders a proxy entry or URL with any userinfo replaced by "***".
// Pool entries keep a #pool fragment, and unparsable inputs become "<invalid>".
func RedactURL(raw string) string {
	clean, pool := parseProxyEntry(raw)
	if clean != "" {
		raw = clean
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid>"
	}
	if u.User != nil {
		u.User = url.User("***")
	}
	if pool && u.Fragment == "" {
		u.Fragment = "pool"
	}
	rendered := u.String()
	if u.User != nil {
		if u.Scheme != "" {
			prefix := u.Scheme + "://"
			if rest, ok := strings.CutPrefix(rendered, prefix+"%2A%2A%2A@"); ok {
				rendered = prefix + "***@" + rest
			}
		} else if rest, ok := strings.CutPrefix(rendered, "//%2A%2A%2A@"); ok {
			rendered = "//***@" + rest
		}
	}
	return rendered
}

func proxySchemeRune(r byte) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.'
}

// ScrubURLCredentials replaces userinfo in every "scheme://user:pass@host"
// token embedded in text with "***" while preserving surrounding diagnostics.
func ScrubURLCredentials(text string) string {
	if text == "" || !strings.Contains(text, "://") {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	rest := text
	for {
		schemeEnd := strings.Index(rest, "://")
		if schemeEnd < 0 {
			out.WriteString(rest)
			return out.String()
		}
		schemeStart := schemeEnd
		for schemeStart > 0 && proxySchemeRune(rest[schemeStart-1]) {
			schemeStart--
		}
		out.WriteString(rest[:schemeStart])
		out.WriteString(rest[schemeStart : schemeEnd+3])

		authority := rest[schemeEnd+3:]
		end := strings.IndexAny(authority, "/?# \t\r\n\"'`")
		if end < 0 {
			end = len(authority)
		}
		segment := authority[:end]
		if at := strings.LastIndexByte(segment, '@'); at > 0 {
			out.WriteString("***")
			segment = segment[at:]
		}
		out.WriteString(segment)
		rest = authority[end:]
	}
}

func parseProxyEntry(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "direct" || trimmed == "direct4" || trimmed == "direct6" {
		return trimmed, false
	}
	pool := false
	if strings.HasPrefix(strings.ToLower(trimmed), "pool+") {
		trimmed = strings.TrimSpace(trimmed[len("pool+"):])
		pool = true
	}
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		if strings.EqualFold(strings.TrimSpace(u.Fragment), "pool") {
			pool = true
			u.Fragment = ""
			trimmed = u.String()
		}
	} else if idx := strings.LastIndex(trimmed, "#"); idx >= 0 && strings.EqualFold(strings.TrimSpace(trimmed[idx+1:]), "pool") {
		pool = true
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	return trimmed, pool
}

// Redactor scrubs configured secrets from text such as log lines and error
// messages. ReplaceValues swaps the replacer atomically so concurrent Scrub
// calls remain lock-free.
type Redactor struct {
	replacer atomic.Value
}

// NewRedactor returns a Redactor initialized with an empty secret set.
func NewRedactor() *Redactor {
	r := &Redactor{}
	r.replacer.Store(strings.NewReplacer())
	return r
}

// ReplaceValues atomically replaces the active secret set. Non-empty unique
// values are ordered longest-first so a secret containing a shorter one is
// scrubbed whole in a single pass.
func (r *Redactor) ReplaceValues(values []string) {
	if r == nil {
		return
	}
	sorted := make([]string, len(values))
	copy(sorted, values)
	sort.Slice(sorted, func(i, j int) bool {
		if len(sorted[i]) != len(sorted[j]) {
			return len(sorted[i]) > len(sorted[j])
		}
		return sorted[i] < sorted[j]
	})

	replacements := make([]string, 0, 2*len(sorted))
	seen := make(map[string]bool, len(sorted))
	for _, value := range sorted {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		replacements = append(replacements, value, "***")
	}
	r.replacer.Store(strings.NewReplacer(replacements...))
}

// Scrub replaces every non-empty configured secret in value in one pass.
func (r *Redactor) Scrub(value string) string {
	if r == nil {
		return value
	}
	replacer, _ := r.replacer.Load().(*strings.Replacer)
	if replacer == nil {
		return value
	}
	return replacer.Replace(value)
}
