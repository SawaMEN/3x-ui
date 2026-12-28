package olcrtc

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeInterfaceCountersRejectStaleAndInvalidIdentity(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "fixture0")
	if err := os.MkdirAll(filepath.Join(base, "statistics"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(base, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("ifindex", "17\n")
	write("statistics/rx_bytes", "42\n")
	write("statistics/tx_bytes", "58\n")
	counters, err := readNativeInterfaceCounters(root, "fixture0", 17)
	if err != nil {
		t.Fatal(err)
	}
	total, err := counters.total()
	if err != nil || total != 100 || counters.rx != 42 || counters.tx != 58 {
		t.Fatal("incorrect interface counters")
	}
	if _, err := readNativeInterfaceCounters(root, "fixture0", 18); err == nil {
		t.Fatal("wrong interface identity accepted")
	}
	if _, err := readNativeInterfaceCounters(root, "../fixture0", 17); err == nil {
		t.Fatal("invalid interface name accepted")
	}
	write("statistics/tx_bytes", "18446744073709551615\n")
	if _, err := readNativeInterfaceCounters(root, "fixture0", 17); err == nil {
		t.Fatal("overflow accepted")
	}
	write("statistics/tx_bytes", "invalid\n")
	if _, err := readNativeInterfaceCounters(root, "fixture0", 17); err == nil {
		t.Fatal("invalid counter accepted")
	}
}

func TestNativeUsageSourceCannotSilentlyChange(t *testing.T) {
	doc := testNativeRoomDocument(t)
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	wire, err := doc.accountNativeUsageFrom(nativeUsageInterface, []nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if wire.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatal("interface sample not counted")
	}
	reloaded, err := parseRoomDocument(wire.source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reloaded.accountNativeUsage([]nativeUsageSample{sample}); err == nil {
		t.Fatal("engine payload mixed into interface ledger")
	}
	sample.Bytes = 150
	next, err := reloaded.accountNativeUsageFrom(nativeUsageInterface, []nativeUsageSample{sample})
	if err != nil || next.config.Clients[0].Quota.UsedBytes != 273 {
		t.Fatalf("interface delta not counted: %v", err)
	}
	engine, err := doc.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	delete(engine.fields, nativeUsageSourceField)
	raw, err := json.Marshal(engine.fields)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := parseRoomDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.accountNativeUsageFrom(nativeUsageInterface, []nativeUsageSample{sample}); err == nil {
		t.Fatal("old engine checkpoints reinterpreted as interface counters")
	}
	if !bytes.Contains(next.source, []byte(`"interface-wire"`)) {
		t.Fatal("source marker not persisted")
	}
}

func TestNativeWireRateUsesOwnedDirectionalDeltas(t *testing.T) {
	now := time.Now()
	var rate nativeWireRate
	rate.observe(nativeInterfaceCounters{rx: 100, tx: 200}, now)
	if rate.fresh(now) {
		t.Fatal("first sample has no rate baseline")
	}
	rate.observe(nativeInterfaceCounters{rx: 1100, tx: 2200}, now.Add(2*time.Second))
	if !rate.fresh(now.Add(2*time.Second)) || rate.up != 500 || rate.down != 1000 {
		t.Fatalf("unexpected directional wire rate: %+v", rate)
	}
	rate.observe(nativeInterfaceCounters{rx: 1200, tx: 2400}, now.Add(2100*time.Millisecond))
	if rate.up != 500 || rate.down != 1000 {
		t.Fatal("short retirement checkpoint distorted rate")
	}
	if rate.fresh(now.Add(time.Minute)) {
		t.Fatal("stale wire rate remained visible")
	}
	rate.observe(nativeInterfaceCounters{rx: 1, tx: 2}, now.Add(2*time.Minute))
	if rate.fresh(now.Add(2 * time.Minute)) {
		t.Fatal("counter regression was presented as a rate")
	}
}
