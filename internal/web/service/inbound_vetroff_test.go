package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/externalvpn"
	"github.com/SawaMEN/3x-ui/v3/internal/web/runtime"
)

func TestVetroffNodeDomain(t *testing.T) {
	sites := []runtime.RemoteManagedSNI{
		{Name: "expired.example.com", Source: "panel", ExpiresAt: 10},
		{Name: "*.example.com", Source: "gateway", ExpiresAt: 20},
		{Name: "third.example.com", Source: "remote", ExpiresAt: 20},
	}
	if _, err := vetroffNodeDomain(sites, 10); err == nil {
		t.Fatal("selected an expired, wildcard or indirect certificate")
	}
	sites = append(sites,
		runtime.RemoteManagedSNI{Name: "vpn.example.com", Source: "distributed", ExpiresAt: 20},
		runtime.RemoteManagedSNI{Name: "VPN.example.com.", Source: "panel", ExpiresAt: 30},
	)
	if name, err := vetroffNodeDomain(sites, 10); err != nil || name != "vpn.example.com" {
		t.Fatalf("expected one distinct node domain, got %q: %v", name, err)
	}
	sites = append(sites, runtime.RemoteManagedSNI{Name: "other.example.com", Source: "gateway", ExpiresAt: 20})
	if _, err := vetroffNodeDomain(sites, 10); err == nil {
		t.Fatal("silently selected one of several different domains")
	}
}

func TestVetroffAutomaticTLSAndCredentials(t *testing.T) {
	setupConflictDB(t)
	cert, key := writeTestCertificate(t)
	svc := &SettingService{}
	if err := svc.SetCertFile(cert); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetKeyFile(key); err != nil {
		t.Fatal(err)
	}
	ib := &model.Inbound{Protocol: model.VetroffProxy, Port: 18443, Settings: `{"clients":[{"email":"alice@example.com","enable":true,"subId":"keep-sub","comment":"keep-comment","expiryTime":1900000000000}]}`}
	if err := prepareExternalVPN(ib, ""); err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Hostname, Certificate, PrivateKey string
		Vetroff                           externalvpn.VetroffSettings
		Clients                           []model.Client
	}
	if err := json.Unmarshal([]byte(ib.Settings), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Hostname != "golden-fixture.test" || settings.Certificate != cert || settings.PrivateKey != key || !settings.Vetroff.AutoTLS || settings.Vetroff.Transport != "h2-connect" {
		t.Fatalf("automatic TLS/settings failed: %+v", settings)
	}
	if len(settings.Clients) != 1 || len(settings.Clients[0].Password) < 24 || settings.Clients[0].SubID != "keep-sub" || settings.Clients[0].Comment != "keep-comment" || settings.Clients[0].ExpiryTime != 1900000000000 {
		t.Fatalf("client metadata lost: %+v", settings.Clients)
	}
	if settings.Vetroff.BrowserProfile != "auto" || settings.Vetroff.HTTP3 {
		t.Fatal("new H2 inbounds should select a profile without binding UDP for H3")
	}
	newCert, newKey := writeTestCertificate(t)
	if err := svc.SetCertFile(newCert); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetKeyFile(newKey); err != nil {
		t.Fatal(err)
	}
	previous := ib.Settings
	if err := prepareExternalVPN(ib, previous); err != nil {
		t.Fatal(err)
	}
	var repeated externalvpn.Settings
	if err := json.Unmarshal([]byte(ib.Settings), &repeated); err != nil {
		t.Fatal(err)
	}
	if !repeated.Vetroff.AutoTLS || repeated.Certificate != newCert || repeated.PrivateKey != newKey {
		t.Fatal("automatic TLS did not follow the updated panel certificate")
	}
	if repeated.Clients[0].Password != settings.Clients[0].Password {
		t.Fatal("automatic settings rotated existing credentials")
	}
	ib.Settings = `{"hostname":"wrong.example.com","vetroff":{"autoTLS":true},"clients":[]}`
	if err := prepareExternalVPN(ib, ""); err == nil || !strings.Contains(err.Error(), "no valid matching") {
		t.Fatalf("mismatched TLS selected: %v", err)
	}
}

func TestVetroffH3ListenerConflictsOnActualAddressAndPort(t *testing.T) {
	setupConflictDB(t)
	seedInboundConflict(t, "vetroff-custom-h3", "127.0.0.1", 18443, model.VetroffProxy, "", `{"vetroff":{"http3":true,"h3Listen":"127.0.0.2:19443"}}`)
	for _, row := range []struct {
		listen   string
		port     int
		protocol model.Protocol
		conflict bool
	}{{"127.0.0.2", 19443, model.Hysteria, true}, {"127.0.0.1", 19443, model.Hysteria, false}, {"127.0.0.2", 19443, model.VLESS, false}, {"127.0.0.1", 18443, model.VLESS, true}, {"127.0.0.1", 18443, model.Hysteria, false}} {
		ib := &model.Inbound{Listen: row.listen, Port: row.port, Protocol: row.protocol}
		detail, err := checkPortConflictTx(database.GetDB(), ib, 0)
		if err != nil {
			t.Fatal(err)
		}
		if (detail != nil) != row.conflict {
			t.Fatalf("%s:%d %s conflict=%+v, want %v", row.listen, row.port, row.protocol, detail, row.conflict)
		}
	}
}

func TestVetroffAutomaticTLSFallsBackToSubscriptionDomain(t *testing.T) {
	setupConflictDB(t)
	cert, key := writeTestCertificate(t)
	svc := &SettingService{}
	for name, value := range map[string]string{"webDomain": "panel.example.com", "subDomain": "golden-fixture.test", "subCertFile": cert, "subKeyFile": key} {
		if err := svc.saveSetting(name, value); err != nil {
			t.Fatal(err)
		}
	}
	ib := &model.Inbound{Protocol: model.VetroffProxy, Port: 18443, Settings: `{"clients":[]}`}
	if err := prepareExternalVPN(ib, ""); err != nil {
		t.Fatal(err)
	}
	var settings externalvpn.Settings
	if err := json.Unmarshal([]byte(ib.Settings), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Hostname != "golden-fixture.test" || settings.Certificate != cert {
		t.Fatalf("wrong TLS identity: %+v", settings)
	}
}

func TestVetroffExplicitTLSPathsTakePrecedence(t *testing.T) {
	setupConflictDB(t)
	panelCert, panelKey := writeTestCertificate(t)
	svc := &SettingService{}
	if err := svc.SetCertFile(panelCert); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetKeyFile(panelKey); err != nil {
		t.Fatal(err)
	}
	cert, key := writeTestCertificate(t)
	settings := externalvpn.Settings{Hostname: "golden-fixture.test", Certificate: cert, PrivateKey: key}
	options := externalvpn.DefaultVetroffSettings()
	options.AutoTLS = true
	settings.Vetroff = &options
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	ib := &model.Inbound{Protocol: model.VetroffProxy, Port: 18443, Settings: string(raw)}
	if err := prepareExternalVPN(ib, ""); err != nil {
		t.Fatal(err)
	}
	var saved externalvpn.Settings
	if err := json.Unmarshal([]byte(ib.Settings), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Certificate != cert || saved.PrivateKey != key || saved.Vetroff.AutoTLS {
		t.Fatal("explicit TLS paths were replaced")
	}
	ib.Settings = `{"hostname":"golden-fixture.test","certificate":"","privateKey":"","vetroff":{"autoTLS":false},"clients":[]}`
	if err := prepareExternalVPN(ib, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(ib.Settings), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Certificate != panelCert || saved.PrivateKey != panelKey || !saved.Vetroff.AutoTLS {
		t.Fatal("empty paths did not restore automatic TLS")
	}
}

func TestVetroffAutomaticTransportAndNodeSelection(t *testing.T) {
	setupConflictDB(t)
	cert, key := writeTestCertificate(t)
	svc := &SettingService{}
	if err := svc.SetCertFile(cert); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetKeyFile(key); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		config     string
		old, http3 bool
		profile    string
	}{
		{`{"transport":"vat","enableUDP":true}`, false, true, "auto"},
		{`{"transport":"vat","browserProfile":"firefox-158"}`, false, true, "firefox-158"},
		{`{"transport":"h3-connect","browserProfile":"firefox-162"}`, false, true, "firefox-162"},
		{`{"transport":"h3-post","http3":false}`, false, true, "auto"},
		{`{"transport":"wss","h3Listen":"127.0.0.1:9443"}`, false, true, "auto"},
		{`{"transport":"h2-connect","http3":true,"browserProfile":"none"}`, false, true, "none"},
		{`{"transport":"h2-connect","http3":false}`, true, false, "auto"},
	} {
		ib := &model.Inbound{Protocol: model.VetroffProxy, Port: 18443, Settings: `{"clients":[],"custom":"keep","vetroff":` + tc.config + `}`}
		previous := ""
		if tc.old {
			previous = ib.Settings
		}
		if err := prepareExternalVPN(ib, previous); err != nil {
			t.Fatal(err)
		}
		var s externalvpn.Settings
		if err := json.Unmarshal([]byte(ib.Settings), &s); err != nil {
			t.Fatal(err)
		}
		if s.Vetroff.Transport == "vat" && (!s.Vetroff.Bond || !s.Vetroff.BondHub || s.Vetroff.EnableUDP) {
			t.Fatal("VAT did not configure a TCP-only Bond Hub")
		}
		if s.Vetroff.HTTP3 != tc.http3 || s.Vetroff.BrowserProfile != tc.profile || !strings.Contains(ib.Settings, `"custom":"keep"`) {
			t.Fatalf("unexpected settings for %s", tc.config)
		}
	}
	ib := &model.Inbound{Protocol: model.VetroffProxy, Port: 18443, Settings: `{"clients":[],"vetroff":{"publicServer":"https://other.example.com"}}`}
	if err := prepareExternalVPN(ib, ""); err == nil {
		t.Fatal("selected a certificate for the wrong public endpoint")
	}
	node := 123
	ib.NodeID = &node
	ib.Settings = `{"clients":[],"hostname":"golden-fixture.test"}`
	if err := prepareExternalVPN(ib, ""); err == nil || !strings.Contains(err.Error(), "selected node") {
		t.Fatalf("missing node must not fall back to panel-local files: %v", err)
	}
}

func TestVetroffCongestionPrepare(t *testing.T) {
	setupConflictDB(t)
	cert, key := writeTestCertificate(t)
	data, err := json.Marshal(map[string]any{
		"hostname": "golden-fixture.test", "certificate": cert, "privateKey": key, "clients": []string{},
		"vetroff": map[string]any{"autoTLS": false, "transport": "h3-connect", "tcpCongestion": "reno", "quicCongestion": "brutal", "brutalMbps": 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	ib := &model.Inbound{Protocol: model.VetroffProxy, Port: 18443, Settings: string(data)}
	if err := prepareExternalVPN(ib, ""); err != nil {
		t.Fatal(err)
	}
	var result externalvpn.Settings
	if err := json.Unmarshal([]byte(ib.Settings), &result); err != nil {
		t.Fatal(err)
	}
	if result.Vetroff == nil || !result.Vetroff.HTTP3 || result.Vetroff.TCPCongestion != "reno" || result.Vetroff.QUICCongestion != "brutal" || result.Vetroff.BrutalMbps != 30 {
		t.Fatal("preparing TLS dropped VetroffProxy congestion choices")
	}
}

func TestVetroffRealityPrepareAndSwitch(t *testing.T) {
	node := 99
	ib := &model.Inbound{Protocol: model.VetroffProxy, NodeID: &node, Port: 18443}
	const input = `{"hostname":" Any.Example. ","certificate":"/old/cert","privateKey":"/old/key","vetroff":{"security":"reality","pin":"stale","transport":"h3-connect"},"clients":[{"email":"alice","enable":true,"subId":"keep"}]}`
	ib.Settings = input
	if err := prepareVetroff(ib, ""); err != nil {
		t.Fatal(err)
	}
	first, err := externalvpn.FromInbound(ib)
	if err != nil {
		t.Fatal(err)
	}
	s := first.Settings
	if s.Hostname != "any.example" || s.Certificate != "" || s.PrivateKey != "" || s.Vetroff.AutoTLS ||
		s.Vetroff.AutoPin || s.Vetroff.Pin != "" || !s.Vetroff.HTTP3 || !strings.Contains(ib.Settings, `"subId":"keep"`) {
		t.Fatal("TLS state leaked into REALITY or lost client metadata")
	}
	previous := ib.Settings
	ib.Settings = strings.Replace(input, "Any.Example", "other.test", 1)
	if err := prepareVetroff(ib, previous); err != nil {
		t.Fatal(err)
	}
	second, err := externalvpn.FromInbound(ib)
	if err != nil {
		t.Fatal(err)
	}
	if second.Settings.Vetroff.RealityPrivateKey != s.Vetroff.RealityPrivateKey ||
		second.Settings.Vetroff.RealityShortID != s.Vetroff.RealityShortID || s.Clients[0].Password != second.Settings.Clients[0].Password {
		t.Fatal("editing SNI rotated identity or client credentials")
	}
	previous = ib.Settings
	ib.Settings = `{"hostname":"own.example","certificate":"/cert","privateKey":"/key","vetroff":{"security":"tls","autoTLS":false,"realityPrivateKey":"stale","realityShortId":"stale"}}`
	if err := prepareVetroff(ib, previous); err != nil || strings.Contains(ib.Settings, "reality") {
		t.Fatal("switching to manual TLS did not clear REALITY", err)
	}
}
