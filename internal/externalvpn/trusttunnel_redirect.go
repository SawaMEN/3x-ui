package externalvpn

import (
	"fmt"
	"net"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

// trustTunnelRedirectPlan describes the official, single-process replacement
// for the patched split endpoint. This is a pure planner: no rules are applied
// until the lifecycle integration has reserved ports and verified ownership.
type trustTunnelRedirectPlan struct {
	Instance     Instance
	Table        string
	Family       string
	PublicBind   string
	InternalBind string
}

// Use a wildcard internal bind because nft redirect targets a local interface.
// IPv6 uses an inet guard to protect both families of the dual-stack socket.
func planTrustTunnelRedirect(inst Instance) (trustTunnelRedirectPlan, error) {
	if inst.ID <= 0 || inst.Protocol != model.TrustTunnel ||
		inst.TrustTunnelQUICBind == "" || inst.Settings.TrustTunnelTCPOnly {
		return trustTunnelRedirectPlan{}, fmt.Errorf("redirect requires a saved combined TrustTunnel migration")
	}
	if err := inst.Validate(); err != nil {
		return trustTunnelRedirectPlan{}, err
	}
	original, err := trustTunnelOriginalInstance(inst)
	if err != nil {
		return trustTunnelRedirectPlan{}, err
	}
	ip := net.ParseIP(original.Listen)
	if ip == nil || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		original.Port < 1 || original.Port > 65535 {
		return trustTunnelRedirectPlan{}, fmt.Errorf("unsupported public TrustTunnel redirect address or port")
	}
	// The panel stores a loopback TCP bind for HAProxy and a public QUIC
	// reservation. Only the generated runtime uses a wildcard combined bind.
	runtime := inst
	runtime.Listen = "0.0.0.0"
	family := "ip"
	if ip.To4() == nil {
		runtime.Listen = "::"
		family = "inet"
	}
	runtime.TrustTunnelQUICBind = ""
	runtime.Settings.TrustTunnelQUICBind = ""
	return trustTunnelRedirectPlan{
		Instance: runtime, Table: fmt.Sprintf("xui_tt_%d", inst.ID), Family: family,
		PublicBind: original.Bind(), InternalBind: runtime.Bind(),
	}, nil
}

// Rules are rendered from a validated Instance, never from untrusted shell
// strings. They must be installed as one nft batch in an owned table. Do not
// flush any other table or accept traffic on behalf of the operator's firewall.
// Existing firewall chains may still reject redirected traffic.
func renderTrustTunnelRedirectRules(inst Instance) (string, error) {
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		return "", err
	}
	host, publicPort, err := net.SplitHostPort(plan.PublicBind)
	if err != nil {
		return "", err
	}
	ip := net.ParseIP(host)
	addressMatch, originalMatch := "", ""
	if ip.IsUnspecified() && ip.To4() == nil {
		// The IPv6 wildcard was reserved as IPv6 by the saved DB record.
		// Do not capture another inbound's public IPv4 UDP port.
		addressMatch = "meta nfproto ipv6 "
		originalMatch = "meta nfproto ipv6 "
	} else if !ip.IsUnspecified() {
		addressFamily := "ip"
		if ip.To4() == nil {
			addressFamily = "ip6"
		}
		addressMatch = addressFamily + " daddr " + ip.String() + " "
		originalMatch = "ct original " + addressFamily + " daddr " + ip.String() + " "
	}
	port := plan.Instance.Port
	var rules strings.Builder
	fmt.Fprintf(&rules, "add table %s %s\n", plan.Family, plan.Table)
	fmt.Fprintf(&rules, "add chain %s %s xui_trusttunnel_owner_v1\n", plan.Family, plan.Table)
	fmt.Fprintf(&rules, "add chain %s %s redirect_udp { type nat hook prerouting priority dstnat; policy accept; }\n", plan.Family, plan.Table)
	// Never redirect transit traffic or traffic addressed to another local IP
	// when the operator selected one explicit public bind.
	fmt.Fprintf(&rules, "add rule %s %s redirect_udp iifname != \"lo\" fib daddr type local %sudp dport %s redirect to :%d\n", plan.Family, plan.Table, addressMatch, publicPort, port)
	fmt.Fprintf(&rules, "add chain %s %s guard_internal { type filter hook input priority -10; policy accept; }\n", plan.Family, plan.Table)
	// Drop non-loopback direct TCP. Allow UDP only when conntrack confirms
	// destination NAT from the reserved public port; all other remote access
	// to the internal port is dropped. A return does not override other chains.
	fmt.Fprintf(&rules, "add rule %s %s guard_internal iifname != \"lo\" tcp dport %d drop\n", plan.Family, plan.Table, port)
	fmt.Fprintf(&rules, "add rule %s %s guard_internal iifname != \"lo\" udp dport %d ct status dnat ct original proto-dst %s %sreturn\n", plan.Family, plan.Table, port, publicPort, originalMatch)
	fmt.Fprintf(&rules, "add rule %s %s guard_internal iifname != \"lo\" udp dport %d drop\n", plan.Family, plan.Table, port)
	return rules.String(), nil
}
