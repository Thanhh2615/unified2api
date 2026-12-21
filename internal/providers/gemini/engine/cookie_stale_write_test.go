package engine

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestMergeAndUpdateAccountCookieRejectsLateRotationAfterRelogin(t *testing.T) {
	orig := "SAPISID=old; __Secure-1PSID=old; OSID=keep; SIDCC=old"
	id, err := accountAdd("late-merge", orig, "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	replacement := "SAPISID=new; __Secure-1PSID=new; OSID=keep; SIDCC=fresh"
	if _, err := accountSync("late-merge", 0, replacement); err != nil {
		t.Fatalf("accountSync: %v", err)
	}
	if cur := accountByID(id).Cookie; cur != replacement {
		t.Fatalf("fixture not replaced: %q", cur)
	}

	merged, changed := mergeAndUpdateAccountCookie(id, orig, 0, []string{"SIDCC=stale; Path=/"})
	if changed {
		t.Fatalf("late rotation from replaced session was written: %q", merged)
	}
	if cur := accountByID(id).Cookie; cur != replacement {
		t.Fatalf("stored cookie changed to %q", cur)
	}
}

func TestMergeAndUpdateAccountCookieRejectsLateRotationAfterSlotChange(t *testing.T) {
	orig := "SAPISID=slot; __Secure-1PSID=slot; OSID=keep; SIDCC=old"
	id, err := accountAdd("late-slot", orig, "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })
	if err := accountSetAuthUser(id, 1); err != nil {
		t.Fatalf("accountSetAuthUser: %v", err)
	}

	if merged, changed := mergeAndUpdateAccountCookie(id, orig, 0, []string{"SIDCC=stale; Path=/"}); changed {
		t.Fatalf("late rotation for old slot was written: %q", merged)
	}
	if cur := accountByID(id).Cookie; cur != orig {
		t.Fatalf("stored cookie changed to %q", cur)
	}
}

func TestUpdateAccountCookieRejectsStaleSnapshotAfterSlotChange(t *testing.T) {
	orig := "SAPISID=slot; __Secure-1PSID=slot; OSID=keep; SIDCC=old"
	id, err := accountAdd("late-slot-update", orig, "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })
	if err := accountSetAuthUser(id, 1); err != nil {
		t.Fatalf("accountSetAuthUser: %v", err)
	}

	updateAccountCookie(id, orig, 0, "SAPISID=slot; __Secure-1PSID=slot; SIDCC=rotated")
	if cur := accountByID(id).Cookie; cur != orig {
		t.Fatalf("stale slot rotation was written: %q", cur)
	}
}

func TestMergeAndUpdateAccountCookiePreservesNewerValue(t *testing.T) {
	const snapshot = "SAPISID=fixture; __Secure-1PSID=fixture; OSID=keep; SIDCC=old; __Secure-1PSIDTS=old"
	const want = "SAPISID=fixture; __Secure-1PSID=fixture; OSID=keep; SIDCC=fresh; __Secure-1PSIDTS=new"
	id, err := accountAdd("late-same-name", snapshot, "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	if _, changed := mergeAndUpdateAccountCookie(id, snapshot, 0, []string{"SIDCC=fresh; Path=/"}); !changed {
		t.Fatal("initial update was not stored")
	}
	merged, changed := mergeAndUpdateAccountCookie(id, snapshot, 0, []string{"SIDCC=late; Path=/", "__Secure-1PSIDTS=new; Path=/"})
	if !changed || merged != want || accountByID(id).Cookie != want {
		t.Errorf("late response overwrote a newer value or lost an independent update: %q", merged)
	}
	if _, changed := mergeAndUpdateAccountCookie(id, snapshot, 0, []string{"SIDCC=older; Path=/"}); changed || accountByID(id).Cookie != want {
		t.Error("response with only stale values was written")
	}
}

func TestUpdateAccountCookieRejectsChangedSnapshot(t *testing.T) {
	const snapshot = "SAPISID=fixture; __Secure-1PSID=fixture; OSID=keep; SIDCC=old"
	const fresh = "SAPISID=fixture; __Secure-1PSID=fixture; OSID=keep; SIDCC=fresh"
	id, err := accountAdd("late-full-update", snapshot, "")
	if err != nil {
		t.Fatalf("accountAdd: %v", err)
	}
	t.Cleanup(func() { _ = accountDelete(id) })

	updateAccountCookie(id, snapshot, 0, fresh)
	if accountByID(id).Cookie != fresh {
		t.Fatal("initial full update was not stored")
	}
	updateAccountCookie(id, snapshot, 0, "SAPISID=fixture; __Secure-1PSID=fixture; OSID=keep; SIDCC=late")
	if got := accountByID(id).Cookie; got != fresh {
		t.Errorf("stale full update overwrote newer state: %q", got)
	}
}

func TestGeminiRetryUsesSentCookieSnapshot(t *testing.T) {
	const snapshot = "SAPISID=retry-fixture; __Secure-1PSID=retry-fixture; OSID=keep; SIDCC=old"
	const fresh = "SAPISID=retry-fixture; __Secure-1PSID=retry-fixture; OSID=keep; SIDCC=fresh"
	oldFetch, oldTier, oldRequest := fetchAppTokensFn, fetchTierFn, doGeminiRequestFn
	oldConfig := rtCfg()
	rtMu.Lock()
	rtVal = RuntimeConfig{RetryAttempts: 2, FallbackDirect: true, PerIPConcurrent: 10, PerIPRPM: 100, PerIPRPH: 1000, PerAccountConcurrent: 1}
	rtMu.Unlock()
	proxyMu.Lock()
	oldProxies := proxyCache
	proxyCache = nil
	proxyMu.Unlock()
	t.Cleanup(func() {
		fetchAppTokensFn, fetchTierFn, doGeminiRequestFn = oldFetch, oldTier, oldRequest
		rtMu.Lock()
		rtVal = oldConfig
		rtMu.Unlock()
		proxyMu.Lock()
		proxyCache = oldProxies
		proxyMu.Unlock()
		invalidateXSRF(snapshot)
	})
	fetchAppTokensFn = func(string, int, string) (xsrfEntry, error) {
		return xsrfEntry{token: "fixture-token", fetched: time.Now()}, nil
	}
	fetchTierFn = func(string, string, string, string, int) (int, error) { return 1, nil }

	for _, route := range []string{"single", "continuation", "unpooled-continuation"} {
		t.Run(route, func(t *testing.T) {
			conv := &convState{cookie: snapshot, turn: 1}
			if route != "unpooled-continuation" {
				id, err := accountAdd("retry-"+route, snapshot, "")
				if err != nil {
					t.Fatalf("accountAdd: %v", err)
				}
				t.Cleanup(func() { _ = accountDelete(id) })
				conv.accountID, conv.sapisid, conv.isLogin = id, "retry-fixture", true
			}
			attempts := 0
			doGeminiRequestFn = func(_ context.Context, _ string, _ string, headers map[string]string, _ string, _ func(string) error) (int, []byte, int64, []string, http.Header, error) {
				attempts++
				if headers["Cookie"] != snapshot {
					t.Fatalf("attempt %d did not send the original cookie snapshot", attempts)
				}
				refresh := "SIDCC=late; Path=/"
				if attempts == 1 {
					refresh = "SIDCC=fresh; Path=/"
				}
				return http.StatusInternalServerError, nil, 0, []string{refresh}, nil, nil
			}
			model := Models["gemini-3.6-flash"]
			model.PinAccountID = conv.accountID
			var err error
			if route == "single" {
				_, err = streamGenerateOnce(context.Background(), "hi", "hi", model, nil, nil, nil, nil)
			} else {
				_, err = streamGenerateConv(context.Background(), "hi", model, conv, nil, nil)
			}
			if err == nil || attempts != 2 {
				t.Fatalf("expected two failed mocked attempts, got %d attempts and %v", attempts, err)
			}
			if conv.accountID > 0 && accountByID(conv.accountID).Cookie != fresh {
				t.Error("retry overwrote the newer persisted cookie")
			}
			if route != "single" && conv.cookie != fresh {
				t.Error("retry overwrote the newer conversation cookie")
			}
		})
	}
}
