package zapret2

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMTProtoFirewallGenerationIsLocalAndExclusive(t *testing.T) {
	workers := []mtprotoWorker{{port: 8443, queue: 2500, profile: MTProtoProfileV2}, {port: 9443, queue: 2501, profile: MTProtoProfileV3}}
	batch := mtprotoFirewallBatch(true, workers)
	for _, s := range []string{"delete table inet xui_telemt_zapret2", "ports { 8443, 9443 }", "hook input", "hook output", "tcp dport 8443", "tcp sport 9443", "queue num 2501 bypass", "ct reply packets 1-40"} {
		if !strings.Contains(batch, s) {
			t.Fatalf("missing %s: %s", s, batch)
		}
	}
	if strings.Contains(batch, "hook forward") || strings.Contains(batch, "xui_zapret2 ") || strings.Contains(batch, "flush ruleset") {
		t.Fatal("unrelated traffic affected")
	}
	if _, err := normalizeMTProtoPlans([]MTProtoProfile{{Ports: []int{443}}, {Ports: []int{443}}}); err == nil {
		t.Fatal("duplicate port accepted")
	}
}

func TestMTProtoModernRuleScope(t *testing.T) {
	workers := []mtprotoWorker{
		{port: 8443, queue: 2500, profile: MTProtoProfileV6},
		{port: 9443, queue: 2501, profile: MTProtoProfileV31},
	}
	batch := mtprotoFirewallBatch(false, workers)
	if strings.Contains(batch, "tcp dport 8443") || strings.Count(batch, "queue num 2500 bypass") != 1 ||
		!strings.Contains(batch, "tcp sport 8443 ct direction reply tcp flags & (syn | ack) == syn,ack") {
		t.Fatal("v6 must queue only outgoing SYN+ACK")
	}
	for _, token := range []string{"ct original bytes 0-4096", "ct reply bytes 0-8192", "ct reply packets 1-16", "tcp sport 8443 meta mark & 0x40000000 != 0 counter notrack"} {
		if !strings.Contains(batch, token) {
			t.Fatalf("missing modern rule scope %s", token)
		}
	}
	if !verifyMTProtoRules(batch, workers) {
		t.Fatal("modern batch failed verification")
	}
	// Real nft -n output observed in the isolated Linux kernel test.
	numeric := strings.NewReplacer(
		"tcp flags & (syn | ack) == syn,ack ", "tcp flags & (0x2 | 0x10) == 0x2 | 0x10 ",
		"tcp flags & (fin | syn | rst) != 0 ", "tcp flags 0x1,0x2,0x4 ",
		"tcp flags & (fin | syn | rst) == 0 ", "tcp flags ! 0x1,0x2,0x4 ",
	).Replace(batch)
	if !verifyMTProtoRules(numeric, workers) {
		t.Fatal("numeric nft flag syntax rejected")
	}
	if verifyMTProtoRules(strings.Replace(numeric, "tcp flags ! 0x1,0x2,0x4 ", "tcp flags 0x1,0x2,0x4 ", 1), workers) {
		t.Fatal("inverted v3.1 data-scope rule verified")
	}
	if verifyMTProtoRules(strings.Replace(batch, "tcp flags & (syn | ack) == syn,ack ", "", 1), workers) {
		t.Fatal("unbounded v6 queue verified")
	}
	if verifyMTProtoRules(strings.Replace(batch, "ct reply bytes 0-8192 ", "", 1), workers) {
		t.Fatal("unbounded v3.1 queue verified")
	}
}

func TestMTProtoRejectsStalePortOnRollback(t *testing.T) {
	old := []mtprotoWorker{{port: 443}, {port: 8443}}
	if workersMatchRequestedPorts(old, []MTProtoProfile{{Ports: []int{443}}}) {
		t.Fatal("removed port retained")
	}
	if !workersMatchRequestedPorts(old, []MTProtoProfile{{Ports: []int{443}}, {Ports: []int{8443}}}) {
		t.Fatal("valid previous generation rejected")
	}
}

func TestMTProtoRuleVerification(t *testing.T) {
	workers := []mtprotoWorker{{port: 8443, queue: 2500, profile: MTProtoProfileV2}}
	for _, form := range []string{"queue num 2500 bypass", "queue flags bypass to 2500", "queue to 2500 bypass"} {
		rules := "hook input\ntcp dport 8443 ct direction original counter " + form + "\nhook output\ntcp sport 8443 ct direction reply counter " + form + "\n"
		if !verifyMTProtoRules(rules, workers) {
			t.Fatalf("valid queue representation rejected: %s", form)
		}
		if verifyMTProtoRules(rules+"tcp dport 9443 queue num 2501 bypass\n", workers) {
			t.Fatal("unexpected queue accepted")
		}
	}
	workers[0].profile = MTProtoProfileV3
	rules := "hook input\ntcp dport 8443 ct direction original ct original packets 1-40 counter queue flags bypass to 2500\n" +
		"hook output\ntcp sport 8443 ct direction reply ct reply packets 1-40 counter queue flags bypass to 2500\n"
	if !verifyMTProtoRules(rules, workers) {
		t.Fatal("correct v3 queue rejected")
	}
	numeric := strings.NewReplacer("ct direction original", "ct direction 0", "ct direction reply", "ct direction 1").Replace(rules)
	if !verifyMTProtoRules(numeric, workers) {
		t.Fatal("numeric conntrack direction rejected")
	}
	if verifyMTProtoRules(strings.Replace(rules, " ct reply packets 1-40", "", 1), workers) {
		t.Fatal("unbounded v3 queue accepted")
	}
	if verifyMTProtoRules(strings.Replace(rules, "ct direction reply", "ct direction original", 1), workers) {
		t.Fatal("wrong v3 queue direction accepted")
	}
}

func TestMTProtoKernelRules(t *testing.T) {
	if os.Getenv("XUI_MTPROTO_KERNEL_TEST") != "1" {
		t.Skip("requires isolated Linux network namespace")
	}
	self, err := os.Readlink("/proc/self/ns/net")
	if err != nil || os.Geteuid() != 0 || self == os.Getenv("XUI_MTPROTO_HOST_NETNS") || os.Getenv("XUI_MTPROTO_HOST_NETNS") == "" {
		t.Fatal("refusing host firewall mutations")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "nft", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("nft %v: %v %s", args, err, out)
		}
		return string(out)
	}
	run("add", "table", "inet", "mtproto_admin_test")
	before := run("-s", "list", "table", "inet", "mtproto_admin_test")
	apply := func(batch string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "nft", "-f", "-")
		cmd.Stdin = strings.NewReader(batch)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("nft transaction: %v %s", err, out)
		}
	}
	workers := []mtprotoWorker{{port: 8443, queue: 2500, profile: MTProtoProfileV2}, {port: 9443, queue: 2501, profile: MTProtoProfileV3}, {port: 10443, queue: 2502, profile: MTProtoProfileV6}, {port: 11443, queue: 2503, profile: MTProtoProfileV31}}
	apply(mtprotoFirewallBatch(false, workers))
	rules := run("-n", "list", "table", "inet", mtprotoTable)
	if !verifyMTProtoRules(rules, workers) {
		t.Fatalf("kernel rules not verified:\n%s", rules)
	}
	apply(mtprotoFirewallBatch(true, workers[:1]))
	rules = run("-n", "list", "table", "inet", mtprotoTable)
	if !verifyMTProtoRules(rules, workers[:1]) {
		t.Fatalf("replacement not verified:\n%s", rules)
	}
	apply(mtprotoFirewallBatch(true, nil))
	if strings.Contains(run("list", "tables"), mtprotoTable) {
		t.Fatal("owned table remains")
	}
	if run("-s", "list", "table", "inet", "mtproto_admin_test") != before {
		t.Fatal("administrator table changed")
	}
}

// Exercise the same staging helpers used for the real worker and upstream smoke test.
func TestMTProtoStagePermissions(t *testing.T) {
	stage, err := newMTProtoStage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stage, "34271.lua")
	if err := writeMTProtoLua(path, "-- generated profile"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		mode os.FileMode
	}{{stage, 0o711}, {path, 0o644}} {
		info, err := os.Stat(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != tc.mode {
			t.Fatalf("%s: mode %o, want %o", tc.path, info.Mode().Perm(), tc.mode)
		}
	}
}

func TestMTProtoConntrackAccounting(t *testing.T) {
	for _, initial := range []string{"0\n", "1\n", "invalid\n"} {
		path := filepath.Join(t.TempDir(), "nf_conntrack_acct")
		if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		err := ensureMTProtoConntrackAccounting(path)
		if initial == "invalid\n" {
			if err == nil {
				t.Fatal("unexpected value accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != "1\n" {
			t.Fatalf("accounting not enabled: %q, %v", raw, err)
		}
	}
	if err := ensureMTProtoConntrackAccounting(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing sysctl accepted")
	}
}

func TestMTProtoVerifiedWorkersAreIndependent(t *testing.T) {
	dead := make(chan struct{})
	close(dead)
	workers := []mtprotoWorker{
		{instance: &instance{done: dead}, port: 443, queue: 2500, profile: MTProtoProfileV2},
		{instance: &instance{done: make(chan struct{})}, port: 8443, queue: 2501, profile: MTProtoProfileV2},
	}
	rules := "hook input\ntcp dport 443 ct direction original counter queue num 2500 bypass\ntcp dport 8443 ct direction original counter queue num 2501 bypass\n" +
		"hook output\ntcp sport 443 ct direction reply counter queue num 2500 bypass\ntcp sport 8443 ct direction reply counter queue num 2501 bypass\n"
	got := verifiedMTProtoWorkers(rules, workers)
	if len(got) != 1 || got[8443] != MTProtoProfileV2 {
		t.Fatalf("unexpected verified ports: %v", got)
	}
}

func TestMTProtoConntrackModuleReadiness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nf_conntrack_acct")
	calls := 0
	load := func() error {
		calls++
		return os.WriteFile(path, []byte("0\n"), 0o600)
	}
	if err := ensureMTProtoConntrackModule(path, load); err != nil {
		t.Fatal(err)
	}
	if err := ensureMTProtoConntrackModule(path, load); err != nil || calls != 1 {
		t.Fatalf("available module must not be reloaded: calls=%d err=%v", calls, err)
	}
	if err := ensureMTProtoConntrackAccounting(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := ensureMTProtoConntrackModule(path, func() error { return os.ErrPermission }); err == nil {
		t.Fatal("unavailable conntrack module accepted")
	}
	if err := ensureMTProtoConntrackModule(path, func() error { return nil }); err == nil {
		t.Fatal("successful modprobe without sysctl accepted")
	}
}
