package olcrtc

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNativeAccountingStorePersistsAtomicCheckpoint(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	root := filepath.Join(t.TempDir(), "private")
	store, err := openNativeAccountingStore(root, testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	if _, err := store.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store.path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("accounting file permissions are not private")
	}
	reopened, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := reopened.account([]nativeUsageSample{sample})
	if err != nil || replayed.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatalf("durable replay changed usage: %v", err)
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	sample.Bytes = 99
	if _, err := reopened.account([]nativeUsageSample{sample}); err == nil {
		t.Fatal("regressed counter accepted")
	}
	after, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed accounting transaction modified stored state")
	}
}

func TestNativeAccountingStoreRefusesPublicDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := openNativeAccountingStore(root, testNativeRoomDocument(t)); err == nil {
		t.Fatal("public accounting directory accepted")
	}
}
