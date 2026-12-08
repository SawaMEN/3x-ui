package service

import (
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestAntiDPISharedIngressBootPlan(t *testing.T) {
	port := 2053
	rows := []model.Inbound{sharedIngressFixture(1, 18200, "vpn.example.com")}
	draft := SharedIngressDraft{Groups: []SharedIngressRequest{{Port: &port, InboundIDs: []int{1}}}}
	plan, err := planSharedIngressRequest(rows, SharedIngressRequest{Groups: draft.Groups})
	if err != nil || plan.Config == "" {
		t.Fatalf("plan: %v", err)
	}
	publication := sharedIngressPublication{Config: plan.Config, Routes: plan.Routes}
	if _, err := validateSharedIngressBootPlan(rows, draft, publication, plan.Config); err != nil {
		t.Fatal(err)
	}
	if _, err := validateSharedIngressBootPlan(rows, draft, publication, plan.Config+"\n"); err == nil {
		t.Fatal("modified config accepted")
	}
	rows[0].Port++
	if _, err := validateSharedIngressBootPlan(rows, draft, publication, plan.Config); err == nil {
		t.Fatal("stale backend accepted")
	}
}
