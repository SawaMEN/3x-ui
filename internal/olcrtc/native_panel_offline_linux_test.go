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

func TestStoppedNativePanelEditsPreserveAccountingReview(t *testing.T) {
	root, store, _ := nativeReviewFixture(t)
	ctx := context.Background()
	verify := func(context.Context, string) error { return nil }
	checkpointed, err := store.mutate(ctx, func(d *roomDocument) (*roomDocument, error) {
		return d.accountNativeUsageFrom(nativeUsageInterface, []nativeUsageSample{{ClientID: "alice", Generation: "run-1", Bytes: 75}})
	})
	if err != nil {
		t.Fatal(err)
	}
	edit := func(fn func(*roomDocument) (*roomDocument, error)) {
		t.Helper()
		if err := editStoppedNativePanel(ctx, root, verify, fn); err != nil {
			t.Fatal(err)
		}
	}
	for _, enabled := range []bool{false, true} {
		edit(func(d *roomDocument) (*roomDocument, error) { return d.setNativeClientEnabled("alice", enabled) })
		doc, err := store.read()
		if err != nil {
			t.Fatal(err)
		}
		if c := doc.config.Clients[0]; c.Disabled == enabled || c.Quota.UsedBytes != 198 {
			t.Fatal("desired state or usage changed incorrectly")
		}
	}
	edit(func(d *roomDocument) (*roomDocument, error) {
		loc := d.config.Clients[0].Locations[0]
		loc.Name = "Renamed"
		return d.updateNativeClient("alice", loc, nil)
	})
	doc, err := store.read()
	if err != nil {
		t.Fatal(err)
	}
	if c := doc.config.Clients[0]; c.Locations[0].Name != "Renamed" || c.Quota.UsedBytes != 198 {
		t.Fatal("edit lost configuration or quota")
	}
	edit(func(d *roomDocument) (*roomDocument, error) { return d.deleteNativeClient("alice") })
	doc, err = store.read()
	if err != nil || len(doc.config.Clients) != 0 {
		t.Fatalf("profile not deleted: %v", err)
	}
	if !bytes.Equal(checkpointed.fields[nativeUsageField], doc.fields[nativeUsageField]) ||
		!bytes.Equal(checkpointed.fields[nativeUsageSourceField], doc.fields[nativeUsageSourceField]) {
		t.Fatal("offline deletion lost accounting history")
	}
	marker, err := os.ReadFile(filepath.Join(root, "accounting-review-required"))
	if err != nil || string(marker) != "retained diagnostic\n" {
		t.Fatal("offline edit cleared accounting protection")
	}
}

func TestStoppedNativePanelRefusesUnresolvedResources(t *testing.T) {
	root, store, original := nativeReviewFixture(t)
	err := editStoppedNativePanel(context.Background(), root, func(context.Context, string) error { return errors.New("resources remain") }, func(d *roomDocument) (*roomDocument, error) { return d.deleteNativeClient("alice") })
	if err == nil {
		t.Fatal("offline edit accepted unresolved resources")
	}
	data, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(data, original) {
		t.Fatal("refused edit changed ledger")
	}
}
