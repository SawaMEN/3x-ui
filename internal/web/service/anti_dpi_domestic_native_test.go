package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
	"github.com/SawaMEN/3x-ui/v3/internal/xray/geodata"
	xraygeodata "github.com/xtls/xray-core/common/geodata"
	"google.golang.org/protobuf/proto"
)

func domesticTestGeoData(t *testing.T) *geodata.Store {
	t.Helper()
	dir := t.TempDir()
	site, err := proto.Marshal(&xraygeodata.GeoSiteList{Entry: []*xraygeodata.GeoSite{
		{Code: "category-ru", Domain: []*xraygeodata.Domain{{Type: xraygeodata.Domain_Domain, Value: "example.test"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ip, err := proto.Marshal(&xraygeodata.GeoIPList{Entry: []*xraygeodata.GeoIP{
		{Code: "ru", Cidr: []*xraygeodata.CIDR{{Ip: []byte{203, 0, 113, 0}, Prefix: 24}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"geosite.dat": site, "geoip.dat": ip} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return geodata.NewStore(dir)
}

func TestAntiDPIDomesticNativeRules(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Inbounds = []map[string]any{
		{"tag": "vpn-b"}, {"tag": PanelEgressInboundTag}, {"tag": "vpn-a"}, {"tag": "unmanaged"},
	}
	original := map[string]any{"action": "route", "outbound": "direct", "domain": []string{"keep.test"}}
	cfg.Route["rules"] = []map[string]any{original}
	cfg.Route["rule_set"] = []map[string]any{{"tag": "keep"}}
	allowed := map[string]bool{"vpn-a": true, "vpn-b": true, PanelEgressInboundTag: true, "missing": true}
	if err := applyNativeDomesticRules(cfg, allowed, domesticTestGeoData(t)); err != nil {
		t.Fatal(err)
	}
	rules, err := nativeRuleArray(cfg.Route["rules"])
	if err != nil || len(rules) != 4 {
		t.Fatalf("unexpected routes: %v (%v)", rules, err)
	}
	want := []string{"vpn-a", "vpn-b"}
	if rules[0]["action"] != "sniff" || !reflect.DeepEqual(rules[0]["inbound"], want) || !reflect.DeepEqual(rules[3], original) {
		t.Fatalf("scope/order changed: %v", rules)
	}
	for i, name := range []string{domesticNativeDomainSet, domesticNativeIPSet} {
		rule := rules[i+1]
		children, err := nativeRuleArray(rule["rules"])
		if err != nil || len(children) != 2 || rule["action"] != "reject" || rule["mode"] != "and" || !reflect.DeepEqual(children[0]["inbound"], want) || !reflect.DeepEqual(children[1]["rule_set"], []string{name}) {
			t.Fatalf("bad scoped reject: %v (%v)", rule, err)
		}
	}
	sets, err := nativeRuleArray(cfg.Route["rule_set"])
	if err != nil || len(sets) != 3 || sets[0]["tag"] != "keep" {
		t.Fatalf("rule sets changed: %v (%v)", sets, err)
	}
	data, err := json.Marshal(sets[1:])
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"example.test", "xn--p1ai", "203.0.113.0/24", "domain_suffix", "ip_cidr"} {
		if !strings.Contains(string(data), token) {
			t.Fatalf("missing matcher %s in %s", token, data)
		}
	}
	if strings.Contains(string(data), "routingGeo") || cfg.Route["final"] != "direct" {
		t.Fatalf("native materialization/default route incorrect: %s", data)
	}
}

func TestAntiDPIDomesticNativeNoScope(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Inbounds = []map[string]any{{"tag": PanelEgressInboundTag}}
	before, _ := json.Marshal(cfg.Route)
	if err := applyNativeDomesticRules(cfg, map[string]bool{PanelEgressInboundTag: true}, nil); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(cfg.Route)
	if string(before) != string(after) {
		t.Fatal("empty client scope changed routing")
	}
}

func TestAntiDPIDomesticNativeMissingData(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Inbounds = []map[string]any{{"tag": "vpn"}}
	before, _ := json.Marshal(cfg.Route)
	if err := applyNativeDomesticRules(cfg, map[string]bool{"vpn": true}, geodata.NewStore(t.TempDir())); err == nil {
		t.Fatal("missing geodata was accepted")
	}
	after, _ := json.Marshal(cfg.Route)
	if string(before) != string(after) {
		t.Fatal("failed generation mutated routing")
	}
}

func TestAntiDPIDomesticNativeCollision(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Inbounds = []map[string]any{{"tag": "vpn"}}
	cfg.Route["rule_set"] = []map[string]any{{"tag": domesticNativeIPSet}}
	if err := applyNativeDomesticRules(cfg, map[string]bool{"vpn": true}, nil); err == nil {
		t.Fatal("reserved rule-set collision was accepted")
	}
}

func TestAntiDPIDomesticNativeSnapshotDisabled(t *testing.T) {
	cfg := singbox.NewConfig()
	before, _ := json.Marshal(cfg.Route)
	snapshot := &nativeConfigSnapshot{settings: map[string]string{antiDPIDomesticKey: "false"}}
	if err := applyNativeDomesticBlock(cfg, snapshot, nil); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(cfg.Route)
	if string(before) != string(after) {
		t.Fatal("disabled policy changed routing")
	}
}
