package security

import (
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	if _, err := HashPassword("short1234"); err == nil {
		t.Fatal("expected error for password shorter than 10 bytes")
	}

	hash, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("unexpected hash prefix: %s", hash)
	}
	if !VerifyPassword(hash, "correct-horse-battery") {
		t.Fatal("VerifyPassword returned false for matching password")
	}
	if VerifyPassword(hash, "wrong-password-1234") {
		t.Fatal("VerifyPassword returned true for wrong password")
	}
	if VerifyPassword("$argon2id$v=19$m=999999999,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", "any-password") {
		t.Fatal("VerifyPassword accepted out-of-bounds memory cost")
	}
}

func TestMaskFingerprintAndKeyDisplayID(t *testing.T) {
	if got := MaskValue("abc"); got != "••••" {
		t.Fatalf("MaskValue(short) = %q, want %q", got, "••••")
	}
	if got := MaskValue("12345"); got != "••••" {
		t.Fatalf("MaskValue(5) = %q, want %q", got, "••••")
	}
	if got := MaskValue("sk-secret-value-98765"); got != "••••98765" {
		t.Fatalf("MaskValue(long) = %q, want %q", got, "••••98765")
	}

	fp1 := Fingerprint("sk-secret-value-98765")
	fp2 := Fingerprint("sk-secret-value-98765")
	if len(fp1) != 16 || fp1 != fp2 {
		t.Fatalf("unexpected Fingerprint: %q vs %q", fp1, fp2)
	}
	if KeyDisplayID("short") != Fingerprint("short") {
		t.Fatalf("KeyDisplayID(short) = %q, want fingerprint %q", KeyDisplayID("short"), Fingerprint("short"))
	}
	if got := KeyDisplayID("sk-secret-value-98765"); got != "98765" {
		t.Fatalf("KeyDisplayID(long) = %q, want %q", got, "98765")
	}
}

func TestRedactURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://user:s3cr3t@api.example.com/v1", "https://***@api.example.com/v1"},
		{"https://user@api.example.com/v1", "https://***@api.example.com/v1"},
		{"pool+socks5://alice:bob@127.0.0.1:1080", "socks5://***@127.0.0.1:1080#pool"},
		{"socks5://alice:bob@127.0.0.1:1080#pool", "socks5://***@127.0.0.1:1080#pool"},
		{"http://127.0.0.1:8080#pool", "http://127.0.0.1:8080#pool"},
		{"direct", "direct"},
		{"://bad url", "<invalid>"},
	}
	for _, tc := range cases {
		got := RedactURL(tc.in)
		if got != tc.want {
			t.Fatalf("RedactURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if strings.Contains(got, "s3cr3t") || strings.Contains(got, "alice") || strings.Contains(got, "bob") {
			t.Fatalf("RedactURL(%q) leaked credential in %q", tc.in, got)
		}
	}
}

func TestRedactorLongestFirstScrub(t *testing.T) {
	r := NewRedactor()
	if got := r.Scrub("unchanged"); got != "unchanged" {
		t.Fatalf("initial Scrub = %q, want %q", got, "unchanged")
	}

	r.ReplaceValues([]string{"", "sk-short", "sk-short-and-longer-secret", "sk-short", "**"})
	input := "long=sk-short-and-longer-secret short=sk-short ok=plain"
	want := "long=*** short=*** ok=plain"
	if got := r.Scrub(input); got != want {
		t.Fatalf("Scrub = %q, want %q", got, want)
	}

	r.ReplaceValues(nil)
	if got := r.Scrub(input); got != input {
		t.Fatalf("Scrub after ReplaceValues(nil) = %q, want %q", got, input)
	}
}
