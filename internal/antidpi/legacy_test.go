package antidpi

import (
	"strings"
	"testing"
)

func TestLegacyPlan(t *testing.T) {
	plan := NFTPlan{Mode: "observe", Networks: []string{"192.0.2.0/24", "2001:db8::/32"}, Allow: []string{"192.0.2.1"}}
	for p := 8000; p < 8031; p++ {
		plan.Ports = append(plan.Ports, p)
	}
	families, hash, err := LegacyPlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(families[0].Rules) != 3 || len(families[1].Rules) != 3 || len(families[0].Sets) != 2 || len(families[1].Sets) != 1 {
		t.Fatalf("unexpected plan")
	}
	for _, family := range families {
		for _, rule := range family.Rules {
			if strings.Contains(rule, " -j ") || !strings.Contains(rule, NFTOwner+hash+":observe") {
				t.Fatal(rule)
			}
		}
		for _, set := range family.Sets {
			if len(set.Name) > 31 {
				t.Fatal(set.Name)
			}
		}
	}
	if !strings.Contains(families[0].Rules[0], "! --match-set "+LegacySetName(hash, 4, true)) {
		t.Fatal("missing exception")
	}
	plan.Mode = "filter"
	filtered, changed, err := LegacyPlan(plan)
	if err != nil || changed == hash || !strings.HasSuffix(filtered[0].Rules[0], " -j DROP") {
		t.Fatal("invalid filter plan")
	}
	plan.Networks = []string{"0.0.0.0/0"}
	if _, _, err := LegacyPlan(plan); err == nil {
		t.Fatal("unsafe prefix accepted")
	}
}
