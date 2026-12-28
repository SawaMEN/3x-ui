package olcrtc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type measuredNativeFixture struct {
	fakeNativeRoomProcess
	generation string
	port       int
	active     atomic.Bool
}

func (p *measuredNativeFixture) Running() bool { return p.active.Load() }

func (p *measuredNativeFixture) measurementIdentity() (string, int) {
	return p.generation, p.port
}

func (p *measuredNativeFixture) ownsStatsListener() bool { return p.Running() }

func TestNativeObservationAccountsOnlyCurrentProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	doc := testNativeRoomDocument(t)
	key := doc.config.Clients[0].Locations[0].Endpoint.Key
	id, err := nativeStatsKeyID(key)
	if err != nil {
		t.Fatal(err)
	}
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), doc)
	if err != nil {
		t.Fatal(err)
	}
	process := &measuredNativeFixture{generation: "run-1"}
	process.active.Store(true)
	var stopDuringRead atomic.Bool
	var counter atomic.Uint64
	counter.Store(20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := counter.Load()
		if stopDuringRead.Load() {
			process.active.Store(false)
		}
		_, _ = fmt.Fprintf(w, `{"link":"up","keys":{"%s":{"up":%d,"down":0}},"total":{"up":%d,"down":0}}`, id, n, n)
	}))
	defer server.Close()
	process.port = server.Listener.Addr().(*net.TCPAddr).Port
	s := newNativeRoomSupervisor(nil)
	roomKey := nativeRoomKey{clientID: "alice"}
	s.rooms[roomKey] = &nativeRoomEntry{process: process, ready: true}
	rows, err := s.observe(context.Background(), store)
	if err != nil || len(rows) != 1 || !rows[0].StatsAvailable || rows[0].Link != "up" || rows[0].UploadBytes != 20 {
		t.Fatalf("unexpected observation: %+v, %v", rows, err)
	}
	data, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(data), id) || strings.Contains(string(data), key) || strings.Contains(string(data), "run-1") {
		t.Fatal("observation exposes internal measurement identity")
	}
	current, err := store.read()
	if err != nil || current.config.Clients[0].Quota.UsedBytes != 143 {
		t.Fatal("observation did not persist usage")
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	counter.Store(40)
	stopDuringRead.Store(true)
	rows, err = s.observe(context.Background(), store)
	if err != nil || len(rows) != 1 || rows[0].StatsAvailable || rows[0].Running || rows[0].Link != "stopped" {
		t.Fatalf("exited process treated as current: %+v, %v", rows, err)
	}
	after, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("exited process changed usage checkpoint")
	}
}

func TestNativeObservationDistinguishesUnavailableAndStopped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	s := newNativeRoomSupervisor(nil)
	s.rooms[nativeRoomKey{clientID: "alice"}] = &nativeRoomEntry{process: &fakeNativeRoomProcess{running: true}}
	s.rooms[nativeRoomKey{clientID: "bob"}] = &nativeRoomEntry{process: &fakeNativeRoomProcess{}}
	rows, err := s.observe(context.Background(), store)
	if err != nil || len(rows) != 2 || !rows[0].Running || rows[0].Link != "unknown" || rows[0].StatsAvailable ||
		rows[1].Running || rows[1].Link != "stopped" || rows[1].StatsAvailable {
		t.Fatalf("incorrect process health: %+v, %v", rows, err)
	}
}

func TestNativeObservationDoesNotAccountIncompleteStart(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	process := &measuredNativeFixture{generation: "run-1", port: 1}
	process.active.Store(true)
	s := newNativeRoomSupervisor(nil)
	s.rooms[nativeRoomKey{clientID: "alice"}] = &nativeRoomEntry{process: process}
	rows, err := s.observe(context.Background(), store)
	if err != nil || len(rows) != 1 || !rows[0].Running || rows[0].StatsAvailable || rows[0].Link != "unknown" {
		t.Fatalf("incomplete startup treated as ready: %+v, %v", rows, err)
	}
}

func TestNativeSupervisorCheckpointsOwnedRooms(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	doc := testNativeRoomDocument(t)
	id, err := nativeStatsKeyID(doc.config.Clients[0].Locations[0].Endpoint.Key)
	if err != nil {
		t.Fatal(err)
	}
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), doc)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprintf(w, `{"link":"up","keys":{"%s":{"up":20,"down":0}},"total":{"up":20,"down":0}}`, id)
	}))
	defer server.Close()
	process := &measuredNativeFixture{generation: "run-1", port: server.Listener.Addr().(*net.TCPAddr).Port}
	process.active.Store(true)
	s := newNativeRoomSupervisor(nil)
	key := nativeRoomKey{clientID: "alice"}
	s.rooms[key] = &nativeRoomEntry{process: process, ready: true}
	for i := 0; i < 2; i++ {
		current, err := s.checkpointRunningRooms(ctx, store)
		if err != nil || current.config.Clients[0].Quota.UsedBytes != 143 {
			t.Fatal("checkpoint lost or double-counted usage")
		}
	}
	before, err := store.read()
	if err != nil {
		t.Fatal(err)
	}
	process.active.Store(false)
	if _, err := s.checkpointRunningRooms(ctx, store); err == nil {
		t.Fatal("stopped room accepted for accounting")
	}
	process.active.Store(true)
	s.publicationUncertain = true
	if _, err := s.checkpointRunningRooms(ctx, store); err == nil {
		t.Fatal("accounting allowed after uncertain publication")
	}
	after, err := store.read()
	if err != nil || !bytes.Equal(before.source, after.source) || calls.Load() != 2 {
		t.Fatal("rejected checkpoint contacted engine or changed stored data")
	}
}

func TestNativeObservationAndShutdownRespectDurabilityFault(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	doc := testNativeRoomDocument(t)
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), doc)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()
	s := newNativeRoomSupervisor(nil)
	process := &measuredNativeFixture{generation: "run-1", port: server.Listener.Addr().(*net.TCPAddr).Port}
	process.active.Store(true)
	s.rooms[nativeRoomKey{clientID: "alice"}] = &nativeRoomEntry{process: process, ready: true}
	s.publicationUncertain = true
	if _, err := s.observe(ctx, store); !errors.Is(err, errNativePublicationUncertain) {
		t.Fatal("observation allowed after uncertain publication")
	}
	// A non-measuring fixture is sufficient to check that shutdown still
	// stops owned processes when accounting cannot safely proceed.
	owned := &fakeNativeRoomProcess{running: true}
	s.rooms[nativeRoomKey{clientID: "alice"}] = &nativeRoomEntry{process: owned, ready: true}
	service := &nativeConfigurationService{store: store, supervisor: s}
	if err := service.shutdownWithCheckpoint(ctx, time.Second); !errors.Is(err, errNativePublicationUncertain) {
		t.Fatal("shutdown hid the accounting durability fault")
	}
	if owned.Running() || !s.closed || calls.Load() != 0 {
		t.Fatal("shutdown failed to stop owned processes or polled after fault")
	}
	after, err := store.read()
	if err != nil || !bytes.Equal(after.source, doc.source) {
		t.Fatal("faulted observation changed accounting")
	}
	if err := service.shutdownWithCheckpoint(ctx, time.Second); err != nil {
		t.Fatal("shutdown retry failed")
	}
}

func TestNativeShutdownStopsRoomsWhenCheckpointUnavailable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	store, err := openNativeAccountingStore(filepath.Join(t.TempDir(), "private"), testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	s := newNativeRoomSupervisor(nil)
	process := &fakeNativeRoomProcess{running: true}
	s.rooms[nativeRoomKey{clientID: "alice"}] = &nativeRoomEntry{process: process, ready: true}
	service := &nativeConfigurationService{store: store, supervisor: s}
	if err := service.shutdownWithCheckpoint(ctx, time.Second); err == nil {
		t.Fatal("shutdown hid unavailable accounting")
	}
	if process.Running() || !s.closed || len(s.rooms) != 0 {
		t.Fatal("accounting failure prevented shutdown")
	}
}
