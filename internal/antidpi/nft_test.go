package antidpi

import (
	"strings"
	"testing"
)

func TestNFTScript(t *testing.T) {
	plan := NFTPlan{Mode: "observe", Ports: []int{8443, 443, 443}, Networks: []string{"192.0.2.0/24", "192.0.2.0/25", "2001:db8::/32"}}
	script, hash, err := NFTScript(plan, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"table inet xui_antidpi", "policy accept", "networks4", "networks6", "tcp dport { 443, 8443 }", "tcp flags & rst == rst", NFTOwner + hash + ":observe"} {
		if !strings.Contains(script, part) {
			t.Fatalf("missing %q", part)
		}
	}
	if strings.Contains(script, " drop") || strings.Contains(script, "delete table") {
		t.Fatal("observe must not drop or delete")
	}
	plan.Mode = "filter"
	replaced, changedHash, err := NFTScript(plan, true)
	if err != nil || changedHash == hash || !strings.HasPrefix(replaced, "delete table inet xui_antidpi\n") || !strings.Contains(replaced, "counter drop") {
		t.Fatalf("unexpected replacement: %v", err)
	}
}

func TestNFTScriptRejectsInvalidInput(t *testing.T) {
	for _, plan := range []NFTPlan{
		{Mode: "other", Ports: []int{443}, Networks: []string{"192.0.2.0/24"}},
		{Mode: "filter", Ports: []int{0}, Networks: []string{"192.0.2.0/24"}},
		{Mode: "filter", Ports: []int{443}, Networks: []string{"0.0.0.0/0"}},
		{Mode: "observe", Ports: []int{443}, Networks: []string{"192.0.2.0/24; flush ruleset"}},
	} {
		if _, _, err := NFTScript(plan, false); err == nil {
			t.Fatalf("accepted %+v", plan)
		}
	}
}
