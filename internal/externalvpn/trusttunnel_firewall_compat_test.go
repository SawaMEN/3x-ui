package externalvpn

import "testing"

func TestTrustTunnelOfficialFirewallCompatibility(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`{"nftables":[]}`, true},
		{`{"nftables":[{"chain":{"family":"inet","table":"xui_firewall","name":"input","hook":"input","policy":"drop","prio":100}}]}`, true},
		{`{"nftables":[{"chain":{"family":"inet","table":"firewalld","name":"filter_INPUT","hook":"input","policy":"accept","prio":10}}]}`, false},
		{`{"nftables":[{"chain":{"family":"ip","table":"filter","name":"INPUT","hook":"input","policy":"drop","prio":0}}]}`, false},
		{`{"nftables":[{"chain":{"family":"ip","table":"xui_tt_42","name":"guard_internal","hook":"input","policy":"accept","prio":-10}}]}`, false},
		{`{"nftables":[{"chain":{"family":"ip","table":"xui_tt_42","name":"xui_trusttunnel_owner_v1"}},{"chain":{"family":"ip","table":"xui_tt_42","name":"guard_internal","hook":"input","policy":"accept","prio":-10}}]}`, true},
	} {
		if err := trustTunnelFirewallCompatible([]byte(tc.raw)); (err == nil) != tc.ok {
			t.Fatalf("policy %s: %v", tc.raw, err)
		}
	}
}
