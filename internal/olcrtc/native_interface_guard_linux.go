//go:build linux

package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// A veth created by the native isolation owner must be identified by all of
// its name, ifindex, link kind and generation-specific kernel alias. An
// interface supplied by a user, an existing host interface, or a stale name
// is not sufficient. This guard never modifies shared host qdiscs or routes.
const nativeInterfaceAliasPrefix = "3x-ui-olcrtc:"

type nativeLinuxInterfaceGuard struct {
	generation string
	name       string
	index      uint64
	// Only the isolation owner supplies these commands; tests inject a
	// simulated kernel. No HTTP request can supply an executable or args.
	command func(context.Context, ...string) ([]byte, error)
}

type nativeLinuxLink struct {
	Index     uint64   `json:"ifindex"`
	Name      string   `json:"ifname"`
	Alias     string   `json:"ifalias"`
	Flags     []string `json:"flags"`
	PeerName  string   `json:"link"`
	PeerIndex uint64   `json:"link_index"`
	Info      struct {
		Kind string `json:"info_kind"`
	} `json:"linkinfo"`
}

func nativeIPCommand(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "ip", args...).Output()
}

func newNativeLinuxInterfaceGuard(generation, name string, index uint64) (*nativeLinuxInterfaceGuard, error) {
	g := &nativeLinuxInterfaceGuard{generation: generation, name: name, index: index, command: nativeIPCommand}
	if _, err := g.inspect(context.Background()); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *nativeLinuxInterfaceGuard) inspect(ctx context.Context) (nativeLinuxLink, error) {
	var result nativeLinuxLink
	if g == nil || g.command == nil || !idPattern.MatchString(g.generation) || !nativeInterfaceName.MatchString(g.name) || g.index == 0 {
		return result, errors.New("invalid native OlcRTC interface guard")
	}
	data, err := g.command(ctx, "-j", "-d", "link", "show", "dev", g.name)
	if err != nil || len(data) > 64<<10 {
		return result, errors.New("native OlcRTC interface identity unavailable")
	}
	var links []nativeLinuxLink
	if err := json.Unmarshal(data, &links); err != nil || len(links) != 1 {
		return result, errors.New("invalid native OlcRTC interface identity")
	}
	link := links[0]
	if link.Index != g.index || link.Name != g.name || link.Alias != nativeInterfaceAliasPrefix+g.generation ||
		link.Info.Kind != "veth" || link.Flags == nil {
		return result, errors.New("native OlcRTC interface is not owned by this generation")
	}
	return link, nil
}

func (g *nativeLinuxInterfaceGuard) owns() bool {
	_, err := g.inspect(context.Background())
	return err == nil
}

// Bring only the owned veth down. Linux leaves its counters and ifindex
// intact while the data path is down. Recheck identity AND administrative
// state before certifying that retirement may capture stable counters.
func (g *nativeLinuxInterfaceGuard) quiesce(ctx context.Context) error {
	link, err := g.inspect(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(link.Flags, "UP") {
		if _, err := g.command(ctx, "link", "set", "dev", g.name, "down"); err != nil {
			return errors.New("native OlcRTC interface could not be disabled")
		}
	}
	link, err = g.inspect(ctx)
	if err != nil || slices.Contains(link.Flags, "UP") {
		return errors.New("native OlcRTC interface shutdown could not be verified")
	}
	return nil
}

// nativeGuardedRoomProcess binds the engine's lifetime to a dedicated
// interface. The isolation driver must create the veth and network namespace
// and establish that the engine is confined to it before constructing this
// wrapper. cleanup removes only generation-owned resources and is retryable.
// A verified shaper is optional for unlimited rooms. No requested speed is
// ever reported as enforced without checking both kernel qdiscs.
type nativeGuardedRoomProcess struct {
	engine          nativeRoomProcess
	guard           *nativeLinuxInterfaceGuard
	cleanup         func(context.Context) error
	shaper          *nativeLinuxRoomShaper
	networkVerified func() bool
	retired         bool
	quiesced        bool
}

func (p *nativeGuardedRoomProcess) safeNativeStopErrors() {}

func (p *nativeGuardedRoomProcess) Running() bool { return p.engine != nil && p.engine.Running() }
func (p *nativeGuardedRoomProcess) quotaInterface() (string, string, uint64) {
	if p.guard == nil {
		return "", "", 0
	}
	return p.guard.generation, p.guard.name, p.guard.index
}

func (p *nativeGuardedRoomProcess) ownsQuotaInterface() bool {
	if p.retired || p.guard == nil {
		return false
	}
	link, err := p.guard.inspect(context.Background())
	if err != nil {
		return false
	}
	// Once the data path is verifiably down, firewall/shaper health is
	// no longer needed to read the owned veth's final counters.
	if p.quiesced {
		return !slices.Contains(link.Flags, "UP")
	}
	return p.networkVerified == nil || p.networkVerified()
}

func (p *nativeGuardedRoomProcess) quiesceQuotaInterface(ctx context.Context) error {
	if p.guard == nil {
		return errors.New("native OlcRTC interface guard unavailable")
	}
	if err := p.guard.quiesce(ctx); err != nil {
		return err
	}
	p.quiesced = true
	return nil
}

func (p *nativeGuardedRoomProcess) enforcedRoomSpeedMbps() int {
	if p.shaper == nil || p.shaper.host != p.guard || p.shaper.verify(context.Background()) != nil {
		return 0
	}
	return p.shaper.speedMbps
}

func (p *nativeGuardedRoomProcess) Stop(ctx context.Context) error {
	if p.retired {
		return nil
	}
	if p.guard != nil {
		// Block the network before termination, even if firewall verification failed.
		_ = p.guard.quiesce(ctx)
	}
	if p.engine != nil {
		if _ = p.engine.Stop(ctx); p.engine.Running() {
			return errors.New("native OlcRTC isolated engine stop failed")
		}
	}
	// Never release ownership simply because the child exited. Cleanup may
	// fail independently, in which case the supervisor retains this entry.
	if p.cleanup == nil || p.cleanup(ctx) != nil {
		return errors.New("native OlcRTC isolated resources cleanup failed")
	}
	p.retired = true
	return nil
}

// Shape both directions on the exclusively owned ends of a veth pair.
// A namespace-specific command runner for the peer is supplied by the
// isolation owner. Install before enabling the link or starting the engine;
// a half-configured pair remains down on any error. Rate is per direction.
type nativeLinuxRoomShaper struct {
	host, peer     *nativeLinuxInterfaceGuard
	hostTC, peerTC func(context.Context, ...string) ([]byte, error)
	speedMbps      int
}

func nativeTCCommand(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "tc", args...).Output()
}

func (s *nativeLinuxRoomShaper) endpoints(ctx context.Context, mustBeDown bool) error {
	if s == nil || s.host == nil || s.peer == nil || s.host == s.peer ||
		s.host.generation != s.peer.generation || s.host.name == s.peer.name ||
		s.hostTC == nil || s.peerTC == nil || s.speedMbps <= 0 || s.speedMbps > 10000 {
		return errors.New("invalid native OlcRTC room shaper")
	}
	for _, pair := range [][2]*nativeLinuxInterfaceGuard{{s.host, s.peer}, {s.peer, s.host}} {
		guard, other := pair[0], pair[1]
		link, err := guard.inspect(ctx)
		// ip reports the peer's name in the same namespace and its
		// ifindex across namespaces. Check both ends of the connection.
		peerMatches := (link.PeerIndex != 0 && link.PeerIndex == other.index) ||
			(link.PeerIndex == 0 && link.PeerName == other.name)
		if err != nil || !peerMatches || (mustBeDown && slices.Contains(link.Flags, "UP")) {
			return errors.New("native OlcRTC shaper requires two owned veth ends")
		}
	}
	return nil
}

func (s *nativeLinuxRoomShaper) install(ctx context.Context) error {
	if err := s.endpoints(ctx, true); err != nil {
		return err
	}
	// 10 ms token bucket, at least enough for normal Ethernet frames.
	// tc's JSON rate is bytes per second; its rate argument uses bits/s.
	burst := max(32768, s.speedMbps*1250)
	for _, end := range []struct {
		g  *nativeLinuxInterfaceGuard
		tc func(context.Context, ...string) ([]byte, error)
	}{{s.host, s.hostTC}, {s.peer, s.peerTC}} {
		if _, err := end.g.inspect(ctx); err != nil {
			return err
		}
		if _, err := end.tc(ctx, "qdisc", "replace", "dev", end.g.name, "root", "tbf", "rate", strconv.Itoa(s.speedMbps)+"mbit", "burst", strconv.Itoa(burst), "latency", "100ms"); err != nil {
			return errors.New("native OlcRTC kernel speed limit installation failed")
		}
	}
	return s.verify(ctx)
}

func (s *nativeLinuxRoomShaper) verify(ctx context.Context) error {
	if err := s.endpoints(ctx, false); err != nil {
		return err
	}
	for _, end := range []struct {
		g  *nativeLinuxInterfaceGuard
		tc func(context.Context, ...string) ([]byte, error)
	}{{s.host, s.hostTC}, {s.peer, s.peerTC}} {
		data, err := end.tc(ctx, "-j", "-d", "qdisc", "show", "dev", end.g.name)
		if err != nil || len(data) > 64<<10 {
			return errors.New("native OlcRTC speed limit could not be inspected")
		}
		var qdiscs []struct {
			Kind    string `json:"kind"`
			Root    bool   `json:"root"`
			Options struct {
				Rate uint64 `json:"rate"`
			} `json:"options"`
		}
		if err := json.Unmarshal(data, &qdiscs); err != nil {
			return errors.New("native OlcRTC speed limit response is invalid")
		}
		roots := 0
		for _, q := range qdiscs {
			if !q.Root {
				continue
			}
			roots++
			if q.Kind != "tbf" || q.Options.Rate != uint64(s.speedMbps)*125000 {
				return errors.New("native OlcRTC speed limit differs from requested rate")
			}
		}
		if roots != 1 {
			return errors.New("native OlcRTC speed limit is missing or ambiguous")
		}
		if _, err := end.g.inspect(ctx); err != nil {
			return err
		}
	}
	return nil
}
