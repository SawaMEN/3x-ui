//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeMigrationCopyPreservesDataWithoutActivatingLimitedClients(t *testing.T) {
	doc := testNativeRoomDocument(t)
	base := t.TempDir()
	source := filepath.Join(base, "legacy.json")
	if err := os.WriteFile(source, doc.source, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "candidate")
	store, report, err := prepareNativeMigrationCopy(context.Background(), source, root, doc)
	if err != nil {
		t.Fatal(err)
	}
	if report.clients != 1 || report.locations != 1 || report.limited != 1 || report.ready() {
		t.Fatalf("incorrect migration assessment: %+v", report)
	}
	raw, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(raw, doc.source) {
		t.Fatal("staged migration lost source data")
	}
	original, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(original, doc.source) {
		t.Fatal("migration modified source")
	}
	if _, _, err := prepareNativeMigrationCopy(context.Background(), source, root, doc); err != nil {
		t.Fatalf("identical staging retry failed: %v", err)
	}
}

func TestNativeMigrationCopyRejectsStaleSourceAndDestination(t *testing.T) {
	doc := testNativeRoomDocument(t)
	base := t.TempDir()
	source := filepath.Join(base, "legacy.json")
	if err := os.WriteFile(source, doc.source, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "candidate")
	store, _, err := prepareNativeMigrationCopy(context.Background(), source, root, doc)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := doc.addNativeUsage("alice", 17)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, changed.source, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareNativeMigrationCopy(context.Background(), source, root, doc); err == nil {
		t.Fatal("stale inspected source accepted")
	}
	if _, _, err := prepareNativeMigrationCopy(context.Background(), source, root, changed); err == nil {
		t.Fatal("older migration destination accepted or overwritten")
	}
	before, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, doc.source) {
		t.Fatal("failed preparation modified staged data")
	}
	fresh, _, err := prepareNativeMigrationCopy(context.Background(), source, filepath.Join(base, "fresh"), changed)
	if err != nil {
		t.Fatal(err)
	}
	current, err := fresh.read()
	if err != nil || current.config.Clients[0].Quota.UsedBytes != 140 {
		t.Fatal("fresh staging lost updated usage")
	}
}

func TestNativeMigrationCopyRejectsNativeLedger(t *testing.T) {
	doc, err := testNativeRoomDocument(t).accountNativeUsage([]nativeUsageSample{{
		ClientID: "alice", Generation: "run-1", Bytes: 5,
	}})
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	source := filepath.Join(base, "native.json")
	if err := os.WriteFile(source, doc.source, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "candidate")
	if _, _, err := prepareNativeMigrationCopy(context.Background(), source, root, doc); err == nil {
		t.Fatal("native ledger imported as legacy state")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("invalid source created a destination")
	}
}
