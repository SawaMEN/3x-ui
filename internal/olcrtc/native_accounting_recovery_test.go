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

func TestNativeAccountingRecoveryContinuesWithoutDoubleCounting(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	doc := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(filepath.Join(base, "original"), doc)
	if err != nil {
		t.Fatal(err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 75}
	if _, err := store.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(base, "backups")
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(backupDir, "recovery.json")
	unchanged, err := store.prepareNativeRollbackSnapshot(ctx, doc, backup)
	if err != nil || unchanged {
		t.Fatalf("backup failed: %v", err)
	}
	root := filepath.Join(base, "restored")
	restored, err := recoverNativeAccounting(ctx, backup, root)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := restored.account([]nativeUsageSample{sample})
	if err != nil || replay.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("restored checkpoint double-counted usage")
	}
	sample.Bytes = 100
	next, err := restored.account([]nativeUsageSample{sample})
	if err != nil || next.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatal("restored ledger lost subsequent usage")
	}
	if _, err := recoverNativeAccounting(ctx, backup, root); err == nil {
		t.Fatal("recovery overwrote newer accounting data")
	}
	current, err := restored.read()
	if err != nil || !bytes.Equal(current.source, next.source) {
		t.Fatal("failed recovery changed current accounting data")
	}
	original, err := store.read()
	if err != nil || original.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("restored accounting changed original store")
	}
	saved, err := loadRoomDocument(backup)
	if err != nil || saved.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("recovery modified its backup")
	}
}

func TestNativeAccountingRecoveryRejectsInvalidBackup(t *testing.T) {
	base := t.TempDir()
	doc := testNativeRoomDocument(t)
	backup := filepath.Join(base, "backup.json")
	if err := os.WriteFile(backup, doc.source, 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "restored")
	if _, err := recoverNativeAccounting(context.Background(), backup, root); err == nil {
		t.Fatal("public backup accepted")
	}
	if err := os.Chmod(backup, 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias.json")
	if err := os.Symlink(backup, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := recoverNativeAccounting(context.Background(), alias, root); err == nil {
		t.Fatal("symlink backup accepted")
	}
	if err := os.WriteFile(backup, []byte(`{"clients":[],"_3xui_usage_source":"engine-payload","_3xui_usage_checkpoints":[{"clientId":"alice","location":-1,"generation":"run-1","bytes":100}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := recoverNativeAccounting(context.Background(), backup, root); err == nil {
		t.Fatal("invalid checkpoint backup accepted")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("invalid recovery created a destination")
	}
}

func TestNativeAccountingConfirmsPublicationWithoutRewriting(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "private")
	initial := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(root, initial)
	if err != nil {
		t.Fatal(err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 75}
	next, err := initial.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("directory sync failed")
	if err := store.publishWithDirSync(next, func(string) error { return injected }); !errors.Is(err, errNativePublicationUncertain) {
		t.Fatal("expected uncertain publication")
	}
	reopened, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.confirmNativePublication(ctx, initial); err == nil {
		t.Fatal("stale recovery snapshot accepted")
	}
	if _, err := reopened.confirmNativePublicationWithSync(ctx, next, func(string) error {
		return injected
	}); !errors.Is(err, errNativePublicationUncertain) {
		t.Fatal("failed durability confirmation accepted")
	}
	before, err := os.Stat(reopened.path)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := reopened.confirmNativePublication(ctx, next)
	if err != nil || !bytes.Equal(confirmed.source, next.source) {
		t.Fatal("visible configuration could not be confirmed")
	}
	after, err := os.Stat(reopened.path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("confirmation replaced accounting file")
	}
	replayed, err := reopened.account([]nativeUsageSample{sample})
	if err != nil || replayed.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("confirmation lost accounting checkpoint")
	}
}
