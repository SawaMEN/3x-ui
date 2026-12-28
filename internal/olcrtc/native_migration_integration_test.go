//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Exercise the migration and recovery chain on isolated files. No service
// is started, and the original limits are deliberately preserved.
func TestNativeMigrationRecoveryPreservesClientEditsAndUsage(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	legacy := testNativeRoomDocument(t)
	source := filepath.Join(base, "legacy.json")
	if err := os.WriteFile(source, legacy.source, 0o600); err != nil {
		t.Fatal(err)
	}
	stagedRoot := filepath.Join(base, "staged")
	store, report, err := prepareNativeMigrationCopy(ctx, source, stagedRoot, legacy)
	if err != nil || report.ready() || report.limited != 1 {
		t.Fatalf("unexpected migration assessment: %+v, %v", report, err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "fixture-1", Bytes: 75}
	if _, err := store.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	loc := legacy.config.Clients[0].Locations[0]
	loc.Name = "Edited"
	edited, err := store.updateClient(ctx, "alice", loc, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := edited.config.Clients[0]
	if client.Quota.UsedBytes != 198 || client.Quota.TrafficGB != 4 ||
		client.Quota.ExpiresAt != legacy.config.Clients[0].Quota.ExpiresAt ||
		client.Locations[0].Endpoint != loc.Endpoint {
		t.Fatal("editing staged configuration lost legacy settings or usage")
	}
	if _, _, err := prepareNativeMigrationCopy(ctx, source, stagedRoot, legacy); err == nil {
		t.Fatal("migration retry accepted an already modified destination")
	}
	backupDir := filepath.Join(base, "backups")
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(backupDir, "recovery.json")
	unchanged, err := store.prepareNativeRollbackSnapshot(ctx, legacy, backup)
	if err != nil || unchanged {
		t.Fatalf("modified data not distinguished from migration baseline: %v", err)
	}
	restored, err := recoverNativeAccounting(ctx, backup, filepath.Join(base, "restored"))
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := restored.read()
	if err != nil || !bytes.Equal(recovered.source, edited.source) {
		t.Fatal("recovery lost configuration fields")
	}
	replay, err := restored.account([]nativeUsageSample{sample})
	if err != nil || replay.config.Clients[0].Quota.UsedBytes != 198 {
		t.Fatal("recovery double-counted recorded usage")
	}
	sample.Bytes = 100
	next, err := restored.account([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	client = next.config.Clients[0]
	if client.Quota.UsedBytes != 223 || client.Quota.TrafficGB != 4 ||
		client.Locations[0].Name != "Edited" {
		t.Fatal("recovered store lost edits, limits or subsequent usage")
	}
	if err := edited.verifySnapshot(backup); err != nil {
		t.Fatal("recovery modified its backup")
	}
	if err := edited.verifySnapshot(store.path); err != nil {
		t.Fatal("recovery modified the staged store")
	}
	if err := legacy.verifySnapshot(source); err != nil {
		t.Fatal("migration modified the legacy configuration")
	}
}
