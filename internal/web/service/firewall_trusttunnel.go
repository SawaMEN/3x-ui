package service

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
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

func trustTunnelRedirectFirewallRules(publicPort int, ports []int) string {
	if publicPort < 1 || publicPort > 65535 {
		return ""
	}
	var out strings.Builder
	seen := map[int]bool{}
	for _, port := range ports {
		if port < 1 || port > 65535 || port == publicPort || seen[port] {
			continue
		}
		seen[port] = true
		fmt.Fprintf(&out, "  ct status dnat udp dport %d ct original proto-dst %d accept\n", port, publicPort)
	}
	return out.String()
}

func addTrustTunnelRedirectTargets(byKey map[string]FirewallRule, rows []model.Inbound) {
	for i := range rows {
		row := &rows[i]
		udp := trustTunnelSeparateUDPListener(row)
		if !row.Enable || row.NodeID != nil || udp == nil || row.Port < 1 || row.Port > 65535 || row.Port == udp.Port {
			continue
		}
		key := firewallRuleKey(udp.Port, "udp")
		rule, ok := byKey[key]
		if !ok {
			continue
		}
		rule.TrustTunnelRedirectPorts = append(rule.TrustTunnelRedirectPorts, row.Port)
		sort.Ints(rule.TrustTunnelRedirectPorts)
		byKey[key] = rule
	}
}
