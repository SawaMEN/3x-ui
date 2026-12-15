package olcrtc

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestNativeQuotaSnapshotReportsStoredEligibility(t *testing.T) {
	doc := testNativeRoomDocument(t)
	bob := doc.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{}
	doc, err := doc.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	snapshot, err := summarizeNativeQuotas(doc, now)
	if err != nil || len(snapshot.Clients) != 2 {
		t.Fatalf("unexpected quota snapshot: %v", err)
	}
	alice, unlimited := snapshot.Clients[0], snapshot.Clients[1]
	if !alice.Eligible || alice.UsedBytes != 123 || alice.LimitBytes != 4*nativeBytesPerGiB ||
		alice.RemainingBytes == nil || *alice.RemainingBytes != 4*nativeBytesPerGiB-123 ||
		unlimited.RemainingBytes != nil || !unlimited.Eligible {
		t.Fatal("incorrect limited or unlimited quota status")
	}
	over, err := doc.addNativeUsage("alice", 4*nativeBytesPerGiB)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err = summarizeNativeQuotas(over, now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	alice = snapshot.Clients[0]
	if alice.Eligible || !alice.Exhausted || !alice.Expired || alice.RemainingBytes == nil || *alice.RemainingBytes != 0 {
		t.Fatal("exhausted and expired quota was not reported")
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil || bytes.Contains(encoded, []byte(bob.Locations[0].Endpoint.Key)) ||
		bytes.Contains(encoded, []byte(bob.Locations[0].Endpoint.RoomID)) {
		t.Fatal("quota status exposed room configuration")
	}
}

func TestNativeQuotaSnapshotDoesNotModifyStore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	doc := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), doc)
	if err != nil {
		t.Fatal(err)
	}
	current, err := store.account([]nativeUsageSample{{ClientID: "alice", Generation: "run-1", Bytes: 75}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.quotaSnapshot(ctx, time.Now())
	if err != nil || snapshot.Source != nativeUsageEngine || snapshot.Clients[0].UsedBytes != 198 ||
		snapshot.Capacity.Used != 1 || snapshot.Capacity.Remaining != maxNativeUsageCheckpoints-1 {
		t.Fatal("snapshot did not read latest saved usage")
	}
	after, err := store.read()
	if err != nil || !bytes.Equal(after.source, current.source) {
		t.Fatal("quota snapshot modified accounting")
	}
}

func TestNativeRuntimeQuotaSnapshotDistinguishesEligibilityFromProcesses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	doc := testNativeRoomDocument(t)
	bob := doc.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{}
	doc, err := doc.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "private")
	store, err := openNativeAccountingStore(root, doc)
	if err != nil {
		t.Fatal(err)
	}
	supervisor := newNativeRoomSupervisor(nil)
	aliceKey := nativeRoomKey{clientID: "alice"}
	plans, err := planNativeRooms(doc, root)
	if err != nil {
		t.Fatal(err)
	}
	aliceRoom := &nativeRoomEntry{plan: plans[0], process: &fakeNativeRoomProcess{running: true}, ready: true}
	supervisor.rooms[aliceKey] = aliceRoom
	supervisor.rooms[nativeRoomKey{clientID: "bob"}] = &nativeRoomEntry{process: &fakeNativeRoomProcess{running: true}}
	supervisor.rooms[nativeRoomKey{clientID: "unknown"}] = &nativeRoomEntry{process: &fakeNativeRoomProcess{running: true}}
	supervisor.publicationUncertain = true
	service := &nativeConfigurationService{store: store, supervisor: supervisor, root: root}
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	snapshot, err := service.runtimeQuotaSnapshot(ctx, now)
	if err != nil || len(snapshot.Clients) != 2 {
		t.Fatalf("unexpected runtime quota snapshot: %v", err)
	}
	alice, unlimited := snapshot.Clients[0], snapshot.Clients[1]
	if alice.Eligible || !alice.Expired || alice.ConfiguredRooms != 1 || alice.RunningRooms != 1 || alice.ReadyRooms != 1 {
		t.Fatal("expired but running client was not distinguished")
	}
	if !unlimited.Eligible || unlimited.RunningRooms != 1 || unlimited.ReadyRooms != 0 {
		t.Fatal("incomplete startup was treated as ready")
	}
	if snapshot.EnforcementAvailable || !snapshot.PublicationUncertain || snapshot.UnexpectedRooms != 1 ||
		snapshot.InactiveRunning != 1 || alice.MismatchedRooms != 0 || unlimited.MismatchedRooms != 1 {
		t.Fatal("runtime quota status hid an unsupported limit or registry fault")
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil || bytes.Contains(encoded, []byte(bob.Locations[0].Endpoint.Key)) ||
		bytes.Contains(encoded, []byte(bob.Locations[0].Endpoint.RoomID)) {
		t.Fatal("runtime status exposed room configuration")
	}
	after, err := store.read()
	if err != nil || !bytes.Equal(after.source, doc.source) ||
		supervisor.rooms[aliceKey] != aliceRoom || !aliceRoom.process.Running() {
		t.Fatal("status read modified configuration or stopped a process")
	}
}

func TestNativeQuotaSnapshotReportsCheckpointCapacity(t *testing.T) {
	doc := testNativeRoomDocument(t)
	now := time.Now()
	empty, err := summarizeNativeQuotas(doc, now)
	if err != nil || empty.Capacity.Used != 0 || empty.Capacity.Limit != maxNativeUsageCheckpoints ||
		empty.Capacity.Remaining != maxNativeUsageCheckpoints {
		t.Fatal("incorrect empty checkpoint capacity")
	}
	samples := make([]nativeUsageSample, maxNativeUsageCheckpoints)
	for i := range samples {
		samples[i] = nativeUsageSample{ClientID: "alice", Generation: "run-" + strconv.Itoa(i)}
	}
	full, err := doc.accountNativeUsage(samples)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := summarizeNativeQuotas(full, now)
	if err != nil || snapshot.Capacity.Used != maxNativeUsageCheckpoints ||
		snapshot.Capacity.Remaining != 0 || snapshot.Clients[0].UsedBytes != 123 {
		t.Fatal("full checkpoint ledger was not correctly reported")
	}
	if _, err := full.accountNativeUsage([]nativeUsageSample{{ClientID: "alice", Generation: "new-run"}}); err == nil {
		t.Fatal("ledger accepted a new generation beyond capacity")
	}
	replayed, err := full.accountNativeUsage(samples[:1])
	if err != nil || !bytes.Equal(replayed.source, full.source) {
		t.Fatal("full ledger rejected an existing checkpoint replay")
	}
}

func TestNativeQuotaSnapshotDistinguishesDeletedClientHistory(t *testing.T) {
	doc := testNativeRoomDocument(t)
	bob := doc.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{}
	doc, err := doc.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	doc, err = doc.accountNativeUsage([]nativeUsageSample{
		{ClientID: "alice", Generation: "run-1", Bytes: 75},
		{ClientID: "alice", Generation: "run-2", Bytes: 25},
		{ClientID: "bob", Generation: "run-3", Bytes: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err = doc.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := summarizeNativeQuotas(doc, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	capacity := snapshot.Capacity
	if capacity.Used != 3 || capacity.ConfiguredClientRecords != 1 ||
		capacity.DeletedClientRecords != 2 || capacity.Remaining != maxNativeUsageCheckpoints-3 {
		t.Fatal("historical checkpoints were omitted or misclassified")
	}
	if len(snapshot.Clients) != 1 || snapshot.Clients[0].UsedBytes != 10 {
		t.Fatal("deleted client history changed another client's usage")
	}
	replayed, err := doc.accountNativeUsage([]nativeUsageSample{{ClientID: "bob", Generation: "run-3", Bytes: 10}})
	if err != nil || !bytes.Equal(replayed.source, doc.source) {
		t.Fatal("capacity reporting changed replay protection")
	}
}
