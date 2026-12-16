package engine

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// 连续鉴权失败要自动停用，否则死号会一直排在挑号队列里，
// 每个请求都得先为它付一次 XSRF 往返才轮到报错。
func TestAutoDisableAfterAuthFailures(t *testing.T) {
	id, err := accountAdd("dead", "SAPISID=aaa; __Secure-1PSID=bbb", "")
	if err != nil {
		t.Fatalf("插账号失败: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	for i := 1; i < maxCookieAuthFailures; i++ {
		markCookieByStatus(id, 401, "no SNlM0e")
		if a := accountByID(id); a == nil || a.Status != "enabled" {
			t.Fatalf("第 %d 次失败就被停用了，太早", i)
		}
	}
	markCookieByStatus(id, 401, "no SNlM0e")
	if a := accountByID(id); a == nil || a.Status != "disabled" {
		t.Errorf("连续 %d 次鉴权失败后应自动停用, got %+v", maxCookieAuthFailures, a)
	}
}

// 非鉴权类失败不该累加 fail_count，更不该导致停用 ——
// 住宅出口退化率很高，把 302/网络错误算进去会让好 cookie 被误伤成"失败最多"。
func TestNonAuthFailureDoesNotDisable(t *testing.T) {
	id, err := accountAdd("noisy", "SAPISID=ccc; __Secure-1PSID=ddd", "")
	if err != nil {
		t.Fatalf("插账号失败: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	for i := 0; i < maxCookieAuthFailures+2; i++ {
		markCookieByStatus(id, 302, "sorry page")
		markCookieByStatus(id, 0, "network error")
	}
	a := accountByID(id)
	if a == nil || a.Status != "enabled" || a.FailCount != 0 {
		t.Errorf("非鉴权失败不该动健康度, got %+v", a)
	}
}

// 成功要清零，否则偶发失败会累积到停用阈值。
func TestSuccessResetsFailCount(t *testing.T) {
	id, err := accountAdd("flappy", "SAPISID=eee; __Secure-1PSID=fff", "")
	if err != nil {
		t.Fatalf("插账号失败: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	markCookieByStatus(id, 401, "x")
	markCookieByStatus(id, 200, "")
	markCookieByStatus(id, 401, "x")
	markCookieByStatus(id, 401, "x")
	if a := accountByID(id); a == nil || a.Status != "enabled" {
		t.Errorf("中间成功过就该清零，不应停用, got %+v", a)
	}
}

// 刷新结果的身份必须跟库里那份一致才写回。
// 不校验的话，上游若在响应里换了整套会话，A 号的凭据会被静默写进 B 号那一行 ——
// 面板上显示的还是原标签，实际发出去的却是别人的会话。
func TestUpdateAccountCookieIdentityGuard(t *testing.T) {
	orig := "SAPISID=keep; __Secure-1PSID=same; SIDCC=old"
	id, err := accountAdd("guarded", orig, "")
	if err != nil {
		t.Fatalf("插账号失败: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	// 只刷新 SIDCC：身份没变，应该写进去
	refreshed := "SAPISID=keep; __Secure-1PSID=same; SIDCC=new"
	updateAccountCookie(id, orig, 0, refreshed)
	if a := accountByID(id); a == nil || a.Cookie != refreshed {
		t.Errorf("同身份的刷新应写回, got %+v", a)
	}

	// 换了 SAPISID：不是同一个账号了，必须丢弃
	updateAccountCookie(id, refreshed, 0, "SAPISID=other; __Secure-1PSID=same; SIDCC=x")
	if a := accountByID(id); a == nil || a.Cookie != refreshed {
		t.Errorf("换了 SAPISID 应丢弃不写, got cookie=%q", a.Cookie)
	}

	// 换了 __Secure-1PSID：同理
	updateAccountCookie(id, refreshed, 0, "SAPISID=keep; __Secure-1PSID=other; SIDCC=x")
	if a := accountByID(id); a == nil || a.Cookie != refreshed {
		t.Errorf("换了 __Secure-1PSID 应丢弃不写, got cookie=%q", a.Cookie)
	}
}

// 取 XSRF 失败只有 cookie 自己的问题才计数。之前任何错误都当 401 记，
// 断网时 GET /app 连着 3 次 EOF，好号就被自动停用了。
func TestXSRFErrBlamesCookie(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"无 SNlM0e", fmt.Errorf("no SNlM0e in page (cookie expired or not signed in)"), true},
		{"401", newAppPageStatusError(401, ""), true},
		{"403", newAppPageStatusError(403, ""), true},
		{"302 跳登录", newAppPageStatusError(302, "https://accounts.google.com/ServiceLogin?continue=x"), true},
		{"302 跳 sorry", newAppPageStatusError(302, "https://www.google.com/sorry/index?continue=x&q=y"), false},
		{"302 无 Location", newAppPageStatusError(302, ""), false},
		{"429", newAppPageStatusError(429, ""), false},
		{"502", newAppPageStatusError(502, ""), false},
		{"EOF", fmt.Errorf(`Get "https://gemini.google.com/app": %w`, io.EOF), false},
		{"包一层的 sorry", fmt.Errorf("wrap: %w", newAppPageStatusError(302, "https://www.google.com/sorry/")), false},
		{"包一层的登录", fmt.Errorf("wrap: %w", newAppPageStatusError(302, "https://accounts.google.com/v3/signin")), true},
		{"nil", nil, false},
		{"其它", errors.New("proxy connect failed"), false},
	}
	for _, c := range cases {
		if got := xsrfErrBlamesCookie(c.err); got != c.want {
			t.Errorf("%s: got %v want %v (err=%v)", c.name, got, c.want, c.err)
		}
	}
}

// 错误文本要保持 "fetch /app: HTTP <code>" 前缀，别处按子串判 "HTTP 302"/"HTTP 429"。
func TestAppPageStatusErrorText(t *testing.T) {
	if s := newAppPageStatusError(302, "https://www.google.com/sorry/index?continue=x").Error(); s != "fetch /app: HTTP 302 -> www.google.com/sorry/index" {
		t.Errorf("got %q", s)
	}
	if s := newAppPageStatusError(429, "").Error(); s != "fetch /app: HTTP 429" {
		t.Errorf("got %q", s)
	}
}

// 跳 /sorry 也是 302，文案不能说成「重定向到登录页」。
func TestExplainCookieFailureSorry(t *testing.T) {
	got := explainCookieFailure(newAppPageStatusError(302, "https://www.google.com/sorry/index"))
	if got != "Egress IP rate-limited upstream (/sorry); switch proxy and retry" {
		t.Errorf("sorry 302: got %q", got)
	}
	got = explainCookieFailure(newAppPageStatusError(302, "https://accounts.google.com/ServiceLogin"))
	if got != "Invalid cookie: redirected to Google sign-in page" {
		t.Errorf("login 302: got %q", got)
	}
}

func TestAppPageErrorMissingOSID(t *testing.T) {
	login := "https://accounts.google.com/ServiceLogin?passive=1209600&osid=1"
	e := appPageError(302, login, "SID=a; SAPISID=b")
	if !e.MissingOSID || !xsrfErrBlamesCookie(e) {
		t.Fatalf("missing OSID redirect: MissingOSID=%v blames=%v", e.MissingOSID, xsrfErrBlamesCookie(e))
	}
	if got := explainCookieFailure(e); got != "Cookie missing OSID: gemini.google.com requires OSID; re-export from gemini.google.com" {
		t.Errorf("explain: got %q", got)
	}
	if e := appPageError(302, login, "SID=a; OSID=c; SAPISID=b"); e.MissingOSID {
		t.Error("带 OSID 的不该报缺 OSID")
	}
	if e := appPageError(302, login, "SID=a; __Secure-OSID=c"); !e.MissingOSID {
		t.Error("__Secure-OSID 不能当成 OSID")
	}
	if e := appPageError(302, "https://www.google.com/sorry/index", "SID=a"); e.MissingOSID {
		t.Error("跳 /sorry 是出口问题，不该报缺 OSID")
	}
	if e := appPageError(302, login, ""); e.MissingOSID {
		t.Error("匿名没有 cookie，不该报缺 OSID")
	}
}

// 302 弹回 gemini.google.com/app 本身不是登录态失效：多号登录共用一份 cookie，
// /u/N 这一档不存在时 Google 会把请求弹回默认号。把它说成「被重定向到登录页」会让人
// 白白重新登录一遍，而真正该改的是导入时选的账号序号。
func TestExplainCookieFailureAuthuserSlot(t *testing.T) {
	slot := appPageError(302, "https://gemini.google.com/app", "SID=a; OSID=b")
	got := explainCookieFailure(slot)
	if !strings.Contains(strings.ToLower(got), "authuser slot") {
		t.Errorf("slot 302 should mention authuser slot, got %q", got)
	}
	if strings.Contains(strings.ToLower(got), "sign-in page") {
		t.Errorf("slot 302 should not report sign-in redirect, got %q", got)
	}
	if xsrfErrBlamesCookie(slot) {
		t.Errorf("slot 302 should not blame cookie")
	}

	login := explainCookieFailure(appPageError(302, "https://accounts.google.com/ServiceLogin", "SID=a; OSID=b"))
	if login != "Invalid cookie: redirected to Google sign-in page" {
		t.Errorf("login 302 should still report sign-in redirect, got %q", login)
	}
}

// 账号序号要能存能读，越界要拒。
func TestAccountAuthUser(t *testing.T) {
	id, err := accountAdd("multi", "SAPISID=ggg; __Secure-1PSID=hhh", "")
	if err != nil {
		t.Fatalf("插账号失败: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	if a := accountByID(id); a == nil || a.AuthUser != 0 {
		t.Fatalf("默认序号应为 0, got %+v", a)
	}
	if err := accountSetAuthUser(id, 1); err != nil {
		t.Fatal(err)
	}
	if a := accountByID(id); a == nil || a.AuthUser != 1 {
		t.Errorf("序号应为 1, got %+v", a)
	}
	for _, bad := range []int{-1, maxAuthUser + 1} {
		if err := accountSetAuthUser(id, bad); err == nil {
			t.Errorf("序号 %d 应被拒", bad)
		}
	}
	if a := accountByID(id); a == nil || a.AuthUser != 1 {
		t.Errorf("被拒后应保持 1, got %+v", a)
	}
}

func TestExplainCookieFailureDoesNotAssumeEvery302IsInvalidSession(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		location  string
		want      string
		wantBlame bool
	}{
		{"login", 302, "https://accounts.google.com/ServiceLogin?continue=https://gemini.google.com/app", "Invalid cookie: redirected to Google sign-in page", true},
		{"slot-relative", 302, "/app?source=test", "Invalid authuser slot: gemini.google.com redirected back to /app; select the matching /u/0../u/9 slot", false},
		{"slot-absolute", 302, "https://gemini.google.com/app", "Invalid authuser slot: gemini.google.com redirected back to /app; select the matching /u/0../u/9 slot", false},
		{"missing-location", 302, "", "Probe failed: fetch /app: HTTP 302", false},
		{"unrelated-host", 302, "https://example.test/redirect", "Probe failed: fetch /app: HTTP 302 -> example.test/redirect", false},
		{"host-prefix", 302, "https://accounts.google.com.example.test/ServiceLogin", "Probe failed: fetch /app: HTTP 302 -> accounts.google.com.example.test/ServiceLogin", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := appPageError(tc.status, tc.location, "SAPISID=synthetic; OSID=synthetic")
			if got := explainCookieFailure(err); got != tc.want {
				t.Errorf("detail = %q, want %q", got, tc.want)
			}
			if got := xsrfErrBlamesCookie(err); got != tc.wantBlame {
				t.Errorf("blames cookie = %v, want %v", got, tc.wantBlame)
			}
		})
	}
}

func TestAccountProbeDoesNotApplyStaleResult(t *testing.T) {
	for _, tc := range []struct {
		name       string
		change     string
		probeError error
	}{
		{"success after cookie replacement", "cookie", nil},
		{"failure after cookie replacement", "cookie", errMissingXSRFToken},
		{"success after slot change", "slot", nil},
		{"failure after slot change", "slot", errMissingXSRFToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetSeedState(t)
			first, err := accountSync("probe", 0, "SAPISID=a; __Secure-1PSID=a; OSID=test")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := getDB().Exec(`UPDATE accounts SET fail_count=1, last_error='prior', last_ok_at=123 WHERE id=?`, first.ID); err != nil {
				t.Fatal(err)
			}
			snapshot := *accountByID(first.ID)
			oldFetch := fetchAppTokensFn
			t.Cleanup(func() { fetchAppTokensFn = oldFetch })
			fetchAppTokensFn = func(string, int, string) (xsrfEntry, error) {
				if tc.change == "cookie" {
					_, err = accountSync("probe", 0, "SAPISID=b; __Secure-1PSID=b; OSID=test")
				} else {
					err = accountSetAuthUser(first.ID, 1)
				}
				if err != nil {
					t.Fatal(err)
				}
				return xsrfEntry{token: "synthetic", fetched: time.Now()}, tc.probeError
			}
			result := checkAccountCookie(snapshot)
			current := accountByID(first.ID)
			if result.OK {
				t.Error("stale probe reported the replacement session as valid")
			}
			if current.FailCount != 1 || current.LastError != "prior" || current.LastOkAt != 0 || current.Status != "enabled" {
				t.Errorf("stale probe changed current health: failures=%d, lastOK=%d, status=%q", current.FailCount, current.LastOkAt, current.Status)
			}
		})
	}
}

func TestMirrorRefreshRejectsChangedSlot(t *testing.T) {
	resetSeedState(t)
	first, err := accountSync("mirror", 0, "SAPISID=a; __Secure-1PSID=a; OSID=test; SIDCC=old")
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{}
	snapshot := engine.MirrorAccountByID(first.ID)
	if err := accountSetAuthUser(first.ID, 1); err != nil {
		t.Fatal(err)
	}
	if engine.ApplyMirrorCookieRefresh(snapshot, []string{"SIDCC=late; Path=/; Secure"}) {
		t.Error("refresh from the old slot was accepted")
	}
	if current := accountByID(first.ID); cookieValue(current.Cookie, "SIDCC") != "old" {
		t.Error("refresh from the old slot changed the current cookie")
	}
}

func TestLoginRedirectWhileAliveNotCounted(t *testing.T) {
	const cookie = "SID=a; OSID=o; SAPISID=s1; __Secure-1PSID=p1"
	login := "https://accounts.google.com/ServiceLogin?passive=1209600&osid=1"
	redirect := appPageError(302, login, cookie)

	alive, err := accountAdd("alive-302", cookie, "")
	if err != nil {
		t.Fatalf("accountAdd failed: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(alive); forgetSessionProof(alive) })
	note1PSIDTSProof(alive, []string{"__Secure-1PSIDTS", "__Secure-3PSIDTS"}, nil)
	for i := 0; i < maxCookieAuthFailures+2; i++ {
		markXSRFFailure(alive, redirect)
	}
	if a := accountByID(alive); a == nil || a.Status != "enabled" || a.FailCount != 0 {
		t.Fatalf("expected alive session redirect not counted, got %+v", a)
	}

	unproven, err := accountAdd("unproven-302", "SID=b; OSID=o; SAPISID=s2; __Secure-1PSID=p2", "")
	if err != nil {
		t.Fatalf("accountAdd failed: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(unproven) })
	for i := 0; i < maxCookieAuthFailures; i++ {
		markXSRFFailure(unproven, redirect)
	}
	if a := accountByID(unproven); a == nil || a.Status != "disabled" {
		t.Fatalf("expected unproven redirect to disable account, got %+v", a)
	}
}

func TestLoginRedirectWhileAliveScope(t *testing.T) {
	const id int64 = -144
	t.Cleanup(func() { forgetSessionProof(id) })
	login := "https://accounts.google.com/ServiceLogin?passive=1209600&osid=1"
	redirect := appPageError(302, login, "SID=a; OSID=o; SAPISID=b")

	if loginRedirectWhileAlive(id, redirect) {
		t.Fatal("expected unproven session not to be exempted")
	}
	note1PSIDTSProof(id, []string{"__Secure-1PSIDTS"}, nil)
	if !loginRedirectWhileAlive(id, redirect) {
		t.Fatal("expected freshly proven OSID session redirect to be exempted")
	}
	if !loginRedirectWhileAlive(id, fmt.Errorf("wrap: %w", redirect)) {
		t.Error("expected wrapped redirect error to be recognized")
	}
	for name, e := range map[string]error{
		"missing OSID": appPageError(302, login, "SID=a; SAPISID=b"),
		"no SNlM0e":    errMissingXSRFToken,
		"401":          newAppPageStatusError(401, ""),
		"sorry":        newAppPageStatusError(302, "https://www.google.com/sorry/index"),
		"network":      io.ErrUnexpectedEOF,
	} {
		if loginRedirectWhileAlive(id, e) {
			t.Errorf("%s must not be exempted", name)
		}
	}

	psidtsMu.Lock()
	psidtsOKAt[id] = time.Now().Add(-sessionAliveWindow - time.Second)
	psidtsMu.Unlock()
	if loginRedirectWhileAlive(id, redirect) {
		t.Error("expired proof must not exempt")
	}

	note1PSIDTSProof(id, []string{"__Secure-1PSIDTS"}, nil)
	note1PSIDTSProof(id, nil, errors.New("RotateCookies 1PSIDTS returned HTTP 401"))
	if loginRedirectWhileAlive(id, redirect) {
		t.Error("401 sentinel rejection must invalidate proof")
	}
}

func TestMirrorHealthDoesNotReportUnverifiedAccountAsOK(t *testing.T) {
	cases := []struct {
		name    string
		account CookieAccount
		want    string
	}{
		{"never checked", CookieAccount{Status: "enabled"}, "unknown"},
		{"probe failed without request", CookieAccount{Status: "enabled", FailCount: 1}, "degraded"},
		{"verified", CookieAccount{Status: "enabled", LastOkAt: 10}, "ok"},
		{"disabled", CookieAccount{Status: "disabled", LastOkAt: 10}, "disabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mirrorAccountHealth(tc.account, 100); got != tc.want {
				t.Errorf("health = %q, want %q", got, tc.want)
			}
		})
	}
}
