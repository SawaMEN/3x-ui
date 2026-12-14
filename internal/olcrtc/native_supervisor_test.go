package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

type fakeNativeRoomProcess struct {
	running  bool
	stopFail bool
}

func (p *fakeNativeRoomProcess) Running() bool { return p.running }

func (p *fakeNativeRoomProcess) Stop(context.Context) error {
	if p.stopFail {
		return errors.New("stop failed")
	}
	p.running = false
	return nil
}

type fakeNativeRoomDriver struct {
	starts  []string
	failFor string
}

func (d *fakeNativeRoomDriver) Start(_ context.Context, plan nativeRoomPlan) (nativeRoomProcess, error) {
	value := string(plan.config)
	d.starts = append(d.starts, value)
	if value == d.failFor {
		return nil, errors.New("private output")
	}
	return &fakeNativeRoomProcess{running: true}, nil
}

func nativeTestPlan(id, config string) nativeRoomPlan {
	return nativeRoomPlan{clientID: id, config: []byte(config)}
}

func TestNativeSupervisorReusesAndReplacesRooms(t *testing.T) {
	driver := &fakeNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	ctx := context.Background()
	a, b := nativeTestPlan("alice", "old"), nativeTestPlan("bob", "unchanged")
	if err := s.reconcile(ctx, []nativeRoomPlan{a, b}); err != nil {
		t.Fatal(err)
	}
	bob := s.rooms[nativeRoomKey{clientID: "bob"}]
	if err := s.reconcile(ctx, []nativeRoomPlan{a, b}); err != nil || len(driver.starts) != 2 {
		t.Fatal("unchanged generation restarted processes")
	}
	a.config = []byte("new")
	if err := s.reconcile(ctx, []nativeRoomPlan{a, b}); err != nil {
		t.Fatal(err)
	}
	if len(driver.starts) != 3 || s.rooms[nativeRoomKey{clientID: "bob"}] != bob {
		t.Fatal("unrelated room was replaced")
	}
	if err := s.reconcile(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if running, stopped := s.processCounts(); running != 0 || stopped != 0 {
		t.Fatal("removed rooms remain tracked")
	}
}

func TestNativeSupervisorRestoresFailedGeneration(t *testing.T) {
	driver := &fakeNativeRoomDriver{failFor: "bad"}
	s := newNativeRoomSupervisor(driver)
	ctx := context.Background()
	old := nativeTestPlan("alice", "old")
	if err := s.reconcile(ctx, []nativeRoomPlan{old}); err != nil {
		t.Fatal(err)
	}
	err := s.reconcile(ctx, []nativeRoomPlan{nativeTestPlan("alice", "new"), nativeTestPlan("bob", "bad")})
	if err == nil || strings.Contains(err.Error(), "private output") {
		t.Fatal("failed generation was not reported safely")
	}
	room := s.rooms[nativeRoomKey{clientID: "alice"}]
	if len(s.rooms) != 1 || room == nil || !room.process.Running() || string(room.plan.config) != "old" {
		t.Fatal("previous generation was not restored")
	}
}

func TestNativeSupervisorDoesNotReplaceProcessThatFailsToStop(t *testing.T) {
	driver := &fakeNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	ctx := context.Background()
	if err := s.reconcile(ctx, []nativeRoomPlan{nativeTestPlan("alice", "old")}); err != nil {
		t.Fatal(err)
	}
	key := nativeRoomKey{clientID: "alice"}
	s.rooms[key].process.(*fakeNativeRoomProcess).stopFail = true
	if err := s.reconcile(ctx, []nativeRoomPlan{nativeTestPlan("alice", "new")}); err == nil {
		t.Fatal("stop failure was ignored")
	}
	if len(driver.starts) != 1 || !s.rooms[key].process.Running() {
		t.Fatal("replacement launched while old process remained")
	}
}

func TestNativeSupervisorRejectsQuotaAndDuplicateBeforeMutation(t *testing.T) {
	driver := &fakeNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	ctx := context.Background()
	a := nativeTestPlan("alice", "old")
	if err := s.reconcile(ctx, []nativeRoomPlan{a}); err != nil {
		t.Fatal(err)
	}
	b := nativeTestPlan("bob", "limited")
	b.quota.TrafficGB = 1
	for _, plans := range [][]nativeRoomPlan{{b}, {a, a}} {
		if err := s.reconcile(ctx, plans); err == nil {
			t.Fatal("unsafe candidate accepted")
		}
	}
	if len(driver.starts) != 1 || len(s.rooms) != 1 {
		t.Fatal("validation mutated running state")
	}
}

func TestNativeExecDriverLocalLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process lifecycle")
	}
	root := t.TempDir()
	engine := nativeStatsHelperScript(t)
	d := nativeExecDriver{engine: engine, root: filepath.Join(root, "runtime")}
	process, err := d.Start(context.Background(), nativeTestPlan("alice", `{"crypto":{"key":"`+strings.Repeat("ab", 32)+`"}}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = process.Stop(context.Background()) })
	entries, err := os.ReadDir(d.root)
	if err != nil || len(entries) != 1 {
		t.Fatal("private runtime directory not created")
	}
	configPath := filepath.Join(d.root, entries[0].Name(), "room.json")
	info, err := os.Stat(configPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("configuration is not private")
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Stats struct {
			Listen string `json:"listen"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	generation, port := process.(*nativeExecProcess).measurementIdentity()
	if generation == "" || port < 1 || port > 65535 ||
		config.Stats.Listen != net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) {
		t.Fatal("native process has no private loopback statistics listener")
	}
	if err := process.Stop(context.Background()); err != nil || process.Running() {
		t.Fatal("owned child did not stop")
	}
	entries, err = os.ReadDir(d.root)
	if err != nil || len(entries) != 0 {
		t.Fatal("temporary room config was not removed")
	}
}

func TestNativeExecDriverRejectsEarlyExit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process lifecycle")
	}
	root := t.TempDir()
	engine := filepath.Join(root, "fixture")
	if err := os.WriteFile(engine, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d := nativeExecDriver{engine: engine, root: filepath.Join(root, "runtime")}
	if process, err := d.Start(context.Background(), nativeTestPlan("alice", `{"crypto":{"key":"`+strings.Repeat("ab", 32)+`"}}`)); err == nil || process != nil {
		t.Fatal("early exit was treated as successful startup")
	}
}

// Shutdown is not an ordinary reconciliation to an empty desired state:
// a failed stop must not cause another process to be restarted.
func TestNativeSupervisorShutdownDoesNotRestartStoppedRooms(t *testing.T) {
	driver := &fakeNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	ctx := context.Background()
	plans := []nativeRoomPlan{
		nativeTestPlan("alice", "first"),
		nativeTestPlan("bob", "second"),
		nativeTestPlan("carol", "third"),
	}
	if err := s.reconcile(ctx, plans); err != nil {
		t.Fatal(err)
	}
	key := nativeRoomKey{clientID: "bob"}
	failed := s.rooms[key].process.(*fakeNativeRoomProcess)
	failed.stopFail = true
	if err := s.shutdown(ctx); err == nil {
		t.Fatal("shutdown ignored a stop failure")
	}
	if len(s.rooms) != 1 || s.rooms[key] == nil || len(driver.starts) != 3 {
		t.Fatal("shutdown restarted a process or failed to clean other rooms")
	}
	if err := s.reconcile(ctx, plans); err == nil || len(driver.starts) != 3 {
		t.Fatal("closed supervisor admitted new rooms")
	}
	failed.stopFail = false
	if err := s.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if running, stopped := s.processCounts(); running != 0 || stopped != 0 {
		t.Fatal("shutdown retry left rooms tracked")
	}
	if err := s.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

type partialNativeRoomDriver struct {
	starts  int
	partial *fakeNativeRoomProcess
}

func (d *partialNativeRoomDriver) Start(context.Context, nativeRoomPlan) (nativeRoomProcess, error) {
	d.starts++
	if d.starts == 1 {
		d.partial = &fakeNativeRoomProcess{running: true, stopFail: true}
		return d.partial, errors.New("incomplete startup")
	}
	return &fakeNativeRoomProcess{running: true}, nil
}

func TestNativeSupervisorDoesNotReuseIncompleteStart(t *testing.T) {
	driver := &partialNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	ctx := context.Background()
	plans := []nativeRoomPlan{nativeTestPlan("alice", "same")}
	key := nativeRoomKey{clientID: "alice"}
	if err := s.reconcile(ctx, plans); err == nil {
		t.Fatal("partial startup reported as successful")
	}
	if room := s.rooms[key]; room == nil || room.ready {
		t.Fatal("partial process lost or marked ready")
	}
	if err := s.reconcile(ctx, plans); err == nil || driver.starts != 1 {
		t.Fatal("partial process reused or duplicated before cleanup")
	}
	driver.partial.stopFail = false
	if err := s.reconcile(ctx, plans); err != nil {
		t.Fatal(err)
	}
	if room := s.rooms[key]; room == nil || !room.ready || driver.starts != 2 || driver.partial.Running() {
		t.Fatal("partial startup was not replaced after cleanup")
	}
	if err := s.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestNativeSupervisorReconcileDocumentPreservesRoomsOnInvalidSnapshot(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	driver := &fakeNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	initial := testNativeRoomDocument(t)
	loc := initial.config.Clients[0].Locations[0]
	valid, err := initial.updateNativeClient("alice", loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileDocument(ctx, valid, root); err != nil {
		t.Fatal(err)
	}
	key := nativeRoomKey{clientID: "alice"}
	previous := s.rooms[key]
	updated, err := valid.addNativeUsage("alice", 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileDocument(ctx, updated, root); err != nil {
		t.Fatal(err)
	}
	if len(driver.starts) != 1 || s.rooms[key] != previous || previous.plan.quota.UsedBytes != 223 {
		t.Fatal("accounting-only update restarted a room or lost metadata")
	}
	for _, raw := range []string{
		`{}`,
		`{"clients":null}`,
		`{"clients":[{"client-id":"alice","locations":[]}]}`,
		`{"clients":[],"locations":[{}]}`,
	} {
		doc, err := parseRoomDocument([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.reconcileDocument(ctx, doc, root); err == nil {
			t.Fatal("incomplete snapshot accepted")
		}
	}
	if err := s.reconcileDocument(ctx, initial, root); err == nil {
		t.Fatal("unsupported limits accepted")
	}
	if len(driver.starts) != 1 || s.rooms[key] != previous || !previous.process.Running() {
		t.Fatal("invalid configuration interrupted a running room")
	}
	empty, err := parseRoomDocument([]byte(`{"clients":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileDocument(ctx, empty, root); err != nil || len(s.rooms) != 0 {
		t.Fatal("explicit empty client list was not applied")
	}
}

func TestNativeSupervisorCommitFailureRestoresPreviousGeneration(t *testing.T) {
	ctx := context.Background()
	driver := &fakeNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	alice, bob := nativeTestPlan("alice", "old"), nativeTestPlan("bob", "unchanged")
	bob.quota.UsedBytes = 10
	if err := s.reconcile(ctx, []nativeRoomPlan{alice, bob}); err != nil {
		t.Fatal(err)
	}
	bobKey := nativeRoomKey{clientID: "bob"}
	previousBob := s.rooms[bobKey]
	alice.config = []byte("new")
	bob.quota.UsedBytes = 20
	commits := 0
	err := s.reconcileWithCommit(ctx, []nativeRoomPlan{alice, bob}, func() error {
		commits++
		return errors.New("private storage path")
	})
	if err == nil || strings.Contains(err.Error(), "private storage path") || commits != 1 {
		t.Fatal("commit failure was not safely reported")
	}
	room := s.rooms[nativeRoomKey{clientID: "alice"}]
	if room == nil || !room.process.Running() || string(room.plan.config) != "old" ||
		s.rooms[bobKey] != previousBob || previousBob.plan.quota.UsedBytes != 10 {
		t.Fatal("failed commit did not restore previous generation and metadata")
	}
	if err := s.reconcileWithCommit(ctx, []nativeRoomPlan{alice, bob}, func() error {
		commits++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if commits != 2 || s.rooms[bobKey] != previousBob || previousBob.plan.quota.UsedBytes != 20 ||
		string(s.rooms[nativeRoomKey{clientID: "alice"}].plan.config) != "new" {
		t.Fatal("successful commit did not retain the new generation")
	}
}

func TestNativeSupervisorDoesNotCommitFailedProcessChange(t *testing.T) {
	ctx := context.Background()
	driver := &fakeNativeRoomDriver{failFor: "bad"}
	s := newNativeRoomSupervisor(driver)
	old := nativeTestPlan("alice", "old")
	if err := s.reconcile(ctx, []nativeRoomPlan{old}); err != nil {
		t.Fatal(err)
	}
	called := false
	err := s.reconcileWithCommit(ctx, []nativeRoomPlan{nativeTestPlan("alice", "bad")}, func() error {
		called = true
		return nil
	})
	if err == nil || called {
		t.Fatal("failed process change reached storage commit")
	}
	room := s.rooms[nativeRoomKey{clientID: "alice"}]
	if room == nil || !room.process.Running() || string(room.plan.config) != "old" {
		t.Fatal("failed process change did not restore previous room")
	}
}

func TestNativeSupervisorUncertainPublicationBlocksFurtherChanges(t *testing.T) {
	ctx := context.Background()
	driver := &fakeNativeRoomDriver{}
	s := newNativeRoomSupervisor(driver)
	alice, bob := nativeTestPlan("alice", "old"), nativeTestPlan("bob", "unchanged")
	if err := s.reconcile(ctx, []nativeRoomPlan{alice, bob}); err != nil {
		t.Fatal(err)
	}
	bobKey := nativeRoomKey{clientID: "bob"}
	previousBob := s.rooms[bobKey]
	alice.config = []byte("new")
	bob.quota.UsedBytes = 20
	err := s.reconcileWithCommit(ctx, []nativeRoomPlan{alice, bob}, func() error {
		return errors.Join(errNativePublicationUncertain, errors.New("private storage path"))
	})
	if !errors.Is(err, errNativePublicationUncertain) || strings.Contains(err.Error(), "private storage path") {
		t.Fatal("uncertain publication was not safely reported")
	}
	key := nativeRoomKey{clientID: "alice"}
	room := s.rooms[key]
	if room == nil || !room.process.Running() || string(room.plan.config) != "new" ||
		s.rooms[bobKey] != previousBob || previousBob.plan.quota.UsedBytes != 20 {
		t.Fatal("visible configuration was rolled back or metadata lost")
	}
	called := false
	err = s.reconcileWithCommit(ctx, nil, func() error {
		called = true
		return nil
	})
	if !errors.Is(err, errNativePublicationUncertain) || called || s.rooms[key] != room || len(driver.starts) != 3 {
		t.Fatal("uncertain supervisor allowed another change")
	}
	if err := s.shutdown(ctx); err != nil || len(s.rooms) != 0 {
		t.Fatal("uncertain publication prevented shutdown")
	}
}
