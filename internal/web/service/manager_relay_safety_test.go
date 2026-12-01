package service

import (
	"net/netip"
	"os/exec"
	"strings"
	"testing"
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
		if strings.Count(script, "sport = :12345") != 2 || ports[0] != 23456 {
			t.Fatal("duplicate port or caller slice mutated")
		}
		if strings.Index(script, "is occupied by a local listener") > strings.Index(script, "trap rollback 0") {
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
