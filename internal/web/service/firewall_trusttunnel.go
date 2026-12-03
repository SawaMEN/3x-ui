package service

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Do not trust a prefix alone: require the actual ownership chain from the
// controller. Foreign tables with similar names stay visible and incompatible.
func trustTunnelOwnedFirewallTables(items []map[string]json.RawMessage) map[string]bool {
	owned := map[string]bool{}
	for _, item := range items {
		var chain struct {
			Family, Table, Name, Hook string
		}
		raw, ok := item["chain"]
		if !ok || json.Unmarshal(raw, &chain) != nil ||
			(chain.Family != "ip" && chain.Family != "inet") ||
			chain.Name != "xui_trusttunnel_owner_v1" || chain.Hook != "" {
			continue
		}
		id, ok := strings.CutPrefix(chain.Table, "xui_tt_")
		n, err := strconv.Atoi(id)
		if ok && err == nil && n > 0 && strconv.Itoa(n) == id {
			owned[chain.Family+"/"+chain.Table] = true
		}
	}
	return owned
}

func trustTunnelRedirectFirewallRules(ports []int) string {
	var out strings.Builder
	seen := map[int]bool{}
	for _, port := range ports {
		if port < 1 || port > 65535 || port == 443 || seen[port] {
			continue
		}
		seen[port] = true
		fmt.Fprintf(&out, "  ct status dnat udp dport %d ct original proto-dst 443 accept\n", port)
	}
	return out.String()
}
