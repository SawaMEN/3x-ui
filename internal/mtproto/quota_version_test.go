package mtproto

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCalendarQuotaVersionCacheTracksBinaryReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemt")
	if err := os.WriteFile(path, []byte("original"), 0o700); err != nil {
		t.Fatal(err)
	}
	var cache quotaVersionCache
	calls := 0
	probe := func(string) (string, error) { calls++; return "telemt 3.5.15", nil }
	for range 10 {
		if err := cache.check(path, probe); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("version probed %d times", calls)
	}
	tmp := filepath.Join(dir, "replacement")
	if err := os.WriteFile(tmp, []byte("original"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	if err := cache.check(path, func(string) (string, error) { calls++; return "telemt 3.5.14", nil }); err == nil {
		t.Fatal("old version accepted after replacement")
	}
	if calls != 2 {
		t.Fatalf("replacement not checked: %d", calls)
	}
	if err := cache.check(path, probe); err == nil || calls != 2 {
		t.Fatal("unsupported version should observe retry cooldown")
	}
}
