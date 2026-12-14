package hub

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMirrorBrokerTicketSingleUseAndSession(t *testing.T) {
	broker := NewMirrorBroker()

	ticket1, err := broker.IssueTicket("alice@example.com")
	if err != nil {
		t.Fatalf("IssueTicket(1) failed: %v", err)
	}
	ticket2, err := broker.IssueTicket("alice@example.com")
	if err != nil {
		t.Fatalf("IssueTicket(2) failed: %v", err)
	}
	if ticket1 == "" || ticket1 == ticket2 {
		t.Fatalf("expected unique non-empty tickets, got %q and %q", ticket1, ticket2)
	}
	rawTicket, err := base64.RawURLEncoding.DecodeString(ticket1)
	if err != nil || len(rawTicket) != 32 {
		t.Fatalf("expected 32-byte base64url ticket, len=%d err=%v", len(rawTicket), err)
	}
	if broker.ValidateCredential(ticket1) {
		t.Fatal("raw launch ticket must not be accepted as a session credential")
	}

	email, sessionToken, ok := broker.ConsumeTicket(ticket1)
	if !ok || email != "alice@example.com" || sessionToken == "" || sessionToken == ticket1 {
		t.Fatalf("ConsumeTicket(1) = (%q, %q, %v), want valid session", email, sessionToken, ok)
	}
	rawSession, err := base64.RawURLEncoding.DecodeString(sessionToken)
	if err != nil || len(rawSession) != 32 {
		t.Fatalf("expected 32-byte base64url session token, len=%d err=%v", len(rawSession), err)
	}

	if !broker.ValidateCredential(sessionToken) {
		t.Fatal("expected issued mirror session token to validate")
	}
	if broker.ValidateCredential("") || broker.ValidateCredential("unknown-token") {
		t.Fatal("expected empty or unknown credential to be rejected")
	}

	// Single-use: replay must fail.
	replayEmail, replayToken, replayOK := broker.ConsumeTicket(ticket1)
	if replayOK || replayEmail != "" || replayToken != "" {
		t.Fatalf("replayed ConsumeTicket = (%q, %q, %v), want failure", replayEmail, replayToken, replayOK)
	}
	// Empty/unknown consume must fail.
	if _, _, ok := broker.ConsumeTicket(""); ok {
		t.Fatal("empty ticket should fail")
	}
	if _, _, ok := broker.ConsumeTicket("does-not-exist"); ok {
		t.Fatal("unknown ticket should fail")
	}
}

func TestMirrorBrokerTicketAndSessionExpiry(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	broker := NewMirrorBroker()
	broker.now = func() time.Time { return now }

	expiredTicket, err := broker.IssueTicket("bob@example.com")
	if err != nil {
		t.Fatalf("IssueTicket failed: %v", err)
	}

	now = now.Add(61 * time.Second)
	if _, _, ok := broker.ConsumeTicket(expiredTicket); ok {
		t.Fatal("expected ticket older than 60s to be rejected")
	}

	validTicket, err := broker.IssueTicket("carol@example.com")
	if err != nil {
		t.Fatalf("IssueTicket(2) failed: %v", err)
	}
	now = now.Add(59 * time.Second)
	email, sessionToken, ok := broker.ConsumeTicket(validTicket)
	if !ok || email != "carol@example.com" || sessionToken == "" {
		t.Fatalf("expected ticket consumed before 60s to succeed, got (%q, %q, %v)", email, sessionToken, ok)
	}
	if !broker.ValidateCredential(sessionToken) {
		t.Fatal("expected active session to validate")
	}

	now = now.Add(25 * time.Hour)
	if broker.ValidateCredential(sessionToken) {
		t.Fatal("expected expired mirror session to be rejected")
	}
}

func TestMirrorBrokerDelegatedPasswordVerification(t *testing.T) {
	currentSecret := "initial-password-123"
	broker := NewMirrorBroker(func(cred string) bool {
		return cred == currentSecret
	})

	if !broker.ValidateCredential("initial-password-123") {
		t.Fatal("expected delegated password callback to accept matching credential")
	}
	if broker.ValidateCredential("wrong-password") {
		t.Fatal("expected delegated password callback to reject non-matching credential")
	}

	// Updating external state proves broker delegates dynamically and stores no plaintext password.
	currentSecret = "rotated-password-456"
	if broker.ValidateCredential("initial-password-123") {
		t.Fatal("expected old credential to fail once external verifier rotates")
	}
	if !broker.ValidateCredential("rotated-password-456") {
		t.Fatal("expected rotated credential to succeed via callback")
	}
}

func TestFrameAncestorsMiddleware(t *testing.T) {
	cases := []struct {
		name    string
		origins func() []string
		wantCSP string
	}{
		{
			name:    "nil origins",
			origins: nil,
			wantCSP: "frame-ancestors 'self'",
		},
		{
			name: "valid deduplicated sanitized origins",
			origins: func() []string {
				return []string{
					" http://127.0.0.1:8081 ",
					"http://localhost:8081/",
					"http://127.0.0.1:8081",
					"'self'",
					"http://bad.example; script-src *",
					"https://evil.example\r\nX-Inject: 1",
					"*",
				}
			},
			wantCSP: "frame-ancestors 'self' http://127.0.0.1:8081 http://localhost:8081",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Frame-Options", "DENY")
				w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			})
			mw := FrameAncestorsMiddleware(tc.origins)(inner)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/new", nil)
			mw.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != tc.wantCSP {
				t.Fatalf("Content-Security-Policy = %q, want %q", got, tc.wantCSP)
			}
			if got := rec.Header().Get("X-Frame-Options"); got != "" {
				t.Fatalf("X-Frame-Options = %q, want stripped", got)
			}
		})
	}
}

func TestMirrorLaunchURLsMatchesLoopbackHost(t *testing.T) {
	srv := &AdminServer{
		effective: EffectiveListeners{
			Mirrors: map[string]string{
				"claude": "127.0.0.1:8789",
			},
		},
	}

	cases := []struct {
		name     string
		reqHost  string
		origin   string
		wantHost string
	}{
		{
			name:     "localhost webui keeps iframe same-site on localhost",
			reqHost:  "localhost:8081",
			wantHost: "http://localhost:8789/__hub_launch?ticket=tok-1",
		},
		{
			name:     "127.0.0.1 webui stays on 127.0.0.1",
			reqHost:  "127.0.0.1:8081",
			wantHost: "http://127.0.0.1:8789/__hub_launch?ticket=tok-1",
		},
		{
			name:     "vite dev proxy on 127.0.0.1 with localhost Origin stays on localhost",
			reqHost:  "127.0.0.1:8081",
			origin:   "http://localhost:5173",
			wantHost: "http://localhost:8789/__hub_launch?ticket=tok-1",
		},
		{
			name:     "non-loopback LAN host does not rewrite loopback listener",
			reqHost:  "192.168.1.50:8081",
			wantHost: "http://127.0.0.1:8789/__hub_launch?ticket=tok-1",
		},
		{
			name:     "ipv6 loopback does not rewrite ipv4-only 127.0.0.1 listener",
			reqHost:  "[::1]:8081",
			wantHost: "http://127.0.0.1:8789/__hub_launch?ticket=tok-1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://"+tc.reqHost+"/api/providers/claude/pool/launch", nil)
			req.Host = tc.reqHost
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			embedded, direct := srv.mirrorLaunchURLs(req, "tok-1")
			if embedded != tc.wantHost || direct != tc.wantHost {
				t.Fatalf("mirrorLaunchURLs = (%q, %q), want %q", embedded, direct, tc.wantHost)
			}
		})
	}
}

func TestMirrorLaunchURLsForGeminiProvider(t *testing.T) {
	srv := &AdminServer{
		effective: EffectiveListeners{
			Mirrors: map[string]string{
				"claude": "127.0.0.1:8789",
				"gemini": "127.0.0.1:8790",
			},
		},
	}

	req := httptest.NewRequest(http.MethodPost, "http://localhost:8081/api/providers/gemini/mirror/launch", nil)
	req.Host = "localhost:8081"
	embedded, direct := srv.mirrorLaunchURLsFor("gemini", req, "gem-tok-1")
	want := "http://localhost:8790/__hub_launch?ticket=gem-tok-1"
	if embedded != want || direct != want {
		t.Fatalf("mirrorLaunchURLsFor(gemini) = (%q, %q), want %q", embedded, direct, want)
	}
}
