//go:build linux

package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

const isolationTestGeneration = "d0123456789abcdef0123456789abcd0"

func TestNativeIsolationSubnetAvoidsHostRoutes(t *testing.T) {
	gen := isolationTestGeneration
	first, err := nativeIsolationSubnet(gen, nil)
	if err != nil || first.Bits() != 30 || !first.Addr().IsPrivate() {
		t.Fatalf("invalid allocation: %v %v", first, err)
	}
	second, err := nativeIsolationSubnet(gen, []netip.Prefix{first, netip.MustParsePrefix("0.0.0.0/0")})
	if err != nil || second.Overlaps(first) {
		t.Fatal("allocated an overlapping subnet")
	}
	pools := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16")}
	if _, err := nativeIsolationSubnet(gen, pools); err == nil {
		t.Fatal("overlapping all private pools must fail closed")
	}
	if _, err := nativeIsolationSubnet("foreign", nil); err == nil {
		t.Fatal("invalid generation accepted")
	}
}

func isolationTestRecord() nativeIsolationRecord {
	return nativeIsolationRecord{Generation: isolationTestGeneration, Subnet: "10.1.2.0/30", Egress: "wan0"}
}

func TestNativeIsolationFirewallOwnershipAndIntegrity(t *testing.T) {
	r := isolationTestRecord()
	host, _, table := nativeIsolationNames(r.Generation)
	script, err := nativeIsolationFirewallScript(r)
	if err != nil || !strings.Contains(script, "create table inet "+table) ||
		!strings.Contains(script, `iifname "`+host+`" drop`) ||
		!strings.Contains(script, `oifname "wan0" ip saddr 10.1.2.2 masquerade`) ||
		strings.Count(script, "comment") != 6 || strings.Contains(script, "flush") {
		t.Fatalf("unexpected firewall plan: %v", err)
	}
	objects := []map[string]any{{"table": map[string]string{"family": "inet", "name": table}}}
	for _, spec := range []struct {
		name  string
		count int
	}{{"host_input", 1}, {"transit", 4}, {"egress_nat", 1}} {
		objects = append(objects, map[string]any{"chain": map[string]string{"family": "inet", "table": table, "name": spec.name}})
		for range spec.count {
			objects = append(objects, map[string]any{"rule": map[string]any{"family": "inet", "table": table, "chain": spec.name, "comment": nativeInterfaceAliasPrefix + r.Generation, "expr": []any{map[string]any{"drop": nil}}}})
		}
	}
	encode := func() []byte {
		data, err := json.Marshal(map[string]any{"nftables": objects})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	initial, err := nativeFirewallIdentity(encode(), table, r.Generation)
	if err != nil {
		t.Fatal(err)
	}
	last := objects[len(objects)-1]["rule"].(map[string]any)
	last["expr"] = []any{map[string]any{"accept": nil}}
	changed, err := nativeFirewallIdentity(encode(), table, r.Generation)
	if err != nil || initial == changed {
		t.Fatal("firewall mutation was not detected")
	}
	last["comment"] = "foreign"
	if _, err := nativeFirewallIdentity(encode(), table, r.Generation); err == nil {
		t.Fatal("foreign rule accepted")
	}
	objects = objects[:len(objects)-1]
	if _, err := nativeFirewallIdentity(encode(), table, r.Generation); err == nil {
		t.Fatal("incomplete table accepted")
	}
	r.Egress = `bad"name`
	if _, err := nativeIsolationFirewallScript(r); err == nil {
		t.Fatal("untrusted interface accepted")
	}
}

func TestNativeIsolationDNSAndJournal(t *testing.T) {
	for _, dns := range []string{"127.0.0.53:53", "0.0.0.0:53", "[::1]:53", "1.1.1.1:54", "169.254.1.1:53", "224.1.2.3:53", "invalid"} {
		if _, err := nativeIsolationDNS([]byte(`{"net":{"dns":"` + dns + `"}}`)); err == nil {
			t.Fatalf("accepted DNS %s", dns)
		}
	}
	if dns, err := nativeIsolationDNS([]byte(`{"net":{"dns":"1.1.1.1:53"}}`)); err != nil || dns != "1.1.1.1" {
		t.Fatal("valid DNS rejected")
	}
	r := isolationTestRecord()
	dir := filepath.Join(t.TempDir(), nativeIsolationDirPrefix+r.Generation)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeIsolationJournal(dir, r); err != nil {
		t.Fatal(err)
	}
	if got, err := readNativeIsolationJournal(dir); err != nil || got != r {
		t.Fatalf("journal round trip: %v %v", got, err)
	}
	if err := writeNativeIsolationJournal(dir, r); err == nil {
		t.Fatal("journal overwrite accepted")
	}
	if err := os.Chmod(filepath.Join(dir, nativeIsolationJournal), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readNativeIsolationJournal(dir); err == nil {
		t.Fatal("public journal accepted")
	}
}

// Run only in a private CI net/mount namespace with sysfs mounted from
// that namespace. The synthetic WAN is another private net namespace;
// all traffic remains on the VM and never contacts a provider.
func TestNativeLinuxIsolatedDriverKernel(t *testing.T) {
	if os.Getenv("OLCRTC_NATIVE_KERNEL_TEST") != "1" {
		t.Skip("requires isolated Linux network namespace")
	}
	fixture := os.Getenv("OLCRTC_NATIVE_ISOLATED_FIXTURE")
	if !filepath.IsAbs(fixture) || os.Geteuid() != 0 {
		t.Fatal("missing privileged test fixture")
	}
	self, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	init, err := os.Readlink("/proc/1/ns/net")
	if err != nil || self == init {
		t.Fatal("refusing to alter host network")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	host, err := netlink.NewHandle(unix.NETLINK_ROUTE)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	external := exec.Command("sleep", "60")
	external.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWNET, Pdeathsig: syscall.SIGKILL}
	if err := external.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = external.Process.Kill(); _ = external.Wait() }()
	ns, err := os.Open("/proc/" + strconv.Itoa(external.Process.Pid) + "/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	peer, err := netlink.NewHandleAt(netns.NsHandle(ns.Fd()), unix.NETLINK_ROUTE)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	veth := netlink.NewVeth(netlink.LinkAttrs{Name: "testwan0", MTU: 1500})
	veth.PeerName = "testwan1"
	veth.PeerNamespace = netlink.NsFd(ns.Fd())
	if err := host.LinkAdd(veth); err != nil {
		t.Fatal(err)
	}
	h, err := host.LinkByName("testwan0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.LinkDel(h)
	p, err := peer.LinkByName("testwan1")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		handle *netlink.Handle
		link   netlink.Link
		ip     string
	}{{host, h, "192.0.2.1/24"}, {peer, p, "192.0.2.2/24"}} {
		addr, err := netlink.ParseAddr(target.ip)
		if err != nil {
			t.Fatal(err)
		}
		if err := target.handle.AddrAdd(target.link, addr); err != nil {
			t.Fatal(err)
		}
		if err := target.handle.LinkSetUp(target.link); err != nil {
			t.Fatal(err)
		}
	}
	if err := host.RouteAdd(&netlink.Route{LinkIndex: h.Attrs().Index, Gw: net.ParseIP("192.0.2.2").To4()}); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "received")
	server := exec.Command("nsenter", "--net=/proc/self/fd/3", "--", fixture, "serve", marker)
	server.ExtraFiles = []*os.File{ns}
	server.Stderr = os.Stderr
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Process.Kill(); _ = server.Wait() }()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	loc := testNativeRoomDocument(t).config.Clients[0].Locations[0]
	loc.Endpoint.RoomID = "https://192.0.2.2:18090/fixture"
	cfg, err := renderNativeRoom(loc, root)
	if err != nil {
		t.Fatal(err)
	}
	plan := nativeRoomPlan{clientID: "alice", config: cfg, wireSpeedMbps: 10}
	driver := nativeLinuxIsolatedDriver{engine: fixture, root: root}
	proc, err := driver.StartIsolated(ctx, plan)
	if err != nil {
		if proc != nil {
			_ = proc.Stop(ctx)
		}
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := proc.Stop(c); err != nil {
			t.Error(err)
		}
	}()
	gen, name, index := proc.quotaInterface()
	if !proc.Running() || !proc.ownsQuotaInterface() || proc.enforcedRoomSpeedMbps() != 10 {
		t.Fatal("unverified room admission")
	}
	record, err := readNativeIsolationJournal(filepath.Join(root, nativeIsolationDirPrefix+gen))
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(marker)
		ip, _, splitErr := net.SplitHostPort(string(data))
		counters, countErr := readNativeInterfaceCounters("/sys/class/net", name, index)
		if err == nil && splitErr == nil && ip == "192.0.2.1" && countErr == nil && counters.tx >= 32768 && counters.rx > 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("fixture traffic/NAT/counters not verified: %v %v %v", err, splitErr, countErr)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := proc.quiesceQuotaInterface(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	before, err := readNativeInterfaceCounters("/sys/class/net", name, index)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	after, err := readNativeInterfaceCounters("/sys/class/net", name, index)
	if err != nil || before != after || !proc.ownsQuotaInterface() {
		t.Fatal("quiescing did not preserve stable counters")
	}
	if err := proc.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = host.LinkByName(name)
	var absent netlink.LinkNotFoundError
	if !errors.As(err, &absent) {
		t.Fatal("owned veth not removed")
	}
	firewall := nativeIsolationFirewall{record: record, command: nativeNFT}
	if exists, err := firewall.exists(ctx); err != nil || exists {
		t.Fatal("owned firewall not removed")
	}
	driver.engine = "/bin/false"
	failed, err := driver.StartIsolated(ctx, plan)
	if err == nil {
		t.Fatal("failed startup unexpectedly succeeded")
	}
	if failed != nil {
		if err := failed.quiesceQuotaInterface(ctx); err != nil {
			t.Fatal(err)
		}
		if _, name, index := failed.quotaInterface(); index != 0 {
			if _, err := readNativeInterfaceCounters("/sys/class/net", name, index); err != nil {
				t.Fatal(err)
			}
		}
		if err := failed.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal("leaked isolation journal or runtime directory")
	}
}
