package service

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestManagerRelaySafetyPreflight(t *testing.T) {
	ports := []int{23456, 12345, 12345}
	for _, ip := range []string{"203.0.113.5", "2001:db8::5"} {
		script, err := managerRelayScript(7, netip.MustParseAddr(ip), ports, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{"flock -w 10 9", "is occupied by a local listener", "is owned by another relay", "trap rollback 0", "relay rollback incomplete", "--ctstate DNAT --ctdir ORIGINAL", "--ctstate DNAT --ctdir REPLY", "sh -n \"$backup/new-script\""} {
			if !strings.Contains(script, fragment) {
				t.Fatalf("missing %q", fragment)
			}
		}
		if strings.Count(script, "sport = :12345") != 6 || ports[0] != 23456 {
			t.Fatal("duplicate port or caller slice mutated")
		}
		if strings.Index(script, "is occupied by a local listener") > strings.LastIndex(script, "trap rollback 0") {
			t.Fatal("preflight must precede deployment")
		}
		if sh, err := exec.LookPath("sh"); err == nil {
			cmd := exec.Command(sh, "-n")
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("invalid shell script: %v: %s", err, out)
			}
		}
	}
	for _, ip := range []string{"127.0.0.1", "0.0.0.0", "fe80::1%eth0"} {
		if _, err := managerRelayScript(7, netip.MustParseAddr(ip), nil, true); err == nil {
			t.Fatalf("accepted unsafe address %s", ip)
		}
	}
}

func TestManagerRelayDiagnosticBound(t *testing.T) {
	var d managerRelayDiagnostic
	p := []byte(strings.Repeat("x", 5000))
	if n, err := d.Write(p); n != len(p) || err != nil {
		t.Fatalf("write: %d %v", n, err)
	}
	_, _ = d.Write(p)
	if d.Len() != 4096 {
		t.Fatalf("diagnostic length: %d", d.Len())
	}
}

func TestManagerRelayRestoreBatches(t *testing.T) {
	for _, tc := range []struct{ ip, restore string }{
		{"203.0.113.5", "iptables-restore"},
		{"2001:db8::5", "ip6tables-restore"},
	} {
		script, err := managerRelayScript(9, netip.MustParseAddr(tc.ip), []int{443}, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{"*nat\n:XMGR_9D", "*filter\n:XMGR_9", tc.restore + " --wait 5 --noflush --test", tc.restore + " --wait 5 --noflush <", "Wants=network-online.target"} {
			if !strings.Contains(script, fragment) {
				t.Fatalf("missing %q", fragment)
			}
		}
		validate := strings.LastIndex(script, "--noflush --test")
		apply := strings.Index(script, "--noflush <")
		if validate < 0 || apply < validate {
			t.Fatal("both restore batches must be validated before applying")
		}
		if strings.Contains(script, "-t nat -F XMGR_9D\n") {
			t.Fatal("live chain flush before applying restore batch")
		}
	}
}

func TestManagerRelayHealthReadOnly(t *testing.T) {
	script, err := managerRelayScript(9, netip.MustParseAddr("203.0.113.5"), []int{443}, true)
	if err != nil {
		t.Fatal(err)
	}
	start := strings.LastIndex(script, "if [ \"$#\" -gt 0 ] && [ \"$1\" = --check ]; then")
	if start < 0 {
		t.Fatal("missing check mode")
	}
	end := strings.Index(script[start:], "  exit 0\nfi\n")
	if end < 0 {
		t.Fatal("missing check mode exit")
	}
	check := script[start : start+end]
	for _, fragment := range []string{"sysctl -n net.ipv4.ip_forward", "-C PREROUTING -j XMGR_9D", "-C XMGR_9D -p tcp", "-C XMGR_9S -p udp", "[ \"$count\" -eq 4 ]", "exit 42"} {
		if !strings.Contains(check, fragment) {
			t.Fatalf("missing %q", fragment)
		}
	}
	for _, fragment := range []string{"sysctl -w", "-restore", " -F ", " -A "} {
		if strings.Contains(check, fragment) {
			t.Fatalf("check mutates state: %q", fragment)
		}
	}
	probe, err := managerRelayHealthScript(9, managerRelayFingerprint(netip.MustParseAddr("203.0.113.5"), []int{443}))
	if err != nil || !strings.Contains(probe, "relay-9.sh --check") || !strings.Contains(probe, "is-active --quiet") {
		t.Fatalf("bad health probe: %v %s", err, probe)
	}
	if _, err := managerRelayHealthScript(0, ""); err == nil {
		t.Fatal("accepted invalid relay ID")
	}
}

func TestManagerRelayNativeBackend(t *testing.T) {
	for _, addr := range []string{"203.0.113.5", "2001:db8::5"} {
		script, err := managerRelayScript(9, netip.MustParseAddr(addr), []int{443}, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{"# XUI_RELAY_BACKEND_NFT", "foreign nftables table present", "nft --check --file", "nft --file", "fib daddr type local", "ct status dnat", "xui_relay_9", "nft --stateless --numeric", "iptables"} {
			if !strings.Contains(script, fragment) {
				t.Fatalf("missing %q", fragment)
			}
		}
		if strings.Contains(script, "flush ruleset") {
			t.Fatal("must not flush foreign tables")
		}
	}
}

func TestManagerRelayGeneratedScriptsSyntax(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell unavailable")
	}
	for _, addr := range []string{"203.0.113.5", "2001:db8::5"} {
		for _, install := range []bool{true, false} {
			for _, ports := range [][]int{nil, {443, 8443}} {
				script, err := managerRelayScript(9, netip.MustParseAddr(addr), ports, install)
				if err != nil {
					t.Fatal(err)
				}
				parts := []string{script}
				for _, match := range regexp.MustCompile(`(?s)<<'XUI_RULES'\n(.*?)\nXUI_RULES\n`).FindAllStringSubmatch(script, -1) {
					parts = append(parts, match[1])
				}
				if install && len(parts) != 4 {
					t.Fatalf("expected outer and three inner scripts, got %d", len(parts))
				}
				for _, part := range parts {
					cmd := exec.Command(sh, "-n")
					cmd.Stdin = strings.NewReader(part)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("shell syntax: %v: %s", err, out)
					}
				}
			}
		}
	}
}

func TestManagerRelayFirewallCompatibility(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell unavailable")
	}
	for _, tc := range []struct {
		name, tables, panel string
		want                bool
	}{
		{"empty", "", "", true},
		{"owned", "table ip xui_relay_9", "", true},
		{"input only", "table inet xui_firewall", "type filter hook input priority 100; policy drop;", true},
		{"coexist", "table inet xui_firewall\ntable ip xui_relay_9", "type filter hook input priority 100; policy drop;", true},
		{"forward", "table inet xui_firewall", "type filter hook input priority 100; policy drop;\ntype filter hook forward priority 0; policy drop;", false},
		{"unknown", "table inet other", "", false},
		{"other relay", "table ip xui_relay_10", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := "nft() { if [ \"$1\" = list ]; then printf '%s\\n' \"$TABLES\"; else printf '%s\\n' \"$PANEL\"; fi; }\n"
			cmd := exec.Command(sh, "-c", mock+managerRelayNFTCompatibility(netip.MustParseAddr("203.0.113.5"), 9)+"relay_nft_compatible\n")
			cmd.Env = append(cmd.Environ(), "TABLES="+tc.tables, "PANEL="+tc.panel)
			if err := cmd.Run(); (err == nil) != tc.want {
				t.Fatalf("compatibility = %v, want %v", err == nil, tc.want)
			}
		})
	}
}

func TestManagerRelayDesiredFingerprint(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.5")
	ports := []int{8443, 443, 443}
	digest := managerRelayFingerprint(ip, ports)
	if len(digest) != 64 || ports[0] != 8443 || digest != managerRelayFingerprint(ip, []int{443, 8443}) {
		t.Fatal("fingerprint must be canonical without modifying caller ports")
	}
	if digest == managerRelayFingerprint(ip, []int{443}) || digest == managerRelayFingerprint(netip.MustParseAddr("203.0.113.6"), ports) {
		t.Fatal("desired configuration change was ignored")
	}
	script, err := managerRelayScript(9, ip, ports, true)
	if err != nil || strings.Count(script, "# XUI_RELAY_CONFIG "+digest) != 3 {
		t.Fatalf("all backend scripts must carry the desired fingerprint: %v", err)
	}
	probe, err := managerRelayHealthScript(9, digest)
	if err != nil || !strings.Contains(probe, "grep -Fxq '# XUI_RELAY_CONFIG "+digest+"'") {
		t.Fatalf("health probe misses desired state: %v", err)
	}
	if _, err := managerRelayHealthScript(9, "'; exit 0; #"); err == nil {
		t.Fatal("invalid fingerprint accepted")
	}
}

// Kernel tests deliberately never execute the deployment wrapper (systemd
// and /etc). Run only in an explicitly isolated network namespace. The
// embedded service script is exactly what production would install.
func managerRelayKernelTest(t *testing.T, native bool, address string) {
	t.Helper()
	if os.Getenv("XUI_RELAY_KERNEL_TEST") != "1" {
		t.Skip("requires explicit isolated Linux network namespace")
	}
	host := os.Getenv("XUI_RELAY_HOST_NETNS")
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || host == "" || current == host {
		t.Fatal("refusing to alter host network rules")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, name, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, out)
		}
		return string(out)
	}
	ip := netip.MustParseAddr(address)
	family, ipt := "ip", "iptables"
	if ip.Is6() {
		family, ipt = "ip6", "ip6tables"
	}
	// Preserve a real unrelated input rule across every relay update.
	if native {
		run("nft", "add", "table", "inet", managedNftTable)
		run("nft", "add", "chain", "inet", managedNftTable, "input", "{ type filter hook input priority 100; policy accept; }")
		run("nft", "add", "rule", "inet", managedNftTable, "input", "tcp", "dport", "32123", "accept")
	} else {
		run(ipt, "-N", "RELAY_TEST_UNRELATED")
		run(ipt, "-A", "RELAY_TEST_UNRELATED", "-p", "tcp", "--dport", "32123", "-j", "ACCEPT")
	}
	foreign := func() string {
		if native {
			return run("nft", "--stateless", "--numeric", "list", "table", "inet", managedNftTable)
		}
		return run(ipt, "-S", "RELAY_TEST_UNRELATED")
	}
	before := foreign()
	path := filepath.Join(t.TempDir(), "relay.sh")
	installScript := func(ports []int) {
		t.Helper()
		script, err := managerRelayScript(9, ip, ports, true)
		if err != nil {
			t.Fatal(err)
		}
		matches := regexp.MustCompile(`(?s)<<'XUI_RULES'\n(.*?)\nXUI_RULES\n`).FindAllStringSubmatch(script, -1)
		if len(matches) != 3 {
			t.Fatalf("unexpected generated scripts: %d", len(matches))
		}
		selected := matches[2][1]
		if native {
			selected = matches[0][1]
		}
		// Keep persistent native health state in the test's temporary directory.
		selected = strings.ReplaceAll(selected, "/etc/3x-ui-manager/relay-9.sh", path)
		if err := os.WriteFile(path, []byte(selected+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run("sh", path)
	}
	check := func(wantDrift bool) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "sh", path, "--check")
		out, err := cmd.CombinedOutput()
		if wantDrift {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 42 {
				t.Fatalf("expected drift (42), got %v: %s", err, out)
			}
		} else if err != nil {
			t.Fatalf("health check failed: %v: %s", err, out)
		}
		if after := foreign(); after != before {
			t.Fatal("relay modified unrelated input rules")
		}
	}
	installScript([]int{443, 8443})
	check(false)
	// Reapply and verify idempotence; then remove a rule as a firewall
	// reload might do and verify the check detects it.
	installScript([]int{443, 8443})
	check(false)
	if native {
		run("nft", "flush", "chain", family, "xui_relay_9", "prerouting")
	} else {
		run(ipt, "-t", "nat", "-F", "XMGR_9D")
	}
	check(true)
	installScript([]int{443})
	check(false)
	if native {
		rules := run("nft", "--numeric", "list", "table", family, "xui_relay_9")
		if strings.Contains(rules, "8443") {
			t.Fatal("retired port still present")
		}
	} else {
		rules := run(ipt, "-t", "nat", "-S", "XMGR_9D")
		if strings.Contains(rules, "8443") {
			t.Fatal("retired port still present")
		}
	}
}

func TestManagerRelayKernelNFTIPv4(t *testing.T) {
	managerRelayKernelTest(t, true, "203.0.113.5")
}

func TestManagerRelayKernelNFTIPv6(t *testing.T) {
	managerRelayKernelTest(t, true, "2001:db8::5")
}

func TestManagerRelayKernelIPTablesIPv4(t *testing.T) {
	managerRelayKernelTest(t, false, "203.0.113.5")
}

func TestManagerRelayKernelIPTablesIPv6(t *testing.T) {
	managerRelayKernelTest(t, false, "2001:db8::5")
}
