package engine

import (
	"net/http"
	"strings"
	"time"
)

// MirrorAccountView is a sanitized summary of a Gemini cookie account for the
// Web Mirror account selector rail.
type MirrorAccountView struct {
	ID             int64  `json:"id"`
	Label          string `json:"label"`
	Status         string `json:"status"`
	Health         string `json:"health"`
	AuthUser       int    `json:"authuser"`
	ProxyID        int64  `json:"proxy_id"`
	ProxyName      string `json:"proxy_name"`
	CookieCount    int    `json:"cookie_count"`
	FailCount      int64  `json:"fail_count"`
	CooldownUntil  int64  `json:"cooldown_until"`
	CooldownReason string `json:"cooldown_reason"`
	LastOkAt       int64  `json:"last_ok_at"`
	LastUsedAt     int64  `json:"last_used_at"`
	LastError      string `json:"last_error"`
}

// MirrorAccountSecret holds the full cookie and routing context needed by the
// Gemini reverse-proxy Web Mirror.
type MirrorAccountSecret struct {
	ID       int64
	Label    string
	Cookie   string
	AuthUser int
	ProxyID  int64
	ProxyURL string
	Status   string
}

func mirrorAccountHealth(a CookieAccount, now int64) string {
	if a.Status != "enabled" {
		return "disabled"
	}
	if a.CooldownUntil > now {
		return "cooling"
	}
	if a.FailCount >= 5 {
		return "dead"
	}
	if a.FailCount > 0 {
		return "degraded"
	}
	if a.LastOkAt == 0 {
		return "unknown"
	}
	return "ok"
}

// MirrorAccounts returns sanitized account views for the Gemini Web Mirror rail.
func (e *Engine) MirrorAccounts() []MirrorAccountView {
	if e == nil {
		return nil
	}
	now := time.Now().Unix()
	raw := accountList()
	out := make([]MirrorAccountView, 0, len(raw))
	for _, a := range raw {
		out = append(out, MirrorAccountView{
			ID:             a.ID,
			Label:          a.Label,
			Status:         a.Status,
			Health:         mirrorAccountHealth(a, now),
			AuthUser:       a.AuthUser,
			ProxyID:        a.ProxyID,
			ProxyName:      proxyNameByID(a.ProxyID),
			CookieCount:    len(splitCookiePairs(a.Cookie)),
			FailCount:      a.FailCount,
			CooldownUntil:  a.CooldownUntil,
			CooldownReason: a.CooldownReason,
			LastOkAt:       a.LastOkAt,
			LastUsedAt:     a.LastUsedAt,
			LastError:      maskProxyUserinfo(a.LastError),
		})
	}
	return out
}

// MirrorAccountByID resolves a single enabled Gemini account with its full cookie
// and bound proxy URL for reverse-proxy requests.
func (e *Engine) MirrorAccountByID(id int64) *MirrorAccountSecret {
	if e == nil || id <= 0 {
		return nil
	}
	a := accountByID(id)
	if a == nil || a.Status != "enabled" || strings.TrimSpace(a.Cookie) == "" {
		return nil
	}
	return &MirrorAccountSecret{
		ID:       a.ID,
		Label:    a.Label,
		Cookie:   a.Cookie,
		AuthUser: a.AuthUser,
		ProxyID:  a.ProxyID,
		ProxyURL: strings.TrimSpace(proxyURLByID(a.ProxyID)),
		Status:   a.Status,
	}
}

// ApplyMirrorCookieRefresh applies response cookie rotations only to the exact
// snapshot that produced them, so a late response cannot overwrite a newer session.
func (e *Engine) ApplyMirrorCookieRefresh(account *MirrorAccountSecret, setCookies []string) bool {
	if e == nil || account == nil || account.ID <= 0 || account.Cookie == "" || len(setCookies) == 0 {
		return false
	}
	cookieUpdateMu.Lock()
	defer cookieUpdateMu.Unlock()
	merged := mergeSetCookie(account.Cookie, setCookies)
	if merged == account.Cookie || cookieIdentity(merged) != cookieIdentity(account.Cookie) {
		return false
	}
	result, err := getDB().Exec(`UPDATE accounts SET cookie=? WHERE id=? AND cookie=? AND authuser=? AND status='enabled'`,
		merged, account.ID, account.Cookie, account.AuthUser)
	if err != nil {
		return false
	}
	updated, err := result.RowsAffected()
	return err == nil && updated == 1
}

// PickMirrorAccount selects the healthiest enabled account for default mirror launch.
func (e *Engine) PickMirrorAccount() *MirrorAccountSecret {
	if e == nil {
		return nil
	}
	now := time.Now().Unix()
	list := accountList()
	var fallback *CookieAccount
	for i := range list {
		a := &list[i]
		if a.Status != "enabled" || strings.TrimSpace(a.Cookie) == "" {
			continue
		}
		if fallback == nil {
			fallback = a
		}
		if mirrorAccountHealth(*a, now) == "ok" {
			return &MirrorAccountSecret{
				ID:       a.ID,
				Label:    a.Label,
				Cookie:   a.Cookie,
				AuthUser: a.AuthUser,
				ProxyID:  a.ProxyID,
				ProxyURL: strings.TrimSpace(proxyURLByID(a.ProxyID)),
				Status:   a.Status,
			}
		}
	}
	if fallback == nil {
		return nil
	}
	return &MirrorAccountSecret{
		ID:       fallback.ID,
		Label:    fallback.Label,
		Cookie:   fallback.Cookie,
		AuthUser: fallback.AuthUser,
		ProxyID:  fallback.ProxyID,
		ProxyURL: strings.TrimSpace(proxyURLByID(fallback.ProxyID)),
		Status:   fallback.Status,
	}
}

// BuildMirrorSAPISIDHash computes the Google SAPISIDHASH Authorization header for
// https://gemini.google.com from a stored cookie string.
func (e *Engine) BuildMirrorSAPISIDHash(cookie string) string {
	sapisid := extractSAPISID(cookie)
	if sapisid == "" {
		return ""
	}
	return makeSAPISIDHash(sapisid)
}

// ApplyMirrorBrowserHeaders applies the engine's browser fingerprint headers to a
// reverse-proxied upstream request.
func (e *Engine) ApplyMirrorBrowserHeaders(req *http.Request) {
	if req == nil {
		return
	}
	applyBrowserHeaders(req)
}

// MirrorUserAgent returns the active browser User-Agent string configured for the engine.
func (e *Engine) MirrorUserAgent() string {
	return currentBrowserUA()
}
