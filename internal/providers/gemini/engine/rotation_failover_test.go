package engine

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func setupRotationTestDB(t *testing.T) {
	t.Helper()
	origDBPath := cfg.DBPath
	tmpPath := filepath.Join(t.TempDir(), "gemini_rot.db")
	_ = closeDB()
	cfg.DBPath = tmpPath
	if err := openDB(); err != nil {
		t.Fatalf("openDB: %v", err)
	}
	resetAccountSlotsForTest()
	resetSlotsForTest()
	downgradeMu.Lock()
	downgradeUntil = map[downgradeKey]time.Time{}
	downgradeMu.Unlock()
	origRT := rtCfg()
	origReq := doGeminiRequestFn
	origXSRF := getXSRFFn
	origSleep := accountPacingSleepFn
	t.Cleanup(func() {
		doGeminiRequestFn = origReq
		getXSRFFn = origXSRF
		accountPacingSleepFn = origSleep
		rtMu.Lock()
		rtVal = origRT
		rtMu.Unlock()
		resetAccountSlotsForTest()
		resetSlotsForTest()
		downgradeMu.Lock()
		downgradeUntil = map[downgradeKey]time.Time{}
		downgradeMu.Unlock()
		_ = closeDB()
		cfg.DBPath = origDBPath
		_ = openDB()
	})
}

func resetSlotsForTest() {
	slotsMu.Lock()
	slots = map[int64]*ipSlot{}
	slotsMu.Unlock()
	proxyMu.Lock()
	proxyCache = nil
	proxyMu.Unlock()
}

func TestGeminiRotatesOnAuth403AndBard1061(t *testing.T) {
	setupRotationTestDB(t)
	rtMu.Lock()
	rtVal = RuntimeConfig{RetryAttempts: 2, RetryDelaySec: 0, PerAccountConcurrent: 1, PerAccountMinIntervalSec: 0, MaxPromptBytes: 128000}
	rtMu.Unlock()

	id1, err := accountAdd("bad-1061", "SAPISID=s1; __Secure-1PSID=p1", "")
	if err != nil {
		t.Fatal(err)
	}
	id2, err := accountAdd("good-2", "SAPISID=s2; __Secure-1PSID=p2", "")
	if err != nil {
		t.Fatal(err)
	}
	getXSRFFn = func(cookie string, _ int, _ string) (string, error) {
		return "xsrf-" + cookie, nil
	}
	var calls int32
	doGeminiRequestFn = func(_ context.Context, _ string, _ string, headers map[string]string, _ string, _ func(string) error) (int, []byte, int64, []string, http.Header, error) {
		atomic.AddInt32(&calls, 1)
		if headers["Cookie"] == "SAPISID=s1; __Secure-1PSID=p1" {
			return 200, []byte(`[["wrb.fr",null,"[[null,[\"BardErrorInfo\",[1061]]]]"]]`), 5, nil, nil, nil
		}
		return 200, []byte(conversationTestRaw(t, "ok from good-2")), 5, nil, nil, nil
	}

	res, err := streamGenerateWithFiles(context.Background(), "hello", "hello", Models["gemini-3.5-flash-lite"], nil, nil, nil)
	if err != nil {
		t.Fatalf("expected rotation past BardErrorInfo 1061 to good-2, got err=%v", err)
	}
	if res.AccountID != id2 {
		t.Fatalf("expected account %d, got %d", id2, res.AccountID)
	}
	a1 := accountByID(id1)
	if a1 == nil || a1.FailCount == 0 || a1.CooldownUntil <= time.Now().Unix() {
		t.Fatalf("expected 1061 account to record failure and cooldown, got %+v", a1)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("expected exactly 2 calls (1 failed + 1 succeeded), got %d", got)
	}
}

func TestGeminiStrictProxyBindingXSRFFailoverSwitchesProxyWithoutPoisoningPacing(t *testing.T) {
	setupRotationTestDB(t)
	rtMu.Lock()
	rtVal = RuntimeConfig{
		RetryAttempts: 1, RetryDelaySec: 0, PerIPConcurrent: 2, PerIPRPM: 10, PerIPRPH: 10,
		PerAccountConcurrent: 1, PerAccountMinIntervalSec: 3, StrictProxyBinding: true, MaxPromptBytes: 128000,
	}
	rtMu.Unlock()

	p1, err := proxyCreate("p1", "http://127.0.0.1:18081", 1)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := proxyCreate("p2", "http://127.0.0.1:18082", 1)
	if err != nil {
		t.Fatal(err)
	}
	id1, err := accountAdd("acc-p1", "SAPISID=s1; __Secure-1PSID=p1", "")
	if err != nil {
		t.Fatal(err)
	}
	id2, err := accountAdd("acc-p2", "SAPISID=s2; __Secure-1PSID=p2", "")
	if err != nil {
		t.Fatal(err)
	}
	bindAccountProxy(id1, p1)
	bindAccountProxy(id2, p2)

	getXSRFFn = func(cookie string, _ int, proxyURL string) (string, error) {
		if cookie == "SAPISID=s1; __Secure-1PSID=p1" {
			return "", &appPageStatusError{Status: 401}
		}
		if proxyURL != "http://127.0.0.1:18082" {
			return "", errors.New("expected account 2 to use its own proxy p2, got " + proxyURL)
		}
		return "xsrf-ok", nil
	}
	doGeminiRequestFn = func(_ context.Context, _ string, _ string, _ map[string]string, proxyURL string, _ func(string) error) (int, []byte, int64, []string, http.Header, error) {
		if proxyURL != "http://127.0.0.1:18082" {
			return 502, nil, 0, nil, nil, errors.New("wrong proxy used: " + proxyURL)
		}
		return 200, []byte(conversationTestRaw(t, "ok via p2")), 5, nil, nil, nil
	}

	res, err := streamGenerateWithFiles(context.Background(), "hi", "hi", Models["gemini-3.5-flash-lite"], nil, nil, nil)
	if err != nil {
		t.Fatalf("expected failover from acc-p1/p1 to acc-p2/p2 under StrictProxyBinding, got err=%v", err)
	}
	if res.AccountID != id2 || res.ProxyID != p2 {
		t.Fatalf("expected account=%d proxy=%d, got account=%d proxy=%d", id2, p2, res.AccountID, res.ProxyID)
	}
	// Verify rollbackAccountSlot restores lastStart.
	baseTime := time.Now().Add(time.Minute)
	ok, _, _, prev := tryAccountSlotAcquireWithPrev(id2, baseTime)
	if !ok {
		t.Fatal("expected slot acquire to succeed")
	}
	rollbackAccountSlot(id2, prev, baseTime)
	ok2, _, reason2, _ := tryAccountSlotAcquireWithPrev(id2, baseTime.Add(10*time.Millisecond))
	if !ok2 {
		t.Fatalf("expected rolled-back slot to be immediately re-acquirable, got reason=%q", reason2)
	}
	releaseAccountSlot(id2)
}

func TestGeminiPoolLargerThan3RotatesPastThirdAccount(t *testing.T) {
	setupRotationTestDB(t)
	rtMu.Lock()
	rtVal = RuntimeConfig{RetryAttempts: 1, RetryDelaySec: 0, PerAccountConcurrent: 1, PerAccountMinIntervalSec: 0, MaxPromptBytes: 128000}
	rtMu.Unlock()

	var ids [5]int64
	for i := 0; i < 5; i++ {
		id, err := accountAdd("pool-"+string(rune('a'+i)), "SAPISID=s"+string(rune('1'+i))+"; __Secure-1PSID=p"+string(rune('1'+i)), "")
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	getXSRFFn = func(cookie string, _ int, _ string) (string, error) { return "xsrf", nil }
	doGeminiRequestFn = func(_ context.Context, _ string, _ string, headers map[string]string, _ string, _ func(string) error) (int, []byte, int64, []string, http.Header, error) {
		if headers["Cookie"] == "SAPISID=s4; __Secure-1PSID=p4" {
			return 200, []byte(conversationTestRaw(t, "ok from 4th")), 5, nil, nil, nil
		}
		return 429, []byte("too many requests"), 5, nil, nil, nil
	}

	res, err := streamGenerateWithFiles(context.Background(), "hi", "hi", Models["gemini-3.5-flash-lite"], nil, nil, nil)
	if err != nil {
		t.Fatalf("expected rotation past 3 failing accounts to 4th account, got err=%v", err)
	}
	if res.AccountID != ids[3] {
		t.Fatalf("expected 4th account %d, got %d", ids[3], res.AccountID)
	}
}

func TestGeminiNormalRequestWaitsShortAccountPacing(t *testing.T) {
	setupRotationTestDB(t)
	rtMu.Lock()
	rtVal = RuntimeConfig{RetryAttempts: 1, RetryDelaySec: 0, PerAccountConcurrent: 1, PerAccountMinIntervalSec: 3, MaxPromptBytes: 128000}
	rtMu.Unlock()

	id1, err := accountAdd("paced-1", "SAPISID=sp1; __Secure-1PSID=pp1", "")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate slot used 2.5s ago -> 0.5s pacing left.
	acctSlotsMu.Lock()
	acctSlots[id1] = &accountSlot{lastStart: time.Now().Add(-2500 * time.Millisecond)}
	acctSlotsMu.Unlock()

	var slept atomic.Int32
	accountPacingSleepFn = func(d time.Duration) {
		slept.Add(1)
		acctSlotsMu.Lock()
		if s := acctSlots[id1]; s != nil {
			s.lastStart = time.Now().Add(-5 * time.Second)
		}
		acctSlotsMu.Unlock()
	}
	getXSRFFn = func(_ string, _ int, _ string) (string, error) { return "xsrf", nil }
	doGeminiRequestFn = func(_ context.Context, _ string, _ string, _ map[string]string, _ string, _ func(string) error) (int, []byte, int64, []string, http.Header, error) {
		return 200, []byte(conversationTestRaw(t, "ok after pacing wait")), 5, nil, nil, nil
	}

	res, err := streamGenerateWithFiles(context.Background(), "hi", "hi", Models["gemini-3.5-flash-lite"], nil, nil, nil)
	if err != nil {
		t.Fatalf("expected bounded pacing wait to succeed instead of failing 429, got err=%v", err)
	}
	if res.AccountID != id1 || slept.Load() == 0 {
		t.Fatalf("expected wait on account %d (slept=%d), got acct=%d", id1, slept.Load(), res.AccountID)
	}
}

func TestGeminiRollbackAccountSlotPreservesNewerAcquire(t *testing.T) {
	setupRotationTestDB(t)
	rtMu.Lock()
	rtVal = RuntimeConfig{
		RetryAttempts: 1, RetryDelaySec: 0,
		PerAccountConcurrent: 2, PerAccountMinIntervalSec: 3, MaxPromptBytes: 128000,
	}
	rtMu.Unlock()

	id, err := accountAdd("acct-rollback", "SAPISID=srb; __Secure-1PSID=prb", "")
	if err != nil {
		t.Fatal(err)
	}

	base := time.Now().Add(time.Minute)
	okA, _, _, prevA := tryAccountSlotAcquireWithPrev(id, base)
	if !okA {
		t.Fatal("expected first acquire to succeed")
	}
	acquiredB := base.Add(3 * time.Second)
	okB, _, _, prevB := tryAccountSlotAcquireWithPrev(id, acquiredB)
	if !okB {
		t.Fatal("expected second acquire to succeed")
	}
	rollbackAccountSlot(id, prevA, base)

	okC, wait, reason, _ := tryAccountSlotAcquireWithPrev(id, base.Add(3*time.Second+150*time.Millisecond))
	if okC {
		t.Fatal("expected pacing to remain enforced after rolling back an earlier acquisition")
	}
	if reason != "account_pacing" {
		t.Fatalf("expected account_pacing rejection, got reason=%q wait=%s", reason, wait)
	}
	rollbackAccountSlot(id, prevB, acquiredB)
}
