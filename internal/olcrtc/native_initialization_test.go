package olcrtc

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPrepareNativeServiceHoldsLeaseWithoutStartingRooms(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux runtime lease")
	}
	ctx := context.Background()
	root := t.TempDir()
	doc := testNativeRoomDocument(t)
	doc, err := doc.updateNativeClient("alice", doc.config.Clients[0].Locations[0], &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := openNativeAccountingStore(filepath.Join(root, "store"), doc)
	if err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(root, "engine")
	record := filepath.Join(root, "record")
	runtimeRoot := filepath.Join(root, "runtime")
	binary := []byte("#!/bin/sh\nexit 99\n")
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte(fmt.Sprintf("%s|%x\n", serverRevision, sha256.Sum256(binary))), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareNativeService(ctx, store, runtimeRoot, engine, record, func(context.Context) (bool, error) {
		return false, errors.New("private service output")
	}); err == nil {
		t.Fatal("unknown legacy state accepted")
	}
	// The failed preparation must have relinquished its lease.
	prepared, err := prepareNativeService(ctx, store, runtimeRoot, engine, record, func(context.Context) (bool, error) {
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(runtimeRoot); !os.IsNotExist(err) {
		t.Fatal("preparation started a runtime")
	}
	waitCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if release, err := acquireNativeRuntimeLease(waitCtx, store); !errors.Is(err, context.DeadlineExceeded) {
		if release != nil {
			release()
		}
		t.Fatal("prepared service did not retain the runtime lease")
	}
	supervisor := prepared.service.supervisor
	key := nativeRoomKey{clientID: "alice"}
	process := &fakeNativeRoomProcess{running: true, stopFail: true}
	supervisor.rooms[key] = &nativeRoomEntry{process: process, ready: true}
	if err := prepared.releaseIfStopped(); err == nil {
		t.Fatal("released lease with tracked room")
	}
	if err := supervisor.shutdown(ctx); err == nil {
		t.Fatal("ignored failed stop")
	}
	if err := prepared.releaseIfStopped(); err == nil {
		t.Fatal("released lease after failed stop")
	}
	process.stopFail = false
	if err := supervisor.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := prepared.releaseIfStopped(); err != nil {
		t.Fatal(err)
	}
	if err := prepared.releaseIfStopped(); err != nil {
		t.Fatal(err)
	}
	release, err := acquireNativeRuntimeLease(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !supervisor.closed {
		t.Fatal("released supervisor still admits work")
	}
}
