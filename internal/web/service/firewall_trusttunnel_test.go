package service

import (
	"strings"
	"testing"
)

func TestTrustTunnelFirewallOwnedRulesHidden(t *testing.T) {
	doc := `{"nftables":[{"chain":{"family":"inet","table":"xui_tt_42","name":"xui_trusttunnel_owner_v1"}},{"rule":{"family":"inet","table":"xui_tt_42","chain":"guard_internal","handle":1,"expr":[{"drop":null}]}},{"rule":{"family":"inet","table":"xui_tt_43","chain":"input","handle":2,"expr":[{"drop":null}]}}]}`
	rules, err := nftExternalRules(doc)
	if err != nil || len(rules) != 1 || !strings.Contains(rules[0].Label, "xui_tt_43") {
		t.Fatal(rules, err)
	}
}

func TestTrustTunnelFirewallTranslatedRules(t *testing.T) {
	got := trustTunnelRedirectFirewallRules([]int{18200, 18200, 0, 443, 65536, 18201})
	want := "  ct status dnat udp dport 18200 ct original proto-dst 443 accept\n  ct status dnat udp dport 18201 ct original proto-dst 443 accept\n"
	if got != want {
		t.Fatalf("unexpected firewall rules: %q", got)
	}
}
