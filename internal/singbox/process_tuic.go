package singbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"time"

	gnet "github.com/shirou/gopsutil/v4/net"
)

type tuicListener struct {
	tag  string
	addr netip.AddrPort
}

// Reject overlapping TUIC listeners while the previous core is still running.
// A TCP listener on the same numeric port is unrelated.
func (cfg *processConfig) tuicListeners() ([]tuicListener, error) {
	var listeners []tuicListener
	for _, in := range cfg.Inbounds {
		if in.Type != "tuic" || in.ListenPort == 0 {
			continue
		}
		host := in.Listen
		if host == "" {
			host = "0.0.0.0"
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return nil, fmt.Errorf("TUIC inbound %q: %w", in.Tag, err)
		}
		ip = ip.Unmap()
		addr := netip.AddrPortFrom(ip, in.ListenPort)
		for _, other := range listeners {
			old := other.addr.Addr()
			if other.addr.Port() == addr.Port() && old.BitLen() == ip.BitLen() &&
				(old == ip || old.IsUnspecified() || ip.IsUnspecified()) {
				return nil, fmt.Errorf("TUIC inbounds %q (%s) and %q (%s) overlap on UDP", other.tag, other.addr, in.Tag, addr)
			}
		}
		listeners = append(listeners, tuicListener{in.Tag, addr})
	}
	return listeners, nil
}

// Only probe after the previous instance has exited. Release the probe
// before exec and never signal another process on the basis of its port.
func checkTUICPorts(ctx context.Context, listeners []tuicListener) error {
	for _, l := range listeners {
		network := "udp4"
		if l.addr.Addr().Is6() {
			network = "udp6"
		}
		pc, err := (&net.ListenConfig{}).ListenPacket(ctx, network, l.addr.String())
		if err != nil {
			return fmt.Errorf("TUIC inbound %q cannot start: %w", l.tag, err)
		}
		_ = pc.Close()
	}
	return nil
}

// A successful probe is only a snapshot. Slow rule loading may delay bind by
// several seconds. Check the child's own sockets, never just port occupancy.
func waitForTUIC(ctx context.Context, pid int, done <-chan struct{}, listeners []tuicListener) error {
	if len(listeners) == 0 || runtime.GOOS != "linux" {
		return nil
	}
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		sockets, err := gnet.ConnectionsPidWithoutUidsWithContext(ctx, "udp", int32(pid))
		bound := make(map[netip.AddrPort]bool, len(sockets))
		for _, socket := range sockets {
			if socket.Pid != int32(pid) || socket.Raddr.Port != 0 {
				continue
			}
			if ip, parseErr := netip.ParseAddr(socket.Laddr.IP); parseErr == nil {
				bound[netip.AddrPortFrom(ip.Unmap(), uint16(socket.Laddr.Port))] = true
			}
		}
		var missing *tuicListener
		for i := range listeners {
			if !bound[listeners[i].addr] {
				missing = &listeners[i]
				break
			}
		}
		if missing == nil {
			return nil
		}
		select {
		case <-done:
			return nil // caller reports the child's exit status and console output
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return errors.Join(fmt.Errorf("timed out waiting for TUIC inbound %q on UDP %s (pid %d)", missing.tag, missing.addr, pid), err)
		case <-tick.C:
		}
	}
}
