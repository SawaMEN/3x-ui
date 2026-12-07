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
