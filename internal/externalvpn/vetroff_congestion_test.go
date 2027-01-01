package externalvpn

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVetroffCongestionValidation(t *testing.T) {
	var legacy VetroffSettings
	if err := json.Unmarshal([]byte(`{"http3":false}`), &legacy); err != nil {
		t.Fatal(err)
	}
	conf := map[string]any{}
	legacy.configureServer(conf)
	if len(conf) != 0 || len(legacy.clientArgs()) != 0 || legacy.check(context.Background(), "missing", false) != nil {
		t.Fatal("old core must not need flags, fields or probes")
	}
	inst := vatInstance(t, t.TempDir())
	for _, key := range []string{"auto", "bbr", "bbr-aggressive", "bbr-conservative", "newreno", "vegas", "brutal", "brutal-fixed", "prague"} {
		inst.Settings.Vetroff.VetroffCongestion = VetroffCongestion{TCPCongestion: "bbr", QUICCongestion: key, BrutalMbps: 25}
		if err := validateVetroffOptions(inst); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	for _, bad := range []VetroffCongestion{
		{TCPCongestion: "brutal"},
		{TCPCongestion: "--help"},
		{QUICCongestion: "cubic"},
		{QUICCongestion: "brutal:20"},
		{QUICCongestion: "brutal"},
		{QUICCongestion: "brutal-fixed", BrutalMbps: -1},
		{QUICCongestion: "brutal", BrutalMbps: 10001},
	} {
		inst.Settings.Vetroff.VetroffCongestion = bad
		if validateVetroffOptions(inst) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if (VetroffCongestion{QUICCongestion: "bbr"}).validate(true, false, false) == nil {
		t.Fatal("missing H3 listener accepted")
	}
	if (VetroffCongestion{QUICCongestion: "prague"}).validate(true, true, true) == nil {
		t.Fatal("Prague accepted on Neqo")
	}
}

func TestVetroffCongestionServerAndLink(t *testing.T) {
	for _, reality := range []bool{false, true} {
		inst := vatInstance(t, t.TempDir())
		if reality {
			inst = realityTestInstance(t)
			inst.Settings.Vetroff.Transport = "h3-post"
		}
		v := inst.Settings.Vetroff
		v.VetroffCongestion = VetroffCongestion{TCPCongestion: "cubic", QUICCongestion: "brutal-fixed", BrutalMbps: 20}
		args, err := vetroffFiles(inst)
		if err != nil {
			t.Fatal(err)
		}
		if reality {
			command := strings.Join(args, " ")
			if !strings.Contains(command, "--tcp-congestion cubic --quic-congestion brutal-fixed:20") {
				t.Fatal("missing REALITY flags")
			}
		} else {
			data, err := os.ReadFile(args[2])
			var conf map[string]any
			if err != nil || json.Unmarshal(data, &conf) != nil || conf["tcp_congestion"] != "cubic" || conf["quic_congestion"] != "brutal-fixed:20" {
				t.Fatal("missing TLS options")
			}
		}
		link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "vetroff://"))
		if err != nil || strings.Contains(strings.ToLower(string(raw)), "congestion") || strings.Contains(string(raw), "brutal") {
			t.Fatal("local settings leaked into link")
		}
		opts := OutboundSettings{Link: link, VetroffCongestion: VetroffCongestion{QUICCongestion: "brutal", BrutalMbps: 10000}}
		if err := validateVetroffOutbound(opts); err != nil {
			t.Fatal(err)
		}
		if strings.Join(opts.clientArgs(), " ") != "--quic-congestion brutal:10000" {
			t.Fatal("wrong client rate")
		}
	}
}

func TestVetroffCongestionPreflight(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	ctx := context.Background()
	binary := filepath.Join(t.TempDir(), "vetroff")
	cc := VetroffCongestion{TCPCongestion: "reno", QUICCongestion: "brutal", BrutalMbps: 1}
	if cc.check(ctx, binary, false) == nil {
		t.Fatal("accepted missing core")
	}
	const catalog = `[{"id":"reno","transport":"tcp","available":true},{"id":"brutal","transport":"quic","available":true,"requires_mbps":true,"backends":["quic-go"]}]`
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(binary, []byte(`#!/bin/sh
[ "$*" = "congestion --json" ] || exit 3
echo '`+data+`'
`), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(catalog)
	if err := cc.check(ctx, binary, false); err != nil {
		t.Fatal(err)
	}
	if cc.check(ctx, binary, true) == nil {
		t.Fatal("accepted wrong backend")
	}
	for _, bad := range []string{"sensitive", "[]", strings.Replace(catalog, "true", "false", 1), strings.Replace(catalog, "requires_mbps", "unknown", 1)} {
		write(bad)
		if err := cc.check(ctx, binary, false); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("unsafe catalog check")
		}
	}
}
