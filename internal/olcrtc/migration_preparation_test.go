//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareMigrationSnapshotVerifiesEngineAndPreservesLegacyData(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := filepath.Join(root, "legacy.json")
	engine := filepath.Join(root, "engine")
	record := filepath.Join(root, "record")
	destination := filepath.Join(root, "staged")
	doc := testNativeRoomDocument(t)
	if err := os.WriteFile(source, doc.source, 0o600); err != nil {
		t.Fatal(err)
	}
	binary := []byte("#!/bin/sh\nexit 99\n")
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareMigrationSnapshot(ctx, source, destination, engine, record); err == nil {
		t.Fatal("unverified engine accepted")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("failed verification created migration data")
	}
	if err := os.WriteFile(record, []byte(fmt.Sprintf("%s|%x\n", serverRevision, sha256.Sum256(binary))), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := prepareMigrationSnapshot(ctx, source, destination, engine, record)
	if err != nil || !result.EngineVerified || result.ConfigCompatible || result.Clients != 1 || result.Locations != 1 {
		t.Fatalf("unexpected preparation result: %+v, %v", result, err)
	}
	if _, err := prepareMigrationSnapshot(ctx, source, destination, engine, record); err != nil {
		t.Fatal("identical preparation retry failed")
	}
	changed, err := doc.addNativeUsage("alice", 17)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, changed.source, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareMigrationSnapshot(ctx, source, destination, engine, record); err == nil {
		t.Fatal("stale migration copy accepted")
	}
	saved, err := os.ReadFile(filepath.Join(destination, "native-accounting.json"))
	if err != nil || !bytes.Equal(saved, doc.source) {
		t.Fatal("migration copy overwritten or lost")
	}
	live, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(live, changed.source) {
		t.Fatal("preparation modified live data")
	}
}
