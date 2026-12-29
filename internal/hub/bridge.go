package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"unified2api/internal/buildinfo"
	"unified2api/internal/fsutil"
)

const (
	bridgePairCodeTTL = 5 * time.Minute
	// A Google cookie pool sync carries the whole ~30-cookie jar (OSID, SAPISID,
	// __Secure-1PSID/1PSIDTS, ...), which does not fit in the old 16 KiB cap.
	bridgeMaxBodyBytes       = 128 << 10
	bridgeMaxPairedTokens    = 16
	bridgeMaxRecentEvents    = 20
	bridgeMaxChallengeLog    = 32
	bridgePairRatePerMin     = 20
	bridgeSyncRatePerMin     = 120
	bridgeHealthRatePerMin   = 180
	bridgeTokensFileName     = "bridge_tokens.json"
	bridgeOriginHeaderName   = "Origin"
	bridgeDefaultClientIDVal = "default"
)

var (
	bridgeExtOriginRe = regexp.MustCompile(`^chrome-extension://[a-p]{32}$`)
	bridgeHex64Re     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	bridgeClientIDRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{4,64}$`)
	errBridgePersist  = errors.New("failed to persist bridge token store")
)

type persistedBridgeToken struct {
	ID               string `json:"id"`
	ClientID         string `json:"client_id"`
	Origin           string `json:"origin"`
	TokenHash        string `json:"token_hash"`
	ExtensionVersion string `json:"extension_version,omitempty"`
	PairedAt         string `json:"paired_at"`
	LastSeenAt       string `json:"last_seen_at,omitempty"`
}

type persistedBridgeStore struct {
	Version int                    `json:"version"`
	Tokens  []persistedBridgeToken `json:"tokens"`
}

// BridgeAccountOption represents an account choice (e.g., Cloudflare accounts) when disambiguation is needed.
type BridgeAccountOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// BridgeSyncEvent records a sanitized recent sync event for the WebUI activity feed.
type BridgeSyncEvent struct {
	ID              string `json:"id"`
	Provider        string `json:"provider"`
	Source          string `json:"source"`
	Status          string `json:"status"`
	Label           string `json:"label,omitempty"`
	MaskedKey       string `json:"masked_key,omitempty"`
	AccountID       string `json:"account_id,omitempty"`
	Verified        *bool  `json:"verified,omitempty"`
	ProviderEnabled bool   `json:"provider_enabled,omitempty"`
	Message         string `json:"message,omitempty"`
	SyncedAt        string `json:"synced_at"`
}

// BridgeStatusResponse is returned to authenticated WebUI clients by GET /api/hub/bridge/status.
type BridgeStatusResponse struct {
	Paired              bool              `json:"paired"`
	PairedCount         int               `json:"paired_count"`
	BridgeURL           string            `json:"bridge_url"`
	ExtensionPath       string            `json:"extension_path"`
	ActiveChallengeID   string            `json:"active_challenge_id,omitempty"`
	ActiveCodeExpiresAt string            `json:"active_code_expires_at,omitempty"`
	ChallengeStatus     string            `json:"challenge_status,omitempty"`
	LastSeenAt          string            `json:"last_seen_at,omitempty"`
	RecentEvents        []BridgeSyncEvent `json:"recent_events"`
}

// BridgeHealthResponse is returned to paired extensions by GET /api/hub/bridge/health.
type BridgeHealthResponse struct {
	OK            bool     `json:"ok"`
	ServerVersion string   `json:"server_version"`
	ClientID      string   `json:"client_id"`
	PairedAt      string   `json:"paired_at"`
	BridgeURL     string   `json:"bridge_url"`
	Providers     []string `json:"providers"`
}

// BridgeSyncResult is returned to the paired browser extension by POST /api/hub/bridge/sync.
type BridgeSyncResult struct {
	OK              bool                  `json:"ok"`
	Provider        string                `json:"provider"`
	Status          string                `json:"status"`
	CredentialID    string                `json:"credential_id,omitempty"`
	Label           string                `json:"label,omitempty"`
	MaskedKey       string                `json:"masked_key,omitempty"`
	AccountID       string                `json:"account_id,omitempty"`
	Accounts        []BridgeAccountOption `json:"accounts,omitempty"`
	Verified        *bool                 `json:"verified,omitempty"`
	VerifyLatencyMS int64                 `json:"verify_latency_ms,omitempty"`
	VerifyError     string                `json:"verify_error,omitempty"`
	ProviderEnabled bool                  `json:"provider_enabled,omitempty"`
	Message         string                `json:"message,omitempty"`
}

// LocalScanItemView represents a single sanitized local-scan import outcome.
type LocalScanItemView struct {
	Provider        string `json:"provider"`
	Source          string `json:"source"`
	Status          string `json:"status"`
	HTTPStatus      int    `json:"http_status,omitempty"`
	MaskedKey       string `json:"masked_key,omitempty"`
	AccountID       string `json:"account_id,omitempty"`
	ProviderEnabled bool   `json:"provider_enabled,omitempty"`
	Message         string `json:"message,omitempty"`
}

// LocalScanResponse is returned by POST /api/hub/bridge/scan-local.
type LocalScanResponse struct {
	ScannedSources int                 `json:"scanned_sources"`
	Found          int                 `json:"found"`
	Added          int                 `json:"added"`
	Exists         int                 `json:"exists"`
	Failed         int                 `json:"failed"`
	Items          []LocalScanItemView `json:"items"`
}

type bridgeTokenMatch struct {
	ClientID string
	PairedAt string
}

// BridgeBroker manages 1-time pairing challenges, per-installation SHA-256 hashed extension
// Bearer tokens, rate limiting, and sanitized sync history for the local browser extension bridge.
type BridgeBroker struct {
	mu                  sync.Mutex
	tokensPath          string
	nowFn               func() time.Time
	activeChallengeID   string
	pairCodeHash        string
	pairExpires         time.Time
	completedChallenges []string
	tokens              []persistedBridgeToken
	recentEvents        []BridgeSyncEvent
	rateBuckets         map[string][]time.Time
}

func NewBridgeBroker(dataDir string, nowFn func() time.Time) *BridgeBroker {
	if nowFn == nil {
		nowFn = time.Now
	}
	tokensPath := ""
	if strings.TrimSpace(dataDir) != "" {
		tokensPath = filepath.Join(dataDir, bridgeTokensFileName)
	}
	b := &BridgeBroker{
		tokensPath:  tokensPath,
		nowFn:       nowFn,
		rateBuckets: make(map[string][]time.Time),
	}
	b.loadPersistedTokens()
	return b
}

func (b *BridgeBroker) loadPersistedTokens() {
	if b.tokensPath == "" {
		return
	}
	raw, err := os.ReadFile(b.tokensPath)
	if err != nil {
		return
	}
	var disk persistedBridgeStore
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
	}
	valid := make([]persistedBridgeToken, 0, len(disk.Tokens))
	for _, tok := range disk.Tokens {
		if bridgeExtOriginRe.MatchString(tok.Origin) && bridgeHex64Re.MatchString(tok.TokenHash) {
			if strings.TrimSpace(tok.ClientID) == "" {
				tok.ClientID = bridgeDefaultClientIDVal
			}
			valid = append(valid, tok)
		}
	}
	if len(valid) > bridgeMaxPairedTokens {
		valid = valid[len(valid)-bridgeMaxPairedTokens:]
	}
	b.tokens = valid
}

func (b *BridgeBroker) persistTokensSlice(tokens []persistedBridgeToken) error {
	if b.tokensPath == "" {
		return nil
	}
	payload := persistedBridgeStore{
		Version: 1,
		Tokens:  slices.Clone(tokens),
	}
	if payload.Tokens == nil {
		payload.Tokens = []persistedBridgeToken{}
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: %v", errBridgePersist, err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(filepath.Dir(b.tokensPath), 0o700); err != nil {
		return fmt.Errorf("%w: %v", errBridgePersist, err)
	}
	if err := fsutil.WriteFileAtomic(b.tokensPath, raw, false); err != nil {
		return fmt.Errorf("%w: %v", errBridgePersist, err)
	}
	return nil
}

func generateHexToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func normalizeBridgeClientID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return bridgeDefaultClientIDVal
	}
	if bridgeClientIDRe.MatchString(trimmed) {
		return trimmed
	}
	return ""
}

// IssuePairCode mints a 1-time 64-hex pairing code with a 5-minute TTL and a unique challenge ID.
func (b *BridgeBroker) IssuePairCode() (string, string, time.Time, error) {
	code, err := generateHexToken(32)
	if err != nil {
		return "", "", time.Time{}, err
	}
	challengeID, err := generateHexToken(12)
	if err != nil {
		return "", "", time.Time{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	expires := b.nowFn().UTC().Add(bridgePairCodeTTL)
	b.activeChallengeID = challengeID
	b.pairCodeHash = sha256Hex(code)
	b.pairExpires = expires
	return challengeID, code, expires, nil
}

// ConsumePairCode validates and consumes the active pairing code, persisting the new
// per-installation token hash atomically to disk BEFORE mutating in-memory state.
func (b *BridgeBroker) ConsumePairCode(origin, clientID, code, extVersion string) (string, string, error) {
	if !bridgeExtOriginRe.MatchString(origin) {
		return "", "", errors.New("invalid extension origin")
	}
	normClient := normalizeBridgeClientID(clientID)
	if normClient == "" {
		return "", "", errors.New("invalid client_id format")
	}
	trimmed := strings.ToLower(strings.TrimSpace(code))
	if !bridgeHex64Re.MatchString(trimmed) {
		return "", "", errors.New("invalid pairing code format")
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.nowFn().UTC()
	if b.pairCodeHash == "" || now.After(b.pairExpires) {
		b.activeChallengeID = ""
		b.pairCodeHash = ""
		b.pairExpires = time.Time{}
		return "", "", errors.New("pairing code is missing or expired")
	}
	gotHash := sha256Hex(trimmed)
	if subtle.ConstantTimeCompare([]byte(b.pairCodeHash), []byte(gotHash)) != 1 {
		return "", "", errors.New("pairing code mismatch")
	}

	token, err := generateHexToken(32)
	if err != nil {
		return "", "", err
	}
	tokenID, err := generateHexToken(8)
	if err != nil {
		return "", "", err
	}
	nowStr := now.Format(time.RFC3339)
	rec := persistedBridgeToken{
		ID:               tokenID,
		ClientID:         normClient,
		Origin:           origin,
		TokenHash:        sha256Hex(token),
		ExtensionVersion: strings.TrimSpace(extVersion),
		PairedAt:         nowStr,
		LastSeenAt:       nowStr,
	}

	// Replace only an existing token for the same (origin, client_id) pair so
	// multiple Chrome/Edge profiles using the same unpacked extension ID coexist cleanly.
	next := make([]persistedBridgeToken, 0, len(b.tokens)+1)
	for _, existing := range b.tokens {
		if !(existing.Origin == origin && existing.ClientID == normClient) {
			next = append(next, existing)
		}
	}
	next = append(next, rec)
	if len(next) > bridgeMaxPairedTokens {
		next = next[len(next)-bridgeMaxPairedTokens:]
	}

	// Commit to disk FIRST so a persistence error never mutates RAM or burns the challenge.
	if err := b.persistTokensSlice(next); err != nil {
		return "", "", err
	}

	pairedChallengeID := b.activeChallengeID
	b.tokens = next
	b.activeChallengeID = ""
	b.pairCodeHash = ""
	b.pairExpires = time.Time{}
	if pairedChallengeID != "" {
		b.completedChallenges = append(b.completedChallenges, pairedChallengeID)
		if len(b.completedChallenges) > bridgeMaxChallengeLog {
			b.completedChallenges = b.completedChallenges[len(b.completedChallenges)-bridgeMaxChallengeLog:]
		}
	}
	return token, normClient, nil
}

func (b *BridgeBroker) verifyTokenDetail(origin, bearerToken string) (bridgeTokenMatch, bool) {
	if !bridgeExtOriginRe.MatchString(origin) {
		return bridgeTokenMatch{}, false
	}
	trimmed := strings.ToLower(strings.TrimSpace(bearerToken))
	if !bridgeHex64Re.MatchString(trimmed) {
		return bridgeTokenMatch{}, false
	}
	gotHash := []byte(sha256Hex(trimmed))

	b.mu.Lock()
	defer b.mu.Unlock()
	nowStr := b.nowFn().UTC().Format(time.RFC3339)
	for i := range b.tokens {
		if b.tokens[i].Origin != origin {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(b.tokens[i].TokenHash), gotHash) == 1 {
			b.tokens[i].LastSeenAt = nowStr
			return bridgeTokenMatch{
				ClientID: b.tokens[i].ClientID,
				PairedAt: b.tokens[i].PairedAt,
			}, true
		}
	}
	return bridgeTokenMatch{}, false
}

func (b *BridgeBroker) verifyTokenDetailByBearer(bearerToken string) (bridgeTokenMatch, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(bearerToken))
	if !bridgeHex64Re.MatchString(trimmed) {
		return bridgeTokenMatch{}, false
	}
	gotHash := []byte(sha256Hex(trimmed))

	b.mu.Lock()
	defer b.mu.Unlock()
	nowStr := b.nowFn().UTC().Format(time.RFC3339)
	for i := range b.tokens {
		if subtle.ConstantTimeCompare([]byte(b.tokens[i].TokenHash), gotHash) == 1 {
			b.tokens[i].LastSeenAt = nowStr
			return bridgeTokenMatch{
				ClientID: b.tokens[i].ClientID,
				PairedAt: b.tokens[i].PairedAt,
			}, true
		}
	}
	return bridgeTokenMatch{}, false
}

func (b *BridgeBroker) VerifyToken(origin, bearerToken string) bool {
	_, ok := b.verifyTokenDetail(origin, bearerToken)
	return ok
}

// RevokeToken revokes only the caller's paired token (disk-first commit).
func (b *BridgeBroker) RevokeToken(origin, bearerToken string) (bool, error) {
	if !bridgeExtOriginRe.MatchString(origin) {
		return false, nil
	}
	trimmed := strings.ToLower(strings.TrimSpace(bearerToken))
	if !bridgeHex64Re.MatchString(trimmed) {
		return false, nil
	}
	gotHash := []byte(sha256Hex(trimmed))

	b.mu.Lock()
	defer b.mu.Unlock()
	next := make([]persistedBridgeToken, 0, len(b.tokens))
	removed := false
	for _, tok := range b.tokens {
		if tok.Origin == origin && subtle.ConstantTimeCompare([]byte(tok.TokenHash), gotHash) == 1 {
			removed = true
			continue
		}
		next = append(next, tok)
	}
	if !removed {
		return false, nil
	}
	if err := b.persistTokensSlice(next); err != nil {
		return false, err
	}
	b.tokens = next
	return true, nil
}

func (b *BridgeBroker) DisconnectAll() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.persistTokensSlice([]persistedBridgeToken{}); err != nil {
		return err
	}
	b.activeChallengeID = ""
	b.pairCodeHash = ""
	b.pairExpires = time.Time{}
	b.tokens = nil
	return nil
}

func (b *BridgeBroker) AllowRate(bucket string, limit int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.nowFn()
	cutoff := now.Add(-time.Minute)
	entries := b.rateBuckets[bucket]
	keep := entries[:0]
	for _, ts := range entries {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	if len(keep) >= limit {
		b.rateBuckets[bucket] = keep
		return false
	}
	keep = append(keep, now)
	b.rateBuckets[bucket] = keep
	return true
}

func (b *BridgeBroker) RecordEvent(ev BridgeSyncEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ev.SyncedAt == "" {
		ev.SyncedAt = b.nowFn().UTC().Format(time.RFC3339)
	}
	if ev.ID == "" {
		if id, err := generateHexToken(6); err == nil {
			ev.ID = id
		}
	}
	b.recentEvents = append([]BridgeSyncEvent{ev}, b.recentEvents...)
	if len(b.recentEvents) > bridgeMaxRecentEvents {
		b.recentEvents = b.recentEvents[:bridgeMaxRecentEvents]
	}
}

func (b *BridgeBroker) StatusSnapshot(bridgeURL, extPath, queryChallengeID string) BridgeStatusResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.nowFn().UTC()
	activeChallenge := ""
	activeExpires := ""
	if b.pairCodeHash != "" && !now.After(b.pairExpires) {
		activeChallenge = b.activeChallengeID
		activeExpires = b.pairExpires.Format(time.RFC3339)
	}
	challengeStatus := ""
	if qid := strings.TrimSpace(queryChallengeID); qid != "" {
		switch {
		case slices.Contains(b.completedChallenges, qid):
			challengeStatus = "paired"
		case activeChallenge != "" && activeChallenge == qid:
			challengeStatus = "pending"
		default:
			challengeStatus = "expired"
		}
	}
	lastSeen := ""
	for _, tok := range b.tokens {
		if tok.LastSeenAt > lastSeen {
			lastSeen = tok.LastSeenAt
		}
	}
	events := slices.Clone(b.recentEvents)
	if events == nil {
		events = []BridgeSyncEvent{}
	}
	return BridgeStatusResponse{
		Paired:              len(b.tokens) > 0,
		PairedCount:         len(b.tokens),
		BridgeURL:           bridgeURL,
		ExtensionPath:       extPath,
		ActiveChallengeID:   activeChallenge,
		ActiveCodeExpiresAt: activeExpires,
		ChallengeStatus:     challengeStatus,
		LastSeenAt:          lastSeen,
		RecentEvents:        events,
	}
}

func isLoopbackBridgeHost(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	host := h
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackPeerAddr(remoteAddr string) bool {
	peer := strings.TrimSpace(remoteAddr)
	if peer == "" {
		return false
	}
	host := peer
	if parsedHost, _, err := net.SplitHostPort(peer); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func maskBridgeSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if len(s) <= 10 {
		return "***"
	}
	return s[:6] + "..." + s[len(s)-4:]
}

var bridgeSupportedProviders = []string{
	"claude",
	"gemini",
	"chatgpt",
	"codebuddy",
	"openrouter",
	"cloudflare",
	"nvidia-nim",
	"cmdcode",
}

func decodeBridgeJWTClaims(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[1] == "" {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		padded := parts[1] + strings.Repeat("=", (4-len(parts[1])%4)%4)
		raw, err = base64.URLEncoding.DecodeString(padded)
		if err != nil {
			return nil
		}
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil
	}
	return claims
}

func classifyBridgeJWT(token string) ProviderID {
	claims := decodeBridgeJWTClaims(token)
	if len(claims) == 0 {
		return ""
	}
	if _, ok := claims["https://api.openai.com/auth"]; ok {
		return "chatgpt"
	}
	if _, ok := claims["https://api.openai.com/profile"]; ok {
		return "chatgpt"
	}
	if iss, _ := claims["iss"].(string); iss != "" {
		lower := strings.ToLower(iss)
		switch {
		case strings.Contains(lower, "openai.com"), strings.Contains(lower, "chatgpt.com"):
			return "chatgpt"
		case strings.Contains(lower, "codebuddy.ai"), strings.Contains(lower, "codebuddy.cn"), strings.Contains(lower, "workbuddy"), strings.Contains(lower, "copilot.tencent.com"):
			return "codebuddy"
		}
	}
	return ""
}

func detectBridgeJSONCredential(raw string) (ProviderID, string) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return "", ""
	}
	if apiKey := firstNonEmptyStringField(obj, "api_key", "apiKey"); strings.HasPrefix(apiKey, "ck_") && len(apiKey) >= 16 {
		return "codebuddy", "api_key"
	}
	if authMap, ok := obj["auth"].(map[string]any); ok && authMap != nil {
		if tok := firstNonEmptyStringField(authMap, "accessToken", "access_token", "bearer_token", "token", "refreshToken", "refresh_token"); tok != "" {
			return "codebuddy", "oauth"
		}
	}
	if tokensMap, ok := obj["tokens"].(map[string]any); ok && tokensMap != nil {
		if tok := firstNonEmptyStringField(tokensMap, "access_token", "accessToken", "token"); tok != "" {
			return "chatgpt", "oauth"
		}
	}
	if tok := firstNonEmptyStringField(obj, "access_token", "accessToken", "bearer_token", "token"); tok != "" {
		if pid := classifyBridgeJWT(tok); pid != "" {
			return pid, "oauth"
		}
		if domain := strings.ToLower(firstNonEmptyStringField(obj, "domain", "issuer")); domain != "" {
			if strings.Contains(domain, "codebuddy") || strings.Contains(domain, "workbuddy") || strings.Contains(domain, "copilot.tencent.com") {
				return "codebuddy", "oauth"
			}
		}
	}
	return "", ""
}

func detectBridgeProviderByValue(value string) (ProviderID, string) {
	v := strings.TrimSpace(value)
	switch {
	case strings.HasPrefix(v, "sk-ant-sid"):
		return "claude", "cookie"
	case strings.HasPrefix(v, "sk-or-v1-") && len(v) >= 40:
		return "openrouter", "api_key"
	case (strings.HasPrefix(v, "cfut_") || strings.HasPrefix(v, "cfat_")) && len(v) >= 24:
		return "cloudflare", "api_key"
	case strings.HasPrefix(v, "nvapi-") && len(v) >= 24:
		return "nvidia-nim", "api_key"
	case strings.HasPrefix(v, "cc_") && len(v) >= 20:
		return "cmdcode", "api_key"
	case strings.HasPrefix(v, "ck_") && len(v) >= 16:
		return "codebuddy", "api_key"
	case strings.HasPrefix(v, "{"):
		return detectBridgeJSONCredential(v)
	case strings.Count(v, ".") == 2 && len(v) > 30:
		if pid := classifyBridgeJWT(v); pid != "" {
			return pid, "oauth"
		}
		return "", ""
	default:
		return "", ""
	}
}

func isSupportedBridgeProvider(pid ProviderID) bool {
	return slices.Contains(bridgeSupportedProviders, string(pid))
}

func (s *AdminServer) bridgeURL() string {
	listen := strings.TrimSpace(s.effective.WebUIListen)
	if listen == "" {
		listen = "127.0.0.1:8081"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return "http://127.0.0.1:8081"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func resolveBridgeExtensionDir() string {
	candidates := make([]string, 0, 3)
	if exe, err := os.Executable(); err == nil && exe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "extension"))
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates, filepath.Join(wd, "extension"))
	}
	for _, dir := range candidates {
		if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err == nil {
			if abs, err := filepath.Abs(dir); err == nil {
				return abs
			}
			return dir
		}
	}
	return "extension"
}

func (s *AdminServer) validateBridgeRequestHeaders(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !isLoopbackPeerAddr(r.RemoteAddr) {
		writeAuthError(w, http.StatusForbidden, "forbidden_peer", "Bridge accepts loopback connections only.")
		return "", false
	}
	if !isLoopbackBridgeHost(r.Host) {
		writeAuthError(w, http.StatusForbidden, "forbidden_host", "Bridge accepts loopback hosts only.")
		return "", false
	}
	origin := strings.TrimSpace(r.Header.Get(bridgeOriginHeaderName))
	if !bridgeExtOriginRe.MatchString(origin) {
		writeAuthError(w, http.StatusForbidden, "forbidden_origin", "Bridge accepts paired browser extension origins only.")
		return "", false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	return origin, true
}

func (s *AdminServer) handleBridgePreflight(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.validateBridgeRequestHeaders(w, r); !ok {
		return
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "300")
	w.WriteHeader(http.StatusNoContent)
}

func readBridgeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct == "" {
		writeAuthError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return false
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil || mt != "application/json" {
		writeAuthError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bridgeMaxBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Bridge request exceeds 128 KiB.")
			return false
		}
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read request body.")
		return false
	}
	if err := decodeStrictObject(raw, dst); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return false
	}
	return true
}

func extractBridgeBearer(r *http.Request) (string, bool) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	return strings.CutPrefix(authHeader, "Bearer ")
}

func (s *AdminServer) handleBridgeStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	qid := r.URL.Query().Get("challenge_id")
	writeAuthJSON(w, http.StatusOK, s.bridge.StatusSnapshot(s.bridgeURL(), resolveBridgeExtensionDir(), qid))
}

func (s *AdminServer) handleBridgeCreatePairCode(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	challengeID, code, expiresAt, err := s.bridge.IssuePairCode()
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "pair_code_failed", "Could not generate pairing code.")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"challenge_id":   challengeID,
		"code":           code,
		"expires_at":     expiresAt.Format(time.RFC3339),
		"expires_in_sec": int(bridgePairCodeTTL.Seconds()),
		"bridge_url":     s.bridgeURL(),
	})
}

func (s *AdminServer) handleBridgeDisconnect(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := s.bridge.DisconnectAll(); err != nil {
		writeAuthError(w, http.StatusInternalServerError, "disconnect_failed", "Could not revoke paired extensions.")
		return
	}
	if s.logger != nil {
		s.logger.Info("[Bridge] Disconnected all paired browser extensions")
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{"disconnected": true})
}

// validateBridgeHealthHeaders validates /api/hub/bridge/health requests.
// Chromium MV3 service workers omit the Origin header on GET requests to host-permission
// loopback URLs (sending Sec-Fetch-Site: none), while always sending Origin on POST.
// Missing Origin is permitted strictly for safe loopback GET requests when Sec-Fetch-Site
// is empty or "none"; any present Origin must match the strict chrome-extension regex.
func (s *AdminServer) validateBridgeHealthHeaders(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !isLoopbackPeerAddr(r.RemoteAddr) {
		writeAuthError(w, http.StatusForbidden, "forbidden_peer", "Bridge accepts loopback connections only.")
		return "", false
	}
	if !isLoopbackBridgeHost(r.Host) {
		writeAuthError(w, http.StatusForbidden, "forbidden_host", "Bridge accepts loopback hosts only.")
		return "", false
	}
	origin := strings.TrimSpace(r.Header.Get(bridgeOriginHeaderName))
	if origin == "" {
		secFetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
		if r.Method == http.MethodGet && (secFetchSite == "" || secFetchSite == "none") {
			return "", true
		}
		writeAuthError(w, http.StatusForbidden, "forbidden_origin", "Bridge accepts paired browser extension origins only.")
		return "", false
	}
	if !bridgeExtOriginRe.MatchString(origin) {
		writeAuthError(w, http.StatusForbidden, "forbidden_origin", "Bridge accepts paired browser extension origins only.")
		return "", false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	return origin, true
}

func (s *AdminServer) handleBridgeHealth(w http.ResponseWriter, r *http.Request) {
	origin, ok := s.validateBridgeHealthHeaders(w, r)
	if !ok {
		return
	}
	if !s.bridge.AllowRate("health", bridgeHealthRatePerMin) {
		writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Too many health checks.")
		return
	}
	bearer, hasBearer := extractBridgeBearer(r)
	var (
		match bridgeTokenMatch
		valid bool
	)
	if origin != "" {
		match, valid = s.bridge.verifyTokenDetail(origin, bearer)
	} else {
		match, valid = s.bridge.verifyTokenDetailByBearer(bearer)
	}
	if !hasBearer || !valid {
		writeAuthError(w, http.StatusUnauthorized, "unauthorized", "Invalid or revoked bridge token.")
		return
	}
	writeAuthJSON(w, http.StatusOK, BridgeHealthResponse{
		OK:            true,
		ServerVersion: buildinfo.Version,
		ClientID:      match.ClientID,
		PairedAt:      match.PairedAt,
		BridgeURL:     s.bridgeURL(),
		Providers:     slices.Clone(bridgeSupportedProviders),
	})
}

func (s *AdminServer) handleBridgeRevoke(w http.ResponseWriter, r *http.Request) {
	origin, ok := s.validateBridgeRequestHeaders(w, r)
	if !ok {
		return
	}
	if !s.bridge.AllowRate("pair", bridgePairRatePerMin) {
		writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Too many revoke requests.")
		return
	}
	bearer, hasBearer := extractBridgeBearer(r)
	if !hasBearer {
		writeAuthError(w, http.StatusUnauthorized, "unauthorized", "Bearer token is required.")
		return
	}
	removed, err := s.bridge.RevokeToken(origin, bearer)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "revoke_failed", "Could not persist token revocation.")
		return
	}
	if !removed {
		writeAuthError(w, http.StatusUnauthorized, "unauthorized", "Invalid or already revoked bridge token.")
		return
	}
	if s.logger != nil {
		s.logger.Info("[Bridge] Browser extension revoked its own token")
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": true})
}

func (s *AdminServer) handleBridgePair(w http.ResponseWriter, r *http.Request) {
	origin, ok := s.validateBridgeRequestHeaders(w, r)
	if !ok {
		return
	}
	if !s.bridge.AllowRate("pair", bridgePairRatePerMin) {
		writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Too many pairing attempts.")
		return
	}
	var req struct {
		Code             string `json:"code"`
		ClientID         string `json:"client_id"`
		ExtensionVersion string `json:"extension_version"`
	}
	if !readBridgeJSONBody(w, r, &req) {
		return
	}
	token, clientID, err := s.bridge.ConsumePairCode(origin, req.ClientID, req.Code, req.ExtensionVersion)
	if err != nil {
		if errors.Is(err, errBridgePersist) {
			writeAuthError(w, http.StatusInternalServerError, "persist_failed", "Could not save paired extension session.")
			return
		}
		writeAuthError(w, http.StatusUnauthorized, "invalid_pair_code", "Pairing code is invalid, used, or expired.")
		return
	}
	if s.logger != nil {
		s.logger.Info("[Bridge] Browser extension paired", "client_id", clientID, "version", strings.TrimSpace(req.ExtensionVersion))
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"token":          token,
		"client_id":      clientID,
		"bridge_url":     s.bridgeURL(),
		"server_version": buildinfo.Version,
		"providers":      slices.Clone(bridgeSupportedProviders),
	})
}

func (s *AdminServer) handleBridgeSync(w http.ResponseWriter, r *http.Request) {
	origin, ok := s.validateBridgeRequestHeaders(w, r)
	if !ok {
		return
	}
	if !s.bridge.AllowRate("sync", bridgeSyncRatePerMin) {
		writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Too many bridge sync requests.")
		return
	}
	bearer, hasBearer := extractBridgeBearer(r)
	if !hasBearer || !s.bridge.VerifyToken(origin, bearer) {
		writeAuthError(w, http.StatusUnauthorized, "unauthorized", "Invalid or revoked bridge token.")
		return
	}

	var req struct {
		Provider   string          `json:"provider"`
		Kind       string          `json:"kind"`
		Value      string          `json:"value"`
		Cookies    json.RawMessage `json:"cookies"`
		Label      string          `json:"label"`
		AuthUser   *int            `json:"authuser"`
		Name       string          `json:"name"`
		AccountID  string          `json:"account_id"`
		AutoEnable *bool           `json:"auto_enable"`
		Verify     *bool           `json:"verify"`
	}
	if !readBridgeJSONBody(w, r, &req) {
		return
	}

	// Re-check token right before commit in case admin revoked while body was being read.
	if !s.bridge.VerifyToken(origin, bearer) {
		writeAuthError(w, http.StatusUnauthorized, "unauthorized", "Bridge token was revoked.")
		return
	}

	autoEnable := true
	if req.AutoEnable != nil {
		autoEnable = *req.AutoEnable
	}
	verify := true
	if req.Verify != nil {
		verify = *req.Verify
	}
	// The extension posts a whole cookie jar as `cookies` (array of cookie objects
	// or a raw string) instead of a single `value`; fold it into the value the
	// provider-specific sync expects.
	pid := ProviderID(strings.ToLower(strings.TrimSpace(req.Provider)))
	value := strings.TrimSpace(req.Value)
	if value == "" && len(req.Cookies) > 0 {
		if pid == "" || pid == "auto" {
			// A cookie jar carries no key prefix, so detectBridgeProviderByValue cannot
			// resolve it; without this the RFC 6265 filtering would be skipped entirely.
			if bridgeCookiePayloadLooksLikeGemini(req.Cookies) {
				pid = "gemini"
			}
		}
		value = normalizeBridgeCookiePayloadForProvider(pid, req.Cookies)
	}
	res, statusCode := s.syncBridgeCredential(r.Context(), bridgeCredentialInput{
		Provider:   pid,
		Kind:       strings.ToLower(strings.TrimSpace(req.Kind)),
		Value:      value,
		Label:      strings.TrimSpace(req.Label),
		AuthUser:   req.AuthUser,
		Name:       strings.TrimSpace(req.Name),
		AccountID:  strings.TrimSpace(req.AccountID),
		Source:     "extension",
		AutoEnable: autoEnable,
		Verify:     verify,
		StillValid: func() bool { return s.bridge.VerifyToken(origin, bearer) },
	})
	writeAuthJSON(w, statusCode, res)
}

func (s *AdminServer) handleBridgeScanLocal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scanner := s.localScanner
	if scanner == nil {
		scanner = NewLocalKeyScanner()
	}
	candidates, sourcesChecked := scanner.Scan()
	resp := LocalScanResponse{
		ScannedSources: sourcesChecked,
		Found:          len(candidates),
		Items:          make([]LocalScanItemView, 0, len(candidates)),
	}
	for _, cand := range candidates {
		res, statusCode := s.syncBridgeCredential(r.Context(), bridgeCredentialInput{
			Provider:   cand.Provider,
			Kind:       cand.Kind,
			Value:      cand.Value,
			Name:       cand.Name,
			AccountID:  cand.AccountID,
			Source:     cand.Source,
			AutoEnable: false,
			Verify:     false,
		})
		prov := res.Provider
		if prov == "" {
			prov = string(cand.Provider)
		}
		item := LocalScanItemView{
			Provider:        prov,
			Source:          cand.Source,
			Status:          res.Status,
			HTTPStatus:      statusCode,
			MaskedKey:       res.MaskedKey,
			AccountID:       res.AccountID,
			ProviderEnabled: res.ProviderEnabled,
			Message:         res.Message,
		}
		isSuccess := res.OK && statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices
		switch {
		case isSuccess && (res.Status == "added" || res.Status == "updated"):
			resp.Added++
		case isSuccess && res.Status == "exists":
			resp.Exists++
		default:
			if item.Status == "" || item.Status == "added" || item.Status == "updated" || item.Status == "exists" {
				item.Status = "failed"
			}
			resp.Failed++
			if s.logger != nil {
				s.logger.Warn("[Bridge] Local scan candidate sync failed",
					"provider", item.Provider,
					"source", item.Source,
					"status", item.Status,
					"http_status", statusCode,
				)
			}
		}
		resp.Items = append(resp.Items, item)
	}
	writeAuthJSON(w, http.StatusOK, resp)
}

type bridgeCredentialInput struct {
	Provider   ProviderID
	Kind       string
	Value      string
	Label      string
	AuthUser   *int
	Name       string
	AccountID  string
	Source     string
	AutoEnable bool
	Verify     bool
	StillValid func() bool
}

func normalizeBridgeCredentialValue(pid ProviderID, raw string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if trimmed == "" {
		return ""
	}
	if (pid == "" || pid == "auto" || pid == "chatgpt" || pid == "codebuddy") &&
		(strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
		var buf bytes.Buffer
		if err := json.Compact(&buf, []byte(trimmed)); err == nil {
			return buf.String()
		}
	}
	return trimmed
}

func extractBridgeSecretTokens(val string) (primary string, all []string) {
	trimmed := strings.TrimSpace(val)
	if !strings.HasPrefix(trimmed, "{") {
		return trimmed, []string{trimmed}
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return trimmed, []string{trimmed}
	}
	secretKeys := []string{
		"access_token", "accessToken", "bearer_token", "token",
		"refresh_token", "refreshToken", "id_token", "idToken",
		"api_key", "apiKey",
	}
	collectFrom := func(m map[string]any) {
		if m == nil {
			return
		}
		for _, k := range secretKeys {
			if s, ok := m[k].(string); ok {
				if st := strings.TrimSpace(s); len(st) >= 8 {
					if primary == "" {
						primary = st
					}
					all = append(all, st)
				}
			}
		}
	}
	collectFrom(obj)
	if authMap, ok := obj["auth"].(map[string]any); ok {
		collectFrom(authMap)
	}
	if tokensMap, ok := obj["tokens"].(map[string]any); ok {
		collectFrom(tokensMap)
	}
	if credsMap, ok := obj["credentials"].(map[string]any); ok {
		collectFrom(credsMap)
	}
	if primary == "" {
		primary = trimmed
	}
	all = append(all, trimmed)
	return primary, all
}

func (s *AdminServer) syncBridgeCredential(ctx context.Context, in bridgeCredentialInput) (BridgeSyncResult, int) {
	pid := in.Provider
	val := normalizeBridgeCredentialValue(pid, in.Value)
	if val == "" || strings.ContainsAny(val, "\r\n") {
		return BridgeSyncResult{OK: false, Status: "invalid", Message: "Credential value is required."}, http.StatusBadRequest
	}
	kind := in.Kind
	if pid == "" || pid == "auto" {
		detectedPID, detectedKind := detectBridgeProviderByValue(val)
		if detectedPID == "" {
			return BridgeSyncResult{OK: false, Status: "invalid", Message: "Could not detect provider from credential format."}, http.StatusBadRequest
		}
		pid = detectedPID
		if kind == "" {
			kind = detectedKind
		}
	}
	if !isSupportedBridgeProvider(pid) {
		return BridgeSyncResult{OK: false, Provider: string(pid), Status: "invalid", Message: "Unsupported provider."}, http.StatusBadRequest
	}
	if pid == "claude" && kind != "" && kind != "cookie" {
		return BridgeSyncResult{OK: false, Provider: "claude", Status: "invalid", Message: "Claude bridge sync requires kind=cookie."}, http.StatusBadRequest
	}
	if pid == "gemini" && kind != "" && kind != "cookie" {
		return BridgeSyncResult{OK: false, Provider: "gemini", Status: "invalid", Message: "Gemini bridge sync requires kind=cookie (a signed-in gemini.google.com cookie jar)."}, http.StatusBadRequest
	}
	if pid != "claude" && pid != "gemini" && kind == "cookie" {
		return BridgeSyncResult{OK: false, Provider: string(pid), Status: "invalid", Message: "Only Claude and Gemini accept cookie sync; API key and OAuth providers require api_key or oauth."}, http.StatusBadRequest
	}
	if _, registered := s.providerAdmins[pid]; !registered {
		return BridgeSyncResult{OK: false, Provider: string(pid), Status: "failed", Message: "Provider is not registered."}, http.StatusNotFound
	}
	// Shared revocation guard: the token can be revoked while a slow body or a
	// provider round-trip is in flight, and nothing may be committed after that.
	if in.StillValid != nil && !in.StillValid() {
		return BridgeSyncResult{OK: false, Provider: string(pid), Status: "invalid", Message: "Bridge token was revoked."}, http.StatusUnauthorized
	}

	primarySecret, allSecrets := extractBridgeSecretTokens(val)
	masked := maskBridgeSecret(primarySecret)
	scrub := func(msg string) string {
		if msg == "" {
			return ""
		}
		out := strings.TrimSpace(msg)
		for _, sec := range allSecrets {
			if len(sec) >= 8 {
				out = strings.ReplaceAll(out, sec, "***")
			}
		}
		return out
	}

	var res BridgeSyncResult
	var httpStatus int

	switch pid {
	case "claude":
		if !strings.HasPrefix(val, "sk-ant-sid") {
			return BridgeSyncResult{OK: false, Provider: "claude", Status: "invalid", Message: "Claude sessionKey must start with sk-ant-sid."}, http.StatusBadRequest
		}
		res, httpStatus = s.syncClaudeCookie(ctx, val, masked, scrub)
	case "gemini":
		res, httpStatus = s.syncGeminiCookie(ctx, in, val, masked, scrub)
	case "chatgpt":
		res, httpStatus = s.syncChatGPTCredential(ctx, in, val, masked, scrub)
	case "codebuddy":
		res, httpStatus = s.syncCodeBuddyCredential(ctx, in, val, masked, scrub)
	case "cloudflare":
		res, httpStatus = s.syncCloudflareKey(ctx, in, val, masked, scrub)
	case "cmdcode":
		res, httpStatus = s.syncCmdCodeKey(ctx, in, val, masked, scrub)
	default:
		res, httpStatus = s.syncFreeKitKey(ctx, pid, in, val, masked, scrub)
	}

	// Strict auto-enable gate:
	// - When verification is requested (extension sync), ONLY auto-enable a newly added
	//   credential that actually passed verification (Verified == true); duplicate 409 retries
	//   or failed/unverified saves MUST NOT bypass verification and auto-enable the provider.
	// - When verification is intentionally disabled (local scan), allow auto-enabling newly added keys.
	canAutoEnable := res.OK && in.AutoEnable && (res.Status == "added" ||
		// Session-rotated pools enable on verified updates too so an existing stale account
		// doesn't leave the provider stuck disabled after a fresh extension sync.
		((pid == "gemini" || pid == "chatgpt" || pid == "codebuddy") && res.Status == "updated")) &&
		((in.Verify && res.Verified != nil && *res.Verified) || (!in.Verify && (res.Verified == nil || *res.Verified)))
	if pid == "gemini" && !geminiCookieCanAutoEnable(val) {
		// The design gate is explicit: only a cookie carrying both __Secure-1PSID
		// and OSID can serve as a signed-in session, so never flip the provider on
		// for a partial jar.
		canAutoEnable = false
	}
	if canAutoEnable {
		if entry, ok := s.store.ProviderEntry(pid); ok {
			if entry.Enabled {
				res.ProviderEnabled = true
			} else if err := s.store.SetProviderEnabled(pid, true); err == nil {
				res.ProviderEnabled = true
			}
		}
	}
	if res.OK {
		s.refreshAllSecrets()
	}

	s.bridge.RecordEvent(BridgeSyncEvent{
		Provider:        string(pid),
		Source:          in.Source,
		Status:          res.Status,
		Label:           res.Label,
		MaskedKey:       res.MaskedKey,
		AccountID:       res.AccountID,
		Verified:        res.Verified,
		ProviderEnabled: res.ProviderEnabled,
		Message:         res.Message,
	})
	if s.logger != nil {
		s.logger.Info("[Bridge] Credential sync processed", "provider", string(pid), "source", in.Source, "status", res.Status)
	}
	return res, httpStatus
}

func (s *AdminServer) callProviderAdminJSON(ctx context.Context, pid ProviderID, method, subPath string, payload any) (int, []byte, error) {
	handler, ok := s.providerAdmins[pid]
	if !ok {
		return http.StatusNotFound, nil, errors.New("provider admin handler not found")
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return http.StatusInternalServerError, nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "/api/providers/"+string(pid)+subPath, bodyReader)
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cw := newMemoryWriter()
	handler.ServeHTTP(cw, req)
	return cw.status, cw.buf.Bytes(), nil
}

func (s *AdminServer) testProviderVerifyEndpoint(ctx context.Context, pid ProviderID, subPath, fallbackErr string, scrub func(string) string) (*bool, int64, string) {
	started := time.Now()
	code, body, err := s.callProviderAdminJSON(ctx, pid, http.MethodPost, subPath, map[string]any{})
	elapsed := time.Since(started).Milliseconds()
	if err != nil {
		f := false
		return &f, elapsed, "Verification request failed."
	}
	if code == http.StatusNotFound {
		// Stub or provider without /test route: treat verification as unattempted rather than false failure.
		return nil, 0, ""
	}
	var parsed struct {
		OK        bool   `json:"ok"`
		LatencyMS int64  `json:"latency_ms"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		ok := code >= 200 && code < 300
		return &ok, elapsed, scrub(extractProviderErrorMessage(body, ""))
	}
	ok := parsed.OK && code >= 200 && code < 300
	latency := parsed.LatencyMS
	if latency <= 0 {
		latency = elapsed
	}
	errMsg := scrub(parsed.Error)
	if !ok && errMsg == "" {
		errMsg = scrub(extractProviderErrorMessage(body, fallbackErr))
	}
	return &ok, latency, errMsg
}

func (s *AdminServer) testFreeKitKey(ctx context.Context, pid ProviderID, keyID string, scrub func(string) string) (*bool, int64, string) {
	if strings.TrimSpace(keyID) == "" {
		return nil, 0, ""
	}
	return s.testProviderVerifyEndpoint(ctx, pid, "/keys/"+keyID+"/test", "Upstream key verification failed.", scrub)
}

func extractCreatedKeyIDAndName(body []byte, fallbackName string) (string, string) {
	var parsed struct {
		Key struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"key"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fallbackName
	}
	id := strings.TrimSpace(parsed.Key.ID)
	if id == "" {
		id = strings.TrimSpace(parsed.ID)
	}
	name := strings.TrimSpace(parsed.Key.Name)
	if name == "" {
		name = strings.TrimSpace(parsed.Name)
	}
	if name == "" {
		name = fallbackName
	}
	return id, name
}

func (s *AdminServer) syncClaudeCookie(ctx context.Context, cookieVal, masked string, scrub func(string) string) (BridgeSyncResult, int) {
	code, body, err := s.callProviderAdminJSON(ctx, "claude", http.MethodPost, "/accounts/import", map[string]string{
		"session_keys": cookieVal,
	})
	if err != nil {
		return BridgeSyncResult{OK: false, Provider: "claude", Status: "failed", MaskedKey: masked, Message: "Failed to import Claude session."}, http.StatusBadGateway
	}
	if code < 200 || code >= 300 {
		return BridgeSyncResult{OK: false, Provider: "claude", Status: "failed", MaskedKey: masked, Message: scrub(extractProviderErrorMessage(body, "Claude import rejected."))}, http.StatusBadGateway
	}

	var importedCount int
	var email, lastErr string
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		dataStr, ok := strings.CutPrefix(trimmed, "data:")
		if !ok {
			continue
		}
		var ev struct {
			Imported int    `json:"imported"`
			Email    string `json:"email"`
			Error    string `json:"error"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(dataStr)), &ev) == nil {
			if ev.Imported > importedCount {
				importedCount = ev.Imported
			}
			if ev.Email != "" {
				email = ev.Email
			}
			if ev.Error != "" {
				lastErr = ev.Error
			}
		}
	}
	if importedCount > 0 {
		verified := true
		return BridgeSyncResult{
			OK:        true,
			Provider:  "claude",
			Status:    "added",
			Label:     email,
			MaskedKey: masked,
			Verified:  &verified,
		}, http.StatusOK
	}
	msg := scrub(lastErr)
	if msg == "" {
		msg = "Claude sessionKey validation failed."
	}
	verified := false
	return BridgeSyncResult{
		OK:          false,
		Provider:    "claude",
		Status:      "failed",
		Label:       email,
		MaskedKey:   masked,
		Verified:    &verified,
		VerifyError: msg,
		Message:     msg,
	}, http.StatusBadGateway
}

// bridgeCookieNameValid rejects cookie names that would forge extra pairs once the jar is
// flattened back into "k=v; k=v" (a name of "x; SID" would inject SID), and control bytes
// that could corrupt logs or downstream headers.
func bridgeCookieNameValid(name string) bool {
	if name == "" || strings.ContainsAny(name, ";= \t\r\n") {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7f {
			return false
		}
	}
	return true
}

// bridgeGeminiCookieNames are the cookies only a signed-in Gemini session carries.
var bridgeGeminiCookieNames = []string{"__Secure-1PSID", "SAPISID", "OSID"}

// bridgeCookiePayloadLooksLikeGemini reports whether a JSON cookie jar carries a cookie that
// only a Gemini session has, so provider=auto can be resolved before RFC 6265 filtering.
func bridgeCookiePayloadLooksLikeGemini(raw json.RawMessage) bool {
	var objects []bridgeCookieEntry
	if err := json.Unmarshal(raw, &objects); err != nil {
		return false
	}
	for _, c := range objects {
		name := strings.TrimSpace(c.Name)
		for _, want := range bridgeGeminiCookieNames {
			if name == want {
				return true
			}
		}
	}
	return false
}

// normalizeBridgeCookiePayload folds the extension's `cookies` field into the
// "k=v; k=v" form every provider sync expects. The value is either a raw string,
// an array of cookie objects ({name, value, domain, ...}), or an array of "k=v".
func normalizeBridgeCookiePayload(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return strings.TrimSpace(single)
	}
	var objects []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &objects); err == nil {
		parts := make([]string, 0, len(objects))
		for _, c := range objects {
			name := strings.TrimSpace(c.Name)
			value := strings.TrimSpace(c.Value)
			if !bridgeCookieNameValid(name) || value == "" {
				continue
			}
			parts = append(parts, name+"="+value)
		}
		return strings.Join(parts, "; ")
	}
	var pairs []string
	if err := json.Unmarshal(raw, &pairs); err == nil {
		return strings.TrimSpace(strings.Join(pairs, "; "))
	}
	return trimmed
}

// bridgeCookieHostByProvider is the host a provider replays a whole browser jar against.
// Only providers that accept a full cookie jar are listed; everything else keeps the legacy
// order-preserving flattening.
var bridgeCookieHostByProvider = map[ProviderID]string{
	"gemini": "gemini.google.com",
}

// bridgeCookieEntry mirrors the {name, value, domain, path} objects the extension posts.
type bridgeCookieEntry struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Domain string `json:"domain"`
	Path   string `json:"path"`
}

// bridgeCookieDomainMatches applies the RFC 6265 domain-match test: a browser only replays a
// cookie to host when Domain equals host or is a dot-suffix of it. An "export all cookies" dump
// also carries accounts.google.com and youtube.com entries, and accounts.google.com owns its
// own OSID, so an unfiltered jar silently overwrites the real Gemini one.
// An empty Domain (older extension builds, raw header strings) always matches.
func bridgeCookieDomainMatches(host, domain string) bool {
	d := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain), "."))
	if d == "" {
		return true
	}
	return d == host || strings.HasSuffix(host, "."+d)
}

// normalizeBridgeCookiePayloadForProvider folds the extension's `cookies` field into the
// "k=v; k=v" form the provider sync expects. JSON cookie objects are filtered by RFC 6265
// domain-match and deduplicated by longest domain suffix (gemini.google.com beats .google.com)
// so the /u/N-specific value wins regardless of export order, matching the upstream
// gemini-web2api-go joinCookieEntries contract.
func normalizeBridgeCookiePayloadForProvider(pid ProviderID, raw json.RawMessage) string {
	host := bridgeCookieHostByProvider[pid]
	if host == "" {
		return normalizeBridgeCookiePayload(raw)
	}
	var objects []bridgeCookieEntry
	if err := json.Unmarshal(raw, &objects); err != nil {
		// Raw header strings and ["k=v"] arrays carry no domain to filter on.
		return normalizeBridgeCookiePayload(raw)
	}
	order := make([]string, 0, len(objects))
	best := make(map[string]string, len(objects))
	bestDomainLen := make(map[string]int, len(objects))
	for _, c := range objects {
		name := strings.TrimSpace(c.Name)
		value := strings.TrimSpace(c.Value)
		if name == "" || value == "" || !bridgeCookieNameValid(name) || !bridgeCookieDomainMatches(host, c.Domain) {
			continue
		}
		domainLen := len(strings.TrimPrefix(strings.TrimSpace(c.Domain), "."))
		prevLen, seen := bestDomainLen[name]
		if !seen {
			order = append(order, name)
			best[name] = value
			bestDomainLen[name] = domainLen
			continue
		}
		if domainLen > prevLen {
			best[name] = value
			bestDomainLen[name] = domainLen
		}
	}
	if len(order) == 0 {
		// Nothing in the jar is ever sent to the target host. Return empty so the caller
		// rejects it instead of storing a foreign cookie set as the provider session.
		return ""
	}
	parts := make([]string, 0, len(order))
	for _, name := range order {
		parts = append(parts, name+"="+best[name])
	}
	return strings.Join(parts, "; ")
}

// geminiCookieHasName reports whether a cookie jar carries the named cookie.
func geminiCookieHasName(cookie, name string) bool {
	for _, part := range strings.Split(cookie, ";") {
		key, _, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), name) {
			return true
		}
	}
	return false
}

// geminiCookieCanAutoEnable encodes the auto-enable gate from the design: a
// Gemini session is only usable when the jar carries both __Secure-1PSID and OSID.
func geminiCookieCanAutoEnable(cookie string) bool {
	return geminiCookieHasName(cookie, "__Secure-1PSID") && geminiCookieHasName(cookie, "OSID")
}

// syncGeminiCookie forwards a browser cookie jar to the embedded Gemini engine's
// POST /cookies/sync and, when requested, verifies the stored account with
// POST /cookies/{id}/check. added/updated/unchanged come straight from the engine.
func (s *AdminServer) syncGeminiCookie(ctx context.Context, in bridgeCredentialInput, cookieVal, masked string, scrub func(string) string) (BridgeSyncResult, int) {
	payload := map[string]any{"cookie": cookieVal}
	if label := strings.TrimSpace(in.Label); label != "" {
		payload["label"] = label
	}
	if in.AuthUser != nil {
		payload["authuser"] = *in.AuthUser
	}
	code, body, err := s.callProviderAdminJSON(ctx, "gemini", http.MethodPost, "/cookies/sync", payload)
	if err != nil {
		return BridgeSyncResult{OK: false, Provider: "gemini", Status: "failed", MaskedKey: masked, Message: "Failed to reach the Gemini provider."}, http.StatusBadGateway
	}
	if code < 200 || code >= 300 {
		return BridgeSyncResult{OK: false, Provider: "gemini", Status: "failed", MaskedKey: masked, Message: scrub(extractProviderErrorMessage(body, "Gemini cookie sync rejected."))}, http.StatusBadGateway
	}

	var parsed struct {
		Success bool   `json:"success"`
		ID      int64  `json:"id"`
		Action  string `json:"action"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || !parsed.Success {
		msg := parsed.Error
		if msg == "" {
			msg = "Gemini cookie sync rejected."
		}
		return BridgeSyncResult{OK: false, Provider: "gemini", Status: "failed", MaskedKey: masked, Message: scrub(msg)}, http.StatusBadGateway
	}

	status := strings.TrimSpace(parsed.Action)
	if status == "" {
		status = "updated"
	}
	res := BridgeSyncResult{
		OK:        true,
		Provider:  "gemini",
		Status:    status,
		Label:     strings.TrimSpace(in.Label),
		MaskedKey: masked,
		Message:   scrub(parsed.Message),
	}
	if parsed.ID > 0 {
		res.AccountID = fmt.Sprintf("%d", parsed.ID)
	}
	if in.Verify && parsed.ID > 0 {
		res.Verified, res.VerifyLatencyMS, res.VerifyError = s.checkGeminiCookie(ctx, parsed.ID, scrub)
		if res.Verified != nil && !*res.Verified {
			res.OK = false
			res.Status = "failed"
			// The row was stored; only the probe failed. Say so, and translate the engine's
			// Chinese verdict into an actionable Vietnamese sentence for the extension popup.
			res.Message = bridgeGeminiVerifyMessage(res.VerifyError)
		}
	}
	return res, http.StatusOK
}

// bridgeGeminiVerifyMessage translates the Gemini engine's probe verdict into the sentence
// the browser extension shows after a cookie was stored but could not be verified. The engine
// keeps its upstream (Chinese) wording; this boundary is where a human reads it.
func bridgeGeminiVerifyMessage(detail string) string {
	d := strings.TrimSpace(detail)
	switch {
	case d == "":
		return "Đã lưu cookie Gemini nhưng chưa xác thực được phiên đăng nhập."
	case strings.Contains(d, "被重定向到登录页"), strings.Contains(strings.ToLower(d), "redirected to google sign-in"):
		return "Đã lưu cookie Gemini nhưng Google chuyển hướng về trang đăng nhập: phiên đã hết hiệu lực hoặc IP ra của máy chủ bị đánh dấu. Hãy đăng nhập lại gemini.google.com rồi đồng bộ lại, hoặc gán proxy dân cư cho tài khoản này."
	case strings.Contains(d, "出口被上游限流"), strings.Contains(strings.ToLower(d), "rate-limited upstream"):
		return "Đã lưu cookie Gemini nhưng IP ra bị Google giới hạn (trang /sorry). Hãy đổi proxy rồi kiểm tra lại."
	case strings.Contains(d, "缺 OSID"), strings.Contains(strings.ToLower(d), "missing osid"):
		return "Đã lưu cookie Gemini nhưng thiếu OSID: hãy mở gemini.google.com khi đã đăng nhập rồi đồng bộ lại."
	case strings.Contains(d, "没有登录态"), strings.Contains(strings.ToLower(d), "without a signed-in session"):
		return "Đã lưu cookie Gemini nhưng trang /app không còn phiên đăng nhập (bị coi là khách). Hãy đăng nhập lại rồi đồng bộ lại."
	case strings.Contains(d, "账号序号"), strings.Contains(strings.ToLower(d), "invalid authuser slot"):
		return "Đã lưu cookie Gemini nhưng khe tài khoản /u/N không tồn tại: Google chuyển hướng về gemini.google.com/app thay vì khe đã chọn. Hãy chọn lại đúng khe /u/0/ … /u/9/ ở popup tiện ích hoặc ô số tài khoản trên WebUI rồi đồng bộ lại — không cần đăng nhập lại."
	default:
		// The engine keeps its upstream Chinese wording; this boundary is where a human
		// reads it. Strip non-ASCII so no raw Chinese reaches the Vietnamese popup, but keep
		// printable diagnostics ("dial tcp 10.0.0.1:443", "HTTP 502") when it carries them.
		if ascii := bridgeDetailASCII(d); ascii != d {
			if ascii != "" {
				return "Đã lưu cookie Gemini nhưng chưa xác thực được: " + ascii
			}
			return "Đã lưu cookie Gemini nhưng kiểm tra phiên trên máy chủ không thành công. Hãy kiểm tra proxy hoặc nhật ký Gemini trên WebUI."
		}
		return "Đã lưu cookie Gemini nhưng chưa xác thực được: " + d
	}
}

// bridgeDetailASCII collapses a probe verdict to printable ASCII with single spaces, dropping
// any Han characters and full-width punctuation the upstream engine emits.
func bridgeDetailASCII(detail string) string {
	var b strings.Builder
	for _, r := range detail {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// checkGeminiCookie asks the engine to validate a stored account (XSRF fetch
// against gemini.google.com through the bound proxy) and reports the verdict.
func (s *AdminServer) checkGeminiCookie(ctx context.Context, accountID int64, scrub func(string) string) (*bool, int64, string) {
	code, body, err := s.callProviderAdminJSON(ctx, "gemini", http.MethodPost,
		fmt.Sprintf("/cookies/%d/check", accountID), map[string]any{})
	if err != nil {
		failed := false
		return &failed, 0, "Verification request failed."
	}
	if code == http.StatusNotFound {
		return nil, 0, ""
	}
	var parsed struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
		TookMs int64  `json:"took_ms"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		ok := code >= 200 && code < 300
		return &ok, 0, scrub(extractProviderErrorMessage(body, ""))
	}
	ok := parsed.OK && code >= 200 && code < 300
	errMsg := ""
	if !ok {
		errMsg = scrub(parsed.Detail)
		if errMsg == "" {
			errMsg = "Gemini session cookie did not validate."
		}
	}
	return &ok, parsed.TookMs, errMsg
}

func (s *AdminServer) syncCloudflareKey(ctx context.Context, in bridgeCredentialInput, apiKey, masked string, scrub func(string) string) (BridgeSyncResult, int) {
	accountID := strings.TrimSpace(in.AccountID)
	if accountID == "" {
		detCode, detBody, detErr := s.callProviderAdminJSON(ctx, "cloudflare", http.MethodPost, "/detect-account", map[string]string{
			"api_key":   apiKey,
			"auth_type": "bearer",
		})
		if detErr != nil || detCode < 200 || detCode >= 300 {
			return BridgeSyncResult{
				OK:        false,
				Provider:  "cloudflare",
				Status:    "needs_account",
				MaskedKey: masked,
				Message:   scrub(extractProviderErrorMessage(detBody, "Could not auto-detect Cloudflare Account ID; enter Account ID manually.")),
			}, http.StatusOK
		}
		var detResp struct {
			AccountID string                `json:"account_id"`
			Accounts  []BridgeAccountOption `json:"accounts"`
		}
		_ = json.Unmarshal(detBody, &detResp)
		if len(detResp.Accounts) > 1 {
			return BridgeSyncResult{
				OK:        false,
				Provider:  "cloudflare",
				Status:    "needs_account",
				MaskedKey: masked,
				Accounts:  detResp.Accounts,
				Message:   "Multiple Cloudflare accounts found; select the target Account ID.",
			}, http.StatusOK
		}
		accountID = strings.TrimSpace(detResp.AccountID)
		if accountID == "" && len(detResp.Accounts) == 1 {
			accountID = strings.TrimSpace(detResp.Accounts[0].ID)
		}
		if accountID == "" {
			return BridgeSyncResult{
				OK:        false,
				Provider:  "cloudflare",
				Status:    "needs_account",
				MaskedKey: masked,
				Message:   "No accessible Cloudflare account returned; enter Account ID manually.",
			}, http.StatusOK
		}
	}

	// Re-check session validity right before committing after potentially slow account discovery.
	if in.StillValid != nil && !in.StillValid() {
		return BridgeSyncResult{
			OK:       false,
			Provider: "cloudflare",
			Status:   "unauthorized",
			Message:  "Bridge token was revoked.",
		}, http.StatusUnauthorized
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("cloudflare-%s", in.Source)
	}
	code, body, err := s.callProviderAdminJSON(ctx, "cloudflare", http.MethodPost, "/keys", map[string]any{
		"name":        name,
		"api_key":     apiKey,
		"account_id":  accountID,
		"quota_group": accountID,
		"auth_type":   "bearer",
	})
	if err != nil {
		return BridgeSyncResult{OK: false, Provider: "cloudflare", Status: "failed", MaskedKey: masked, AccountID: accountID, Message: "Failed to save Cloudflare key."}, http.StatusBadGateway
	}
	if code == http.StatusConflict {
		// Do not echo the submitted accountID because FreeKit deduplicates by token hash
		// and the stored key may belong to a different account.
		return BridgeSyncResult{OK: true, Provider: "cloudflare", Status: "exists", Label: name, MaskedKey: masked}, http.StatusOK
	}
	if code < 200 || code >= 300 {
		outStatus := http.StatusBadRequest
		if code >= 500 {
			outStatus = http.StatusInternalServerError
		}
		return BridgeSyncResult{
			OK:        false,
			Provider:  "cloudflare",
			Status:    "failed",
			MaskedKey: masked,
			AccountID: accountID,
			Message:   scrub(extractProviderErrorMessage(body, "Cloudflare key rejected.")),
		}, outStatus
	}

	credID, savedName := extractCreatedKeyIDAndName(body, name)
	res := BridgeSyncResult{
		OK:           true,
		Provider:     "cloudflare",
		Status:       "added",
		CredentialID: credID,
		Label:        savedName,
		MaskedKey:    masked,
		AccountID:    accountID,
	}
	if in.Verify && credID != "" {
		res.Verified, res.VerifyLatencyMS, res.VerifyError = s.testFreeKitKey(ctx, "cloudflare", credID, scrub)
	}
	return res, http.StatusOK
}

func (s *AdminServer) syncFreeKitKey(ctx context.Context, pid ProviderID, in bridgeCredentialInput, apiKey, masked string, scrub func(string) string) (BridgeSyncResult, int) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("%s-%s", pid, in.Source)
	}
	code, body, err := s.callProviderAdminJSON(ctx, pid, http.MethodPost, "/keys", map[string]any{
		"name":    name,
		"api_key": apiKey,
	})
	if err != nil {
		return BridgeSyncResult{OK: false, Provider: string(pid), Status: "failed", MaskedKey: masked, Message: "Failed to save API key."}, http.StatusBadGateway
	}
	if code == http.StatusConflict {
		return BridgeSyncResult{OK: true, Provider: string(pid), Status: "exists", Label: name, MaskedKey: masked}, http.StatusOK
	}
	if code < 200 || code >= 300 {
		outStatus := http.StatusBadRequest
		if code >= 500 {
			outStatus = http.StatusInternalServerError
		}
		return BridgeSyncResult{
			OK:        false,
			Provider:  string(pid),
			Status:    "failed",
			MaskedKey: masked,
			Message:   scrub(extractProviderErrorMessage(body, "API key rejected.")),
		}, outStatus
	}

	credID, savedName := extractCreatedKeyIDAndName(body, name)
	res := BridgeSyncResult{
		OK:           true,
		Provider:     string(pid),
		Status:       "added",
		CredentialID: credID,
		Label:        savedName,
		MaskedKey:    masked,
	}
	if in.Verify && credID != "" {
		res.Verified, res.VerifyLatencyMS, res.VerifyError = s.testFreeKitKey(ctx, pid, credID, scrub)
	}
	return res, http.StatusOK
}

func (s *AdminServer) syncCmdCodeKey(ctx context.Context, in bridgeCredentialInput, apiKey, masked string, scrub func(string) string) (BridgeSyncResult, int) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("cmdcode-%s", in.Source)
	}
	code, body, err := s.callProviderAdminJSON(ctx, "cmdcode", http.MethodPost, "/accounts", map[string]any{
		"name":    name,
		"api_key": apiKey,
	})
	if err != nil {
		return BridgeSyncResult{OK: false, Provider: "cmdcode", Status: "failed", MaskedKey: masked, Message: "Failed to save Command Code key."}, http.StatusBadGateway
	}
	if code == http.StatusConflict {
		return BridgeSyncResult{OK: true, Provider: "cmdcode", Status: "exists", Label: name, MaskedKey: masked}, http.StatusOK
	}
	if code < 200 || code >= 300 {
		outStatus := http.StatusBadRequest
		if code >= 500 {
			outStatus = http.StatusInternalServerError
		}
		return BridgeSyncResult{
			OK:        false,
			Provider:  "cmdcode",
			Status:    "failed",
			MaskedKey: masked,
			Message:   scrub(extractProviderErrorMessage(body, "Command Code key rejected.")),
		}, outStatus
	}
	credID, savedName := extractCreatedKeyIDAndName(body, name)
	res := BridgeSyncResult{OK: true, Provider: "cmdcode", Status: "added", CredentialID: credID, Label: savedName, MaskedKey: masked}
	if in.Verify && credID != "" {
		res.Verified, res.VerifyLatencyMS, res.VerifyError = s.testCmdCodeAccount(ctx, credID, scrub)
	}
	return res, http.StatusOK
}

func (s *AdminServer) testCmdCodeAccount(ctx context.Context, accountID string, scrub func(string) string) (*bool, int64, string) {
	if strings.TrimSpace(accountID) == "" {
		return nil, 0, ""
	}
	return s.testProviderVerifyEndpoint(ctx, "cmdcode", "/accounts/"+accountID+"/test", "Command Code account verification failed.", scrub)
}

func extractChatGPTEmailHint(val string) string {
	trimmed := strings.TrimSpace(val)
	var accessToken, emailHint string
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(trimmed), &obj) == nil {
			emailHint = firstNonEmptyStringField(obj, "email")
			if tokens, ok := obj["tokens"].(map[string]any); ok && tokens != nil {
				accessToken = firstNonEmptyStringField(tokens, "access_token", "accessToken", "token")
			}
			if accessToken == "" {
				if creds, ok := obj["credentials"].(map[string]any); ok && creds != nil {
					accessToken = firstNonEmptyStringField(creds, "access_token", "accessToken", "token")
				}
			}
			if accessToken == "" {
				accessToken = firstNonEmptyStringField(obj, "access_token", "accessToken", "token")
			}
		}
	} else {
		accessToken = trimmed
	}
	if claims := decodeBridgeJWTClaims(accessToken); len(claims) > 0 {
		if prof, ok := claims["https://api.openai.com/profile"].(map[string]any); ok {
			if email := firstNonEmptyStringField(prof, "email"); email != "" {
				return strings.ToLower(email)
			}
		}
		if email := firstNonEmptyStringField(claims, "email"); email != "" {
			return strings.ToLower(email)
		}
	}
	return strings.ToLower(emailHint)
}

func (s *AdminServer) syncChatGPTCredential(ctx context.Context, in bridgeCredentialInput, val, masked string, scrub func(string) string) (BridgeSyncResult, int) {
	code, body, err := s.callProviderAdminJSON(ctx, "chatgpt", http.MethodPost, "/accounts/import", map[string]string{
		"payload": val,
	})
	if err != nil {
		return BridgeSyncResult{OK: false, Provider: "chatgpt", Status: "failed", MaskedKey: masked, Message: "Failed to import ChatGPT account."}, http.StatusBadGateway
	}
	if code < 200 || code >= 300 {
		outStatus := http.StatusBadRequest
		if code >= 500 {
			outStatus = http.StatusBadGateway
		}
		return BridgeSyncResult{
			OK:        false,
			Provider:  "chatgpt",
			Status:    "failed",
			MaskedKey: masked,
			Message:   scrub(extractProviderErrorMessage(body, "ChatGPT credential rejected.")),
		}, outStatus
	}

	var parsed struct {
		Added   int      `json:"added"`
		Updated int      `json:"updated"`
		Failed  int      `json:"failed"`
		Errors  []string `json:"errors"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return BridgeSyncResult{OK: false, Provider: "chatgpt", Status: "failed", MaskedKey: masked, Message: "Invalid response from ChatGPT import."}, http.StatusBadGateway
	}
	if parsed.Added == 0 && parsed.Updated == 0 {
		msg := "ChatGPT credential import rejected."
		if len(parsed.Errors) > 0 && strings.TrimSpace(parsed.Errors[0]) != "" {
			msg = parsed.Errors[0]
		}
		return BridgeSyncResult{OK: false, Provider: "chatgpt", Status: "failed", MaskedKey: masked, Message: scrub(msg)}, http.StatusBadRequest
	}

	status := "added"
	if parsed.Added == 0 && parsed.Updated > 0 {
		if in.Source != "extension" {
			status = "exists"
		} else {
			status = "updated"
		}
	}

	emailHint := extractChatGPTEmailHint(val)
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = emailHint
	}
	if label == "" {
		label = strings.TrimSpace(in.Name)
	}

	var credID string
	if listCode, listBody, listErr := s.callProviderAdminJSON(ctx, "chatgpt", http.MethodGet, "/accounts", nil); listErr == nil && listCode == http.StatusOK {
		var listResp struct {
			Accounts []struct {
				ID          string `json:"id"`
				Email       string `json:"email"`
				Name        string `json:"name"`
				TokenMasked string `json:"token_masked"`
			} `json:"accounts"`
		}
		if json.Unmarshal(listBody, &listResp) == nil && len(listResp.Accounts) > 0 {
			for _, acc := range listResp.Accounts {
				if (emailHint != "" && strings.EqualFold(strings.TrimSpace(acc.Email), emailHint)) ||
					(masked != "" && acc.TokenMasked == masked) {
					credID = strings.TrimSpace(acc.ID)
					if e := strings.TrimSpace(acc.Email); e != "" {
						label = e
					} else if n := strings.TrimSpace(acc.Name); n != "" && label == "" {
						label = n
					}
					break
				}
			}
			if credID == "" && len(listResp.Accounts) == 1 {
				acc := listResp.Accounts[0]
				credID = strings.TrimSpace(acc.ID)
				if label == "" {
					label = firstNonEmptyStringField(map[string]any{"email": acc.Email, "name": acc.Name}, "email", "name")
				}
			}
		}
	}

	res := BridgeSyncResult{
		OK:           true,
		Provider:     "chatgpt",
		Status:       status,
		CredentialID: credID,
		Label:        label,
		MaskedKey:    masked,
	}
	if in.Verify && credID != "" {
		res.Verified, res.VerifyLatencyMS, res.VerifyError = s.testProviderVerifyEndpoint(
			ctx,
			"chatgpt",
			"/accounts/"+credID+"/test",
			"ChatGPT account verification failed.",
			scrub,
		)
	}
	return res, http.StatusOK
}

func extractCodeBuddyHints(val string) (region string, email string, name string) {
	trimmed := strings.TrimSpace(val)
	if !strings.HasPrefix(trimmed, "{") {
		if claims := decodeBridgeJWTClaims(trimmed); len(claims) > 0 {
			iss := strings.ToLower(firstNonEmptyStringField(claims, "iss"))
			if strings.Contains(iss, "codebuddy.cn") || strings.Contains(iss, "workbuddy.cn") || strings.Contains(iss, "copilot.tencent.com") {
				region = "cn"
			}
			email = firstNonEmptyStringField(claims, "email")
			name = firstNonEmptyStringField(claims, "preferred_username", "name")
		}
		return region, email, name
	}
	var obj map[string]any
	if json.Unmarshal([]byte(trimmed), &obj) != nil {
		return "", "", ""
	}
	region = strings.ToLower(firstNonEmptyStringField(obj, "region"))
	email = firstNonEmptyStringField(obj, "email")
	name = firstNonEmptyStringField(obj, "name")
	if acctMap, ok := obj["account"].(map[string]any); ok && acctMap != nil {
		if email == "" {
			email = firstNonEmptyStringField(acctMap, "email")
		}
		if name == "" {
			name = firstNonEmptyStringField(acctMap, "nickname", "label")
		}
	}
	domain := strings.ToLower(firstNonEmptyStringField(obj, "domain"))
	if authMap, ok := obj["auth"].(map[string]any); ok && authMap != nil {
		if d := strings.ToLower(firstNonEmptyStringField(authMap, "domain", "issuer")); d != "" {
			domain = d
		}
	}
	if region == "" && (strings.Contains(domain, "codebuddy.cn") || strings.Contains(domain, "workbuddy.cn") || strings.Contains(domain, "copilot.tencent.com")) {
		region = "cn"
	}
	return region, email, name
}

func (s *AdminServer) syncCodeBuddyCredential(ctx context.Context, in bridgeCredentialInput, val, masked string, scrub func(string) string) (BridgeSyncResult, int) {
	regionHint, emailHint, nameHint := extractCodeBuddyHints(val)
	payload := map[string]any{"content": val}
	if regionHint != "" {
		payload["region"] = regionHint
	}
	code, body, err := s.callProviderAdminJSON(ctx, "codebuddy", http.MethodPost, "/accounts/import", payload)
	if err != nil {
		return BridgeSyncResult{OK: false, Provider: "codebuddy", Status: "failed", MaskedKey: masked, Message: "Failed to import CodeBuddy credential."}, http.StatusBadGateway
	}
	if code < 200 || code >= 300 {
		outStatus := http.StatusBadRequest
		if code >= 500 {
			outStatus = http.StatusBadGateway
		}
		return BridgeSyncResult{
			OK:        false,
			Provider:  "codebuddy",
			Status:    "failed",
			MaskedKey: masked,
			Message:   scrub(extractProviderErrorMessage(body, "CodeBuddy credential rejected.")),
		}, outStatus
	}

	var parsed struct {
		OK       bool `json:"ok"`
		Added    int  `json:"added"`
		Updated  int  `json:"updated"`
		Accounts []struct {
			ID               string `json:"id"`
			Name             string `json:"name"`
			Email            string `json:"email"`
			Region           string `json:"region"`
			CredentialMasked string `json:"credential_masked"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return BridgeSyncResult{OK: false, Provider: "codebuddy", Status: "failed", MaskedKey: masked, Message: "Invalid response from CodeBuddy import."}, http.StatusBadGateway
	}
	if parsed.Added == 0 && parsed.Updated == 0 {
		return BridgeSyncResult{OK: false, Provider: "codebuddy", Status: "failed", MaskedKey: masked, Message: "CodeBuddy credential import rejected."}, http.StatusBadRequest
	}

	status := "added"
	if parsed.Added == 0 && parsed.Updated > 0 {
		if in.Source != "extension" {
			status = "exists"
		} else {
			status = "updated"
		}
	}

	var credID string
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = emailHint
	}
	if label == "" {
		label = nameHint
	}
	if label == "" {
		label = strings.TrimSpace(in.Name)
	}

	for _, acc := range parsed.Accounts {
		if (masked != "" && acc.CredentialMasked == masked) ||
			(emailHint != "" && strings.EqualFold(strings.TrimSpace(acc.Email), emailHint)) ||
			(nameHint != "" && strings.EqualFold(strings.TrimSpace(acc.Name), nameHint)) {
			credID = strings.TrimSpace(acc.ID)
			if e := strings.TrimSpace(acc.Email); e != "" {
				label = e
			} else if n := strings.TrimSpace(acc.Name); n != "" {
				label = n
			}
			break
		}
	}
	if credID == "" && len(parsed.Accounts) > 0 {
		last := parsed.Accounts[len(parsed.Accounts)-1]
		credID = strings.TrimSpace(last.ID)
		if label == "" {
			label = firstNonEmptyStringField(map[string]any{"email": last.Email, "name": last.Name}, "email", "name")
		}
	}

	res := BridgeSyncResult{
		OK:           true,
		Provider:     "codebuddy",
		Status:       status,
		CredentialID: credID,
		Label:        label,
		MaskedKey:    masked,
	}
	if in.Verify && credID != "" {
		res.Verified, res.VerifyLatencyMS, res.VerifyError = s.testProviderVerifyEndpoint(
			ctx,
			"codebuddy",
			"/accounts/"+credID+"/test",
			"CodeBuddy account verification failed.",
			scrub,
		)
	}
	return res, http.StatusOK
}

func extractProviderErrorMessage(body []byte, fallback string) string {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return fallback
	}
	if rawErr, ok := parsed["error"]; ok {
		switch typed := rawErr.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return typed
			}
		case map[string]any:
			if msg, ok := typed["message"].(string); ok && strings.TrimSpace(msg) != "" {
				return msg
			}
		}
	}
	if msg, ok := parsed["message"].(string); ok && strings.TrimSpace(msg) != "" {
		return msg
	}
	return fallback
}
