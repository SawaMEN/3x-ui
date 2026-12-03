//go:build linux

package antidpi

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// These tests are explicitly enabled only in a dedicated Linux network
// namespace created by the CI workflow. Never execute against a host ruleset.
func requireAntiDPINamespace(t *testing.T) {
	t.Helper()
	if os.Getenv("XUI_ANTIDPI_KERNEL_TEST") != "1" {
		t.Skip("requires isolated Linux network namespace")
	}
	self, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	host := os.Getenv("XUI_ANTIDPI_HOST_NETNS")
	if host == "" || self == host {
		t.Fatal("refusing to alter host network namespace")
	}
}

func kernelCommand(t *testing.T, input string, binary string, args ...string) string {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", binary, args, err, out)
	}
	return string(out)
}

func kernelPlan() NFTPlan {
	return NFTPlan{
		Mode: "observe", Ports: []int{443, 8443},
		Networks: []string{"192.0.2.0/24", "192.0.2.0/25", "2001:db8::/32"},
		Allow:    []string{"192.0.2.1", "2001:db8::1"},
		GeoNew:   []string{"192.0.2.0/24", "2001:db8::/32"},
	}
}

func TestKernelNFTLifecycle(t *testing.T) {
	requireAntiDPINamespace(t)
	kernelCommand(t, "table inet xui_test_unrelated {}\n", "nft", "-f", "-")
	defer kernelCommand(t, "delete table inet xui_test_unrelated\n", "nft", "-f", "-")
	plan := kernelPlan()
	for _, mode := range []string{"observe", "filter", "observe"} {
		plan.Mode = mode
		tables := kernelCommand(t, "", "nft", "list", "tables")
		script, hash, err := NFTScript(plan, strings.Contains(tables, "table inet "+NFTTable))
		if err != nil {
			t.Fatal(err)
		}
		kernelCommand(t, script, "nft", "-c", "-f", "-")
		kernelCommand(t, script, "nft", "-f", "-")
		out := kernelCommand(t, "", "nft", "-j", "-t", "list", "table", "inet", NFTTable)
		if !strings.Contains(out, NFTOwner+hash+":"+mode+":geo") {
			t.Fatal("missing generation marker")
		}
	}
	kernelCommand(t, "delete table inet "+NFTTable+"\n", "nft", "-f", "-")
	tables := kernelCommand(t, "", "nft", "list", "tables")
	if strings.Contains(tables, "table inet "+NFTTable) || !strings.Contains(tables, "table inet xui_test_unrelated") {
		t.Fatal("unexpected tables after removal")
	}
}

func TestKernelLegacyLifecycle(t *testing.T) {
	requireAntiDPINamespace(t)
	plan := kernelPlan()
	binaries := []string{"iptables-legacy", "ip6tables-legacy"}
	restore := []string{"iptables-legacy-restore", "ip6tables-legacy-restore"}
	for _, binary := range binaries {
		kernelCommand(t, "", binary, "-N", "XUI-TEST-UNRELATED")
	}
	var previous [2]LegacyFamily
	hook := "-A INPUT -m comment --comment " + LegacyHook + " -j " + LegacyChain
	for _, mode := range []string{"observe", "filter", "observe"} {
		plan.Mode = mode
		families, hash, err := LegacyPlan(plan)
		if err != nil {
			t.Fatal(err)
		}
		for i, family := range families {
			for _, set := range family.Sets {
				kernelCommand(t, "", "ipset", "create", set.Name, "hash:net", "family", set.Family)
				var data strings.Builder
				for _, entry := range set.Entries {
					data.WriteString("add " + set.Name + " " + entry + "\n")
				}
				kernelCommand(t, data.String(), "ipset", "restore")
			}
			script := "*filter\n"
			if len(previous[i].Rules) == 0 {
				script += "-N " + LegacyChain + "\n"
			} else {
				script += strings.Replace(hook, "-A ", "-D ", 1) + "\n-F " + LegacyChain + "\n"
			}
			script += strings.Join(family.Rules, "\n") + "\n" + hook + "\nCOMMIT\n"
			kernelCommand(t, script, restore[i], "--noflush", "--test")
			kernelCommand(t, script, restore[i], "--noflush")
			out := kernelCommand(t, "", binaries[i], "-S", LegacyChain)
			if !strings.Contains(out, NFTOwner+hash+":"+mode) {
				t.Fatal("missing legacy generation marker")
			}
			for _, set := range previous[i].Sets {
				kernelCommand(t, "", "ipset", "destroy", set.Name)
			}
		}
		previous = families
	}
	for i, family := range previous {
		script := "*filter\n" + strings.Replace(hook, "-A ", "-D ", 1) + "\n-F " + LegacyChain + "\n-X " + LegacyChain + "\nCOMMIT\n"
		kernelCommand(t, script, restore[i], "--noflush")
		out := kernelCommand(t, "", binaries[i], "-S")
		if strings.Contains(out, LegacyChain) || !strings.Contains(out, "-N XUI-TEST-UNRELATED") {
			t.Fatal("unexpected legacy rules after removal")
		}
		for _, set := range family.Sets {
			kernelCommand(t, "", "ipset", "destroy", set.Name)
		}
		kernelCommand(t, "", binaries[i], "-X", "XUI-TEST-UNRELATED")
	}
}
