package config

import (
	"strings"
	"testing"
)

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
		if strings.Contains(got, "%2A%2A%2A") {
			t.Fatalf("RedactURL(%q) left percent-encoded stars in %q", tc.in, got)
		}
		if tc.want != "<invalid>" && RedactURL(got) != tc.want {
			t.Fatalf("RedactURL not idempotent: RedactURL(%q) = %q, want %q", got, RedactURL(got), tc.want)
		}
	}
}
