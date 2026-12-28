package service

import (
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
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

func TestAntiDPISharedIngressMigrationSecurity(t *testing.T) {
	for _, protocol := range []model.Protocol{model.VLESS, model.VMESS, model.Trojan, model.Shadowsocks, model.AnyTLS, model.NaiveProxy, model.MASQUE, model.ShadowTLS, model.VetroffProxy, model.TrustTunnel} {
		if !sharedIngressMigrationSecuritySupported(protocol, "tls") {
			t.Fatalf("TLS migration rejected: %s", protocol)
		}
		if sharedIngressMigrationSecuritySupported(protocol, "reality") != (protocol == model.VLESS) {
			t.Fatalf("unexpected REALITY eligibility: %s", protocol)
		}
		if sharedIngressMigrationSecuritySupported(protocol, "none") {
			t.Fatalf("unencrypted migration accepted: %s", protocol)
		}
	}
	for _, protocol := range []model.Protocol{model.TUIC, model.WireGuard} {
		if sharedIngressMigrationSecuritySupported(protocol, "tls") {
			t.Fatalf("unsupported automatic migration accepted: %s", protocol)
		}
	}
	port := 2053
	row := sharedIngressFixture(1, port, "vpn.example.com")
	row.Listen = "0.0.0.0"
	row.StreamSettings = `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["cover.example.com"]}}`
	req := SharedIngressApplyRequest{
		Groups: []SharedIngressRequest{{Port: &port, PublicDomain: "vpn.example.com", InboundIDs: []int{1}}},
		Moves: []SharedIngressMove{{
			ID: 1, PublicPort: port, OldListen: row.Listen, OldPort: port,
			NewListen: "127.0.0.1", NewPort: 18200, Revision: telemtVPNMigrationRevision(row),
		}},
	}
	_, _, plan, err := sharedIngressApplyProjection([]model.Inbound{row}, req)
	if err != nil || len(plan.Routes) != 1 || plan.Routes[0].Security != "reality" {
		t.Fatalf("REALITY projection failed: %v", err)
	}
}

func TestAntiDPISharedIngressSidecarVetroff(t *testing.T) {
	row := sharedIngressFixture(1, 2053, "vpn.example.com")
	row.Protocol = model.VetroffProxy
	row.Listen = "0.0.0.0"
	row.Settings = `{"hostname":"vpn.example.com","vetroff":{"transport":"h2-connect","http3":true},"clients":[]}`
	move, settings, err := sharedIngressSidecarMigration(row, 2053)
	if err != nil || move.VetroffH3Bind != "0.0.0.0:2053" || !move.VetroffPinH3 {
		t.Fatalf("VetrOFF plan: %v", err)
	}
	row.Settings = settings
	row.Listen, row.Port = "127.0.0.1", 18200
	udp := independentUDPListener(&row)
	if udp == nil || udp.Port != 2053 || udp.Listen != "0.0.0.0" {
		t.Fatal("HTTP/3 bind changed")
	}
	restored, err := restoreSharedIngressSidecarSettings(settings, move)
	if err != nil || strings.Contains(restored, "h3Listen") {
		t.Fatalf("VetrOFF rollback: %v", err)
	}
}

func TestAntiDPISharedIngressSidecarTrustTunnel(t *testing.T) {
	row := sharedIngressFixture(1, 443, "vpn.example.com")
	row.Protocol = model.TrustTunnel
	row.Listen = "0.0.0.0"
	row.Settings = `{"hostname":"vpn.example.com","trustTunnelTcpOnly":false,"clients":[]}`
	move, settings, err := sharedIngressSidecarMigration(row, 443)
	if err != nil || move.TrustTunnelQUICBind != "0.0.0.0:443" {
		t.Fatalf("TrustTunnel plan: %v", err)
	}
	if _, _, err := sharedIngressSidecarMigration(row, 2053); err == nil {
		t.Fatal("changing the original QUIC port was accepted")
	}
	restored, err := restoreSharedIngressSidecarSettings(settings, move)
	if err != nil || strings.Contains(restored, "trustTunnelQuicBind") {
		t.Fatalf("TrustTunnel rollback: %v", err)
	}
}

func TestAntiDPISharedIngressTrustTunnelCustomPort(t *testing.T) {
	port := 2053
	row := sharedIngressFixture(1, port, "vpn.example.com")
	row.Protocol = model.TrustTunnel
	row.Listen = "0.0.0.0"
	row.Settings = `{"hostname":"vpn.example.com","trustTunnelTcpOnly":false,"clients":[]}`
	move, settings, err := sharedIngressSidecarMigration(row, port)
	if err != nil || move.TrustTunnelQUICBind != "0.0.0.0:2053" {
		t.Fatalf("custom TrustTunnel migration: %v", err)
	}
	row.Settings = settings
	row.Listen, row.Port = "127.0.0.1", 18200
	udp := independentUDPListener(&row)
	if udp == nil || udp.Port != port {
		t.Fatal("custom UDP port was not retained")
	}
	restored, err := restoreSharedIngressSidecarSettings(settings, move)
	if err != nil || strings.Contains(restored, "trustTunnelQuicBind") {
		t.Fatalf("custom TrustTunnel rollback: %v", err)
	}
}

func TestAntiDPISharedIngressTransactionalRecovery(t *testing.T) {
	setupConflictDB(t)
	db := database.GetDB()
	port := 24553
	row := sharedIngressFixture(1, port, "vpn.example.com")
	row.Listen = "0.0.0.0"
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	req := SharedIngressApplyRequest{
		Groups: []SharedIngressRequest{{Port: &port, InboundIDs: []int{row.Id}}},
		Moves: []SharedIngressMove{{
			ID: row.Id, PublicPort: port, OldListen: row.Listen, OldPort: port,
			NewListen: "127.0.0.1", NewPort: 18200, Revision: telemtVPNMigrationRevision(row),
		}},
	}
	_, _, plan, err := sharedIngressApplyProjection([]model.Inbound{row}, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := stageSharedIngressMigration(req, CoreTypeSingBox, plan.Config+"invalid"); err == nil {
		t.Fatal("stale config accepted")
	}
	var current model.Inbound
	if err := db.First(&current, row.Id).Error; err != nil || current.Port != port {
		t.Fatalf("failed transaction changed listener: %v", err)
	}
	if err := stageSharedIngressMigration(req, CoreTypeSingBox, plan.Config); err != nil {
		t.Fatal(err)
	}
	journal, err := readSharedIngressMigration(db)
	if err != nil || journal == nil {
		t.Fatalf("missing journal: %v", err)
	}
	if err := db.First(&current, row.Id).Error; err != nil || current.Port != 18200 || current.Listen != "127.0.0.1" {
		t.Fatalf("migration not staged: %v", err)
	}
	if err := restoreSharedIngressMigrationRows(); err != nil {
		t.Fatal(err)
	}
	if err := restoreSharedIngressMigrationRows(); err != nil {
		t.Fatalf("repeat restore: %v", err)
	}
	if err := db.First(&current, row.Id).Error; err != nil || current.Port != port || current.Listen != row.Listen {
		t.Fatalf("original listener not restored: %v", err)
	}
	if err := clearSharedIngressMigration(); err != nil {
		t.Fatal(err)
	}
	if journal, err := readSharedIngressMigration(db); err != nil || journal != nil {
		t.Fatalf("journal not cleared: %v", err)
	}
}

func TestAntiDPISharedIngressRecoveryRejectsCorruptJournal(t *testing.T) {
	journal := &sharedIngressMigrationJournal{Core: CoreTypeSingBox, Moves: []sharedIngressMigrationRow{{
		SharedIngressMove: SharedIngressMove{ID: 1, OldPort: 2053, PublicPort: 2053, NewPort: 18200, NewListen: "127.0.0.1"},
		Protocol:          model.VLESS, Tag: "test",
	}}}
	if err := validateSharedIngressMigrationJournal(journal); err != nil {
		t.Fatal(err)
	}
	journal.Moves[0].NewPort = 2053
	if err := validateSharedIngressMigrationJournal(journal); err == nil {
		t.Fatal("unsafe journal accepted")
	}
}
