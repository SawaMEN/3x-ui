package antidpi

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	LegacyChain = "XUI-ANTIDPI"
	LegacyHook  = "3x-ui-antidpi-hook"
)

type LegacySet struct {
	Name    string
	Family  string
	Entries []string
}

type LegacyFamily struct {
	Rules []string
	Sets  []LegacySet
}

func LegacySetName(hash string, family int, allow bool) string {
	role := "d"
	if allow {
		role = "a"
	}
	return fmt.Sprintf("xuiad_%s_%d%s", hash[:20], family, role)
}

func LegacyGeoSetName(hash string, family int) string {
	return fmt.Sprintf("xuiad_%s_%dg", hash[:20], family)
}

// LegacyPlan shares the native validation rules. iptables multiport permits
// at most 15 ports per rule; split without overlapping port groups.
func LegacyPlan(plan NFTPlan) ([2]LegacyFamily, string, error) {
	var result [2]LegacyFamily
	_, nativeHash, err := NFTScript(plan, false)
	if err != nil {
		return result, "", err
	}
	hash := SourceHash([]string{"legacy-v1", nativeHash})
	ports := slices.Clone(plan.Ports)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	networks, err := normalizeNetworks(plan.Networks, 2*MaxSourceEntries+MaxPolicyEntries)
	if err != nil {
		return result, "", err
	}
	allow, err := normalizeNetworks(plan.Allow, 2*MaxSourceEntries+MaxPolicyEntries)
	if err != nil {
		return result, "", err
	}
	geo, err := normalizeNetworks(plan.GeoNew, 2*MaxSourceEntries+MaxPolicyEntries)
	if err != nil {
		return result, "", err
	}
	for i := range result {
		family, af := 4+2*i, "inet"
		if i == 1 {
			af = "inet6"
		}
		selectFamily := func(entries []string) []string {
			var out []string
			for _, entry := range entries {
				if strings.ContainsRune(entry, ':') == (i == 1) {
					out = append(out, entry)
				}
			}
			return out
		}
		denyEntries, allowEntries := selectFamily(networks), selectFamily(allow)
		geoEntries := selectFamily(geo)
		if len(denyEntries) == 0 {
			continue
		}
		denyName, allowName := LegacySetName(hash, family, false), LegacySetName(hash, family, true)
		result[i].Sets = append(result[i].Sets, LegacySet{Name: denyName, Family: af, Entries: denyEntries})
		geoName := LegacyGeoSetName(hash, family)
		if len(geoEntries) > 0 {
			result[i].Sets = append(result[i].Sets, LegacySet{Name: geoName, Family: af, Entries: geoEntries})
		}
		exception := ""
		if len(allowEntries) > 0 {
			result[i].Sets = append(result[i].Sets, LegacySet{Name: allowName, Family: af, Entries: allowEntries})
			exception = " -m set ! --match-set " + allowName + " src"
		}
		verdict := ""
		if plan.Mode == "filter" {
			verdict = " -j DROP"
		}
		for start := 0; start < len(ports); start += 15 {
			end := min(start+15, len(ports))
			group := make([]string, 0, end-start)
			for _, port := range ports[start:end] {
				group = append(group, strconv.Itoa(port))
			}
			rule := "-A " + LegacyChain + " ! -i lo -p tcp -m tcp --tcp-flags RST RST -m multiport --dports " + strings.Join(group, ",") + " -m set --match-set " + denyName + " src" + exception + " -m comment --comment " + NFTOwner + hash + ":" + plan.Mode + verdict
			result[i].Rules = append(result[i].Rules, rule)
			if len(geoEntries) > 0 {
				geoRule := "-A " + LegacyChain + " ! -i lo -p tcp -m tcp --tcp-flags FIN,SYN,RST,ACK SYN -m multiport --dports " + strings.Join(group, ",") + " -m conntrack --ctstate NEW -m set --match-set " + geoName + " src" + exception + " -m comment --comment " + NFTOwner + hash + ":" + plan.Mode + ":geo" + verdict
				result[i].Rules = append(result[i].Rules, geoRule)
			}
		}
	}
	return result, hash, nil
}
