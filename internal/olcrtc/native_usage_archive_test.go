//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeUsageArchivePreservesDeletedIdentityAndCurrentUsage(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	doc := testNativeRoomDocument(t)
	bob := doc.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{}
	doc, err := doc.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	store, err := openNativeAccountingStore(filepath.Join(base, "store"), doc)
	if err != nil {
		t.Fatal(err)
	}
	aliceSample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 75}
	bobSample := nativeUsageSample{ClientID: "bob", Generation: "run-2", Bytes: 10}
	if _, err := store.account([]nativeUsageSample{aliceSample, bobSample}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.deleteClient(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	archived, err := store.archiveDeletedClientCheckpoints(ctx)
	if err != nil {
		t.Fatal(err)
	}
	history, err := archived.archivedNativeCheckpoints()
	if err != nil || len(history) != 1 || history[0].ClientID != "alice" || history[0].Bytes != 75 {
		t.Fatal("deleted client history was not preserved")
	}
	snapshot, err := summarizeNativeQuotas(archived, time.Now())
	if err != nil || snapshot.Capacity.Used != 1 || snapshot.Capacity.ArchivedRecords != 1 ||
		len(snapshot.Clients) != 1 || snapshot.Clients[0].UsedBytes != 10 {
		t.Fatal("archive changed active client usage or capacity")
	}
	retried, err := store.archiveDeletedClientCheckpoints(ctx)
	if err != nil || !bytes.Equal(retried.source, archived.source) {
		t.Fatal("archive retry changed history")
	}
	backup := filepath.Join(base, "backup.json")
	if err := archived.snapshotTo(backup); err != nil {
		t.Fatal(err)
	}
	restored, err := recoverNativeAccounting(ctx, backup, filepath.Join(base, "restored"))
	if err != nil {
		t.Fatal(err)
	}
	alice := testNativeRoomDocument(t).config.Clients[0]
	alice.Quota = Quota{}
	if _, err := restored.createClient(ctx, alice); err == nil {
		t.Fatal("archived client ID was reused")
	}
	if _, err := restored.account([]nativeUsageSample{aliceSample}); err == nil {
		t.Fatal("archived counter was accepted as active")
	}
	if _, err := inspectLegacyMigration(archived, time.Now()); err == nil {
		t.Fatal("archive accepted as a legacy document")
	}
	replay, err := restored.account([]nativeUsageSample{bobSample})
	if err != nil || !bytes.Equal(replay.source, archived.source) {
		t.Fatal("restoration lost active replay protection")
	}
	saved, err := os.ReadFile(backup)
	if err != nil || !bytes.Equal(saved, archived.source) {
		t.Fatal("restoration changed archive backup")
	}
}

func TestNativeUsageArchiveRejectsInvalidHistory(t *testing.T) {
	for _, raw := range []string{
		`{"clients":[],"_3xui_usage_archived_checkpoints":[]}`,
		`{"clients":[],"_3xui_usage_source":"engine-payload","_3xui_usage_archived_checkpoints":null}`,
		`{"clients":[{"client-id":"alice"}],"_3xui_usage_source":"engine-payload","_3xui_usage_archived_checkpoints":[{"clientId":"alice","location":0,"generation":"run-1","bytes":1}]}`,
		`{"clients":[],"_3xui_usage_source":"engine-payload","_3xui_usage_archived_checkpoints":[{"clientId":"alice","location":0,"generation":"run-1","bytes":1}],"_3xui_usage_checkpoints":[{"clientId":"alice","location":0,"generation":"run-2","bytes":2}]}`,
	} {
		doc, err := parseRoomDocument([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := doc.accountNativeUsage(nil); err == nil {
			t.Fatal("invalid archive accepted")
		}
	}
}

func TestNativeUsageArchiveRecoversUncertainPublication(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "store")
	doc := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(root, doc)
	if err != nil {
		t.Fatal(err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 75}
	if _, err := store.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.deleteClient(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := prepareNativeUsageArchive(deleted)
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("directory sync failed")
	err = store.publishWithDirSync(candidate, func(string) error {
		return injected
	})
	if !errors.Is(err, errNativePublicationUncertain) || !errors.Is(err, injected) {
		t.Fatal("archive publication did not report uncertain durability")
	}
	reopened, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.confirmNativePublication(ctx, deleted); err == nil {
		t.Fatal("stale pre-archive snapshot accepted for recovery")
	}
	confirmed, err := reopened.confirmNativePublication(ctx, candidate)
	if err != nil || !bytes.Equal(confirmed.source, candidate.source) {
		t.Fatal("published archive could not be confirmed")
	}
	retried, err := reopened.archiveDeletedClientCheckpoints(ctx)
	if err != nil || !bytes.Equal(retried.source, candidate.source) {
		t.Fatal("retry changed the recovered archive")
	}
	history, err := retried.archivedNativeCheckpoints()
	if err != nil || len(history) != 1 || history[0].Bytes != 75 {
		t.Fatal("recovery lost or duplicated archived usage")
	}
	if _, err := reopened.createClient(ctx, doc.config.Clients[0]); err == nil {
		t.Fatal("recovery lost archived identity protection")
	}
}

func TestNativeArchiveMaintenanceRequiresCompletedRoomCleanup(t *testing.T) {
	ctx := context.Background()
	doc := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "store"), doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.account([]nativeUsageSample{{ClientID: "alice", Generation: "run-1", Bytes: 75}}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.deleteClient(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	supervisor := newNativeRoomSupervisor(nil)
	service := &nativeConfigurationService{store: store, supervisor: supervisor}
	key := nativeRoomKey{clientID: "alice"}
	process := &fakeNativeRoomProcess{running: true}
	supervisor.rooms[key] = &nativeRoomEntry{process: process}
	if _, err := service.archiveRetiredClientHistory(ctx); err == nil {
		t.Fatal("archive accepted a deleted client with an owned process")
	}
	process.running = false
	if _, err := service.archiveRetiredClientHistory(ctx); err == nil {
		t.Fatal("archive accepted a retained stopped room")
	}
	delete(supervisor.rooms, key)
	supervisor.publicationUncertain = true
	if _, err := service.archiveRetiredClientHistory(ctx); !errors.Is(err, errNativePublicationUncertain) {
		t.Fatal("archive accepted uncertain publication state")
	}
	supervisor.publicationUncertain = false
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := service.archiveRetiredClientHistory(cancelled); err == nil {
		t.Fatal("cancelled archive operation succeeded")
	}
	current, err := store.read()
	if err != nil || !bytes.Equal(current.source, deleted.source) {
		t.Fatal("rejected archive operation modified history")
	}
	archived, err := service.archiveRetiredClientHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	history, err := archived.archivedNativeCheckpoints()
	if err != nil || len(history) != 1 || history[0].Bytes != 75 {
		t.Fatal("completed room cleanup did not permit archive")
	}
	before, err := os.Stat(store.path)
	if err != nil {
		t.Fatal(err)
	}
	retried, err := service.archiveRetiredClientHistory(ctx)
	if err != nil || !bytes.Equal(retried.source, archived.source) {
		t.Fatal("idle archive maintenance modified history")
	}
	after, err := os.Stat(store.path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("idle archive maintenance replaced the file")
	}
	supervisor.closed = true
	if _, err := service.archiveRetiredClientHistory(ctx); err == nil {
		t.Fatal("archive maintenance accepted a closed supervisor")
	}
}
