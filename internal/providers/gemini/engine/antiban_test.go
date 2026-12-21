package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAccountCooldownPersistsAcrossDBReopen(t *testing.T) {
	origDBPath := cfg.DBPath
	tmpPath := filepath.Join(t.TempDir(), "gemini_cooldown.db")
	_ = closeDB()
	cfg.DBPath = tmpPath
	if err := openDB(); err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() {
		_ = closeDB()
		cfg.DBPath = origDBPath
		_ = openDB()
		resetAccountSlotsForTest()
	})

	id1, err := accountAdd("acc1", "SAPISID=s1; __Secure-1PSID=p1", "")
	if err != nil {
		t.Fatalf("accountAdd 1: %v", err)
	}
	id2, err := accountAdd("acc2", "SAPISID=s2; __Secure-1PSID=p2", "")
	if err != nil {
		t.Fatalf("accountAdd 2: %v", err)
	}

	until := time.Now().Add(20 * time.Minute)
	markAccountCooldown(id1, until, "rate_limit_429")

	picked, ok := pickCookieAccountExcept(nil)
	if !ok || picked.ID != id2 {
		t.Fatalf("expected acc2 while acc1 cooling down, got ok=%v acct=%+v", ok, picked)
	}

	// Reopen DB from disk to prove cooldown_until survives restart.
	if err := closeDB(); err != nil {
		t.Fatalf("closeDB: %v", err)
	}
	if err := openDB(); err != nil {
		t.Fatalf("reopenDB: %v", err)
	}

	a1 := accountByID(id1)
	if a1 == nil || a1.CooldownUntil < until.Unix()-1 || a1.CooldownReason != "rate_limit_429" {
		t.Fatalf("cooldown not persisted across reopen: %+v", a1)
	}
	pickedAfter, ok := pickCookieAccountExcept(nil)
	if !ok || pickedAfter.ID != id2 {
		t.Fatalf("after reopen expected acc2, got ok=%v acct=%+v", ok, pickedAfter)
	}

	// Mark acc2 cooling shorter (5m) -> earliestAccountCooldownWait must return ~5m (MIN positive).
	markAccountCooldown(id2, time.Now().Add(5*time.Minute), "ip_sorry_cooldown")
	if _, ok := pickCookieAccountExcept(nil); ok {
		t.Fatal("expected no available account when both are cooling down")
	}
	wait := earliestAccountCooldownWait(time.Now())
	if wait < 4*time.Minute || wait > 6*time.Minute {
		t.Fatalf("earliestAccountCooldownWait = %v, want ~5m", wait)
	}

	// Clear cooldown on acc1 -> acc1 becomes selectable immediately.
	clearAccountCooldown(id1)
	pickedCleared, ok := pickCookieAccountExcept(nil)
	if !ok || pickedCleared.ID != id1 {
		t.Fatalf("after clearAccountCooldown expected acc1, got ok=%v acct=%+v", ok, pickedCleared)
	}
}

func TestPerAccountConcurrencyAndPacingRotatesToIdleAccount(t *testing.T) {
	resetAccountSlotsForTest()
	rtMu.Lock()
	oldCfg := rtVal
	rtVal = RuntimeConfig{
		PerAccountConcurrent:     1,
		PerAccountMinIntervalSec: 3,
	}
	rtMu.Unlock()
	t.Cleanup(func() {
		rtMu.Lock()
		rtVal = oldCfg
		rtMu.Unlock()
		resetAccountSlotsForTest()
	})

	id1, err := accountAdd("slot-a1", "SAPISID=sa1; __Secure-1PSID=pa1", "")
	if err != nil {
		t.Fatalf("accountAdd 1: %v", err)
	}
	id2, err := accountAdd("slot-a2", "SAPISID=sa2; __Secure-1PSID=pa2", "")
	if err != nil {
		t.Fatalf("accountAdd 2: %v", err)
	}
	t.Cleanup(func() {
		_ = accountDelete(id1)
		_ = accountDelete(id2)
	})

	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	a1, wait1, reason1 := pickCookieAccountWithSlot(nil, now)
	if a1 == nil || wait1 != 0 || reason1 != "" {
		t.Fatalf("first pick failed: acct=%+v wait=%v reason=%q", a1, wait1, reason1)
	}

	// While a1 holds its concurrency=1 slot, second pick MUST rotate to the other account.
	a2, wait2, reason2 := pickCookieAccountWithSlot(nil, now)
	if a2 == nil || a2.ID == a1.ID || wait2 != 0 || reason2 != "" {
		t.Fatalf("second pick should rotate to idle account, got a1=%d a2=%+v wait=%v reason=%q", a1.ID, a2, wait2, reason2)
	}

	// Both accounts busy -> third pick returns nil + positive wait + reason.
	a3, wait3, reason3 := pickCookieAccountWithSlot(nil, now)
	if a3 != nil || wait3 <= 0 || reason3 == "" {
		t.Fatalf("expected busy rejection when both accounts at concurrency=1, got acct=%+v wait=%v reason=%q", a3, wait3, reason3)
	}

	// Release both slots -> immediately at now+1s pacing (3s min interval) must still defer with ~2s wait.
	releaseAccountSlot(a1.ID)
	releaseAccountSlot(a2.ID)
	a4, wait4, reason4 := pickCookieAccountWithSlot(nil, now.Add(time.Second))
	if a4 != nil || wait4 != 2*time.Second || reason4 != "account_pacing" {
		t.Fatalf("expected 2s account_pacing wait, got acct=%+v wait=%v reason=%q", a4, wait4, reason4)
	}

	// At now+3s pacing clears and account is selectable again.
	a5, wait5, reason5 := pickCookieAccountWithSlot(nil, now.Add(3*time.Second))
	if a5 == nil || wait5 != 0 || reason5 != "" {
		t.Fatalf("expected pick after pacing window, got acct=%+v wait=%v reason=%q", a5, wait5, reason5)
	}
	releaseAccountSlot(a5.ID)
}

func TestMergeAndUpdateAccountCookiePreservesConcurrentSetCookie(t *testing.T) {
	id, err := accountAdd("merge-acc", "SAPISID=ms1; __Secure-1PSID=mp1; SIDCC=old; __Secure-1PSIDTS=oldts", "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	var wg sync.WaitGroup
	snapshot := "SAPISID=ms1; __Secure-1PSID=mp1; SIDCC=old; __Secure-1PSIDTS=oldts"
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = mergeAndUpdateAccountCookie(id, snapshot, 0, []string{"SIDCC=new_sidcc; Path=/; Secure"})
	}()
	go func() {
		defer wg.Done()
		_, _ = mergeAndUpdateAccountCookie(id, snapshot, 0, []string{"__Secure-1PSIDTS=new_ts; Path=/; Secure"})
	}()
	wg.Wait()

	fresh := accountByID(id)
	if fresh == nil {
		t.Fatal("account missing after concurrent cookie updates")
	}
	if !strings.Contains(fresh.Cookie, "SIDCC=new_sidcc") || !strings.Contains(fresh.Cookie, "__Secure-1PSIDTS=new_ts") {
		t.Fatalf("concurrent Set-Cookie lost update: %q", fresh.Cookie)
	}
}

func TestClassifyGeminiUpstreamFailureAndRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	kind, d := classifyGeminiUpstreamFailure(429, "Too Many Requests", http.Header{"Retry-After": {"180"}}, nil, now)
	if kind != "rate_limit" || d != 15*time.Minute {
		t.Fatalf("429 Retry-After 180s = (%q, %v), want (rate_limit, 15m floor)", kind, d)
	}
	kind, d = classifyGeminiUpstreamFailure(429, "Too Many Requests", http.Header{"Retry-After": {"1800"}}, nil, now)
	if kind != "rate_limit" || d != 30*time.Minute {
		t.Fatalf("429 Retry-After 1800s = (%q, %v), want (rate_limit, 30m)", kind, d)
	}

	kind, d = classifyGeminiUpstreamFailure(302, "", http.Header{"Location": {"https://www.google.com/sorry/index"}}, nil, now)
	if kind != "ip_sorry" || d != 5*time.Minute {
		t.Fatalf("302 /sorry = (%q, %v), want (ip_sorry, 5m)", kind, d)
	}

	kind, d = classifyGeminiUpstreamFailure(200, `[["wrb.fr",null,null,null,null,[1037]]]`, nil, nil, now)
	if kind != "rate_limit" || d != 15*time.Minute {
		t.Fatalf("Bard 1037 = (%q, %v), want (rate_limit, 15m)", kind, d)
	}

	kind, d = classifyGeminiUpstreamFailure(200, `[["wrb.fr",null,null,null,null,[1052]]]`, nil, nil, now)
	if kind != "account_challenge" || d != 24*time.Hour {
		t.Fatalf("Bard 1052 = (%q, %v), want (account_challenge, 24h)", kind, d)
	}

	kind, d = classifyGeminiUpstreamFailure(403, "Your account has been disabled", nil, nil, now)
	if kind != "account_challenge" || d != 24*time.Hour {
		t.Fatalf("disabled account = (%q, %v), want (account_challenge, 24h)", kind, d)
	}

	// Overflow-safe Retry-After parsing capped at 24h.
	if got := parseGeminiRetryAfter(http.Header{"Retry-After": {"999999999999999"}}, now); got != 24*time.Hour {
		t.Fatalf("parseGeminiRetryAfter overflow = %v, want 24h", got)
	}
}

func TestStreamGenerateRotatesAccountOnPostXSRF429AndReturns429WhenExhausted(t *testing.T) {
	resetAccountSlotsForTest()
	rtMu.Lock()
	oldCfg := rtVal
	rtVal = RuntimeConfig{
		RetryAttempts:            3,
		RetryDelaySec:            0,
		RequestTimeout:           10,
		PerIPConcurrent:          5,
		PerIPRPM:                 30,
		PerIPRPH:                 80,
		PerAccountConcurrent:     1,
		PerAccountMinIntervalSec: 0,
		StrictProxyBinding:       false,
	}
	rtMu.Unlock()

	proxyMu.Lock()
	oldProxies := proxyCache
	proxyCache = nil
	proxyMu.Unlock()

	oldFetch := fetchAppTokensFn
	oldDo := doGeminiRequestFn
	t.Cleanup(func() {
		fetchAppTokensFn = oldFetch
		doGeminiRequestFn = oldDo
		rtMu.Lock()
		rtVal = oldCfg
		rtMu.Unlock()
		proxyMu.Lock()
		proxyCache = oldProxies
		proxyMu.Unlock()
		resetAccountSlotsForTest()
	})

	id1, err := accountAdd("rot-a1", "SAPISID=rs1; __Secure-1PSID=rp1", "")
	if err != nil {
		t.Fatalf("accountAdd 1: %v", err)
	}
	id2, err := accountAdd("rot-a2", "SAPISID=rs2; __Secure-1PSID=rp2", "")
	if err != nil {
		t.Fatalf("accountAdd 2: %v", err)
	}
	t.Cleanup(func() {
		_ = accountDelete(id1)
		_ = accountDelete(id2)
	})

	fetchAppTokensFn = func(cookie string, _ int, _ string) (xsrfEntry, error) {
		return xsrfEntry{token: "tok-" + extractSAPISID(cookie), fetched: time.Now()}, nil
	}

	validText := "Hello from healthy account 2! " + strings.Repeat("This response frame is padded past 200 bytes so textsInLine accepts it as a genuine Gemini payload. ", 2)
	validInner, _ := json.Marshal([]interface{}{nil, nil, nil, nil, []interface{}{[]interface{}{"rc_1", []interface{}{validText}}}})
	validLine, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, string(validInner)}})
	validBody := append(validLine, '\n')

	var a1Calls, a2Calls atomic.Int32
	a2Should429 := atomic.Bool{}
	doGeminiRequestFn = func(_ context.Context, _ string, _ string, headers map[string]string, _ string, onLine func(string) error) (int, []byte, int64, []string, http.Header, error) {
		cookie := headers["Cookie"]
		if strings.Contains(cookie, "SAPISID=rs1") {
			a1Calls.Add(1)
			return 429, []byte("Too Many Requests"), 10, nil, http.Header{"Retry-After": {"1200"}}, nil
		}
		a2Calls.Add(1)
		if a2Should429.Load() {
			return 429, []byte("Too Many Requests"), 10, nil, http.Header{"Retry-After": {"900"}}, nil
		}
		if onLine != nil {
			_ = onLine(string(validLine))
		}
		return 200, validBody, 10, nil, http.Header{}, nil
	}

	mc := Models["gemini-3.6-flash"]
	res, err := streamGenerateWithFiles(context.Background(), "hi", "hi", mc, nil, nil, nil)
	if err != nil {
		t.Fatalf("expected post-XSRF 429 rotation from a1 to a2 to succeed, got err=%v", err)
	}
	if res.AccountID != id2 {
		t.Fatalf("expected result from account 2 (%d), got %d", id2, res.AccountID)
	}
	if a1Calls.Load() != 1 {
		t.Fatalf("blocked account 1 must NOT be retried 3 times after 429: got %d calls, want 1", a1Calls.Load())
	}
	if a1 := accountByID(id1); a1 == nil || a1.CooldownUntil <= time.Now().Unix() {
		t.Fatalf("account 1 should have persisted cooldown_until after 429: %+v", a1)
	}

	// Now rate-limit a2 as well -> HTTP handler MUST return 429 + Retry-After (NOT 502).
	a2Should429.Store(true)
	reqBody := bytes.NewBufferString(`{"model":"gemini-3.6-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", reqBody)
	rec := httptest.NewRecorder()
	handleChatCompletions(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 when all accounts rate-limited, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Header().Get("Retry-After")) == "" {
		t.Fatalf("expected Retry-After header on 429 response, headers=%v", rec.Header())
	}
}

func TestRotateAccountNeverLeaksDirectIPWhenProxyPoolConfigured(t *testing.T) {
	resetRotateStateForTest()
	rtMu.Lock()
	oldCfg := rtVal
	rtVal = RuntimeConfig{
		ProxyCooldownMin:   120,
		FallbackDirect:     false,
		StrictProxyBinding: true,
	}
	rtMu.Unlock()

	proxyMu.Lock()
	oldProxies := proxyCache
	proxyCache = []Proxy{
		{ID: 88001, Name: "cooling-p1", URL: "http://127.0.0.1:1", Enabled: true, FailCount: proxyFailThreshold, LastUsed: time.Now().Unix()},
	}
	proxyMu.Unlock()

	oldRotateDo := rotateDoFn
	oldCheck := checkAccountCookieFn
	oldJitter := rotateJitterFn
	rotateJitterFn = func() time.Duration { return 0 }
	t.Cleanup(func() {
		rotateDoFn = oldRotateDo
		checkAccountCookieFn = oldCheck
		rotateJitterFn = oldJitter
		rtMu.Lock()
		rtVal = oldCfg
		rtMu.Unlock()
		proxyMu.Lock()
		proxyCache = oldProxies
		proxyMu.Unlock()
		resetRotateStateForTest()
	})

	var directHits atomic.Int32
	rotateDoFn = func(_, _ string, _ map[string]string, _ []byte, proxyURL string) (int, []string, []byte, error) {
		if proxyURL == "" {
			directHits.Add(1)
		}
		return 401, nil, []byte("unauthorized"), nil
	}

	// Account with unbound ProxyID=0 while only proxy is cooling -> MUST NOT leak direct IP.
	idUnbound, err := accountAdd("unbound-rot", "SAPISID=ru1; __Secure-1PSID=rpu1; __Secure-1PSIDTS=ts1", "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(idUnbound) })

	a := accountByID(idUnbound)
	_, _, err = rotateAccount(*a)
	if err == nil {
		t.Fatal("expected rotateAccount to skip/error when no usable proxy and FallbackDirect=false")
	}
	if directHits.Load() != 0 {
		t.Fatalf("rotateAccount leaked %d direct-IP requests despite configured proxy pool!", directHits.Load())
	}

	// Now make proxy healthy and test DBSC 401 backoff: RotateCookies returns 401 while /app check is OK ->
	// second rotateAllAccounts call must skip hitting RotateCookies due to 2h DBSC backoff!
	proxyMu.Lock()
	proxyCache[0].FailCount = 0
	proxyMu.Unlock()
	bindAccountProxy(idUnbound, 88001)

	var rotateHits atomic.Int32
	rotateDoFn = func(_, _ string, _ map[string]string, _ []byte, proxyURL string) (int, []string, []byte, error) {
		if proxyURL == "" {
			directHits.Add(1)
		}
		rotateHits.Add(1)
		return 401, nil, []byte("unauthorized"), nil
	}
	checkAccountCookieFn = func(_ CookieAccount) CookieCheck {
		return CookieCheck{OK: true, Detail: "valid /app"}
	}

	rotateAllAccounts()
	hitsAfterFirst := rotateHits.Load()
	if hitsAfterFirst == 0 || directHits.Load() != 0 {
		t.Fatalf("first rotate hits=%d directHits=%d", hitsAfterFirst, directHits.Load())
	}

	// Second call immediately after must be skipped by DBSC 2h backoff!
	rotateAllAccounts()
	if rotateHits.Load() != hitsAfterFirst {
		t.Fatalf("DBSC 2h backoff failed to suppress repeat RotateCookies 401: hits went %d -> %d", hitsAfterFirst, rotateHits.Load())
	}
}

func TestStrictModelPostXSRF429ExhaustedReturns429Not502(t *testing.T) {
	resetAccountSlotsForTest()
	rtMu.Lock()
	oldCfg := rtVal
	rtVal = RuntimeConfig{
		StrictModel:              true,
		StrictModelCooldownMin:   300,
		RetryAttempts:            3,
		RetryDelaySec:            0,
		PerIPConcurrent:          10,
		PerIPRPM:                 100,
		PerIPRPH:                 1000,
		FallbackDirect:           true,
		FallbackAnon:             false,
		AnonFirst:                false,
		StrictProxyBinding:       false,
		PerAccountConcurrent:     1,
		PerAccountMinIntervalSec: 0,
	}
	rtMu.Unlock()

	proxyMu.Lock()
	oldProxies := proxyCache
	proxyCache = nil
	proxyMu.Unlock()

	oldFetch := fetchAppTokensFn
	oldDo := doGeminiRequestFn
	t.Cleanup(func() {
		fetchAppTokensFn = oldFetch
		doGeminiRequestFn = oldDo
		rtMu.Lock()
		rtVal = oldCfg
		rtMu.Unlock()
		proxyMu.Lock()
		proxyCache = oldProxies
		proxyMu.Unlock()
		resetAccountSlotsForTest()
	})

	id1, err := accountAdd("sm-429-a1", "SAPISID=sm1; __Secure-1PSID=smp1", "")
	if err != nil {
		t.Fatalf("accountAdd 1: %v", err)
	}
	id2, err := accountAdd("sm-429-a2", "SAPISID=sm2; __Secure-1PSID=smp2", "")
	if err != nil {
		t.Fatalf("accountAdd 2: %v", err)
	}
	t.Cleanup(func() {
		_ = accountDelete(id1)
		_ = accountDelete(id2)
	})

	fetchAppTokensFn = func(cookie string, _ int, _ string) (xsrfEntry, error) {
		return xsrfEntry{token: "tok-" + extractSAPISID(cookie), fetched: time.Now()}, nil
	}
	doGeminiRequestFn = func(_ context.Context, _ string, _ string, _ map[string]string, _ string, _ func(string) error) (int, []byte, int64, []string, http.Header, error) {
		return 429, []byte("Too Many Requests"), 10, nil, http.Header{"Retry-After": {"300"}}, nil
	}

	reqBody := bytes.NewBufferString(`{"model":"gemini-3.6-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", reqBody)
	rec := httptest.NewRecorder()
	handleChatCompletions(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 with StrictModel=true when all accounts 429, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Header().Get("Retry-After")) == "" {
		t.Fatalf("expected Retry-After header on 429, headers=%v", rec.Header())
	}
}

func TestConversationMidStreamRateLimitPreservesEmitted(t *testing.T) {
	resetAccountSlotsForTest()
	rtMu.Lock()
	oldCfg := rtVal
	rtVal = RuntimeConfig{
		RetryAttempts:        2,
		RetryDelaySec:        0,
		PerIPConcurrent:      10,
		PerIPRPM:             100,
		PerIPRPH:             1000,
		FallbackDirect:       true,
		StrictProxyBinding:   false,
		PerAccountConcurrent: 1,
	}
	rtMu.Unlock()

	proxyMu.Lock()
	oldProxies := proxyCache
	proxyCache = nil
	proxyMu.Unlock()

	oldFetch := fetchAppTokensFn
	oldDo := doGeminiRequestFn
	t.Cleanup(func() {
		fetchAppTokensFn = oldFetch
		doGeminiRequestFn = oldDo
		rtMu.Lock()
		rtVal = oldCfg
		rtMu.Unlock()
		proxyMu.Lock()
		proxyCache = oldProxies
		proxyMu.Unlock()
		resetAccountSlotsForTest()
	})

	id1, err := accountAdd("conv-mid-a1", "SAPISID=cm1; __Secure-1PSID=cmp1", "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id1) })

	fetchAppTokensFn = func(cookie string, _ int, _ string) (xsrfEntry, error) {
		return xsrfEntry{token: "tok-cm1", fetched: time.Now()}, nil
	}

	partialText := "Partial chunk already sent to client! " + strings.Repeat("Padding text past 200 bytes for textsInLine. ", 5)
	validInner, _ := json.Marshal([]interface{}{nil, nil, nil, nil, []interface{}{[]interface{}{"rc_1", []interface{}{partialText}}}})
	validLine, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, string(validInner)}})

	doGeminiRequestFn = func(_ context.Context, _ string, _ string, _ map[string]string, _ string, onLine func(string) error) (int, []byte, int64, []string, http.Header, error) {
		if onLine != nil {
			_ = onLine(string(validLine))
		}
		return 429, []byte("Too Many Requests"), 10, nil, http.Header{"Retry-After": {"60"}}, errors.New("stream aborted mid-response")
	}

	var emitted string
	conv := &convState{accountID: id1, cookie: "SAPISID=cm1; __Secure-1PSID=cmp1", sapisid: "cm1", isLogin: true}
	res, err := streamGenerateConv(context.Background(), "hi", Models["gemini-3.6-flash"], conv, func(d string) { emitted += d }, nil)
	if err == nil {
		t.Fatal("expected mid-stream error")
	}
	if emitted == "" {
		t.Fatal("expected onDelta to receive partial chunk")
	}
	if res == nil || res.Emitted == "" {
		t.Fatalf("expected StreamResult.Emitted preserved on mid-stream error so caller will not duplicate stream, got %+v", res)
	}
}
