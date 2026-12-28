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
	if got := readMigrationCopyState(source, destination, doc); got != migrationCopyRequired {
		t.Fatalf("initial copy state: %s", got)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("status created migration data")
	}
	// Keep an older version's fixed-path preparation intact, even when
	// a newer generation is staged separately.
	legacyCopy := filepath.Join(destination, "native-accounting.json")
	if err := doc.snapshotTo(legacyCopy); err != nil {
		t.Fatal(err)
	}
	result, err := prepareMigrationSnapshot(ctx, source, destination, engine, record)
	if err != nil || !result.EngineVerified || result.ConfigCompatible || result.Clients != 1 || result.Locations != 1 {
		t.Fatalf("unexpected preparation result: %+v, %v", result, err)
	}
	if got := readMigrationCopyState(source, destination, doc); got != migrationCopyCurrent {
		t.Fatalf("prepared copy state: %s", got)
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
	if got := readMigrationCopyState(source, destination, changed); got != migrationCopyRequired {
		t.Fatalf("changed source copy state: %s", got)
	}
	if _, err := prepareMigrationSnapshot(ctx, source, destination, engine, record); err != nil {
		t.Fatalf("changed source could not be prepared independently: %v", err)
	}
	if got := readMigrationCopyState(source, destination, changed); got != migrationCopyCurrent {
		t.Fatalf("changed prepared copy state: %s", got)
	}
	if err := changed.verifySnapshot(filepath.Join(migrationSnapshotRoot(destination, changed), "native-accounting.json")); err != nil {
		t.Fatal("new copy differs from current source")
	}
	saved, err := os.ReadFile(filepath.Join(migrationSnapshotRoot(destination, doc), "native-accounting.json"))
	if err != nil || !bytes.Equal(saved, doc.source) {
		t.Fatal("migration copy overwritten or lost")
	}
	if err := doc.verifySnapshot(legacyCopy); err != nil {
		t.Fatal("original fixed-path preparation was modified")
	}
	live, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(live, changed.source) {
		t.Fatal("preparation modified live data")
	}
}

func TestMigrationCopyStateRejectsTamperingAndAliases(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "legacy.json")
	destination := filepath.Join(root, "copies")
	doc := testNativeRoomDocument(t)
	if err := os.WriteFile(source, doc.source, 0o600); err != nil {
		t.Fatal(err)
	}
	staged, err := ensureMigrationSnapshotRoot(destination, doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(staged, "native-accounting.json")
	if err := os.Link(source, path); err != nil {
		t.Fatal(err)
	}
	if got := readMigrationCopyState(source, destination, doc); got != migrationCopyUnavailable {
		t.Fatalf("aliased copy state: %s", got)
	}
	if _, _, err := prepareNativeMigrationCopy(context.Background(), source, staged, doc); err == nil {
		t.Fatal("aliased copy was accepted for preparation")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readMigrationCopyState(source, destination, doc); got != migrationCopyUnavailable {
		t.Fatalf("damaged copy state: %s", got)
	}
	if _, _, err := prepareNativeMigrationCopy(context.Background(), source, staged, doc); err == nil {
		t.Fatal("damaged copy overwritten")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "{}" {
		t.Fatal("damaged copy was not preserved")
	}
}

func TestMigrationSnapshotRootRejectsRedirectedDirectories(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "copies")
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, migrationSnapshotsDir)); err != nil {
		t.Fatal(err)
	}
	doc := testNativeRoomDocument(t)
	if _, err := ensureMigrationSnapshotRoot(root, doc); err == nil {
		t.Fatal("redirected snapshots directory accepted")
	}
	if got := readMigrationCopyState(filepath.Join(base, "legacy.json"), root, doc); got != migrationCopyUnavailable {
		t.Fatalf("redirected snapshots directory state: %s", got)
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("preparation wrote through redirected directory")
	}
}
