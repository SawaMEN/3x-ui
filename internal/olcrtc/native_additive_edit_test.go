//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeAdditiveEditKeepsExistingProcessesAndCounters(t *testing.T) {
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
	current, err = store.account([]nativeUsageSample{{ClientID: "alice", Generation: "run-1", Bytes: 75}})
	if err != nil {
		t.Fatal(err)
	}
	driver := &fakeNativeRoomDriver{}
	supervisor := newNativeRoomSupervisor(driver)
	if err := supervisor.reconcileDocument(ctx, current, root); err != nil {
		t.Fatal(err)
	}
	s := &nativeConfigurationService{store: store, supervisor: supervisor, root: root}
	alice := supervisor.rooms[nativeRoomKey{clientID: "alice"}]
	loc.Endpoint.RoomID = "https://meet.jit.si/another-room"
	loc.Endpoint.Key = strings.Repeat("12", 32)
	bob := Client{ID: "bob", Locations: []Location{loc}}
	candidate, err := current.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	// An unsuccessful start cannot alter the original document or restart
	// an existing process. Retry can then use the same exact candidate.
	config, err := renderNativeRoom(loc, root)
	if err != nil {
		t.Fatal(err)
	}
	driver.failFor = string(config)
	if _, err := s.applyAdditiveEdit(ctx, current, candidate); err == nil {
		t.Fatal("failed new room was published")
	}
	unchanged, err := store.read()
	if err != nil || !bytes.Equal(unchanged.source, current.source) || supervisor.rooms[nativeRoomKey{clientID: "alice"}] != alice || len(supervisor.rooms) != 1 {
		t.Fatal("failed new room changed the old configuration or runtime")
	}
	driver.failFor = ""
	saved, err := s.applyAdditiveEdit(ctx, current, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.config.Clients) != 2 || saved.config.Clients[0].Quota.UsedBytes != 198 || len(supervisor.rooms) != 2 || supervisor.rooms[nativeRoomKey{clientID: "alice"}] != alice || len(driver.starts) != 3 {
		t.Fatal("adding a new client lost accounting or restarted existing rooms")
	}
	if err := saved.verifySnapshot(store.path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.applyAdditiveEdit(ctx, current, candidate); err == nil {
		t.Fatal("stale candidate accepted")
	}
	rotated, err := saved.rotateNativeClientKey("alice")
	if err != nil {
		t.Fatal(err)
	}
	removed, err := saved.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []*roomDocument{rotated, removed} {
		if _, err := s.applyAdditiveEdit(ctx, saved, change); err == nil {
			t.Fatal("process-changing edit bypassed final accounting")
		}
	}
	if len(driver.starts) != 3 || len(supervisor.rooms) != 2 || supervisor.rooms[nativeRoomKey{clientID: "alice"}] != alice {
		t.Fatal("rejected changes modified running generation")
	}
}

// Keep references even to processes rolled back from the registry; this
// detects a leaked running child, not merely a missing map entry.
type additiveTestDriver struct {
	started map[string]*fakeNativeRoomProcess
	failID  string
}

func (d *additiveTestDriver) Start(_ context.Context, plan nativeRoomPlan) (nativeRoomProcess, error) {
	process := &fakeNativeRoomProcess{running: true}
	d.started[plan.clientID] = process
	if plan.clientID == d.failID {
		return process, context.DeadlineExceeded
	}
	return process, nil
}

func TestNativeAdditiveEditCleansEveryPartialStart(t *testing.T) {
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
	driver := &additiveTestDriver{started: make(map[string]*fakeNativeRoomProcess), failID: "carol"}
	supervisor := newNativeRoomSupervisor(driver)
	if err := supervisor.reconcileDocument(ctx, current, root); err != nil {
		t.Fatal(err)
	}
	service := &nativeConfigurationService{store: store, supervisor: supervisor, root: root}
	loc.Endpoint.RoomID = "https://meet.jit.si/bob-room"
	candidate, err := current.createNativeClient(Client{ID: "bob", Locations: []Location{loc}})
	if err != nil {
		t.Fatal(err)
	}
	loc.Endpoint.RoomID = "https://meet.jit.si/carol-room"
	candidate, err = candidate.createNativeClient(Client{ID: "carol", Locations: []Location{loc}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.applyAdditiveEdit(ctx, current, candidate); err == nil {
		t.Fatal("partial new generation was committed")
	}
	if !driver.started["alice"].Running() || driver.started["bob"].Running() || driver.started["carol"].Running() || len(supervisor.rooms) != 1 {
		t.Fatal("failed generation did not clean up only its newly started processes")
	}
	if err := current.verifySnapshot(store.path); err != nil {
		t.Fatal("failed generation modified the committed file")
	}
}
