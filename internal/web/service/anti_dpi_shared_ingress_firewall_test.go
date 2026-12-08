package service

import (
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestAntiDPISharedIngressFirewallRules(t *testing.T) {
	port := 2053
	rows := []model.Inbound{
		sharedIngressFixture(1, 18200, "vpn.example.com"),
		sharedIngressFixture(2, 18201, "vpn2.example.com"),
	}
	req := SharedIngressRequest{Port: &port, InboundIDs: []int{1, 2}}
	plan, err := planSharedIngress(rows, req)
	if err != nil || len(plan.Routes) != 2 || plan.Config == "" {
		t.Fatalf("plan: %v", err)
	}
	selected := map[int]bool{1: true, 2: true}
	published := make(map[int]SharedIngressRoute)
	for _, route := range plan.Routes {
		published[route.ID] = route
	}
	if got := sharedIngressFirewallRules(rows, selected, nil); len(got) != 0 {
		t.Fatal("draft alone opened public ports")
	}
	rules := sharedIngressFirewallRules(rows, selected, published)
	if len(rules) != 1 || firewallRuleSpec(rules[0]) != "2053/tcp" {
		t.Fatalf("public rules: %+v", rules)
	}
	if !sharedIngressPrivateFirewallInbound(&rows[0], selected) {
		t.Fatal("loopback backend was not excluded")
	}
	rows[0].Port++
	rows[1].Enable = false
	if got := sharedIngressFirewallRules(rows, selected, published); len(got) != 0 {
		t.Fatalf("stale or disabled route opened ports: %+v", got)
	}
	rows[0].Listen = "0.0.0.0"
	if sharedIngressPrivateFirewallInbound(&rows[0], selected) {
		t.Fatal("non-loopback listener was excluded")
	}
}
