//go:build linux

package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

const (
	nativeIsolatedStatsPort  = 17863
	nativeIsolationDirPrefix = "isolation-"
	nativeIsolationJournal   = "network.json"
)

// The child is born in anonymous network and mount namespaces and waits for
// the parent to finish every isolation step. Only the fixed script is
// evaluated by sh; engine paths are positional arguments, never shell text.
// A private resolver mount avoids inheriting a host-local DNS stub. Drop all
// capabilities and run the pinned engine as an unprivileged user before any
// provider code executes. No named namespace is left mounted on the host.
const nativeIsolatedLaunchScript = `set -eu
IFS= read -r gate <&3
[ "$gate" = start ]
exec 3<&-
mount --make-rprivate /
mount -t proc -o nosuid,nodev,noexec proc /proc
mount --bind "$2" /etc/resolv.conf
exec setpriv --reuid=65534 --regid=65534 --clear-groups --bounding-set=-all --inh-caps=-all --ambient-caps=-all --no-new-privs --pdeathsig=keep -- "$1" room.json
`

// nativeLinuxIsolatedDriver is the concrete interface-accounting driver. A
// prepared native runtime must exclusively own its private root and have
// excluded the Manager before it invokes StartIsolated. It will never
// enable host-wide forwarding or replace a shared firewall or qdisc.
type nativeLinuxIsolatedDriver struct{ engine, root string }

var _ nativeIsolatedRoomDriver = nativeLinuxIsolatedDriver{}

func nativeIsolationDNS(config []byte) (string, error) {
	var room struct {
		Net struct {
			DNS string `json:"dns"`
		} `json:"net"`
	}
	if json.Unmarshal(config, &room) != nil {
		return "", errors.New("invalid OlcRTC isolated configuration")
	}
	host, port, err := net.SplitHostPort(room.Net.DNS)
	ip, ipErr := netip.ParseAddr(host)
	// The isolated runtime is IPv4-only and resolv.conf cannot express a
	// port. Reject rather than silently substitute a different DNS server.
	if err != nil || ipErr != nil || port != "53" || !ip.Is4() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip == netip.MustParseAddr("255.255.255.255") {
		return "", errors.New("native OlcRTC isolation requires a reachable IPv4 DNS server on port 53")
	}
	return ip.String(), nil
}

func inspectNativeIsolationHost(root string) error {
	if os.Geteuid() != 0 || !filepath.IsAbs(root) {
		return errors.New("native OlcRTC isolation requires root and an absolute runtime path")
	}
	for _, binary := range []string{"ip", "tc", "nft", "nsenter", "mount", "setpriv", "curl", "sysctl"} {
		if _, err := exec.LookPath(binary); err != nil {
			return fmt.Errorf("native OlcRTC isolation prerequisite missing: %s", binary)
		}
	}
	if data, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward"); err != nil || strings.TrimSpace(string(data)) != "1" {
		return errors.New("native OlcRTC isolation requires IPv4 forwarding to be enabled by the host administrator")
	}
	return nil
}

// Persist ownership before creating any link or firewall entry. Both the
// journal and its parent directory must be durable; a crash before this
// point cannot leave network resources behind.
func writeNativeIsolationJournal(dir string, r nativeIsolationRecord) error {
	if !r.valid() {
		return errors.New("invalid OlcRTC isolation journal")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, nativeIsolationJournal), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err != nil {
		return err
	}
	return errors.Join(syncNativeAccountingDir(dir), syncNativeAccountingDir(filepath.Dir(dir)))
}

func readNativeIsolationJournal(dir string) (nativeIsolationRecord, error) {
	var r nativeIsolationRecord
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return r, errors.New("invalid OlcRTC isolation journal directory")
	}
	path := filepath.Join(dir, nativeIsolationJournal)
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() <= 0 || info.Size() > 4096 {
		return r, errors.New("invalid OlcRTC isolation journal file")
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &r) != nil || !r.valid() || filepath.Base(dir) != nativeIsolationDirPrefix+r.Generation {
		return nativeIsolationRecord{}, errors.New("invalid OlcRTC isolation journal identity")
	}
	return r, nil
}

// Commands run in the namespace referenced by an open file descriptor, not
// by a reusable process ID or a caller-provided namespace name.
func nativeInNamespace(ctx context.Context, ns *os.File, program string, args ...string) ([]byte, error) {
	if ns == nil {
		return nil, errors.New("OlcRTC network namespace unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	all := append([]string{"--net=/proc/self/fd/3", "--", program}, args...)
	cmd := exec.CommandContext(ctx, "nsenter", all...)
	cmd.ExtraFiles = []*os.File{ns}
	// Do not inherit application credentials or proxy variables.
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	return cmd.Output()
}

func nativeIsolationLink(host *netlink.Handle, r nativeIsolationRecord) (netlink.Link, bool, error) {
	if !r.valid() {
		return nil, false, errors.New("invalid OlcRTC isolation ownership")
	}
	name, _, _ := nativeIsolationNames(r.Generation)
	link, err := host.LinkByName(name)
	var absent netlink.LinkNotFoundError
	if errors.As(err, &absent) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("cannot inspect OlcRTC isolation interface: %w", err)
	}
	if link.Type() != "veth" || link.Attrs().Alias != nativeInterfaceAliasPrefix+r.Generation {
		return nil, false, fmt.Errorf("native OlcRTC isolation interface ownership is uncertain: type=%s alias_length=%d expected_alias_length=%d", link.Type(), len(link.Attrs().Alias), len(nativeInterfaceAliasPrefix+r.Generation))
	}
	return link, true, nil
}

// Recover only old owned rules after an anonymous namespace has disappeared.
// A still-existing veth means another process may be holding the namespace:
// bring that verified interface down and refuse startup. Never kill a PID
// discovered from stale disk data or remove an interface with a foreign alias.
func recoverNativeIsolation(ctx context.Context, root string) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("cannot inspect OlcRTC isolation journals")
	}
	host, err := netlink.NewHandle(unix.NETLINK_ROUTE)
	if err != nil {
		return errors.New("cannot inspect host links for OlcRTC recovery")
	}
	defer host.Close()
	_ = host.SetSocketTimeout(3 * time.Second)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), nativeIsolationDirPrefix) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := filepath.Join(root, entry.Name())
		r, err := readNativeIsolationJournal(dir)
		if err != nil {
			return err
		}
		link, exists, err := nativeIsolationLink(host, r)
		if err != nil {
			return err
		}
		if exists {
			if err := host.LinkSetDown(link); err != nil {
				return errors.New("cannot disable stale OlcRTC isolation link")
			}
			return errors.New("stale OlcRTC isolation namespace remains; admission closed until it is retired")
		}
		firewall := nativeIsolationFirewall{record: r, command: nativeNFT}
		if err := firewall.remove(ctx); err != nil {
			return err
		}
		// The previous process disappeared without completing retirement.
		// The last interface counters may have been lost. Keep the durable
		// journal for explicit accounting recovery; never silently reopen.
		return errors.New("stale OlcRTC isolation journal requires final accounting review")
	}
	return nil
}

// Resources remain owned after engine exit until the supervisor takes its
// final wire checkpoint. Cleanup is idempotent and removes only resources
// matching the generation alias and journal.
type nativeLinuxIsolationResources struct {
	dir        string
	record     nativeIsolationRecord
	host, peer *netlink.Handle
	ns         *os.File
	firewall   *nativeIsolationFirewall
}

func (r *nativeLinuxIsolationResources) cleanup(ctx context.Context) error {
	if r.host != nil {
		link, exists, err := nativeIsolationLink(r.host, r.record)
		if err != nil {
			return err
		}
		if exists {
			if err := r.host.LinkSetDown(link); err != nil {
				return errors.New("cannot disable owned OlcRTC veth")
			}
			if err := r.host.LinkDel(link); err != nil {
				return errors.New("cannot remove owned OlcRTC veth")
			}
			if _, still, err := nativeIsolationLink(r.host, r.record); err != nil || still {
				return errors.New("OlcRTC veth cleanup could not be verified")
			}
		}
		r.host.Close()
		r.host = nil
	}
	if r.peer != nil {
		r.peer.Close()
		r.peer = nil
	}
	if r.ns != nil {
		_ = r.ns.Close()
		r.ns = nil
	}
	if r.firewall != nil {
		if err := r.firewall.remove(ctx); err != nil {
			return err
		}
		r.firewall = nil
	}
	if r.dir != "" {
		if err := os.RemoveAll(r.dir); err != nil {
			return errors.New("cannot remove OlcRTC isolated runtime directory")
		}
		if err := syncNativeAccountingDir(filepath.Dir(r.dir)); err != nil {
			return err
		}
		r.dir = ""
	}
	return nil
}

func (r *nativeLinuxIsolationResources) configure(ctx context.Context, speed int) (*nativeLinuxInterfaceGuard, *nativeLinuxRoomShaper, error) {
	record := r.record
	hostName, peerName, _ := nativeIsolationNames(record.Generation)
	// The kernel creates the peer directly inside the anonymous namespace
	// using its FD. Some kernels ignore the alias during LinkAdd; verify
	// the reciprocal peer indices before explicitly marking the host.
	egress, err := r.host.LinkByName(record.Egress)
	if err != nil || egress.Attrs().MTU < 576 || egress.Attrs().Flags&net.FlagUp == 0 {
		return nil, nil, errors.New("OlcRTC egress interface changed before isolation")
	}
	mtu := min(1500, egress.Attrs().MTU)
	veth := netlink.NewVeth(netlink.LinkAttrs{Name: hostName, Alias: nativeInterfaceAliasPrefix + record.Generation, MTU: mtu, TxQLen: 1000})
	veth.PeerName = peerName
	veth.PeerMTU = uint32(mtu)
	veth.PeerNamespace = netlink.NsFd(r.ns.Fd())
	if err := r.host.LinkAdd(veth); err != nil {
		return nil, nil, errors.New("cannot create dedicated OlcRTC veth pair")
	}
	r.peer, err = netlink.NewHandleAt(netns.NsHandle(r.ns.Fd()), unix.NETLINK_ROUTE)
	if err != nil {
		return nil, nil, errors.New("cannot inspect private OlcRTC namespace")
	}
	_ = r.peer.SetSocketTimeout(3 * time.Second)
	host, err := r.host.LinkByName(hostName)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot inspect new OlcRTC host interface: %w", err)
	}
	peer, err := r.peer.LinkByName(peerName)
	if err != nil || host.Type() != "veth" || peer.Type() != "veth" ||
		host.Attrs().Index <= 0 || peer.Attrs().Index <= 0 ||
		peer.Attrs().ParentIndex != host.Attrs().Index || host.Attrs().ParentIndex != peer.Attrs().Index {
		return nil, nil, errors.New("cannot verify OlcRTC veth pair")
	}
	alias := nativeInterfaceAliasPrefix + record.Generation
	if host.Attrs().Alias == "" {
		if err := r.host.LinkSetAlias(host, alias); err != nil {
			return nil, nil, fmt.Errorf("cannot mark owned OlcRTC host interface: %w", err)
		}
	}
	host, exists, err := nativeIsolationLink(r.host, record)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot verify new OlcRTC host interface: %w", err)
	}
	if !exists {
		return nil, nil, errors.New("new OlcRTC host interface is missing")
	}
	if err := r.peer.LinkSetAlias(peer, nativeInterfaceAliasPrefix+record.Generation); err != nil {
		return nil, nil, errors.New("cannot mark owned OlcRTC veth peer")
	}
	guard, err := newNativeLinuxInterfaceGuard(record.Generation, hostName, uint64(host.Attrs().Index))
	if err != nil {
		return nil, nil, err
	}
	peerGuard := &nativeLinuxInterfaceGuard{generation: record.Generation, name: peerName, index: uint64(peer.Attrs().Index), command: func(c context.Context, args ...string) ([]byte, error) {
		return nativeInNamespace(c, r.ns, "ip", args...)
	}}
	if _, err := peerGuard.inspect(ctx); err != nil {
		return guard, nil, err
	}
	// Do not rely on the IPv4 firewall for IPv6. Disable IPv6 on the room
	// namespace; failure is safe (the veth pair is still down).
	if _, err := nativeInNamespace(ctx, r.ns, "sysctl", "-w", "net.ipv6.conf.all.disable_ipv6=1", "net.ipv6.conf.default.disable_ipv6=1"); err != nil {
		return guard, nil, errors.New("cannot disable IPv6 in the OlcRTC namespace")
	}
	gateway, room := record.addresses()
	address := func(ip netip.Addr) *netlink.Addr {
		return &netlink.Addr{IPNet: &net.IPNet{IP: net.IP(ip.AsSlice()), Mask: net.CIDRMask(30, 32)}}
	}
	if err := r.host.AddrAdd(host, address(gateway)); err != nil {
		return guard, nil, errors.New("cannot assign OlcRTC host gateway address")
	}
	if err := r.peer.AddrAdd(peer, address(room)); err != nil {
		return guard, nil, errors.New("cannot assign OlcRTC room address")
	}
	// nft transaction and both shapers precede enabling any link.
	r.firewall = &nativeIsolationFirewall{record: record, command: nativeNFT}
	if err := r.firewall.install(ctx); err != nil {
		return guard, nil, err
	}
	var shaper *nativeLinuxRoomShaper
	if speed > 0 {
		shaper = &nativeLinuxRoomShaper{host: guard, peer: peerGuard, hostTC: nativeTCCommand, peerTC: func(c context.Context, args ...string) ([]byte, error) {
			return nativeInNamespace(c, r.ns, "tc", args...)
		}, speedMbps: speed}
		if err := shaper.install(ctx); err != nil {
			return guard, nil, err
		}
	}
	loop, err := r.peer.LinkByName("lo")
	if err != nil || r.peer.LinkSetUp(loop) != nil || r.host.LinkSetUp(host) != nil || r.peer.LinkSetUp(peer) != nil {
		return guard, nil, errors.New("cannot enable verified OlcRTC namespace interfaces")
	}
	if err := r.peer.RouteAdd(&netlink.Route{LinkIndex: peer.Attrs().Index, Gw: net.IP(gateway.AsSlice())}); err != nil {
		return guard, nil, errors.New("cannot configure OlcRTC namespace default route")
	}
	return guard, shaper, nil
}

func (d nativeLinuxIsolatedDriver) StartIsolated(ctx context.Context, plan nativeRoomPlan) (nativeIsolatedRoomProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(d.engine) || plan.wireSpeedMbps < 0 || plan.wireSpeedMbps > 10000 {
		return nil, errors.New("invalid OlcRTC isolated engine or rate")
	}
	if err := inspectNativeIsolationHost(d.root); err != nil {
		return nil, err
	}
	dns, err := nativeIsolationDNS(plan.config)
	if err != nil {
		return nil, err
	}
	roomKey, err := nativeRoomKeyFromConfig(plan.config)
	if err != nil {
		return nil, err
	}
	config, err := withNativeStatsListen(plan.config, nativeIsolatedStatsPort)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(d.root, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(d.root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("native OlcRTC isolation requires a private runtime directory")
	}
	generation, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	host, err := netlink.NewHandle(unix.NETLINK_ROUTE)
	if err != nil {
		return nil, errors.New("cannot inspect host network for OlcRTC")
	}
	_ = host.SetSocketTimeout(3 * time.Second)
	record, err := nativeIsolationRoutePlan(host, generation)
	if err != nil {
		host.Close()
		return nil, err
	}
	dir := filepath.Join(d.root, nativeIsolationDirPrefix+generation)
	if err := os.Mkdir(dir, 0o700); err != nil {
		host.Close()
		return nil, errors.New("cannot allocate private OlcRTC isolation directory")
	}
	resources := &nativeLinuxIsolationResources{dir: dir, record: record, host: host}
	p := &nativeGuardedRoomProcess{cleanup: resources.cleanup}
	admitted := false
	fail := func(cause error) (nativeIsolatedRoomProcess, error) {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if p.guard != nil {
			_ = p.guard.quiesce(stopCtx)
		}
		// Once the launch gate may have opened, the caller must retain
		// the interface for a final wire checkpoint, even on failed
		// readiness. Never destroy possibly unaccounted counters here.
		if admitted {
			return p, cause
		}
		if err := p.Stop(stopCtx); err != nil {
			return p, errors.Join(cause, err)
		}
		return nil, cause
	}
	if err := writeNativeIsolationJournal(dir, record); err != nil {
		return fail(errors.New("cannot publish OlcRTC isolation ownership journal"))
	}
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(work, "room.json"), config, 0o600); err != nil {
		return fail(err)
	}
	resolver := filepath.Join(work, "resolv.conf")
	if err := os.WriteFile(resolver, []byte("nameserver "+dns+"\n"), 0o644); err != nil {
		return fail(err)
	}
	// cwd is established by the root launcher before dropping privileges.
	// The parent directory remains root-only; the engine opens room.json
	// relative to its already established working directory.
	if os.Chown(filepath.Join(work, "room.json"), 65534, 65534) != nil || os.Chown(work, 65534, 65534) != nil {
		return fail(errors.New("cannot prepare unprivileged OlcRTC room directory"))
	}
	rd, gate, err := os.Pipe()
	if err != nil {
		return fail(err)
	}
	defer gate.Close()
	// An admitted room outlives startup; retirement must checkpoint wire counters
	// before stopping its process. The startup context must never kill it.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), "/bin/sh", "-c", nativeIsolatedLaunchScript, "olcrtc-launch", d.engine, resolver)
	cmd.Dir = work
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=.", "TMPDIR=.", "LANG=C"}
	cmd.ExtraFiles = []*os.File{rd}
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWNET | unix.CLONE_NEWNS | unix.CLONE_NEWPID, Pdeathsig: syscall.SIGKILL, Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = rd.Close()
		return fail(errors.New("cannot create private OlcRTC process namespaces"))
	}
	_ = rd.Close()
	engine := &nativeExecProcess{process: cmd.Process, done: make(chan struct{}), generation: generation, port: nativeIsolatedStatsPort}
	p.engine = engine
	go func() { _ = cmd.Wait(); close(engine.done) }()
	resources.ns, err = os.Open(fmt.Sprintf("/proc/%d/ns/net", cmd.Process.Pid))
	if err != nil {
		return fail(errors.New("cannot retain private OlcRTC network namespace"))
	}
	self, err := netns.Get()
	if err != nil {
		return fail(err)
	}
	same := self.Equal(netns.NsHandle(resources.ns.Fd()))
	_ = self.Close()
	if same || !engine.Running() {
		return fail(errors.New("OlcRTC child network namespace is not private"))
	}
	p.guard, p.shaper, err = resources.configure(ctx, plan.wireSpeedMbps)
	if err != nil {
		return fail(err)
	}
	p.networkVerified = resources.firewall.verified
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	admitted = true
	if _, err := gate.WriteString("start\n"); err != nil {
		return fail(errors.New("cannot admit isolated OlcRTC engine"))
	}
	_ = gate.Close()
	// Local statistics never listen on the veth or a public address. Probe
	// the private loopback endpoint through the retained namespace FD.
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	id, _ := nativeStatsKeyID(roomKey)
	for {
		if !engine.Running() {
			return fail(errors.New("isolated OlcRTC engine exited during startup"))
		}
		if nativeProcessOwnsLoopbackListener(cmd.Process.Pid, nativeIsolatedStatsPort) {
			probeCtx, cancel := context.WithTimeout(ctx, time.Second)
			body, probeErr := nativeInNamespace(probeCtx, resources.ns, "curl", "--noproxy", "*", "--silent", "--fail", "--max-time", "1", "--max-filesize", strconv.Itoa(maxNativeStatsBytes), "http://127.0.0.1:"+strconv.Itoa(nativeIsolatedStatsPort)+"/stats")
			cancel()
			if probeErr == nil {
				if _, err := decodeNativeEngineStats(body, id); err == nil && engine.Running() && p.ownsQuotaInterface() {
					return p, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case <-deadline.C:
			return fail(errors.New("isolated OlcRTC engine readiness could not be verified"))
		case <-engine.done:
			return fail(errors.New("isolated OlcRTC engine exited before readiness"))
		case <-ticker.C:
		}
	}
}
