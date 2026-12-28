package service

import (
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestAntiDPISharedIngressSubscriptionHost(t *testing.T) {
	in := sharedIngressFixture(1, 18200, "vpn.example.com")
	port := 2053
	plan, err := planSharedIngress([]model.Inbound{in}, SharedIngressRequest{Port: &port, InboundIDs: []int{1}})
	if err != nil || len(plan.Routes) != 1 {
		t.Fatalf("plan: %v", err)
	}
	route := plan.Routes[0]
	host := sharedIngressSubscriptionHost(&in, route)
	if host == nil || host.Port != port || host.Address != "vpn.example.com" || host.Sni != "vpn.example.com" {
		t.Fatalf("published host: %+v", host)
	}
	in.Port++
	if sharedIngressSubscriptionHost(&in, route) != nil {
		t.Fatal("stale backend published")
	}
	in.Port--
	in.Enable = false
	if sharedIngressSubscriptionHost(&in, route) != nil {
		t.Fatal("disabled inbound published")
	}
}
