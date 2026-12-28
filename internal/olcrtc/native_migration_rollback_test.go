//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeMigrationRejectsSourceAlias(t *testing.T) {
	doc := testNativeRoomDocument(t)
	base := t.TempDir()
	root := filepath.Join(base, "private")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(base, "legacy.json")
	if err := os.WriteFile(source, doc.source, 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "native-accounting.json")
	if err := os.Link(source, destination); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareNativeMigrationCopy(context.Background(), source, root, doc); err == nil {
		t.Fatal("source hard link accepted as a migration copy")
	}
	if _, _, err := prepareNativeMigrationCopy(context.Background(), destination, root, doc); err == nil {
		t.Fatal("source file accepted as its own migration copy")
	}
}

func TestNativeRollbackSnapshotRetainsNewUsage(t *testing.T) {
	doc := testNativeRoomDocument(t)
	base := t.TempDir()
	source := filepath.Join(base, "legacy.json")
	if err := os.WriteFile(source, doc.source, 0o600); err != nil {
		t.Fatal(err)
	}
	store, _, err := prepareNativeMigrationCopy(context.Background(), source, filepath.Join(base, "candidate"), doc)
	if err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(base, "recovery")
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	originalBackup := filepath.Join(backupDir, "before.json")
	unchanged, err := store.prepareNativeRollbackSnapshot(ctx, doc, originalBackup)
	if err != nil || !unchanged {
		t.Fatalf("unchanged candidate rejected: %v", err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "test-run", Bytes: 75}
	updated, err := store.account([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.prepareNativeRollbackSnapshot(ctx, doc, originalBackup); err == nil {
		t.Fatal("stale recovery backup silently overwritten")
	}
	recovery := filepath.Join(backupDir, "after.json")
	unchanged, err = store.prepareNativeRollbackSnapshot(ctx, doc, recovery)
	if err != nil || unchanged {
		t.Fatalf("modified candidate allowed a stale rollback: %v", err)
	}
	if err := updated.verifySnapshot(recovery); err != nil {
		t.Fatal(err)
	}
	recovered, err := loadRoomDocument(recovery)
	if err != nil || recovered.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("recovery lost newly recorded usage")
	}
	replayed, err := recovered.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil || replayed.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("recovery lost the accounting checkpoint")
	}
	legacy, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(legacy, doc.source) {
		t.Fatal("rehearsal modified legacy source")
	}
	if _, err := store.prepareNativeRollbackSnapshot(ctx, doc, store.path); err == nil {
		t.Fatal("accounting store accepted as its own backup")
	}
}

func TestNativeSnapshotConfirmationRequiresDirectorySync(t *testing.T) {
	doc := testNativeRoomDocument(t)
	path := filepath.Join(t.TempDir(), "backup.json")
	if err := doc.snapshotTo(path); err != nil {
		t.Fatal(err)
	}
	injected := errors.New("directory sync failed")
	calls := 0
	err := doc.checkSnapshot(path, func(dir string) error {
		calls++
		if dir != filepath.Dir(path) {
			t.Fatal("wrong snapshot directory")
		}
		return injected
	})
	if !errors.Is(err, injected) || calls != 1 {
		t.Fatal("existing snapshot accepted without successful synchronization")
	}
	if err := doc.confirmSnapshot(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"clients":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	err = doc.checkSnapshot(path, func(string) error {
		calls++
		return nil
	})
	if err == nil || calls != 1 {
		t.Fatal("changed snapshot accepted or synchronized")
	}
}
