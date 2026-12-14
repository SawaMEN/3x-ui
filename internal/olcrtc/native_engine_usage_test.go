package olcrtc

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestNativeEngineUsagePersistsVerifiedCounters(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	doc := testNativeRoomDocument(t)
	key := doc.config.Clients[0].Locations[0].Endpoint.Key
	id, err := nativeStatsKeyID(key)
	if err != nil {
		t.Fatal(err)
	}
	var counter atomic.Uint64
	counter.Store(20)
	var mismatch atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		keyID := id
		if mismatch.Load() {
			keyID = "unrelated"
		}
		n := counter.Load()
		_, _ = fmt.Fprintf(w, `{"link":"up","keys":{"%s":{"up":%d,"down":0}},"total":{"up":%d,"down":0}}`, keyID, n, n)
	}))
	defer server.Close()
	root := filepath.Join(t.TempDir(), "private")
	store, err := openNativeAccountingStore(root, doc)
	if err != nil {
		t.Fatal(err)
	}
	target := nativeEngineTarget{
		clientID: "alice", generation: "run-1", port: server.Listener.Addr().(*net.TCPAddr).Port,
	}
	if _, err := store.collectEngineUsage(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	store, err = openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.collectEngineUsage(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	counter.Store(35)
	if _, err := store.collectEngineUsage(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	current, err := store.read()
	if err != nil || current.config.Clients[0].Quota.UsedBytes != 158 {
		t.Fatalf("incorrect persisted usage: %v", err)
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	mismatch.Store(true)
	if _, err := store.collectEngineUsage(context.Background(), target); err == nil {
		t.Fatal("foreign room counters accepted")
	}
	after, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed collection changed persisted usage")
	}
}

func TestNativeEngineCheckpointBatchIsAtomic(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	doc := testNativeRoomDocument(t)
	bob := doc.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{}
	doc, err := doc.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	id, err := nativeStatsKeyID(bob.Locations[0].Endpoint.Key)
	if err != nil {
		t.Fatal(err)
	}
	var invalid atomic.Bool
	makeServer := func(n uint64, mayFail bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if mayFail && invalid.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `{"link":"up","keys":{"%s":{"up":%d,"down":0}},"total":{"up":%d,"down":0}}`, id, n, n)
		}))
	}
	first, second := makeServer(20, false), makeServer(35, true)
	defer first.Close()
	defer second.Close()
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), doc)
	if err != nil {
		t.Fatal(err)
	}
	owned := func() bool { return true }
	measurements := []nativeOwnedEngineSample{
		{target: nativeEngineTarget{clientID: "alice", generation: "run-1", port: first.Listener.Addr().(*net.TCPAddr).Port}, owns: owned},
		{target: nativeEngineTarget{clientID: "bob", generation: "run-2", port: second.Listener.Addr().(*net.TCPAddr).Port}, owns: owned},
	}
	invalid.Store(true)
	if _, err := store.checkpointEngineBatch(ctx, measurements); err == nil {
		t.Fatal("incomplete measurement batch accepted")
	}
	current, err := store.read()
	if err != nil || !bytes.Equal(current.source, doc.source) {
		t.Fatal("failed batch changed stored data")
	}
	invalid.Store(false)
	for i := 0; i < 2; i++ {
		current, err = store.checkpointEngineBatch(ctx, measurements)
		if err != nil {
			t.Fatal(err)
		}
		if current.config.Clients[0].Quota.UsedBytes != 143 || current.config.Clients[1].Quota.UsedBytes != 35 {
			t.Fatal("batch lost or double-counted usage")
		}
	}
	measurements[1].owns = func() bool { return false }
	if _, err := store.checkpointEngineBatch(ctx, measurements); err == nil {
		t.Fatal("unowned measurement accepted")
	}
	saved, err := store.read()
	if err != nil || !bytes.Equal(saved.source, current.source) {
		t.Fatal("unowned batch changed stored data")
	}
}
