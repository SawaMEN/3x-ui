package service

import (
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestTrustTunnelFirewallOwnedRulesHidden(t *testing.T) {
	doc := `{"nftables":[{"chain":{"family":"inet","table":"xui_tt_42","name":"xui_trusttunnel_owner_v1"}},{"rule":{"family":"inet","table":"xui_tt_42","chain":"guard_internal","handle":1,"expr":[{"drop":null}]}},{"rule":{"family":"inet","table":"xui_tt_43","chain":"input","handle":2,"expr":[{"drop":null}]}}]}`
	rules, err := nftExternalRules(doc)
	if err != nil || len(rules) != 1 || !strings.Contains(rules[0].Label, "xui_tt_43") {
		t.Fatal(rules, err)
	}
}

func TestTrustTunnelFirewallTranslatedRules(t *testing.T) {
	got := trustTunnelRedirectFirewallRules(443, []int{18200, 18200, 0, 443, 65536, 18201})
	want := "  ct status dnat udp dport 18200 ct original proto-dst 443 accept\n  ct status dnat udp dport 18201 ct original proto-dst 443 accept\n"
	if got != want {
		t.Fatalf("unexpected firewall rules: %q", got)
	}
}

func TestTrustTunnelFirewallMultiplePublicPorts(t *testing.T) {
	rules := map[string]FirewallRule{
		"443/udp":  {Port: 443, Protocol: "udp"},
		"2053/udp": {Port: 2053, Protocol: "udp"},
	}
	rows := []model.Inbound{
		{Enable: true, Protocol: model.TrustTunnel, Port: 18200, Settings: `{"trustTunnelQuicBind":"0.0.0.0:443"}`},
		{Enable: true, Protocol: model.TrustTunnel, Port: 18201, Settings: `{"trustTunnelQuicBind":"0.0.0.0:2053"}`},
		{Enable: true, Protocol: model.TrustTunnel, Port: 18202, Settings: `{"trustTunnelQuicBind":"0.0.0.0:8443"}`},
	}
	addTrustTunnelRedirectTargets(rules, rows)
	if len(rules["443/udp"].TrustTunnelRedirectPorts) != 1 || rules["443/udp"].TrustTunnelRedirectPorts[0] != 18200 {
		t.Fatal("wrong 443 target")
	}
	rule := rules["2053/udp"]
	if len(rule.TrustTunnelRedirectPorts) != 1 || rule.TrustTunnelRedirectPorts[0] != 18201 || len(rules) != 2 {
		t.Fatal("wrong custom port target")
	}
	got := trustTunnelRedirectFirewallRules(rule.Port, rule.TrustTunnelRedirectPorts)
	if got != "  ct status dnat udp dport 18201 ct original proto-dst 2053 accept\n" {
		t.Fatalf("unexpected custom rule: %q", got)
	}
}
