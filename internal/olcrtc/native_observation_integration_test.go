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

// Exercise the actual process supervisor, local HTTP statistics fixture,
// interface accounting store and shutdown together. No live room, network
// namespace, host firewall rule or Manager service is modified.
func TestNativeSupervisorObservationWithInterfaceLedger(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process lifecycle")
	}
	root := t.TempDir()
	doc := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(filepath.Join(root, "private"), doc)
	if err != nil {
		t.Fatal(err)
	}
	sysfs := filepath.Join(root, "counters")
	nativeCounterFixture(t, sysfs, "fixture0", "17", "30", "70")
	a := nativeInterfaceAssignment{
		clientID: "alice", generation: "interface-1", name: "fixture0", index: 17,
		owns: func() bool { return true },
	}
	if _, err := store.collectInterfaceUsage(context.Background(), sysfs, []nativeInterfaceAssignment{a}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// The production migration guard still refuses all configured quotas.
	// Use a quota-free test plan solely to exercise the local fixture.
	planConfig, err := renderNativeRoom(doc.config.Clients[0].Locations[0], root)
	if err != nil {
		t.Fatal(err)
	}
	driver := nativeExecDriver{engine: nativeStatsHelperScript(t), root: filepath.Join(root, "runtime")}
	supervisor := newNativeRoomSupervisor(driver)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Cleanup(func() {
		if err := supervisor.reconcile(context.Background(), nil); err != nil {
			t.Error(err)
		}
	})
	if err := supervisor.reconcile(ctx, []nativeRoomPlan{{clientID: "alice", config: planConfig}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rows, err := supervisor.observe(ctx, store)
		if err != nil || len(rows) != 1 || !rows[0].StatsAvailable || !rows[0].Running || rows[0].Link != "connecting" {
			t.Fatalf("local observation unavailable with interface accounting: %+v, %v", rows, err)
		}
	}
	after, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("display observation modified interface ledger")
	}
	reloaded, err := store.read()
	if err != nil || reloaded.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatal("authoritative usage changed")
	}
	if err := supervisor.reconcile(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if running, stopped := supervisor.processCounts(); running != 0 || stopped != 0 {
		t.Fatal("fixture process remained after shutdown")
	}
}
