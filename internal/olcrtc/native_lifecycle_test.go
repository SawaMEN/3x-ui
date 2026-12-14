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
