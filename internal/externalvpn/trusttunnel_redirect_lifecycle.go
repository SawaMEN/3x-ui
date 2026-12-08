package externalvpn

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/sidecaregress"

	"github.com/SawaMEN/3x-ui/v3/internal/logger"
)

// Reserve the combined listener on Linux by default. An installed historical
// patched endpoint continues using its previous split topology until upgraded.
func TrustTunnelRedirectEnabled() bool {
	return runtime.GOOS == "linux" && os.Getenv("XUI_TRUSTTUNNEL_REDIRECT_EXPERIMENTAL") != "0"
}

func trustTunnelRedirectMode(ctx context.Context) (bool, error) {
	if !TrustTunnelRedirectEnabled() {
		return false, nil
	}
	if os.Getenv("XUI_TRUSTTUNNEL_REDIRECT_EXPERIMENTAL") == "1" {
		return true, nil
	}
	version, err := binaryVersion(ctx, binary(model.TrustTunnel), []string{"--version"})
	if err != nil {
		return false, fmt.Errorf("identify installed TrustTunnel: %w", err)
	}
	if strings.Contains(version, "-xui.") {
		return false, nil
	}
	if !trustTunnelOfficialTag.MatchString("v" + version) {
		return false, fmt.Errorf("unsupported TrustTunnel version %q", version)
	}
	return true, nil
}

func checkTrustTunnelRedirectBind(bind string) error {
	host, port, err := net.SplitHostPort(bind)
	ip := net.ParseIP(host)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number < 1 || number > 65535 || ip == nil || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return errors.New("TrustTunnel redirect requires a valid public UDP bind")
	}
	return nil
}

func CheckTrustTunnelSharedIngress(ctx context.Context, bind string) error {
	redirect, err := trustTunnelRedirectMode(ctx)
	if err != nil {
		return err
	}
	if !redirect {
		return CheckTrustTunnelQUICOnly(ctx)
	}
	if err := checkTrustTunnelRedirectBind(bind); err != nil {
		return err
	}
	return checkTrustTunnelRedirectFirewall(ctx)
}

func (m *Manager) prepareRedirectTrustTunnelCommand(inst Instance, metrics string) (*exec.Cmd, context.CancelFunc, error) {
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		return nil, nil, err
	}
	// The official link generator reads vpn.toml; preserve the saved public
	// address and use a separate config file for the private runtime socket.
	original, err := trustTunnelOriginalInstance(inst)
	if err != nil {
		return nil, nil, err
	}
	args, err := files(original, metrics)
	if err != nil {
		return nil, nil, err
	}
	folder := filepath.Join(directory(), strconv.Itoa(inst.ID))
	cfg, err := renderTrustTunnelEndpointConfig(plan.InternalBind, filepath.Join(folder, "credentials.toml"), sidecaregress.Address(inst.ID), metrics, trustTunnelCombined)
	if err != nil {
		return nil, nil, err
	}
	runtimePath := filepath.Join(folder, "vpn-redirect.toml")
	if err := writePrivate(runtimePath, []byte(cfg)); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, binary(inst.Protocol), runtimePath, args[1])
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	prepareVetroffCommand(cmd)
	return cmd, cancel, nil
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
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	var listen net.ListenConfig
	tcp, err := listen.Listen(ctx, tcpNetwork, plan.InternalBind)
	if err != nil {
		return trustTunnelNFTLease{}, fmt.Errorf("TrustTunnel internal TCP port unavailable: %w", err)
	}
	defer tcp.Close()
	udp, err := listen.ListenPacket(ctx, udpNetwork, plan.InternalBind)
	if err != nil {
		return trustTunnelNFTLease{}, fmt.Errorf("TrustTunnel internal UDP port unavailable: %w", err)
	}
	defer udp.Close()
	return newTrustTunnelNFT().apply(ctx, inst)
}

func waitTrustTunnelRedirectReady(proc *running) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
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
