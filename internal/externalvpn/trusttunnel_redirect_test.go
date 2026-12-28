package externalvpn

import (
	"os"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func redirectFixture() Instance {
	return Instance{
		ID: 42, Protocol: model.TrustTunnel, Listen: "127.0.0.1", Port: 18200,
		TrustTunnelQUICBind: "0.0.0.0:443",
		Settings:            Settings{Hostname: "vpn.example", TrustTunnelQUICBind: "0.0.0.0:443"},
	}
}

func TestTrustTunnelOfficialRedirectPlan(t *testing.T) {
	inst := redirectFixture()
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Table != "xui_tt_42" || plan.PublicBind != "0.0.0.0:443" ||
		plan.InternalBind != "0.0.0.0:18200" || plan.Instance.TrustTunnelQUICBind != "" ||
		plan.Instance.Settings.TrustTunnelQUICBind != "" || plan.Instance.Settings.TrustTunnelTCPOnly {
		t.Fatalf("unexpected runtime plan: %+v", plan)
	}
	if inst.Bind() != "127.0.0.1:18200" || inst.TrustTunnelQUICBind != "0.0.0.0:443" {
		t.Fatal("persistent instance changed")
	}
	cfg, err := renderTrustTunnelEndpointConfig(plan.InternalBind, "/tmp/test-credentials", "127.0.0.1:12345", "127.0.0.1:12346", trustTunnelCombined)
	if err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"http1", "http2", "quic"} {
		if !strings.Contains(cfg, "[listen_protocols."+protocol+"]") {
			t.Fatalf("official endpoint missing %s", protocol)
		}
	}
}

func TestTrustTunnelOfficialRedirectGuard(t *testing.T) {
	inst := redirectFixture()
	inst.TrustTunnelQUICBind = "192.0.2.12:443"
	inst.Settings.TrustTunnelQUICBind = inst.TrustTunnelQUICBind
	rules, err := renderTrustTunnelRedirectRules(inst)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"add table ip xui_tt_42",
		"fib daddr type local ip daddr 192.0.2.12 udp dport 443 redirect to :18200",
		"iifname != \"lo\" tcp dport 18200 drop",
		"udp dport 18200 ct status dnat ct original proto-dst 443 ct original ip daddr 192.0.2.12 return",
		"iifname != \"lo\" udp dport 18200 drop",
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("missing rule %q", want)
		}
	}
	if strings.Contains(rules, "flush ruleset") {
		t.Fatal("planner must not flush operator firewall")
	}
}

func TestTrustTunnelOfficialRedirectRejectsUnsupported(t *testing.T) {
	for _, change := range []func(*Instance){
		func(i *Instance) { i.ID = 0 },
		func(i *Instance) { i.Port = 443 },
		func(i *Instance) { i.TrustTunnelQUICBind = "[fe80::1]:443" },
		func(i *Instance) { i.TrustTunnelQUICBind = "127.0.0.1:443" },
		func(i *Instance) { i.TrustTunnelQUICBind = "0.0.0.0:0" },
		func(i *Instance) { i.TrustTunnelQUICBind = "0.0.0.0:65536" },
		func(i *Instance) { i.Settings.TrustTunnelTCPOnly = true },
		func(i *Instance) { i.Listen = "0.0.0.0" },
	} {
		inst := redirectFixture()
		change(&inst)
		if _, err := planTrustTunnelRedirect(inst); err == nil {
			t.Errorf("accepted unsafe instance: %+v", inst)
		}
	}
}

// The privileged smoke test exports the exact production planner output,
// rather than maintaining an independent handwritten nft fixture.
func TestTrustTunnelExportRedirectRules(t *testing.T) {
	path := os.Getenv("XUI_TEST_TRUSTTUNNEL_RULES")
	if path == "" {
		t.Skip("namespace smoke test only")
	}
	inst := redirectFixture()
	inst.TrustTunnelQUICBind = trustTunnelNamespaceBind()
	inst.Settings.TrustTunnelQUICBind = inst.TrustTunnelQUICBind
	rules, err := renderTrustTunnelRedirectRules(inst)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
}

func trustTunnelNamespaceBind() string {
	if os.Getenv("XUI_TEST_TRUSTTUNNEL_FAMILY") == "inet" {
		return "[2001:db8::1]:443"
	}
	return "192.0.2.1:443"
}

func TestTrustTunnelOfficialIPv6RedirectPlan(t *testing.T) {
	inst := redirectFixture()
	inst.TrustTunnelQUICBind = "[2001:db8::1]:443"
	inst.Settings.TrustTunnelQUICBind = inst.TrustTunnelQUICBind
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil || plan.Family != "inet" || plan.InternalBind != "[::]:18200" {
		t.Fatal(plan, err)
	}
	rules, err := renderTrustTunnelRedirectRules(inst)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"add table inet xui_tt_42",
		"ip6 daddr 2001:db8::1 udp dport 443",
		"ct original ip6 daddr 2001:db8::1 return",
		"iifname != \"lo\" tcp dport 18200 drop",
		"iifname != \"lo\" udp dport 18200 drop",
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("missing rule %q", want)
		}
	}
}

func TestTrustTunnelIPv6WildcardDoesNotCaptureIPv4(t *testing.T) {
	inst := redirectFixture()
	inst.TrustTunnelQUICBind = "[::]:443"
	inst.Settings.TrustTunnelQUICBind = inst.TrustTunnelQUICBind
	rules, err := renderTrustTunnelRedirectRules(inst)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rules, "meta nfproto ipv6 udp dport 443 redirect") ||
		!strings.Contains(rules, "ct original proto-dst 443 meta nfproto ipv6 return") {
		t.Fatal("IPv6 wildcard must not capture IPv4", rules)
	}
}

func TestTrustTunnelOfficialCustomPublicPorts(t *testing.T) {
	for _, bind := range []string{"0.0.0.0:2053", "[::]:2053", "192.0.2.12:2053", "[2001:db8::1]:2053"} {
		inst := redirectFixture()
		inst.TrustTunnelQUICBind = bind
		inst.Settings.TrustTunnelQUICBind = bind
		if err := checkTrustTunnelRedirectBind(bind); err != nil {
			t.Fatal(err)
		}
		rules, err := renderTrustTunnelRedirectRules(inst)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rules, "udp dport 2053 redirect to :18200") ||
			!strings.Contains(rules, "ct original proto-dst 2053 ") ||
			strings.Contains(rules, "proto-dst 443") {
			t.Fatalf("wrong custom port rules for %s: %s", bind, rules)
		}
	}
}
