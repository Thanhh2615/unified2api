package engine

import "testing"

func TestNormalizeLegacyAccountNote(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"由浏览器扩展同步", "Synced via browser extension"},
		{"  由浏览器扩展同步  ", "Synced via browser extension"},
		{"从「设置」页迁入", "Migrated from Settings"},
		{"来自 --cookie-file", "Imported from --cookie-file"},
		{"Personal Pro account", "Personal Pro account"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeLegacyAccountNote(tc.in); got != tc.want {
			t.Fatalf("normalizeLegacyAccountNote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	view := cookieAcctView(CookieAccount{
		ID:     1,
		Label:  "gemini-u0",
		Status: "enabled",
		Note:   "由浏览器扩展同步",
	})
	if got, _ := view["note"].(string); got != "Synced via browser extension" {
		t.Fatalf("cookieAcctView note = %q, want %q", got, "Synced via browser extension")
	}
}
