package service

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestAntiDPISharedIngressUnit(t *testing.T) {
	unit, err := renderSharedIngressUnit("/usr/sbin/haproxy")
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"ExecStartPre=/usr/sbin/haproxy -c -f " + sharedIngressConfigPath, "ExecStart=/usr/sbin/haproxy -W -db", "NoNewPrivileges=yes", "ProtectSystem=strict", "CAP_NET_BIND_SERVICE"} {
		if !strings.Contains(unit, token) {
			t.Fatalf("missing unit field %q", token)
		}
	}
	for _, path := range []string{"haproxy", "/tmp/haproxy\nExecStart=/bin/sh", "/tmp/../haproxy", "/usr/bin/other", "/tmp/%n/haproxy"} {
		if _, err := renderSharedIngressUnit(path); err == nil {
			t.Fatalf("unsafe unit path accepted: %q", path)
		}
	}
}

func TestAntiDPISharedIngressBinaryValidation(t *testing.T) {
	binary, err := exec.LookPath("haproxy")
	if err != nil {
		if os.Getenv("XUI_REQUIRE_HAPROXY") == "1" {
			t.Fatal(err)
		}
		t.Skip("HAProxy not installed")
	}
	for _, ipv6 := range []bool{false, true} {
		config := renderSharedIngressHAProxy([]telemtIngressProxyRoute{{id: 1, host: "vpn.example.com", address: "127.0.0.1:8443"}, {id: 2, host: "web.example.com", address: "[::1]:8444"}}, 8443, ipv6)
		if ipv6 != strings.Contains(string(config), "bind [::]:8443 v4v6") {
			t.Fatal("wrong IP family bind")
		}
		if diagnostic, err := checkSharedIngressBinary(context.Background(), binary, string(config)); err != nil {
			t.Fatalf("HAProxy rejected generated configuration: %s (%v)", diagnostic, err)
		}
	}
	multi := sharedIngressHAProxyHeader +
		renderSharedIngressSection([]telemtIngressProxyRoute{{id: 1, host: "same.example.com", address: "127.0.0.1:18200"}}, 443, false) +
		renderSharedIngressSection([]telemtIngressProxyRoute{{id: 2, host: "same.example.com", address: "127.0.0.1:18201"}}, 2053, true)
	if diagnostic, err := checkSharedIngressBinary(context.Background(), binary, multi); err != nil {
		t.Fatalf("multi-group config rejected: %s (%v)", diagnostic, err)
	}
	if _, err := checkSharedIngressBinary(context.Background(), binary, "this is not valid HAProxy syntax"); err == nil {
		t.Fatal("invalid configuration accepted")
	}
}
