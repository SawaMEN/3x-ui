package externalvpn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Redirect changes the port observed by input hooks. Only known compatible
// policies are admitted automatically. Never rewrite a foreign firewall.
func trustTunnelFirewallCompatible(raw []byte) error {
	var doc struct{ Nftables []map[string]json.RawMessage }
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Nftables == nil {
		return fmt.Errorf("invalid nftables policy inventory: %w", err)
	}
	type chain struct {
		Family, Table, Name, Hook, Policy string
		Prio                              int
	}
	var chains []chain
	owners := map[string]bool{}
	for _, entry := range doc.Nftables {
		data, ok := entry["chain"]
		if !ok {
			continue
		}
		var c chain
		if err := json.Unmarshal(data, &c); err != nil {
			return err
		}
		chains = append(chains, c)
		id, ok := strings.CutPrefix(c.Table, "xui_tt_")
		n, err := strconv.Atoi(id)
		if ok && err == nil && n > 0 && strconv.Itoa(n) == id &&
			(c.Family == "ip" || c.Family == "inet") &&
			c.Name == trustTunnelOwnerChain && c.Hook == "" {
			owners[c.Family+"/"+c.Table] = true
		}
	}
	for _, c := range chains {
		if c.Hook != "input" {
			continue
		}
		if c.Family == "inet" && c.Table == "xui_firewall" && c.Name == "input" && c.Prio == 100 && c.Policy == "drop" {
			continue
		}
		if owners[c.Family+"/"+c.Table] && c.Name == "guard_internal" && c.Prio == -10 && c.Policy == "accept" {
			continue
		}
		return fmt.Errorf("TrustTunnel shared ingress requires a compatible firewall; unverified input hook %s/%s/%s (existing installation preserved)", c.Family, c.Table, c.Name)
	}
	return nil
}

func checkTrustTunnelRedirectFirewall(ctx context.Context) error {
	raw, err := newTrustTunnelNFT().command(ctx, "", "-j", "-t", "list", "ruleset")
	if err != nil {
		return fmt.Errorf("TrustTunnel requires usable nftables: %w", err)
	}
	if err := trustTunnelFirewallCompatible(raw); err != nil {
		return err
	}
	// Legacy iptables hooks are not represented in nft's inventory.
	for _, path := range []string{"/proc/net/ip_tables_names", "/proc/net/ip6_tables_names"} {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		for _, name := range strings.Fields(string(data)) {
			if name == "filter" {
				return errors.New("TrustTunnel shared ingress is not yet verified with legacy iptables filter policy")
			}
		}
	}
	return nil
}
