package externalvpn

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestVetroffUpdatePlanValidatesActiveTLSOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux bundle launcher")
	}
	tmp := t.TempDir()
	binary := filepath.Join(tmp, "vetroff")
	capabilities := func(features string) {
		t.Helper()
		if err := os.WriteFile(binary, []byte("#!/bin/sh\n[ \"$1\" = version ] || exit 1\necho '{\"feature_stability\":{"+features+"}}'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	server := func(v VetroffSettings) *running {
		return &running{protocol: model.VetroffProxy, instance: Instance{Settings: Settings{Vetroff: &v}}}
	}
	outbound := func(s string) *managedOutbound {
		return &managedOutbound{raw: map[string]any{"protocol": "vetroff", "settings": map[string]any{"link": vetroffOutboundTestLink(s)}}}
	}
	tls := VetroffSettings{Transport: "vat", UserPolicy: VetroffUserPolicy{UDPPacketsPerSecond: 10}}
	servers := map[int]*running{1: server(tls), 2: server(VetroffSettings{Security: "reality"}), 3: {protocol: model.Pingtunnel}}
	client := outbound(`{"transport":"vat","bond_udp":true,"password":"do-not-log"}`)
	clients := map[string]*managedOutbound{"tls": client, "reality": outbound(`{"security":"reality","transport":"vat","bond_udp":true}`), "other": {raw: map[string]any{"protocol": "sudoku"}}}
	for _, features := range []string{"", `"udp-user-rate":"experimental"`, `"vat-udp":"experimental"`} {
		capabilities(features)
		plan, err := planVetroffUpdate(t.Context(), binary, servers, clients)
		if err == nil || len(plan.servers)+len(plan.clients) != 0 || strings.Contains(err.Error(), "do-not-log") {
			t.Fatal("partial upgrade of incompatible live profiles")
		}
	}
	capabilities(`"udp-user-rate":"experimental","vat-udp":"experimental"`)
	plan, err := planVetroffUpdate(t.Context(), binary, servers, clients)
	if err != nil || len(plan.servers) != 1 || plan.servers[0] != 1 || len(plan.clients) != 1 || plan.clients[0] != client {
		t.Fatalf("unrelated process included in swap: %v", err)
	}
	tls.QUICCongestion = "bbr"
	servers[1] = server(tls)
	if _, err := planVetroffUpdate(t.Context(), binary, servers, clients); err == nil {
		t.Fatal("accepted a binary without the active congestion profile")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := planVetroffUpdate(ctx, binary, nil, nil); err == nil {
		t.Fatal("canceled update proceeded")
	}
}
