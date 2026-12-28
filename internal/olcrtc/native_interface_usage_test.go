package olcrtc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func nativeCounterFixture(t *testing.T, root, name, index, rx, tx string) {
	t.Helper()
	base := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(base, "statistics"), 0o700); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"ifindex": index, "statistics/rx_bytes": rx, "statistics/tx_bytes": tx,
	} {
		if err := os.WriteFile(filepath.Join(base, key), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNativeInterfaceCollectionPersistsUsageAndQuotaState(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	doc := testNativeRoomDocument(t)
	root := filepath.Join(t.TempDir(), "private")
	store, err := openNativeAccountingStore(root, doc)
	if err != nil {
		t.Fatal(err)
	}
	sysfs := t.TempDir()
	nativeCounterFixture(t, sysfs, "fixture0", "17", "2147483648", "2147483648")
	a := nativeInterfaceAssignment{
		clientID: "alice", generation: "run-1", name: "fixture0", index: 17,
		owns: func() bool { return true },
	}
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	states, err := store.collectInterfaceUsage(context.Background(), sysfs, []nativeInterfaceAssignment{a}, now)
	if err != nil {
		t.Fatal(err)
	}
	if state := states["alice"]; !state.exhausted || state.usedBytes != 4*nativeBytesPerGiB+123 {
		t.Fatalf("unexpected quota state: %+v", state)
	}
	reopened, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	states, err = reopened.collectInterfaceUsage(context.Background(), sysfs, []nativeInterfaceAssignment{a}, now)
	if err != nil || states["alice"].usedBytes != 4*nativeBytesPerGiB+123 {
		t.Fatal("replayed interface counters changed usage")
	}
}

func TestNativeInterfaceCollectionRejectsUnownedAndDuplicateAssignments(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	sysfs := t.TempDir()
	nativeCounterFixture(t, sysfs, "fixture0", "17", "10", "20")
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	a := nativeInterfaceAssignment{
		clientID: "alice", generation: "run-1", name: "fixture0", index: 17,
		owns: func() bool { return true },
	}
	checks := 0
	changed := a
	changed.owns = func() bool {
		checks++
		return checks == 1
	}
	unowned := a
	unowned.owns = nil
	for _, batch := range [][]nativeInterfaceAssignment{{a, a}, {unowned}, {changed}} {
		if _, err := store.collectInterfaceUsage(context.Background(), sysfs, batch, time.Now()); err == nil {
			t.Fatal("unsafe batch accepted")
		}
		after, err := os.ReadFile(store.path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("failed collection changed persisted data")
		}
	}
}
