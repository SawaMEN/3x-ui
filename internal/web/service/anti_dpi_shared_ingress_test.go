package service

import (
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func sharedIngressFixture(id, port int, host string) model.Inbound {
	return model.Inbound{
		Id: id, Enable: true, Protocol: model.VLESS, Tag: host, Listen: "127.0.0.1", Port: port,
		Settings: "{}", StreamSettings: `{"network":"tcp","security":"tls","tlsSettings":{"serverName":"` + host + `"}}`,
	}
}

func TestAntiDPISharedIngressPreview(t *testing.T) {
	rows := []model.Inbound{sharedIngressFixture(2, 8444, "b.example.com"), sharedIngressFixture(1, 8443, "a.example.com")}
	out, err := planSharedIngress(rows, SharedIngressRequest{InboundIDs: []int{2, 1, 2}})
	if err != nil || len(out.Blockers) != 0 || len(out.Routes) != 2 || out.Routes[0].ID != 1 {
		t.Fatalf("unexpected plan: %+v (%v)", out, err)
	}
	for _, token := range []string{"bind 0.0.0.0:443", "mode tcp", "req.ssl_sni -i a.example.com", "server local 127.0.0.1:8443", "reject if WAIT_END", "!known_sni"} {
		if !strings.Contains(out.Config, token) {
			t.Fatalf("missing config %q", token)
		}
	}
	for _, forbidden := range []string{"default_backend", "telemt", " ssl crt ", "send-proxy"} {
		if strings.Contains(out.Config, forbidden) {
			t.Fatalf("unexpected config %q", forbidden)
		}
	}
}

func TestAntiDPISharedIngressInvalidSelection(t *testing.T) {
	for _, change := range []func(*model.Inbound){
		func(in *model.Inbound) { in.Listen = "0.0.0.0" },
		func(in *model.Inbound) { in.Port = 443 },
		func(in *model.Inbound) { in.Enable = false },
		func(in *model.Inbound) { in.StreamSettings = `{"network":"tcp","security":"none"}` },
	} {
		in := sharedIngressFixture(1, 8443, "a.example.com")
		change(&in)
		out, err := planSharedIngress([]model.Inbound{in}, SharedIngressRequest{InboundIDs: []int{1}})
		if err != nil || len(out.Blockers) == 0 || out.Config != "" {
			t.Fatalf("unsafe backend accepted: %+v (%v)", out, err)
		}
	}
	out, err := planSharedIngress(nil, SharedIngressRequest{InboundIDs: []int{99}})
	if err != nil || len(out.Blockers) == 0 || out.Config != "" {
		t.Fatalf("missing inbound accepted: %+v (%v)", out, err)
	}
}

func TestAntiDPISharedIngressDuplicateSNI(t *testing.T) {
	rows := []model.Inbound{sharedIngressFixture(1, 8443, "a.example.com"), sharedIngressFixture(2, 8444, "a.example.com")}
	out, err := planSharedIngress(rows, SharedIngressRequest{InboundIDs: []int{1, 2}})
	if err != nil || len(out.Blockers) == 0 || out.Config != "" {
		t.Fatalf("duplicate SNI accepted: %+v (%v)", out, err)
	}
}

func TestAntiDPISharedIngressRealityAddress(t *testing.T) {
	in := sharedIngressFixture(1, 8443, "a.example.com")
	in.StreamSettings = `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["cover.example.com"]}}`
	req := SharedIngressRequest{InboundIDs: []int{1}}
	out, err := planSharedIngress([]model.Inbound{in}, req)
	if err != nil || len(out.Blockers) == 0 || out.Config != "" {
		t.Fatal("REALITY accepted without public hostname")
	}
	req.PublicDomain = "server.example.com"
	out, err = planSharedIngress([]model.Inbound{in}, req)
	if err != nil || len(out.Routes) != 1 || out.Routes[0].PublicAddress != req.PublicDomain || out.Routes[0].SNI != "cover.example.com" {
		t.Fatalf("wrong REALITY public address: %+v (%v)", out, err)
	}
	req.PublicDomain = "https://server.example.com"
	if _, err := planSharedIngress([]model.Inbound{in}, req); err == nil {
		t.Fatal("URL accepted as a hostname")
	}
}

func TestAntiDPISharedIngressCustomPort(t *testing.T) {
	port := 2053
	req := SharedIngressRequest{Port: &port, InboundIDs: []int{1}}
	row := sharedIngressFixture(1, 443, "vpn.example.com")
	out, err := planSharedIngress([]model.Inbound{row}, req)
	if err != nil || len(out.Blockers) != 0 || len(out.Routes) != 1 || out.Port != port || out.Routes[0].PublicPort != port || !strings.Contains(out.Config, "bind 0.0.0.0:2053") || !strings.Contains(out.Config, "server local 127.0.0.1:443") {
		t.Fatalf("custom port plan: %+v (%v)", out, err)
	}
	req.IPv6 = true
	out, err = planSharedIngress([]model.Inbound{row}, req)
	if err != nil || !strings.Contains(out.Config, "bind [::]:2053 v4v6") {
		t.Fatalf("custom dual-stack plan: %+v (%v)", out, err)
	}
	row.Port = port
	out, err = planSharedIngress([]model.Inbound{row}, req)
	if err != nil || len(out.Blockers) == 0 || out.Config != "" {
		t.Fatalf("self-referencing backend accepted: %+v (%v)", out, err)
	}
	for _, invalid := range []int{0, -1, 65536} {
		req.Port = &invalid
		if _, err := planSharedIngress(nil, req); err == nil {
			t.Fatalf("invalid public port %d accepted", invalid)
		}
	}
}

func TestAntiDPISharedIngressCustomVetroffOrigin(t *testing.T) {
	row := sharedIngressFixture(1, 8443, "vpn.example.com")
	row.Protocol = model.VetroffProxy
	row.Settings = `{"hostname":"vpn.example.com","vetroff":{"transport":"h2-connect","publicServer":"https://vpn.example.com:2053"}}`
	if _, _, _, _, err := sharedIngressProxyEndpoint(&row, "", 2053); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := telemtIngressProxyEndpoint(&row, ""); err == nil {
		t.Fatal("legacy 443 ingress accepted mismatched public origin")
	}
	row.Settings = `{"hostname":"vpn.example.com","vetroff":{"transport":"h2-connect","publicServer":"https://vpn.example.com"}}`
	if _, _, _, _, err := sharedIngressProxyEndpoint(&row, "", 2053); err == nil {
		t.Fatal("custom port accepted implicit HTTPS 443 origin")
	}
}

func TestAntiDPISharedIngressMultipleGroups(t *testing.T) {
	a, b := 443, 2053
	rows := []model.Inbound{sharedIngressFixture(1, 18200, "same.example.com"), sharedIngressFixture(2, 18201, "same.example.com")}
	req := SharedIngressRequest{Groups: []SharedIngressRequest{
		{Port: &a, InboundIDs: []int{1}},
		{Port: &b, InboundIDs: []int{2}, IPv6: true},
	}}
	out, err := planSharedIngressRequest(rows, req)
	if err != nil || len(out.Blockers) != 0 || len(out.Groups) != 2 || len(out.Routes) != 2 {
		t.Fatalf("multi-group plan: %+v (%v)", out, err)
	}
	for _, token := range []string{"frontend shared_vpn_443", "frontend shared_vpn_2053", "bind [::]:2053 v4v6", "backend vpn_443_1", "backend vpn_2053_2"} {
		if !strings.Contains(out.Config, token) {
			t.Fatalf("missing %s", token)
		}
	}
	if strings.Count(out.Config, "\nglobal\n") > 0 || strings.Count(out.Config, "\ndefaults\n") != 1 {
		t.Fatal("duplicate global/default sections")
	}
	req.Groups[1].Port = &a
	out, err = planSharedIngressRequest(rows, req)
	if err != nil || len(out.Blockers) == 0 || out.Config != "" {
		t.Fatal("duplicate public port accepted")
	}
	req.Groups[1].Port = &b
	req.Groups[1].InboundIDs = []int{1}
	out, err = planSharedIngressRequest(rows, req)
	if err != nil || len(out.Blockers) == 0 || out.Config != "" {
		t.Fatal("duplicate inbound accepted")
	}
	req.Groups[1].InboundIDs = []int{2}
	rows[0].Port = b
	out, err = planSharedIngressRequest(rows, req)
	if err != nil || len(out.Blockers) == 0 || out.Config != "" {
		t.Fatal("public/backend collision accepted")
	}
}
