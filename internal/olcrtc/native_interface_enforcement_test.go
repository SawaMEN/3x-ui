//go:build linux

package olcrtc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeNativeIsolatedProcess struct {
	generation, name   string
	index              uint64
	running, owned     bool
	quiesced, stopFail bool
	quiesceFail        bool
	speed              int
	onQuiesce          func()
	onOwn              func()
	onStop             func()
}

func (p *fakeNativeIsolatedProcess) Running() bool { return p.running }
func (p *fakeNativeIsolatedProcess) Stop(context.Context) error {
	if p.onStop != nil {
		p.onStop()
	}
	p.running = false
	if p.stopFail {
		return errors.New("interface cleanup failed")
	}
	p.owned = false
	return nil
}

func (p *fakeNativeIsolatedProcess) quotaInterface() (string, string, uint64) {
	return p.generation, p.name, p.index
}

func (p *fakeNativeIsolatedProcess) ownsQuotaInterface() bool {
	if p.onOwn != nil {
		p.onOwn()
	}
	return p.owned
}
func (p *fakeNativeIsolatedProcess) enforcedRoomSpeedMbps() int { return p.speed }
func (p *fakeNativeIsolatedProcess) quiesceQuotaInterface(context.Context) error {
	if p.quiesceFail {
		return errors.New("quiesce failed")
	}
	if p.onQuiesce != nil {
		p.onQuiesce()
	}
	p.quiesced = true
	return nil
}

func isolatedQuotaFixture(t *testing.T, doc *roomDocument) (*nativeConfigurationService, map[nativeRoomKey]*fakeNativeIsolatedProcess) {
	t.Helper()
	base := t.TempDir()
	store, err := openNativeAccountingStore(filepath.Join(base, "store"), doc)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "runtime")
	plans, err := planNativeRooms(doc, root)
	if err != nil {
		t.Fatal(err)
	}
	supervisor := newNativeRoomSupervisor(nil)
	processes := make(map[nativeRoomKey]*fakeNativeIsolatedProcess)
	sysfs := filepath.Join(base, "sysfs")
	for i, plan := range plans {
		key := nativeRoomKey{clientID: plan.clientID, location: plan.location}
		p := &fakeNativeIsolatedProcess{
			generation: fmt.Sprintf("generation-%d", i), name: fmt.Sprintf("fixture%d", i),
			index: uint64(17 + i), running: true, owned: true,
		}
		nativeCounterFixture(t, sysfs, p.name, fmt.Sprint(p.index), "0", "0")
		processes[key] = p
		supervisor.rooms[key] = &nativeRoomEntry{plan: plan, process: p, ready: true}
	}
	return &nativeConfigurationService{store: store, supervisor: supervisor, root: root, interfaceRoot: sysfs}, processes
}

func setIsolatedCounter(t *testing.T, service *nativeConfigurationService, process *fakeNativeIsolatedProcess, value uint64) {
	t.Helper()
	nativeCounterFixture(t, service.interfaceRoot, process.name, fmt.Sprint(process.index), fmt.Sprint(value), "0")
}

func TestNativeInterfaceEnforcementAggregatesRoomsAndCheckpointsBeforeStop(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	doc := testNativeRoomDocument(t)
	alice := doc.config.Clients[0]
	second := alice.Locations[0]
	second.Endpoint.RoomID = "https://meet.example.org/second"
	alice.Locations = append(alice.Locations, second)
	bob := Client{ID: "bob", Locations: []Location{second}}
	bob.Locations[0].Endpoint.RoomID = "https://meet.example.org/bob"
	// Construct a second location and an independent unlimited client.
	var err error
	doc, err = doc.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	doc, err = doc.createNativeClient(alice)
	if err != nil {
		t.Fatal(err)
	}
	doc, err = doc.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	service, processes := isolatedQuotaFixture(t, doc)
	a := processes[nativeRoomKey{clientID: "alice", location: 0}]
	b := processes[nativeRoomKey{clientID: "alice", location: 1}]
	other := processes[nativeRoomKey{clientID: "bob"}]
	setIsolatedCounter(t, service, a, 2*nativeBytesPerGiB)
	setIsolatedCounter(t, service, b, 2*nativeBytesPerGiB)
	setIsolatedCounter(t, service, other, 30)
	// Simulate packets accounted between the initial read and actual freeze.
	a.onQuiesce = func() { setIsolatedCounter(t, service, a, 2*nativeBytesPerGiB+11) }
	b.onQuiesce = func() { setIsolatedCounter(t, service, b, 2*nativeBytesPerGiB+7) }
	for _, p := range []*fakeNativeIsolatedProcess{a, b} {
		p.onStop = func() {
			latest, err := service.store.read()
			if err != nil {
				t.Fatal(err)
			}
			if !a.quiesced || !b.quiesced || latest.config.Clients[0].Quota.UsedBytes != 4*nativeBytesPerGiB+141 {
				t.Fatal("interface destroyed before the aggregate final checkpoint")
			}
		}
	}
	if err := service.supervisor.enforceInterfaceQuotas(ctx, service.store, service.interfaceRoot, now); err != nil {
		t.Fatal(err)
	}
	if a.running || b.running || !other.running || other.quiesced || len(service.supervisor.rooms) != 1 {
		t.Fatal("traffic cutoff did not retire exactly all rooms of the exhausted client")
	}
	if err := service.supervisor.enforceInterfaceQuotas(ctx, service.store, service.interfaceRoot, now); err != nil {
		t.Fatal(err)
	}
	saved, err := service.store.read()
	if err != nil || saved.config.Clients[0].Quota.UsedBytes != 4*nativeBytesPerGiB+141 || saved.config.Clients[1].Quota.UsedBytes != 30 {
		t.Fatal("repeat collection lost or duplicated counters")
	}
}

func TestNativeInterfaceEnforcementExpiresClientAndRetiresExitedRoom(t *testing.T) {
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	p := processes[nativeRoomKey{clientID: "alice"}]
	p.running = false // Engine exit must not discard the still-owned interface.
	setIsolatedCounter(t, service, p, 60)
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	if err := service.supervisor.enforceInterfaceQuotas(context.Background(), service.store, service.interfaceRoot, now); err != nil {
		t.Fatal(err)
	}
	if !p.quiesced || p.owned || len(service.supervisor.rooms) != 0 {
		t.Fatal("expired/exited room resources not retired")
	}
	saved, err := service.store.read()
	if err != nil || saved.config.Clients[0].Quota.UsedBytes != 183 {
		t.Fatal("last counters were lost")
	}
}

func TestNativeInterfaceEnforcementFailsClosedOnUnverifiedCounter(t *testing.T) {
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	p := processes[nativeRoomKey{clientID: "alice"}]
	// An interface index change makes the sample untrustworthy.
	nativeCounterFixture(t, service.interfaceRoot, p.name, "999", "20", "30")
	err := service.supervisor.enforceInterfaceQuotas(context.Background(), service.store, service.interfaceRoot, time.Now())
	if !errors.Is(err, errNativeInterfaceQuotaUnsafe) || !service.supervisor.closed || !p.quiesced {
		t.Fatal("accounting failure left admission open")
	}
	saved, err := service.store.read()
	if err != nil || saved.config.Clients[0].Quota.UsedBytes != 123 {
		t.Fatal("an unsafe measurement was persisted")
	}
	if err := service.supervisor.reconcile(context.Background(), nil); err == nil {
		t.Fatal("closed supervisor accepted reconciliation")
	}
}

func TestNativeInterfaceEnforcementRejectsUnverifiedSpeedAndRetainsFailedCleanup(t *testing.T) {
	doc := testNativeRoomDocument(t)
	q := doc.config.Clients[0].Quota
	q.SpeedMbps = 10
	doc, err := doc.updateNativeClient("alice", doc.config.Clients[0].Locations[0], &q)
	if err != nil {
		t.Fatal(err)
	}
	service, processes := isolatedQuotaFixture(t, doc)
	p := processes[nativeRoomKey{clientID: "alice"}]
	p.quiesceFail = true
	p.stopFail = true
	err = service.supervisor.enforceInterfaceQuotas(context.Background(), service.store, service.interfaceRoot, time.Now())
	if !errors.Is(err, errNativeInterfaceQuotaUnsafe) || p.running || len(service.supervisor.rooms) != 1 {
		t.Fatal("unverified speed limit bypassed, or failed cleanup was forgotten")
	}
	p.stopFail = false
	if err := service.supervisor.shutdown(context.Background()); err != nil || len(service.supervisor.rooms) != 0 {
		t.Fatal("failed resource cleanup could not be retried")
	}
}

func TestNativeInterfaceLifecycleFinalCheckpointOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	p := processes[nativeRoomKey{clientID: "alice"}]
	// Do not rely on the current wall clock: remove expiry for this test.
	loc := testNativeRoomDocument(t).config.Clients[0].Locations[0]
	if _, err := service.store.updateClient(ctx, "alice", loc, &Quota{TrafficGB: 4}); err != nil {
		t.Fatal(err)
	}
	setIsolatedCounter(t, service, p, 90)
	p.onQuiesce = func() { setIsolatedCounter(t, service, p, 101) }
	calls := 0
	err := service.runLifecycle(ctx, time.Second, time.Second, 5*time.Second, func(cycle nativeAccountingCycle) {
		calls++
		if !cycle.Available {
			t.Fatal("interface accounting cycle failed")
		}
		cancel()
	})
	if err != nil || calls != 1 || p.running || p.owned || !p.quiesced {
		t.Fatalf("wrong lifecycle shutdown: %v", err)
	}
	current, err := service.store.read()
	if err != nil || current.config.Clients[0].Quota.UsedBytes != 224 {
		t.Fatal("shutdown omitted stable final counters")
	}
	if _, err := os.Stat(service.store.path); err != nil {
		t.Fatal(err)
	}
}

func TestNativeInterfaceExpiredCycleDoesNotCloseAdmission(t *testing.T) {
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := service.supervisor.enforceInterfaceQuotas(ctx, service.store, service.interfaceRoot, time.Now())
	if !errors.Is(err, context.Canceled) || service.supervisor.closed || !processes[nativeRoomKey{clientID: "alice"}].running {
		t.Fatalf("cancelled cycle caused a runtime failure: %v", err)
	}
}

func TestNativeInterfaceCleanupRetryDoesNotResampleRetiredCounters(t *testing.T) {
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	p := processes[nativeRoomKey{clientID: "alice"}]
	setIsolatedCounter(t, service, p, 100)
	p.stopFail = true
	err := service.shutdownWithCheckpoint(context.Background(), time.Second)
	if !errors.Is(err, errNativeResourceRetirement) || errors.Is(err, errNativeFinalAccounting) {
		t.Fatalf("cleanup failure confused with accounting loss: %v", err)
	}
	// Real cleanup can delete the veth before a later step fails.
	p.owned = false
	p.stopFail = false
	if err := service.shutdownWithCheckpoint(context.Background(), time.Second); err != nil {
		t.Fatalf("cleanup retry tried to sample a removed veth: %v", err)
	}
	doc, err := service.store.read()
	if err != nil || doc.config.Clients[0].Quota.UsedBytes != 223 || len(service.supervisor.rooms) != 0 {
		t.Fatal("final usage lost or counted twice")
	}
}

func TestNativeFinalCheckpointRetriesTransientCounterFailure(t *testing.T) {
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	p := processes[nativeRoomKey{clientID: "alice"}]
	nativeCounterFixture(t, service.interfaceRoot, p.name, "999", "0", "0")
	checks, stops := 0, 0
	p.onOwn = func() {
		checks++
		// First collection fails its index check. The next ownership
		// validation sees the restored counter before the interface is retired.
		if checks == 4 {
			setIsolatedCounter(t, service, p, 100)
		}
	}
	p.onStop = func() { stops++ }
	if err := service.shutdownWithCheckpoint(context.Background(), time.Second); err != nil {
		t.Fatalf("transient read error blocked restart: %v", err)
	}
	saved, err := service.store.read()
	if err != nil || saved.config.Clients[0].Quota.UsedBytes != 223 || stops != 1 || len(service.supervisor.rooms) != 0 {
		t.Fatal("retry lost or duplicated usage or failed to retire resources")
	}
}

func TestNativeFinalCheckpointPersistentFailureStillBlocks(t *testing.T) {
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	p := processes[nativeRoomKey{clientID: "alice"}]
	nativeCounterFixture(t, service.interfaceRoot, p.name, "999", "0", "0")
	err := service.shutdownWithCheckpoint(context.Background(), time.Second)
	if !errors.Is(err, errNativeFinalAccounting) || p.running {
		t.Fatalf("unverified counters must prevent restart and stop engine: %v", err)
	}
	saved, err := service.store.read()
	if err != nil || saved.config.Clients[0].Quota.UsedBytes != 123 {
		t.Fatal("unverified counter was persisted")
	}
}

func TestNativeAccountedCleanupRetryDoesNotRequireStore(t *testing.T) {
	service, processes := isolatedQuotaFixture(t, testNativeRoomDocument(t))
	p := processes[nativeRoomKey{clientID: "alice"}]
	p.stopFail = true
	setIsolatedCounter(t, service, p, 100)
	if err := service.shutdownWithCheckpoint(context.Background(), time.Second); !errors.Is(err, errNativeResourceRetirement) || errors.Is(err, errNativeFinalAccounting) {
		t.Fatalf("incorrect initial retirement status: %v", err)
	}
	// The ledger was already durable before cleanup failed. A temporary
	// storage outage during resource cleanup must not imply lost accounting.
	if err := os.Rename(service.store.path, service.store.path+".offline"); err != nil {
		t.Fatal(err)
	}
	p.stopFail = false
	p.owned = false
	if err := service.shutdownWithCheckpoint(context.Background(), time.Second); err != nil {
		t.Fatalf("already accounted cleanup falsely reported accounting loss: %v", err)
	}
}
