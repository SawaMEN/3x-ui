//go:build linux

package olcrtc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func twoRoomQuotaDocument(t *testing.T, speed int) *roomDocument {
	t.Helper()
	doc := testNativeRoomDocument(t)
	alice := doc.config.Clients[0]
	second := alice.Locations[0]
	second.Endpoint.RoomID = "https://meet.example.org/second"
	alice.Locations = append(alice.Locations, second)
	alice.Quota.SpeedMbps = speed
	doc, err := doc.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	doc, err = doc.createNativeClient(alice)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestNativeInterfaceAdmissionPartitionsSpeedAndSkipsExpiredClients(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	doc := twoRoomQuotaDocument(t, 11)
	plans, err := planNativeInterfaceAdmission(doc, t.TempDir(), now)
	if err != nil || len(plans) != 2 || plans[0].wireSpeedMbps != 6 || plans[1].wireSpeedMbps != 5 {
		t.Fatalf("bad speed partition: %v", err)
	}
	plans, err = planNativeInterfaceAdmission(doc, t.TempDir(), now.AddDate(0, 1, 0))
	if err != nil || len(plans) != 0 {
		t.Fatal("expired client admitted")
	}
	if _, err = planNativeInterfaceAdmission(twoRoomQuotaDocument(t, 1), t.TempDir(), now); err == nil {
		t.Fatal("an unlimited room slipped into a bandwidth-limited client")
	}
	accounted, err := doc.accountNativeUsage([]nativeUsageSample{{ClientID: "alice", Generation: "engine1", Bytes: 5}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = planNativeInterfaceAdmission(accounted, t.TempDir(), now); err == nil {
		t.Fatal("engine payload ledger accepted by wire accounting")
	}
}

func TestNativeInterfaceEnforcementRejectsAggregateSpeedOversubscription(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	service, processes := isolatedQuotaFixture(t, twoRoomQuotaDocument(t, 10))
	a := processes[nativeRoomKey{clientID: "alice", location: 0}]
	b := processes[nativeRoomKey{clientID: "alice", location: 1}]
	a.speed, b.speed = 5, 5
	if err := service.supervisor.enforceInterfaceQuotas(context.Background(), service.store, service.interfaceRoot, now); err != nil {
		t.Fatal(err)
	}
	b.speed = 6
	if err := service.supervisor.enforceInterfaceQuotas(context.Background(), service.store, service.interfaceRoot, now); !errors.Is(err, errNativeInterfaceQuotaUnsafe) || !a.quiesced || !b.quiesced {
		t.Fatal("oversubscribed client did not fail closed")
	}
}

type fakeIsolatedDriver struct {
	t         *testing.T
	sysfs     string
	failAt    int
	processes []*fakeNativeIsolatedProcess
}

func (d *fakeIsolatedDriver) StartIsolated(_ context.Context, plan nativeRoomPlan) (nativeIsolatedRoomProcess, error) {
	i := len(d.processes)
	p := &fakeNativeIsolatedProcess{generation: fmt.Sprintf("start%d", i), name: fmt.Sprintf("fixture%d", i), index: uint64(i + 1), speed: plan.wireSpeedMbps, running: true, owned: true}
	d.processes = append(d.processes, p)
	nativeCounterFixture(d.t, d.sysfs, p.name, fmt.Sprint(p.index), "5", "7")
	if d.failAt == i+1 {
		return p, errors.New("private startup details")
	}
	return p, nil
}

func TestNativeInterfaceInitialAdmissionAndPartialStartCleanup(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	for _, failAt := range []int{0, 2} {
		base := t.TempDir()
		store, err := openNativeAccountingStore(filepath.Join(base, "store"), twoRoomQuotaDocument(t, 10))
		if err != nil {
			t.Fatal(err)
		}
		s := newNativeRoomSupervisor(nil)
		d := &fakeIsolatedDriver{t: t, sysfs: filepath.Join(base, "sysfs"), failAt: failAt}
		err = s.startInterfaceRooms(ctx, store, filepath.Join(base, "runtime"), d.sysfs, d, now)
		if failAt == 0 {
			if err != nil || len(s.rooms) != 2 || s.closed {
				t.Fatalf("valid startup failed: %v", err)
			}
			current, err := store.read()
			if err != nil || current.config.Clients[0].Quota.UsedBytes != 147 {
				t.Fatal("startup traffic not recorded")
			}
			service := &nativeConfigurationService{store: store, supervisor: s, interfaceRoot: d.sysfs}
			if err := service.shutdownWithCheckpoint(ctx, time.Second); err != nil {
				t.Fatal(err)
			}
		} else {
			if err != nil || s.closed || len(s.rooms) != 1 || d.processes[1].owned || d.processes[1].running {
				t.Fatalf("one failed room stopped the entire runtime: %v", err)
			}
			current, err := store.read()
			if err != nil || current.config.Clients[0].Quota.UsedBytes != 147 {
				t.Fatal("failed room final traffic was lost")
			}
			service := &nativeConfigurationService{store: store, supervisor: s, interfaceRoot: d.sysfs}
			if err := service.shutdownWithCheckpoint(ctx, time.Second); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range d.processes {
			if p.owned || p.running {
				t.Fatal("startup/shutdown leaked resources")
			}
		}
	}
}

func TestNativeDisabledClientPreservesQuotaAndSkipsAdmission(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	doc := testNativeRoomDocument(t)
	disabled, err := doc.setNativeClientEnabled("alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePreparedAccounting(doc, disabled); err != nil {
		t.Fatal(err)
	}
	plans, err := planNativeInterfaceAdmission(disabled, t.TempDir(), now)
	if err != nil || len(plans) != 0 || !disabled.config.Clients[0].Disabled {
		t.Fatalf("disabled client admitted: %v", err)
	}
	enabled, err := disabled.setNativeClientEnabled("alice", true)
	if err != nil {
		t.Fatal(err)
	}
	plans, err = planNativeInterfaceAdmission(enabled, t.TempDir(), now)
	if err != nil || len(plans) != 1 || enabled.config.Clients[0].Disabled ||
		enabled.config.Clients[0].Quota != doc.config.Clients[0].Quota {
		t.Fatalf("saved client was not restored: %v", err)
	}
}
