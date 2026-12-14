package olcrtc

import (
	"bytes"
	"context"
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

func TestNativeAccountingStoreClientEditPreservesLatestUsage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	root := filepath.Join(t.TempDir(), "private")
	initial := testNativeRoomDocument(t)
	editor, err := openNativeAccountingStore(root, initial)
	if err != nil {
		t.Fatal(err)
	}
	accounting, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	loc := initial.config.Clients[0].Locations[0]
	loc.Name = "Edited"
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	if _, err := accounting.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	updated, err := editor.updateClient(context.Background(), "alice", loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	client := updated.config.Clients[0]
	if client.Quota.UsedBytes != 223 || client.Quota.TrafficGB != 0 || client.Locations[0].Name != "Edited" {
		t.Fatal("client edit lost accounting or settings")
	}
	replayed, err := accounting.account([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if replayed.config.Clients[0].Quota.UsedBytes != 223 || replayed.config.Clients[0].Locations[0].Name != "Edited" {
		t.Fatal("accounting replay lost client edit or counted traffic twice")
	}
	before, err := os.ReadFile(editor.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := editor.updateClient(context.Background(), "missing", loc, nil); err == nil {
		t.Fatal("missing client accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := editor.updateClient(ctx, "alice", loc, nil); err == nil {
		t.Fatal("cancelled edit accepted")
	}
	after, err := os.ReadFile(editor.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed edit changed stored data")
	}
}
