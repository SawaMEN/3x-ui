package antidpi

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

const (
	NFTTable = "xui_antidpi"
	NFTChain = "input"
	NFTOwner = "3x-ui-antidpi:"
)

type NFTPlan struct {
	Mode     string
	Ports    []int
	Networks []string
	Allow    []string
	GeoNew   []string
}

// NFTScript builds a single transaction using validated values only. It never
// flushes the host ruleset or changes the host's default input policy.
func NFTScript(plan NFTPlan, replace bool) (string, string, error) {
	if plan.Mode != "observe" && plan.Mode != "filter" {
		return "", "", fmt.Errorf("invalid Anti-DPI mode")
	}
	ports := slices.Clone(plan.Ports)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	if len(ports) == 0 {
		return "", "", fmt.Errorf("no eligible TCP inbounds")
	}
	portText := make([]string, 0, len(ports))
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return "", "", fmt.Errorf("invalid TCP port")
		}
		portText = append(portText, strconv.Itoa(p))
	}
	if len(plan.Networks) > 2*MaxSourceEntries+MaxPolicyEntries {
		return "", "", fmt.Errorf("too many networks")
	}
	var families [2][]string
	for _, raw := range plan.Networks {
		p, err := netip.ParsePrefix(raw)
		if err != nil || p.Bits() == 0 || p.Addr().Is4In6() {
			return "", "", fmt.Errorf("invalid cached network")
		}
		i := 0
		if p.Addr().Is6() {
			i = 1
		}
		families[i] = append(families[i], p.Masked().String())
	}
	for i := range families {
		slices.Sort(families[i])
		families[i] = slices.Compact(families[i])
	}
	if len(families[0])+len(families[1]) == 0 {
		return "", "", fmt.Errorf("no validated networks")
	}
	allow, err := normalizeNetworks(plan.Allow, 2*MaxSourceEntries+MaxPolicyEntries)
	if err != nil {
		return "", "", err
	}
	var exceptions [2][]string
	for _, entry := range allow {
		if strings.ContainsRune(entry, ':') {
			exceptions[1] = append(exceptions[1], entry)
		} else {
			exceptions[0] = append(exceptions[0], entry)
		}
	}
	geo, err := normalizeNetworks(plan.GeoNew, 2*MaxSourceEntries+MaxPolicyEntries)
	if err != nil {
		return "", "", err
	}
	var geoFamilies [2][]string
	for _, entry := range geo {
		i := 0
		if strings.ContainsRune(entry, ':') {
			i = 1
		}
		if len(families[i]) == 0 {
			return "", "", fmt.Errorf("GeoIP requires a validated matching family")
		}
		geoFamilies[i] = append(geoFamilies[i], entry)
	}
	hash := SourceHash([]string{"nft-v2", plan.Mode, strings.Join(portText, ","), strings.Join(families[0], ","), strings.Join(families[1], ","), strings.Join(exceptions[0], ","), strings.Join(exceptions[1], ",")})
	if len(geo) != 0 {
		hash = SourceHash([]string{"nft-geo-v1", hash, strings.Join(geo, ",")})
	}
	var out strings.Builder
	if replace {
		fmt.Fprintf(&out, "delete table inet %s\n", NFTTable)
	}
	fmt.Fprintf(&out, "table inet %s {\n", NFTTable)
	for i, entries := range families {
		if len(entries) == 0 {
			continue
		}
		family := "ipv4"
		if i == 1 {
			family = "ipv6"
		}
		fmt.Fprintf(&out, " set networks%d { type %s_addr; flags interval; auto-merge; elements = { %s }; }\n", 4+2*i, family, strings.Join(entries, ", "))
		if len(geoFamilies[i]) != 0 {
			fmt.Fprintf(&out, " set geo%d { type %s_addr; flags interval; auto-merge; elements = { %s }; }\n", 4+2*i, family, strings.Join(geoFamilies[i], ", "))
		}
		if len(exceptions[i]) != 0 {
			fmt.Fprintf(&out, " set allow%d { type %s_addr; flags interval; auto-merge; elements = { %s }; }\n", 4+2*i, family, strings.Join(exceptions[i], ", "))
		}
	}
	out.WriteString(" chain input { type filter hook input priority 90; policy accept;\n")
	for i, entries := range families {
		if len(entries) == 0 {
			continue
		}
		family := "ip"
		set := "networks4"
		if i == 1 {
			family, set = "ip6", "networks6"
		}
		verdict := ""
		if plan.Mode == "filter" {
			verdict = " drop"
		}
		exception := ""
		if len(exceptions[i]) != 0 {
			exception = fmt.Sprintf(" %s saddr != @allow%d", family, 4+2*i)
		}
		fmt.Fprintf(&out, "  iifname != \"lo\" %s saddr @%s%s tcp dport { %s } tcp flags & rst == rst counter%s comment \"%s%s:%s\"\n", family, set, exception, strings.Join(portText, ", "), verdict, NFTOwner, hash, plan.Mode)
		if len(geoFamilies[i]) != 0 {
			fmt.Fprintf(&out, "  iifname != \"lo\" %s saddr @geo%d%s tcp dport { %s } ct state new tcp flags & (syn | ack | fin | rst) == syn counter%s comment \"%s%s:%s:geo\"\n", family, 4+2*i, exception, strings.Join(portText, ", "), verdict, NFTOwner, hash, plan.Mode)
		}
	}
	out.WriteString(" }\n}\n")
	return out.String(), hash, nil
}
