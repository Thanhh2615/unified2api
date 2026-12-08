package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteFileAtomic_CreatesNewFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "sample.json")
	want := []byte("{\"hello\":\"world\"}\n")

	if err := WriteFileAtomic(target, want, true); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("content = %q, want %q", got, want)
	}
	if _, err := os.Stat(target + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("unexpected backup file for new file: err=%v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("Stat failed: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("perm = %o, want 0600", perm)
		}
	}
}

func TestWriteFileAtomic_OverwritesWithBackup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.json")
	initial := []byte("{\"v\":1}\n")
	if err := os.WriteFile(target, initial, 0o640); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	updated := []byte("{\"v\":2}\n")
	if err := WriteFileAtomic(target, updated, true); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile target failed: %v", err)
	}
	if string(got) != string(updated) {
		t.Fatalf("target = %q, want %q", got, updated)
	}

	gotBak, err := os.ReadFile(target + ".bak")
	if err != nil {
		t.Fatalf("ReadFile backup failed: %v", err)
	}
	if string(gotBak) != string(initial) {
		t.Fatalf("backup = %q, want %q", gotBak, initial)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("Stat target failed: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o640 {
			t.Fatalf("target perm = %o, want 0640", perm)
		}
		bakInfo, err := os.Stat(target + ".bak")
		if err != nil {
			t.Fatalf("Stat backup failed: %v", err)
		}
		if perm := bakInfo.Mode().Perm(); perm != 0o640 {
			t.Fatalf("backup perm = %o, want 0640", perm)
		}
	}
}

func TestWriteFileAtomic_OverwritesWithoutBackup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")
	if err := os.WriteFile(target, []byte("old"), 0o640); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := WriteFileAtomic(target, []byte("new"), false); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != "new" {
		t.Fatalf("content = %q, want %q", got, "new")
	}
	if _, err := os.Stat(target + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("unexpected backup file when createBackup=false: err=%v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("Stat failed: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o640 {
			t.Fatalf("perm = %o, want 0640", perm)
		}
	}
}

func TestWriteFileAtomic_EmptyDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	if err := WriteFileAtomic("", []byte("nope"), false); err == nil {
		t.Fatal("expected error for empty path, got nil")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty dir after empty path error, got %d entries", len(entries))
	}

	if err := WriteFileAtomic("bare.txt", []byte("ok"), false); err != nil {
		t.Fatalf("WriteFileAtomic with bare filename failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "bare.txt"))
	if err != nil {
		t.Fatalf("ReadFile bare.txt failed: %v", err)
	}
	if string(got) != "ok" {
		t.Fatalf("bare.txt content = %q, want %q", got, "ok")
	}
}
