package externalvpn

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/coremodel"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/dbtest"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestTrustTunnelCombinedCounterStream(t *testing.T) {
	proc := &running{tag: "tt"}
	for _, tc := range []struct {
		up, down         uint64
		sessions         int
		wantUp, wantDown int64
	}{
		{100, 200, 1, 100, 200},
		{130, 220, 0, 30, 20},
		{130, 220, 0, 0, 0},
		{5, 7, 0, 5, 7},
	} {
		rows := collectTrustTunnelCombinedMetrics(proc, []trustTunnelMetric{
			{Username: "alice", Inbound: tc.up, Outbound: tc.down, Sessions: tc.sessions},
		}, true)
		if len(rows) != 1 || rows[0].Up != tc.wantUp || rows[0].Down != tc.wantDown ||
			rows[0].Active != (tc.sessions > 0) || rows[0].Email != "alice" {
			t.Fatalf("unexpected combined delta: %+v", rows)
		}
	}
	if len(proc.counters) != 1 {
		t.Fatal("combined counters must contain one identity")
	}
	if rows := collectTrustTunnelCombinedMetrics(proc, []trustTunnelMetric{{Username: "alice", Inbound: 5, Outbound: 7}}, false); len(rows) != 0 {
		t.Fatal("idle unchanged counters were emitted")
	}
}

func TestTrustTunnelTransitionCheckpointAndFreshBaseline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
	db := database.GetDB()
	inst := redirectFixture()
	inst.Tag = "tt-migration"
	inst.Settings.Clients = []Client{{Email: "alice", Password: "secret", Enable: true}}
	if err := db.Create(&model.Inbound{Id: inst.ID, Tag: inst.Tag, Enable: true, Protocol: model.TrustTunnel}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&coremodel.ClientTraffic{InboundId: inst.ID, Email: "alice", Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	owner, err := captureTrafficOwner(inst)
	if err != nil {
		t.Fatal(err)
	}
	metrics := func(up, down int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `[{"username":"alice","inbound":%d,"outbound":%d}]`, up, down)
		}))
	}
	tcp, udp := metrics(120, 240), metrics(230, 460)
	defer tcp.Close()
	defer udp.Close()
	old := &running{
		protocol: model.TrustTunnel, instance: inst, accounting: owner, tag: inst.Tag,
		metricsAddr: strings.TrimPrefix(tcp.URL, "http://"), quicMetricsAddr: strings.TrimPrefix(udp.URL, "http://"),
		counters: map[string]trafficCounters{"alice": {up: 100, down: 200}, "\x00quic:alice": {up: 200, down: 400}},
	}
	m := &Manager{}
	if err := m.checkpointTrustTunnelTransitionLocked(old); err != nil {
		t.Fatal(err)
	}
	if old.counters["alice"].up != 120 || old.counters["\x00quic:alice"].up != 230 {
		t.Fatal("old checkpoint not advanced")
	}
	combined := metrics(7, 14)
	defer combined.Close()
	// A replacement process owns a fresh baseline, never old split counters.
	next := &running{
		protocol: model.TrustTunnel, instance: inst, accounting: owner, tag: inst.Tag,
		metricsAddr: strings.TrimPrefix(combined.URL, "http://"), counters: map[string]trafficCounters{},
	}
	rows, err := m.collectProcessTrafficChecked(next)
	if err != nil || len(rows) != 1 || rows[0].Up != 7 || rows[0].Down != 14 || len(next.counters) != 1 {
		t.Fatalf("new epoch wrong: %+v %v", rows, err)
	}
	// A missing secondary sample must not consume the old process baseline.
	previous := map[string]trafficCounters{"alice": {up: 120, down: 240}, "\x00quic:alice": {up: 230, down: 460}}
	udp.Close()
	if err := m.checkpointTrustTunnelTransitionLocked(old); err == nil {
		t.Fatal("unsafe transition accepted after failed final sample")
	}
	if !reflect.DeepEqual(old.counters, previous) {
		t.Fatal("failed transition consumed old counters")
	}
}
