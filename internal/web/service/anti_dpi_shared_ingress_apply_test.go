package service

import (
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestAntiDPISharedIngressApplyProjection(t *testing.T) {
	port := 2053
	row := sharedIngressFixture(1, port, "vpn.example.com")
	row.Listen = "0.0.0.0"
	req := SharedIngressApplyRequest{
		Groups: []SharedIngressRequest{{Port: &port, InboundIDs: []int{1}}},
		Moves: []SharedIngressMove{{
			ID: 1, PublicPort: port, OldListen: row.Listen, OldPort: port,
			NewListen: "127.0.0.1", NewPort: 18200, Revision: telemtVPNMigrationRevision(row),
		}},
	}
	projected, journal, plan, err := sharedIngressApplyProjection([]model.Inbound{row}, req)
	if err != nil || projected[0].Port != 18200 || len(journal.Moves) != 1 || plan.Config == "" {
		t.Fatalf("migration projection: %v", err)
	}
	req.Moves[0].Revision = "stale"
	if _, _, _, err := sharedIngressApplyProjection([]model.Inbound{row}, req); err == nil {
		t.Fatal("stale migration accepted")
	}
	req.Moves[0].Revision = telemtVPNMigrationRevision(row)
	req.Moves[0].NewPort = port
	if _, _, _, err := sharedIngressApplyProjection([]model.Inbound{row}, req); err == nil {
		t.Fatal("public port accepted as backend")
	}
}
