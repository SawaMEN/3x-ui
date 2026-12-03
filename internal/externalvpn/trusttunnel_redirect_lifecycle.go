package externalvpn

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/logger"
)

// Experimental opt-in only. Do not select this mode automatically until
// firewall coexistence, recovery and IPv6 acceptance are complete.
func TrustTunnelRedirectEnabled() bool {
	return runtime.GOOS == "linux" && os.Getenv("XUI_TRUSTTUNNEL_REDIRECT_EXPERIMENTAL") == "1"
}

func CheckTrustTunnelSharedIngress(ctx context.Context, bind string) error {
	if !TrustTunnelRedirectEnabled() {
		return CheckTrustTunnelQUICOnly(ctx)
	}
	host, port, err := net.SplitHostPort(bind)
	ip := net.ParseIP(host)
	if err != nil || port != "443" || ip == nil || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return errors.New("experimental TrustTunnel redirect requires a valid public UDP 443 address")
	}
	if _, err := newTrustTunnelNFT().command(ctx, "", "-j", "list", "tables"); err != nil {
		return fmt.Errorf("TrustTunnel requires usable nftables: %w", err)
	}
	return nil
}

func (m *Manager) prepareRedirectTrustTunnelCommand(inst Instance, metrics string) (*exec.Cmd, context.CancelFunc, error) {
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		return nil, nil, err
	}
	return m.prepareInboundCommand(plan.Instance, metrics)
}

func prepareTrustTunnelRedirect(inst Instance) (trustTunnelNFTLease, error) {
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		return trustTunnelNFTLease{}, err
	}
	// Check both actual kernel sockets after the previous child stopped,
	// before touching NAT. The panel separately reserves the DB port.
	tcpNetwork, udpNetwork := "tcp4", "udp4"
	if plan.Family == "inet" {
		tcpNetwork, udpNetwork = "tcp", "udp"
	}
	tcp, err := net.Listen(tcpNetwork, plan.InternalBind)
	if err != nil {
		return trustTunnelNFTLease{}, fmt.Errorf("TrustTunnel internal TCP port unavailable: %w", err)
	}
	defer tcp.Close()
	udp, err := net.ListenPacket(udpNetwork, plan.InternalBind)
	if err != nil {
		return trustTunnelNFTLease{}, fmt.Errorf("TrustTunnel internal UDP port unavailable: %w", err)
	}
	defer udp.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return newTrustTunnelNFT().apply(ctx, inst)
}

func waitTrustTunnelRedirectReady(proc *running) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tick := time.NewTicker(100*time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-proc.done:
			return errors.New("combined TrustTunnel endpoint exited during startup")
		case <-ctx.Done():
			return errors.New("combined TrustTunnel metrics did not become ready")
		case <-tick.C:
			if _, err := readTrustTunnelMetrics(ctx, proc.metricsAddr); err != nil {
				continue
			}
			// HAProxy always connects through IPv4 loopback, including when
			// the public QUIC listener is IPv6 or dual-stack.
			conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", proc.instance.Bind())
			if err != nil {
				continue
			}
			conn.Close()
			if err := newTrustTunnelNFT().check(ctx, *proc.trustTunnelRedirect); err != nil {
				return err
			}
			select {
			case <-proc.done:
				return errors.New("combined TrustTunnel endpoint exited during startup")
			default:
				return nil
			}
		}
	}
}

// A changed or unavailable guard stops the child instead of continuing to
// serve on a wildcard port. This is a periodic check, not a guarantee of
// instantaneous protection against an administrator flushing the firewall.
func watchTrustTunnelRedirect(proc *running) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-proc.done:
			return
		case <-tick.C:
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := newTrustTunnelNFT().check(ctx, *proc.trustTunnelRedirect)
			cancel()
			if err != nil {
				logger.Warningf("TrustTunnel inbound %d redirect lost: %v", proc.instance.ID, err)
				proc.cancel()
				return
			}
		}
	}
}

// Used by the Telemt WEB migration's existing post-start socket verification.
// The public QUIC reservation remains unchanged, but the actual socket lives
// on the internal combined port and must have the verified NAT/guard lease.
func (m *Manager) TrustTunnelRedirectSocket(ctx context.Context, id int, publicBind string) (bool, int, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	proc := m.procs[id]
	if proc == nil || proc.trustTunnelRedirect == nil {
		return false, 0, "", nil
	}
	plan, err := planTrustTunnelRedirect(proc.instance)
	if err != nil {
		return true, 0, "", err
	}
	if publicBind != plan.PublicBind || proc.stopping.Load() || proc.cmd == nil || proc.cmd.Process == nil {
		return true, 0, "", errors.New("combined TrustTunnel endpoint does not match the saved public bind")
	}
	select {
	case <-proc.done:
		return true, 0, "", errors.New("combined TrustTunnel endpoint exited")
	default:
	}
	if err := newTrustTunnelNFT().check(ctx, *proc.trustTunnelRedirect); err != nil {
		return true, 0, "", err
	}
	return true, proc.cmd.Process.Pid, plan.InternalBind, nil
}
