package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"unified2api/internal/security"
)

const AdminCookieName = "unified2api_session"

const (
	loginWindow       = 5 * time.Minute
	maxLoginTries     = 5
	maxLoginPeers     = 4096
	maxAdminSessions  = 2048
	reauthWindow      = 5 * time.Minute
	maxReauthFailures = 5
)

type SessionInfo struct {
	Username    string    `json:"username"`
	CSRFToken   string    `json:"csrf_token"`
	ExpiresAt   time.Time `json:"expires_at"`
	AuthVersion string    `json:"-"`
}

type AuthManager struct {
	store          *ConfigStore
	logger         *slog.Logger
	mu             sync.Mutex
	sessions       map[[sha256.Size]byte]SessionInfo
	attempts       map[string][]time.Time
	reauthFailures []time.Time
	reauthInFlight int
	nextPrune      time.Time
	generation     uint64
	argonSlots     chan struct{}
}

func NewAuthManager(store *ConfigStore, logger *slog.Logger) *AuthManager {
	return &AuthManager{
		store: store, logger: logger,
		sessions:   make(map[[sha256.Size]byte]SessionInfo),
		attempts:   make(map[string][]time.Time),
		argonSlots: make(chan struct{}, 4),
	}
}

func (a *AuthManager) HandleLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAuthError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST to log in.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		var sizeError *http.MaxBytesError
		if errors.As(err, &sizeError) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Login payload exceeds 64 KiB.")
			return
		}
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Invalid login payload.")
		return
	}
	var credentials struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeStrictObject(body, &credentials); err != nil || credentials.Username == "" || credentials.Password == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Username and password are required.")
		return
	}
	generation, allowed := a.allowLogin(directPeerIP(r.RemoteAddr))
	if !allowed {
		writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Too many login attempts.")
		return
	}
	cfg := a.store.authConfig()
	select {
	case a.argonSlots <- struct{}{}:
	default:
		writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Too many concurrent login attempts.")
		return
	}
	passwordOK := security.VerifyPassword(cfg.PasswordHash, credentials.Password)
	<-a.argonSlots
	if !constantTimeEqual(cfg.Username, credentials.Username) || !passwordOK {
		writeAuthError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password.")
		return
	}
	token, session, err := a.createSession(cfg, generation)
	if err != nil {
		if a.logger != nil {
			a.logger.Error("admin session creation failed")
		}
		writeAuthError(w, http.StatusServiceUnavailable, "session_unavailable", "Could not create an admin session.")
		return
	}
	if old, err := r.Cookie(AdminCookieName); err == nil {
		a.deleteSession(old.Value)
	}
	http.SetCookie(w, adminCookie(r, token, session.ExpiresAt))
	writeAuthJSON(w, http.StatusOK, session)
}

func (a *AuthManager) allowLogin(peer string) (uint64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-loginWindow)
	if !now.Before(a.nextPrune) {
		for key, attempts := range a.attempts {
			if !attempts[len(attempts)-1].After(cutoff) {
				delete(a.attempts, key)
			}
		}
		a.nextPrune = now.Add(time.Minute)
	}
	attempts := a.attempts[peer]
	for len(attempts) > 0 && !attempts[0].After(cutoff) {
		attempts = attempts[1:]
	}
	if len(attempts) >= maxLoginTries || (len(attempts) == 0 && len(a.attempts) >= maxLoginPeers) {
		return 0, false
	}
	a.attempts[peer] = append(attempts, now)
	return a.generation, true
}

func directPeerIP(remote string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	return addr.WithZone("").Unmap().String()
}

func (a *AuthManager) createSession(cfg AuthConfig, generation uint64) (string, SessionInfo, error) {
	token := randomHex(32)
	now := time.Now().UTC()
	session := SessionInfo{
		Username: cfg.Username, CSRFToken: randomHex(32),
		ExpiresAt:   now.Add(time.Duration(cfg.SessionTTLMinutes) * time.Minute),
		AuthVersion: security.Fingerprint(cfg.PasswordHash),
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.generation != generation {
		return "", SessionInfo{}, errors.New("admin sessions invalidated during login")
	}
	if len(a.sessions) >= maxAdminSessions {
		var oldest [sha256.Size]byte
		var expiry time.Time
		for hash, existing := range a.sessions {
			if expiry.IsZero() || existing.ExpiresAt.Before(expiry) {
				oldest, expiry = hash, existing.ExpiresAt
			}
		}
		delete(a.sessions, oldest)
	}
	a.sessions[sha256.Sum256([]byte(token))] = session
	return token, session, nil
}

func (a *AuthManager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(AdminCookieName); err == nil {
		a.deleteSession(cookie.Value)
	}
	cookie := adminCookie(r, "", time.Unix(1, 0).UTC())
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
	w.WriteHeader(http.StatusNoContent)
}

func (a *AuthManager) deleteSession(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, sha256.Sum256([]byte(token)))
}

func (a *AuthManager) SessionFromRequest(r *http.Request) (SessionInfo, bool) {
	cookie, err := r.Cookie(AdminCookieName)
	if err != nil || cookie.Value == "" {
		return SessionInfo{}, false
	}
	key := sha256.Sum256([]byte(cookie.Value))
	cfg := a.store.authConfig()
	a.mu.Lock()
	defer a.mu.Unlock()
	session, ok := a.sessions[key]
	if !ok {
		return SessionInfo{}, false
	}
	if !time.Now().Before(session.ExpiresAt) || cfg.PasswordHash == "" ||
		session.Username != cfg.Username || session.AuthVersion != security.Fingerprint(cfg.PasswordHash) {
		delete(a.sessions, key)
		return SessionInfo{}, false
	}
	return session, true
}

func (a *AuthManager) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.SessionFromRequest(r); !ok {
			writeAuthError(w, http.StatusUnauthorized, "authentication_required", "Admin authentication is required.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *AuthManager) RequireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session, ok := a.SessionFromRequest(r)
		if !ok || !sameRequestOrigin(r) || !constantTimeEqual(session.CSRFToken, r.Header.Get("X-CSRF-Token")) {
			writeAuthError(w, http.StatusForbidden, "csrf_failed", "CSRF validation failed.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *AuthManager) pruneReauthFailuresLocked(now time.Time) []time.Time {
	cutoff := now.Add(-reauthWindow)
	failures := a.reauthFailures
	for len(failures) > 0 && !failures[0].After(cutoff) {
		failures = failures[1:]
	}
	if len(failures) == 0 {
		a.reauthFailures = nil
		return nil
	}
	a.reauthFailures = failures
	return failures
}

// ReauthRateLimitStatus reports whether admin re-authentication is currently
// locked out across all reveal/export/account routes and the retry delay in seconds.
func (a *AuthManager) ReauthRateLimitStatus() (bool, int) {
	if a == nil {
		return false, 0
	}
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	failures := a.pruneReauthFailuresLocked(now)
	if len(failures)+a.reauthInFlight < maxReauthFailures {
		return false, 0
	}
	if len(failures) == 0 {
		return true, int(reauthWindow / time.Second)
	}
	remaining := failures[0].Add(reauthWindow).Sub(now)
	if remaining < time.Second {
		remaining = time.Second
	}
	secs := int((remaining + time.Second - 1) / time.Second)
	return true, secs
}

// VerifyAdminPasswordChecked enforces a shared sliding-window failure budget
// before executing expensive Argon2id verification.
func (a *AuthManager) VerifyAdminPasswordChecked(password string) (bool, bool) {
	if a == nil || a.store == nil {
		return false, false
	}
	now := time.Now()
	a.mu.Lock()
	failures := a.pruneReauthFailuresLocked(now)
	if len(failures)+a.reauthInFlight >= maxReauthFailures {
		a.mu.Unlock()
		return false, true
	}
	a.reauthInFlight++
	a.mu.Unlock()

	accounted := false
	defer func() {
		if !accounted {
			a.mu.Lock()
			a.reauthInFlight--
			a.mu.Unlock()
		}
	}()

	a.argonSlots <- struct{}{}
	defer func() { <-a.argonSlots }()
	cfg := a.store.authConfig()
	ok := false
	if security.VerifyPassword(cfg.PasswordHash, password) {
		latest := a.store.authConfig()
		ok = cfg.Username == latest.Username && cfg.PasswordHash == latest.PasswordHash
	}

	now = time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reauthInFlight--
	accounted = true
	if ok {
		a.reauthFailures = nil
		return true, false
	}
	failures = a.pruneReauthFailuresLocked(now)
	failures = append(failures, now)
	if len(failures) > maxReauthFailures {
		failures = failures[len(failures)-maxReauthFailures:]
	}
	a.reauthFailures = failures
	return false, false
}

func (a *AuthManager) VerifyAdminPassword(password string) bool {
	ok, _ := a.VerifyAdminPasswordChecked(password)
	return ok
}

func (a *AuthManager) InvalidateAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.sessions)
	a.generation++
}

func (s *ConfigStore) authConfig() AuthConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.current.Hub.Auth
	cfg.RequireReauthForReveal = cloneBoolPtr(cfg.RequireReauthForReveal)
	return cfg
}

func requestHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.URL.Scheme, "https")
}

func adminCookie(r *http.Request, token string, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name: AdminCookieName, Value: token, Path: "/", HttpOnly: true,
		Secure: requestHTTPS(r), SameSite: http.SameSiteStrictMode, Expires: expires,
	}
}

func sameRequestOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	if len(values) == 0 {
		return true
	}
	origin, err := url.Parse(values[0])
	if len(values) != 1 || err != nil || origin.User != nil || origin.Path != "" || origin.RawQuery != "" ||
		origin.ForceQuery || origin.Fragment != "" || strings.Contains(values[0], "#") {
		return false
	}
	scheme := "http"
	if requestHTTPS(r) {
		scheme = "https"
	}
	return strings.EqualFold(origin.Scheme, scheme) && strings.EqualFold(origin.Host, r.Host)
}

func constantTimeEqual(a, b string) bool {
	left := sha256.Sum256([]byte(a))
	right := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(left[:], right[:]) == 1
}

func randomHex(size int) string {
	data := make([]byte, size)
	rand.Read(data) // crypto/rand guarantees success or terminates the process.
	return hex.EncodeToString(data)
}

func writeAuthError(w http.ResponseWriter, status int, code, message string) {
	writeAuthJSON(w, status, map[string]map[string]string{"error": {"code": code, "message": message}})
}

func writeAuthJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
