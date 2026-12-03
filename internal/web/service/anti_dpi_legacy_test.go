package service

import (
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
)

func TestAntiDPILegacyOwnershipAndRestore(t *testing.T) {
	families, hash, err := antidpi.LegacyPlan(antidpi.NFTPlan{Mode: "filter", Ports: []int{443}, Networks: []string{"192.0.2.0/24"}, Allow: []string{"192.0.2.1"}})
	if err != nil {
		t.Fatal(err)
	}
	raw := "-P INPUT ACCEPT\n-N " + antidpi.LegacyChain + "\n-A INPUT -p tcp -j ACCEPT\n" + legacyHookRule() + "\n" + strings.Join(families[0].Rules, "\n")
	state, err := parseAntiDPILegacyState(raw, 4)
	if err != nil || state.hash != hash || state.hookPosition != 2 || len(state.sets) != 2 {
		t.Fatalf("state=%+v error=%v", state, err)
	}
	remove := legacyRestoreScript(state, nil, 1)
	if !strings.Contains(remove, "-D INPUT -m comment") || !strings.Contains(remove, "-X XUI-ANTIDPI") || strings.Contains(remove, "-F INPUT") {
		t.Fatal(remove)
	}
	restore := legacyRestoreScript(antiDPILegacyState{}, state.rules, state.hookPosition)
	if !strings.Contains(restore, "-I INPUT 2 ") || !strings.Contains(restore, "-N XUI-ANTIDPI") {
		t.Fatal(restore)
	}
	for _, bad := range []string{raw + "\n-A XUI-ANTIDPI -j ACCEPT", raw + "\n-A FORWARD -j XUI-ANTIDPI", strings.Replace(raw, "3x-ui-antidpi-hook", "foreign", 1), strings.Replace(raw, "-j DROP", "-j ACCEPT", 1)} {
		if _, err := parseAntiDPILegacyState(bad, 4); err == nil {
			t.Fatal("accepted foreign rule")
		}
	}
}

func TestAntiDPILegacyGeoOwnership(t *testing.T) {
	families, hash, err := antidpi.LegacyPlan(antidpi.NFTPlan{
		Mode: "filter", Ports: []int{443}, Networks: []string{"192.0.2.0/24"},
		Allow: []string{"192.0.2.1"}, GeoNew: []string{"192.0.2.0/24"},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := "-P INPUT ACCEPT\n-N " + antidpi.LegacyChain + "\n" + legacyHookRule() + "\n" + strings.Join(families[0].Rules, "\n")
	state, err := parseAntiDPILegacyState(raw, 4)
	if err != nil || len(state.geoRules) != 2 || state.geoRules[0] || !state.geoRules[1] || !strings.Contains(strings.Join(state.sets, ","), antidpi.LegacyGeoSetName(hash, 4)) {
		t.Fatalf("state=%+v error=%v", state, err)
	}
	if _, err := parseAntiDPILegacyState(strings.Replace(raw, "--ctstate NEW", "--ctstate ESTABLISHED", 1), 4); err == nil {
		t.Fatal("accepted unsafe GeoIP state")
	}
}
