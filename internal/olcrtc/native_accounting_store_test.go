package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNativeAccountingStorePersistsAtomicCheckpoint(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	root := filepath.Join(t.TempDir(), "private")
	store, err := openNativeAccountingStore(root, testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	if _, err := store.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store.path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("accounting file permissions are not private")
	}
	reopened, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := reopened.account([]nativeUsageSample{sample})
	if err != nil || replayed.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatalf("durable replay changed usage: %v", err)
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	sample.Bytes = 99
	if _, err := reopened.account([]nativeUsageSample{sample}); err == nil {
		t.Fatal("regressed counter accepted")
	}
	after, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed accounting transaction modified stored state")
	}
}

func TestNativeAccountingStoreRefusesPublicDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := openNativeAccountingStore(root, testNativeRoomDocument(t)); err == nil {
		t.Fatal("public accounting directory accepted")
	}
}

func TestNativeAccountingStoreClientEditPreservesLatestUsage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	root := filepath.Join(t.TempDir(), "private")
	initial := testNativeRoomDocument(t)
	editor, err := openNativeAccountingStore(root, initial)
	if err != nil {
		t.Fatal(err)
	}
	accounting, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	loc := initial.config.Clients[0].Locations[0]
	loc.Name = "Edited"
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	if _, err := accounting.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	updated, err := editor.updateClient(context.Background(), "alice", loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	client := updated.config.Clients[0]
	if client.Quota.UsedBytes != 223 || client.Quota.TrafficGB != 0 || client.Locations[0].Name != "Edited" {
		t.Fatal("client edit lost accounting or settings")
	}
	replayed, err := accounting.account([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if replayed.config.Clients[0].Quota.UsedBytes != 223 || replayed.config.Clients[0].Locations[0].Name != "Edited" {
		t.Fatal("accounting replay lost client edit or counted traffic twice")
	}
	before, err := os.ReadFile(editor.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := editor.updateClient(context.Background(), "missing", loc, nil); err == nil {
		t.Fatal("missing client accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := editor.updateClient(ctx, "alice", loc, nil); err == nil {
		t.Fatal("cancelled edit accepted")
	}
	after, err := os.ReadFile(editor.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed edit changed stored data")
	}
}

func TestNativeAccountingStoreClientLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "private")
	initial := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(root, initial)
	if err != nil {
		t.Fatal(err)
	}
	second, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	bob := initial.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{}
	if _, err := store.createClient(ctx, bob); err != nil {
		t.Fatal(err)
	}
	if _, err := second.createClient(ctx, bob); err == nil {
		t.Fatal("duplicate client accepted")
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	if _, err := second.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	rotated, err := store.rotateClientKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	alice := rotated.config.Clients[0]
	if alice.Quota.UsedBytes != 223 || alice.Locations[0].Endpoint.Key == initial.config.Clients[0].Locations[0].Endpoint.Key {
		t.Fatal("rotation lost usage or retained old key")
	}
	if _, err := second.account([]nativeUsageSample{sample}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.deleteClient(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted.config.Clients) != 1 || deleted.config.Clients[0].ID != "bob" {
		t.Fatal("deletion changed an unrelated client")
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.createClient(ctx, alice); err == nil {
		t.Fatal("client identity with retained usage history reused")
	}
	if _, err := second.account([]nativeUsageSample{sample}); err == nil {
		t.Fatal("deleted client usage accepted")
	}
	if _, err := second.deleteClient(ctx, "alice"); err == nil {
		t.Fatal("missing client deleted")
	}
	after, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed lifecycle operation modified stored state")
	}
	reopened, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := reopened.read()
	if err != nil || !bytes.Equal(saved.fields[nativeUsageField], deleted.fields[nativeUsageField]) {
		t.Fatal("reopening lost retained accounting checkpoints")
	}
}

func TestNativeAccountingStorePanelInput(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "private")
	initial := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(root, initial)
	if err != nil {
		t.Fatal(err)
	}
	defaults := defaultSettings()
	created, err := store.createClientInput(ctx, ClientInput{
		ClientID: "bob",
		RoomID:   "https://meet.example.org/other",
		Quota:    &Quota{TrafficGB: 2, UsedBytes: 999, UsedGB: 999},
	}, defaults)
	if err != nil {
		t.Fatal(err)
	}
	bob := created.config.Clients[1]
	if bob.ID != "bob" || bob.Quota.TrafficGB != 2 || bob.Quota.UsedBytes != 0 ||
		bob.Quota.UsedGB != 0 || len(bob.Locations[0].Endpoint.Key) != 64 ||
		bob.Locations[0].Transport.Type != defaults.Transport {
		t.Fatal("new client did not receive validated defaults or clean accounting")
	}
	if _, err := store.account([]nativeUsageSample{{ClientID: "alice", Generation: "run-1", Bytes: 100}}); err != nil {
		t.Fatal(err)
	}
	updated, err := store.updateClientInput(ctx, "alice", ClientInput{
		Name:  "Edited",
		Quota: &Quota{UsedBytes: 999},
	}, defaults)
	if err != nil {
		t.Fatal(err)
	}
	alice := updated.config.Clients[0]
	if alice.Quota.UsedBytes != 223 || alice.Quota.TrafficGB != 0 ||
		alice.Locations[0].Name != "Edited" ||
		alice.Locations[0].Endpoint != initial.config.Clients[0].Locations[0].Endpoint {
		t.Fatal("partial edit lost saved identity, room or usage")
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.updateClientInput(ctx, "alice", ClientInput{DNS: "invalid"}, defaults); err == nil {
		t.Fatal("invalid editor input accepted")
	}
	if _, err := store.createClientInput(ctx, ClientInput{ClientID: "unresolved", Carrier: "salutejazz"}, defaults); err == nil {
		t.Fatal("unresolved external room accepted")
	}
	after, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("invalid request changed stored state")
	}
}

func TestNativeAccountingStorePreparedDocumentRejectsStaleState(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "private")
	initial := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(root, initial)
	if err != nil {
		t.Fatal(err)
	}
	second, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	loc := initial.config.Clients[0].Locations[0]
	loc.Name = "Edited"
	candidate, err := initial.updateNativeClient("alice", loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	current, err := second.account([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.commitPreparedDocument(ctx, initial, candidate); err == nil {
		t.Fatal("stale candidate accepted")
	}
	saved, err := store.read()
	if err != nil || !bytes.Equal(saved.source, current.source) {
		t.Fatal("stale candidate modified stored state")
	}
	if _, err := store.commitPreparedDocument(ctx, current, current); err == nil {
		t.Fatal("unsupported limits accepted for runtime candidate")
	}
	fresh, err := current.updateNativeClient("alice", loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	committed, err := store.commitPreparedDocument(ctx, current, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if committed.config.Clients[0].Quota.UsedBytes != 223 ||
		committed.config.Clients[0].Locations[0].Name != "Edited" {
		t.Fatal("fresh candidate lost usage or settings")
	}
	replayed, err := second.account([]nativeUsageSample{sample})
	if err != nil || replayed.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatal("prepared commit lost accounting checkpoint")
	}
}

func TestNativeAccountingStorePreparedDocumentPreservesLedger(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	initial := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), initial)
	if err != nil {
		t.Fatal(err)
	}
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	current, err := store.account([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	valid, err := current.updateNativeClient("alice", current.config.Clients[0].Locations[0], &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	changedUsage, err := valid.addNativeUsage("alice", 1)
	if err != nil {
		t.Fatal(err)
	}
	withoutLedger, err := parseRoomDocument([]byte(`{"clients":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []*roomDocument{changedUsage, withoutLedger} {
		if _, err := store.commitPreparedDocument(ctx, current, candidate); err == nil {
			t.Fatal("accounting change accepted as configuration edit")
		}
	}
	saved, err := store.read()
	if err != nil || !bytes.Equal(saved.source, current.source) {
		t.Fatal("rejected candidate changed stored document")
	}
	deleted, err := valid.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.commitPreparedDocument(ctx, current, deleted); err != nil {
		t.Fatal(err)
	}
	client := valid.config.Clients[0]
	client.Quota = Quota{}
	reused, err := deleted.createNativeClient(client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.commitPreparedDocument(ctx, deleted, reused); err == nil {
		t.Fatal("retained accounting identity reused")
	}
}

func TestNativeAccountingPublicationDistinguishesUncertainDurability(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	initial := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), initial)
	if err != nil {
		t.Fatal(err)
	}
	next, err := initial.addNativeUsage("alice", 100)
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("directory sync failed")
	err = store.publishWithDirSync(next, func(string) error { return injected })
	if !errors.Is(err, errNativePublicationUncertain) || !errors.Is(err, injected) {
		t.Fatal("post-publication failure was not classified")
	}
	saved, err := store.read()
	if err != nil || !bytes.Equal(saved.source, next.source) {
		t.Fatal("published document not visible after failed directory sync")
	}
	missing := &nativeAccountingStore{path: filepath.Join(t.TempDir(), "missing", "accounting.json")}
	called := false
	err = missing.publishWithDirSync(next, func(string) error {
		called = true
		return injected
	})
	if err == nil || errors.Is(err, errNativePublicationUncertain) || called {
		t.Fatal("failure before publication classified as uncertain")
	}
	if err := store.publish(next); err != nil {
		t.Fatal(err)
	}
}

func TestValidatePreparedDocumentUsesSerializedSnapshots(t *testing.T) {
	current := testNativeRoomDocument(t)
	loc := current.config.Clients[0].Locations[0]
	next, err := current.updateNativeClient("alice", loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	// Mutating the decoded data must not change the prepared snapshot.
	next.config.Clients[0].Quota.UsedBytes = 9999
	validated, err := validatePreparedDocument(current, next)
	if err != nil {
		t.Fatal(err)
	}
	if validated.config.Clients[0].Quota.UsedBytes != current.config.Clients[0].Quota.UsedBytes {
		t.Fatal("validation trusted modified decoded fields")
	}
	forged, err := next.addNativeUsage("alice", 1)
	if err != nil {
		t.Fatal(err)
	}
	forged.config.Clients[0].Quota.UsedBytes = current.config.Clients[0].Quota.UsedBytes
	if _, err := validatePreparedDocument(current, forged); err == nil {
		t.Fatal("validation accepted altered serialized usage")
	}
	if _, err := validatePreparedDocument(nil, next); err == nil {
		t.Fatal("validation accepted missing source snapshot")
	}
}
