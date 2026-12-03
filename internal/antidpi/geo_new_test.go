package antidpi

import (
	"strings"
	"testing"
)

func TestGeoNewScopedRules(t *testing.T) {
	plan := NFTPlan{
		Mode:     "filter",
		Ports:    []int{443},
		Networks: []string{"192.0.2.0/24", "198.51.100.0/24"},
		Allow:    []string{"192.0.2.1"},
		GeoNew:   []string{"192.0.2.0/24"},
	}
	script, hash, err := NFTScript(plan, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"set geo4", "ip saddr @geo4 ip saddr != @allow4", "ct state new", "== syn counter drop", NFTOwner + hash + ":filter:geo"} {
		if !strings.Contains(script, fragment) {
			t.Fatalf("missing %s", fragment)
		}
	}
	families, legacyHash, err := LegacyPlan(plan)
	if err != nil || len(families[0].Rules) != 2 || len(families[0].Sets) != 3 {
		t.Fatalf("unexpected legacy geo rules: %v, %v", families, err)
	}
	if !strings.Contains(families[0].Rules[1], "--ctstate NEW") || !strings.Contains(families[0].Rules[1], LegacyGeoSetName(legacyHash, 4)) {
		t.Fatal("missing new connection scope")
	}
	plan.GeoNew = nil
	_, without, err := NFTScript(plan, false)
	if err != nil || without == hash {
		t.Fatal("scope must change generation hash")
	}
}
