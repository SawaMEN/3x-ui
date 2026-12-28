package service

import (
	"strings"
	"testing"
)

func TestAntiDPIPorts(t *testing.T) {
	rules := []FirewallRule{
		{Port: 443, Protocol: "tcp", Source: "inbound"},
		{Port: 8443, Protocol: "tcp", Source: "inbound"},
		{Port: 8443, Protocol: "tcp", Source: "panel"},
		{Port: 9000, Protocol: "tcp", Source: "inbound"},
		{PortRange: "8999-9001", Protocol: "tcp", Source: "manual"},
		{Port: 53, Protocol: "udp", Source: "inbound"},
	}
	got := antiDPIPorts(rules)
	if len(got) != 1 || got[0] != 443 {
		t.Fatalf("unexpected ports: %v", got)
	}
}

func TestAntiDPINFTState(t *testing.T) {
	hash := strings.Repeat("a", 64)
	raw := `{"nftables":[{"table":{"family":"inet","name":"xui_antidpi"}},{"set":{"family":"inet","table":"xui_antidpi","name":"networks4","type":"ipv4_addr"}},{"chain":{"family":"inet","table":"xui_antidpi","name":"input","hook":"input","prio":90,"policy":"accept"}},{"rule":{"family":"inet","table":"xui_antidpi","chain":"input","comment":"3x-ui-antidpi:` + hash + `:filter","expr":[{"counter":{"packets":7,"bytes":280}},{"drop":null}]}}]}`
	state, err := parseAntiDPINFTState(raw)
	if err != nil || state.Actual != "filter" || state.Packets != 7 || state.Bytes != 280 || state.hash != hash {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	for _, bad := range []string{strings.Replace(raw, "3x-ui-antidpi:", "foreign:", 1), strings.Replace(raw, ",{\"drop\":null}", "", 1), strings.Replace(raw, "\"accept\"", "\"drop\"", 1), strings.Replace(raw, "\"networks4\"", "\"foreign_set\"", 1)} {
		if _, err := parseAntiDPINFTState(bad); err == nil {
			t.Fatal("accepted foreign or inconsistent state")
		}
	}
}

func TestAntiDPINFTGeoCounters(t *testing.T) {
	hash := strings.Repeat("a", 64)
	raw := `{"nftables":[{"table":{"family":"inet","name":"xui_antidpi"}},{"set":{"family":"inet","table":"xui_antidpi","name":"networks4","type":"ipv4_addr"}},{"set":{"family":"inet","table":"xui_antidpi","name":"geo4","type":"ipv4_addr"}},{"chain":{"family":"inet","table":"xui_antidpi","name":"input","hook":"input","prio":90,"policy":"accept"}},{"rule":{"family":"inet","table":"xui_antidpi","chain":"input","comment":"3x-ui-antidpi:` + hash + `:filter","expr":[{"counter":{"packets":7,"bytes":280}},{"drop":null}]}},{"rule":{"family":"inet","table":"xui_antidpi","chain":"input","comment":"3x-ui-antidpi:` + hash + `:filter:geo","expr":[{"counter":{"packets":3,"bytes":180}},{"drop":null}]}}]}`
	state, err := parseAntiDPINFTState(raw)
	if err != nil || state.Packets != 7 || state.Bytes != 280 || !state.GeoActive || state.GeoPackets != 3 || state.GeoBytes != 180 {
		t.Fatalf("state=%+v error=%v", state, err)
	}
	for _, bad := range []string{
		strings.Replace(raw, "geo4", "foreign", 1),
		strings.Replace(raw, ":filter:geo", ":observe:geo", 1),
		strings.Replace(raw, ":filter:geo", ":filter", 1),
	} {
		if state, err := parseAntiDPINFTState(bad); err == nil || state.Actual != "unknown" || state.GeoActive || state.Packets != 0 {
			t.Fatalf("accepted or reported partial GeoIP generation: %+v, %v", state, err)
		}
	}
}
