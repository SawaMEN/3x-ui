//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
)

func TestNativeConfigurationServiceAppliesMetadataWithoutRestart(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "private")
	initial := testNativeRoomDocument(t)
	loc := initial.config.Clients[0].Locations[0]
	current, err := initial.updateNativeClient("alice", loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := openNativeAccountingStore(root, current)
	if err != nil {
		t.Fatal(err)
	}
	driver := &fakeNativeRoomDriver{}
	supervisor := newNativeRoomSupervisor(driver)
	if err := supervisor.reconcileDocument(ctx, current, root); err != nil {
		t.Fatal(err)
	}
	service := &nativeConfigurationService{store: store, supervisor: supervisor, root: root}
	key := nativeRoomKey{clientID: "alice"}
	room := supervisor.rooms[key]
	loc.Name = "Renamed"
	candidate, err := current.updateNativeClient("alice", loc, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := service.applyMetadataEdit(ctx, current, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if saved.config.Clients[0].Locations[0].Name != "Renamed" ||
		len(driver.starts) != 1 || supervisor.rooms[key] != room {
		t.Fatal("metadata edit failed or restarted the room")
	}
	rotated, err := saved.rotateNativeClientKey("alice")
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := saved.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []*roomDocument{rotated, deleted} {
		if _, err := service.applyMetadataEdit(ctx, saved, change); err == nil {
			t.Fatal("process-changing edit accepted")
		}
	}
	latest, err := store.read()
	if err != nil || !bytes.Equal(latest.source, saved.source) ||
		len(driver.starts) != 1 || supervisor.rooms[key] != room {
		t.Fatal("rejected edit modified stored state or process")
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 75}
	accounted, err := store.account([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	loc.Name = "Another name"
	stale, err := saved.updateNativeClient("alice", loc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.applyMetadataEdit(ctx, saved, stale); err == nil {
		t.Fatal("stale metadata edit accepted")
	}
	latest, err = store.read()
	if err != nil || !bytes.Equal(latest.source, accounted.source) ||
		latest.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("stale edit lost accounting data")
	}
	fresh, err := accounted.updateNativeClient("alice", loc, nil)
	if err != nil {
		t.Fatal(err)
	}
	room.process.(*fakeNativeRoomProcess).running = false
	if _, err := service.applyMetadataEdit(ctx, accounted, fresh); err == nil {
		t.Fatal("stopped process accepted as active")
	}
}
