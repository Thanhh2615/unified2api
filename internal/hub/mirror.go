package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// MirrorCookieName is the HTTP cookie carrying an opaque mirror session token.
const MirrorCookieName = "unified2api_mirror_session"

const (
	mirrorTicketTTL   = 60 * time.Second
	mirrorSessionTTL  = 24 * time.Hour
	mirrorTokenBytes  = 32
	maxMirrorTickets  = 2048
	maxMirrorSessions = 2048
)

type mirrorTicket struct {
	email        string
	sessionToken string
	expiresAt    time.Time
}

type mirrorSession struct {
	email     string
	expiresAt time.Time
}

// MirrorBroker issues single-use 60s launch tickets and validates opaque mirror
// session tokens without storing plaintext passwords.
type MirrorBroker struct {
	verifyPassword func(string) bool
	now            func() time.Time

	mu       sync.Mutex
	tickets  map[[sha256.Size]byte]mirrorTicket
	sessions map[[sha256.Size]byte]mirrorSession
}

// NewMirrorBroker constructs a MirrorBroker with an optional delegated password
// verifier callback used for direct mirror authentication.
func NewMirrorBroker(verifyPassword ...func(string) bool) *MirrorBroker {
	var verifier func(string) bool
	if len(verifyPassword) > 0 {
		verifier = verifyPassword[0]
	}
	return &MirrorBroker{
		verifyPassword: verifier,
		now:            time.Now,
		tickets:        make(map[[sha256.Size]byte]mirrorTicket),
		sessions:       make(map[[sha256.Size]byte]mirrorSession),
	}
}

// IssueTicket generates a 60-second single-use 32-byte base64url launch ticket
// paired with a fresh opaque mirror session token.
func (b *MirrorBroker) IssueTicket(email string) (string, error) {
	ticket, err := randomBase64URL(mirrorTokenBytes)
	if err != nil {
		return "", err
	}
	sessionToken, err := randomBase64URL(mirrorTokenBytes)
	if err != nil {
		return "", err
	}

	now := b.now()
	digest := sha256.Sum256([]byte(ticket))

	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	if len(b.tickets) >= maxMirrorTickets {
		evictOldestTicket(b.tickets)
	}
	b.tickets[digest] = mirrorTicket{
		email:        strings.TrimSpace(email),
		sessionToken: sessionToken,
		expiresAt:    now.Add(mirrorTicketTTL),
	}
	return ticket, nil
}

// ConsumeTicket redeems a single-use launch ticket if present and unexpired,
// activating and returning the paired opaque session token.
func (b *MirrorBroker) ConsumeTicket(ticket string) (email string, sessionToken string, ok bool) {
	if ticket == "" {
		return "", "", false
	}
	now := b.now()
	digest := sha256.Sum256([]byte(ticket))

	b.mu.Lock()
	defer b.mu.Unlock()
	entry, found := b.tickets[digest]
	if !found {
		return "", "", false
	}
	delete(b.tickets, digest)
	if !now.Before(entry.expiresAt) {
		return "", "", false
	}
	b.pruneLocked(now)
	if len(b.sessions) >= maxMirrorSessions {
		evictOldestSession(b.sessions)
	}
	sessionDigest := sha256.Sum256([]byte(entry.sessionToken))
	b.sessions[sessionDigest] = mirrorSession{
		email:     entry.email,
		expiresAt: now.Add(mirrorSessionTTL),
	}
	return entry.email, entry.sessionToken, true
}

// ValidateCredential verifies an active opaque mirror session token or
// delegates to the optional password verifier callback.
func (b *MirrorBroker) ValidateCredential(cred string) bool {
	if cred == "" {
		return false
	}
	now := b.now()
	digest := sha256.Sum256([]byte(cred))

	b.mu.Lock()
	sess, found := b.sessions[digest]
	if found {
		if now.Before(sess.expiresAt) {
			b.mu.Unlock()
			return true
		}
		delete(b.sessions, digest)
	}
	b.mu.Unlock()

	if b.verifyPassword != nil {
		return b.verifyPassword(cred)
	}
	return false
}

func (b *MirrorBroker) pruneLocked(now time.Time) {
	for k, t := range b.tickets {
		if !now.Before(t.expiresAt) {
			delete(b.tickets, k)
		}
	}
	for k, s := range b.sessions {
		if !now.Before(s.expiresAt) {
			delete(b.sessions, k)
		}
	}
}

func evictOldestTicket(m map[[sha256.Size]byte]mirrorTicket) {
	var oldestKey [sha256.Size]byte
	var oldest time.Time
	first := true
	for k, v := range m {
		if first || v.expiresAt.Before(oldest) {
			oldestKey = k
			oldest = v.expiresAt
			first = false
		}
	}
	if !first {
		delete(m, oldestKey)
	}
}

func evictOldestSession(m map[[sha256.Size]byte]mirrorSession) {
	var oldestKey [sha256.Size]byte
	var oldest time.Time
	first := true
	for k, v := range m {
		if first || v.expiresAt.Before(oldest) {
			oldestKey = k
			oldest = v.expiresAt
			first = false
		}
	}
	if !first {
		delete(m, oldestKey)
	}
}

func randomBase64URL(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// FrameAncestorsMiddleware enforces Content-Security-Policy: frame-ancestors
// on mirror responses, restricting framing to 'self' and configured WebUI origins.
func FrameAncestorsMiddleware(webuiOrigins func() []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if next == nil {
			next = http.NotFoundHandler()
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var rawOrigins []string
			if webuiOrigins != nil {
				rawOrigins = webuiOrigins()
			}
			csp := buildFrameAncestorsCSP(rawOrigins)
			w.Header().Del("X-Frame-Options")
			w.Header().Set("Content-Security-Policy", csp)
			fw := &framePolicyWriter{ResponseWriter: w, csp: csp}
			next.ServeHTTP(fw, r)
		})
	}
}

func buildFrameAncestorsCSP(origins []string) string {
	parts := []string{"'self'"}
	seen := map[string]struct{}{"'self'": {}}
	for _, raw := range origins {
		normalized, ok := sanitizeOrigin(raw)
		if !ok {
			continue
		}
		if _, dup := seen[normalized]; dup {
			continue
		}
		seen[normalized] = struct{}{}
		parts = append(parts, normalized)
	}
	return "frame-ancestors " + strings.Join(parts, " ")
}

func sanitizeOrigin(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, ";,\r\n\t *") {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return scheme + "://" + u.Host, true
}

type framePolicyWriter struct {
	http.ResponseWriter
	csp         string
	wroteHeader bool
}

func (w *framePolicyWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *framePolicyWriter) applyHeaders() {
	w.Header().Del("X-Frame-Options")
	w.Header().Set("Content-Security-Policy", w.csp)
}

func (w *framePolicyWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.applyHeaders()
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *framePolicyWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.applyHeaders()
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}
