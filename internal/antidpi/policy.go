package antidpi

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

const MaxPolicyEntries = 4096

// Policy only changes the Anti-DPI RST matching scope. It never grants
// access through the host firewall or blocks other kinds of traffic.
type Policy struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
	Ports []int    `json:"ports"`
}

func normalizePolicyNetworks(values []string) ([]string, error) {
	return normalizeNetworks(values, MaxPolicyEntries)
}

func normalizeNetworks(values []string, limit int) ([]string, error) {
	if len(values) > limit {
		return nil, fmt.Errorf("too many policy networks")
	}
	result := make([]string, 0, len(values))
	for i, value := range values {
		value = strings.TrimSpace(value)
		p, err := netip.ParsePrefix(value)
		if err != nil {
			ip, ipErr := netip.ParseAddr(value)
			if ipErr != nil || ip.Zone() != "" {
				return nil, fmt.Errorf("invalid IP/CIDR at entry %d", i+1)
			}
			p = netip.PrefixFrom(ip, ip.BitLen())
		}
		if p.Bits() == 0 || p.Addr().Is4In6() {
			return nil, fmt.Errorf("unsafe IP/CIDR at entry %d", i+1)
		}
		result = append(result, p.Masked().String())
	}
	slices.Sort(result)
	return slices.Compact(result), nil
}

func NormalizePolicy(input Policy) (Policy, error) {
	var result Policy
	var err error
	result.Allow, err = normalizePolicyNetworks(input.Allow)
	if err != nil {
		return result, fmt.Errorf("allow list: %w", err)
	}
	result.Deny, err = normalizePolicyNetworks(input.Deny)
	if err != nil {
		return result, fmt.Errorf("deny list: %w", err)
	}
	if len(input.Ports) > MaxPolicyEntries {
		return result, fmt.Errorf("too many ports")
	}
	result.Ports = append([]int{}, input.Ports...)
	for _, port := range result.Ports {
		if port < 1 || port > 65535 {
			return result, fmt.Errorf("invalid TCP port: %d", port)
		}
	}
	slices.Sort(result.Ports)
	result.Ports = slices.Compact(result.Ports)
	return result, nil
}

func RestrictPorts(eligible, requested []int) []int {
	if len(requested) == 0 {
		return slices.Clone(eligible)
	}
	result := make([]int, 0, len(requested))
	selected := make(map[int]struct{}, len(requested))
	for _, port := range requested {
		selected[port] = struct{}{}
	}
	for _, port := range eligible {
		if _, ok := selected[port]; ok {
			result = append(result, port)
		}
	}
	return result
}
