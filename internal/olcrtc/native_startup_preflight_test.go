package olcrtc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNativeStartupPreflightDoesNotActivateOrModifyState(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	root := t.TempDir()
	engine := filepath.Join(root, "olcrtc")
	record := filepath.Join(root, "engine-revision")
	// The fixture is never executed by the preflight.
	binary := []byte("#!/bin/sh\nexit 99\n")
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	validRecord := []byte(fmt.Sprintf("%s|%x\n", serverRevision, sha256.Sum256(binary)))
	if err := os.WriteFile(record, validRecord, 0o600); err != nil {
		t.Fatal(err)
	}
	doc := testNativeRoomDocument(t)
	limited, err := openNativeAccountingStore(filepath.Join(root, "limited"), doc)
	if err != nil {
		t.Fatal(err)
	}
	unlimited, err := doc.updateNativeClient("alice", doc.config.Clients[0].Locations[0], &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := openNativeAccountingStore(filepath.Join(root, "private"), unlimited)
	if err != nil {
		t.Fatal(err)
	}
	runtimeRoot := filepath.Join(root, "runtime")
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, false); err == nil {
		t.Fatal("unknown legacy service state accepted")
	}
	if err := inspectNativeStartup(ctx, limited, runtimeRoot, engine, record, true); err == nil {
		t.Fatal("unsupported quota accepted")
	}
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(engine, []byte("changed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, true); err == nil {
		t.Fatal("changed engine accepted")
	}
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, true); err == nil {
		t.Fatal("missing record accepted")
	}
	after, err := store.read()
	if err != nil || !bytes.Equal(after.source, unlimited.source) {
		t.Fatal("preflight modified configuration")
	}
	if _, err := os.Stat(runtimeRoot); !os.IsNotExist(err) {
		t.Fatal("preflight created runtime files")
	}
}
