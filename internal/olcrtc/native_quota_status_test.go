package olcrtc

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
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
	if err != nil || snapshot.Source != nativeUsageEngine || snapshot.Clients[0].UsedBytes != 198 {
		t.Fatal("snapshot did not read latest saved usage")
	}
	after, err := store.read()
	if err != nil || !bytes.Equal(after.source, current.source) {
		t.Fatal("quota snapshot modified accounting")
	}
}
