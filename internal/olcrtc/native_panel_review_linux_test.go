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

func nativeReviewFixture(t *testing.T) (string, *nativeAccountingStore, []byte) {
	t.Helper()
	root := t.TempDir()
	store, err := openNativeAccountingStore(filepath.Join(root, "store"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "accounting-review-required"), []byte("retained diagnostic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	return root, store, original
}

func TestNativeAccountingReviewPreservesLedgerAndMarker(t *testing.T) {
	root, store, original := nativeReviewFixture(t)
	backup, err := acknowledgeNativeAccounting(context.Background(), root, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{store.path, filepath.Join(backup, "native-accounting.json")} {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, original) {
			t.Fatalf("review modified the saved accounting: %v", err)
		}
	}
	marker, err := os.ReadFile(filepath.Join(backup, "accounting-review-required"))
	if err != nil || string(marker) != "retained diagnostic\n" {
		t.Fatal("original review diagnostic not retained")
	}
	if _, err := os.Stat(filepath.Join(root, "accounting-review-required")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("review did not clear the marker")
	}
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("review backup is not private")
	}
}

func TestNativeAccountingReviewRefusesUnresolvedResources(t *testing.T) {
	root, store, original := nativeReviewFixture(t)
	if _, err := acknowledgeNativeAccounting(context.Background(), root, func(context.Context, string) error {
		return errors.New("remaining resources")
	}); err == nil {
		t.Fatal("review accepted unresolved resources")
	}
	if _, err := os.Stat(filepath.Join(root, "accounting-review-required")); err != nil {
		t.Fatal("review removed the marker despite unresolved resources")
	}
	data, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(data, original) {
		t.Fatal("failed review changed the ledger")
	}
}

func TestNativeAccountingReviewRefusesInvalidLedger(t *testing.T) {
	root, store, _ := nativeReviewFixture(t)
	if err := os.WriteFile(store.path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := acknowledgeNativeAccounting(context.Background(), root, func(context.Context, string) error { return nil }); err == nil {
		t.Fatal("review accepted a corrupt ledger")
	}
	if _, err := os.Stat(filepath.Join(root, "accounting-review-required")); err != nil {
		t.Fatal("review cleared the marker despite corrupt ledger")
	}
}
