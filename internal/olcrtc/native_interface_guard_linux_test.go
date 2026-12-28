//go:build linux

package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"testing"
)

func TestNativeLinuxInterfaceGuardVerifiesIdentityAndShutdown(t *testing.T) {
	link := nativeLinuxLink{Index: 17, Name: "fixture0", Alias: nativeInterfaceAliasPrefix + "generation-1", Flags: []string{"UP", "BROADCAST"}}
	link.Info.Kind = "veth"
	changes := 0
	blockChange := false
	g := &nativeLinuxInterfaceGuard{
		generation: "generation-1", name: "fixture0", index: 17,
		command: func(_ context.Context, args ...string) ([]byte, error) {
			if reflect.DeepEqual(args, []string{"-j", "-d", "link", "show", "dev", "fixture0"}) {
				return json.Marshal([]nativeLinuxLink{link})
			}
			if !reflect.DeepEqual(args, []string{"link", "set", "dev", "fixture0", "down"}) {
				t.Fatalf("unexpected kernel command: %v", args)
			}
			changes++
			if !blockChange {
				link.Flags = []string{"BROADCAST"}
			}
			return nil, nil
		},
	}
	ctx := context.Background()
	link.Alias = "unrelated"
	if err := g.quiesce(ctx); err == nil || changes != 0 {
		t.Fatal("touched a foreign link")
	}
	link.Alias = nativeInterfaceAliasPrefix + g.generation
	link.Index++
	if err := g.quiesce(ctx); err == nil || changes != 0 {
		t.Fatal("touched a recycled ifindex")
	}
	link.Index = g.index
	link.Info.Kind = "bridge"
	if err := g.quiesce(ctx); err == nil || changes != 0 {
		t.Fatal("touched a shared bridge")
	}
	link.Info.Kind = "veth"
	blockChange = true
	if err := g.quiesce(ctx); err == nil || changes != 1 {
		t.Fatal("accepted an interface that stayed up")
	}
	blockChange = false
	if err := g.quiesce(ctx); err != nil || changes != 2 || !g.owns() || slices.Contains(link.Flags, "UP") {
		t.Fatal("owned link was not quiesced and retained")
	}
	if err := g.quiesce(ctx); err != nil || changes != 2 {
		t.Fatal("repeated quiesce was not idempotent")
	}
}

func TestNativeGuardedRoomRetainsOwnershipUntilCleanupSucceeds(t *testing.T) {
	engine := &fakeNativeRoomProcess{running: true}
	attempts := 0
	p := &nativeGuardedRoomProcess{engine: engine, cleanup: func(context.Context) error {
		attempts++
		if attempts == 1 {
			return errors.New("cleanup failed")
		}
		return nil
	}}
	ctx := context.Background()
	if err := p.Stop(ctx); err == nil || p.Running() || p.retired {
		t.Fatal("engine exit hid resource cleanup failure")
	}
	if err := p.Stop(ctx); err != nil || !p.retired || attempts != 2 {
		t.Fatal("failed resource cleanup was not retried")
	}
	if err := p.Stop(ctx); err != nil || attempts != 2 {
		t.Fatal("retired process repeated cleanup")
	}
}

// Requires a privileged disposable network namespace, never the CI host
// namespace. Validate the real Linux ip JSON shape and confirm quiescing
// does not remove the interface or reset its accounting identity.
func TestNativeLinuxInterfaceGuardKernel(t *testing.T) {
	if os.Getenv("OLCRTC_NATIVE_KERNEL_TEST") != "1" {
		t.Skip("requires isolated Linux network namespace")
	}
	self, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	init, err := os.Readlink("/proc/1/ns/net")
	if err != nil || self == init {
		t.Fatal("refusing to alter host network namespace")
	}
	command := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
			t.Fatalf("ip fixture: %v: %s", err, out)
		}
	}
	command("link", "add", "olc-test0", "type", "veth", "peer", "name", "olc-test1")
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", "olc-test0").Run() })
	command("link", "set", "dev", "olc-test0", "alias", nativeInterfaceAliasPrefix+"kernel-fixture")
	command("link", "set", "dev", "olc-test1", "alias", nativeInterfaceAliasPrefix+"kernel-fixture")
	iface, err := net.InterfaceByName("olc-test0")
	if err != nil {
		t.Fatal(err)
	}
	g, err := newNativeLinuxInterfaceGuard("kernel-fixture", iface.Name, uint64(iface.Index))
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.InterfaceByName("olc-test1")
	if err != nil {
		t.Fatal(err)
	}
	peerGuard, err := newNativeLinuxInterfaceGuard("kernel-fixture", peer.Name, uint64(peer.Index))
	if err != nil {
		t.Fatal(err)
	}
	shaper := &nativeLinuxRoomShaper{host: g, peer: peerGuard, hostTC: nativeTCCommand, peerTC: nativeTCCommand, speedMbps: 10}
	if err := shaper.install(context.Background()); err != nil {
		t.Fatal(err)
	}
	command("link", "set", "dev", "olc-test0", "up")
	command("link", "set", "dev", "olc-test1", "up")
	if err := shaper.verify(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := g.quiesce(context.Background()); err != nil {
		t.Fatal(err)
	}
	current, err := net.InterfaceByName("olc-test0")
	if err != nil || current.Index != iface.Index || current.Flags&net.FlagUp != 0 || !g.owns() {
		t.Fatal("kernel did not retain the disabled link identity")
	}
	// A different alias on the *same* interface must invalidate the guard.
	command("link", "set", "dev", "olc-test0", "alias", "unrelated-owner")
	if g.owns() || g.quiesce(context.Background()) == nil {
		t.Fatal("stale guard accepted a reallocated identity")
	}
}

func TestNativeLinuxRoomShaperVerifiesBothDirections(t *testing.T) {
	ctx := context.Background()
	type fixtureEnd struct {
		guard   *nativeLinuxInterfaceGuard
		link    nativeLinuxLink
		rate    uint64
		changes int
	}
	makeEnd := func(name string, index uint64) *fixtureEnd {
		end := &fixtureEnd{link: nativeLinuxLink{Index: index, Name: name, Alias: nativeInterfaceAliasPrefix + "generation-1", Flags: []string{"BROADCAST"}}}
		end.link.Info.Kind = "veth"
		end.guard = &nativeLinuxInterfaceGuard{generation: "generation-1", name: name, index: index, command: func(context.Context, ...string) ([]byte, error) { return json.Marshal([]nativeLinuxLink{end.link}) }}
		return end
	}
	host, peer := makeEnd("fixture0", 17), makeEnd("fixture1", 18)
	host.link.PeerIndex, peer.link.PeerIndex = 18, 17
	tc := func(end *fixtureEnd) func(context.Context, ...string) ([]byte, error) {
		return func(_ context.Context, args ...string) ([]byte, error) {
			if len(args) > 2 && args[0] == "qdisc" && args[1] == "replace" {
				end.rate = 1250000
				end.changes++
				return nil, nil
			}
			return json.Marshal([]map[string]any{{"kind": "tbf", "root": true, "options": map[string]any{"rate": end.rate}}})
		}
	}
	shaper := &nativeLinuxRoomShaper{host: host.guard, peer: peer.guard, hostTC: tc(host), peerTC: tc(peer), speedMbps: 10}
	peer.link.Flags = append(peer.link.Flags, "UP")
	if err := shaper.install(ctx); err == nil || host.changes != 0 || peer.changes != 0 {
		t.Fatal("changed qdisc on an active interface")
	}
	peer.link.Flags = []string{"BROADCAST"}
	if err := shaper.install(ctx); err != nil || host.changes != 1 || peer.changes != 1 {
		t.Fatalf("both directions not shaped: %v", err)
	}
	room := &nativeGuardedRoomProcess{engine: &fakeNativeRoomProcess{running: true}, guard: host.guard, shaper: shaper}
	if room.enforcedRoomSpeedMbps() != 10 {
		t.Fatal("verified cap not reported")
	}
	peer.rate = 2000000
	if room.enforcedRoomSpeedMbps() != 0 {
		t.Fatal("unverified cap reported as enforced")
	}
}

func TestNativeFinalCountersRemainOwnedAfterFirewallFailure(t *testing.T) {
	link := nativeLinuxLink{Index: 17, Name: "fixture0", Alias: nativeInterfaceAliasPrefix + "generation-1", Flags: []string{"UP"}}
	link.Info.Kind = "veth"
	g := &nativeLinuxInterfaceGuard{
		generation: "generation-1", name: link.Name, index: link.Index,
		command: func(_ context.Context, args ...string) ([]byte, error) {
			if args[0] == "link" {
				link.Flags = []string{"BROADCAST"}
				return nil, nil
			}
			return json.Marshal([]nativeLinuxLink{link})
		},
	}
	p := &nativeGuardedRoomProcess{guard: g, networkVerified: func() bool { return false }}
	if p.ownsQuotaInterface() {
		t.Fatal("active room with missing firewall was accepted")
	}
	if err := p.quiesceQuotaInterface(context.Background()); err != nil || !p.ownsQuotaInterface() {
		t.Fatalf("cannot account for independently verified disabled interface: %v", err)
	}
	link.Flags = []string{"UP"}
	if p.ownsQuotaInterface() {
		t.Fatal("re-enabled interface passed final checkpoint")
	}
}
