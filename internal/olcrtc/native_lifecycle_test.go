package olcrtc

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestNativeLifecycleOwnsSingleAccountingLoopAndShutdown(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newNativeRoomSupervisor(nil)
	process := &fakeNativeRoomProcess{running: true}
	s.rooms[nativeRoomKey{clientID: "alice"}] = &nativeRoomEntry{process: process, ready: true}
	service := &nativeConfigurationService{store: store, supervisor: s}

	if err := service.runLifecycle(ctx, time.Second, time.Second, time.Second, nil); err == nil {
		t.Fatal("invalid shutdown budget accepted")
	}
	calls := 0
	err = service.runLifecycle(ctx, time.Second, time.Second, 3*time.Second, func(cycle nativeAccountingCycle) {
		calls++
		if cycle.Available {
			t.Fatal("unmeasured process reported as accounted")
		}
		if err := service.runLifecycle(ctx, time.Second, time.Second, 3*time.Second, nil); err == nil {
			t.Fatal("second lifecycle admitted")
		}
		cancel()
	})
	if err == nil || errors.Is(err, context.Canceled) {
		t.Fatal("failed final checkpoint hidden or normal cancellation reported as a failure")
	}
	if calls != 1 || process.Running() || !s.closed || len(s.rooms) != 0 {
		t.Fatal("lifecycle did not stop its owned processes")
	}
	if err := service.runLifecycle(ctx, time.Second, time.Second, 3*time.Second, nil); err == nil {
		t.Fatal("closed lifecycle reused")
	}
}

func TestNativeLifecycleRetainsDurabilityFault(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	s := newNativeRoomSupervisor(nil)
	s.publicationUncertain = true
	service := &nativeConfigurationService{store: store, supervisor: s}
	err = service.runLifecycle(context.Background(), time.Second, time.Second, 3*time.Second, nil)
	if !errors.Is(err, errNativePublicationUncertain) || !s.closed {
		t.Fatal("durability fault did not terminate lifecycle safely")
	}
}

func TestNativeLifecycleArchivesRetiredHistoryAfterCheckpoint(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.account([]nativeUsageSample{{ClientID: "alice", Generation: "run-1", Bytes: 75}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.deleteClient(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	supervisor := newNativeRoomSupervisor(nil)
	service := &nativeConfigurationService{store: store, supervisor: supervisor}
	calls := 0
	err = service.runLifecycle(ctx, time.Second, time.Second, 3*time.Second, func(cycle nativeAccountingCycle) {
		calls++
		if !cycle.Available {
			t.Fatal("idle archive maintenance failed")
		}
		cancel()
	})
	if err != nil || calls != 1 || !supervisor.closed {
		t.Fatalf("unexpected archive maintenance lifecycle: %v", err)
	}
	current, err := store.read()
	if err != nil {
		t.Fatal(err)
	}
	history, err := current.archivedNativeCheckpoints()
	if err != nil || len(history) != 1 || history[0].Bytes != 75 {
		t.Fatal("lifecycle did not retain archived history")
	}
	snapshot, err := summarizeNativeQuotas(current, time.Now())
	if err != nil || snapshot.Capacity.Used != 0 || snapshot.Capacity.ArchivedRecords != 1 {
		t.Fatal("lifecycle did not release active checkpoint capacity")
	}
}
