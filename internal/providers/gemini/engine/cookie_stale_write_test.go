package engine

import "testing"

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
