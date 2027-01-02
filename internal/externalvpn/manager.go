package externalvpn

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
	"github.com/SawaMEN/3x-ui/v3/internal/sidecaregress"
	"github.com/SawaMEN/3x-ui/v3/internal/sidecartraffic"
)

type running struct {
	trafficEpoch uint64 // Writes hold both manager.mu and statsMu.

	statsMu             sync.Mutex
	accounting          *sidecartraffic.Owner
	stopping            atomic.Bool
	protocol            model.Protocol
	metricsAddr         string
	tag                 string
	instance            Instance
	counters            map[string]trafficCounters
	fingerprint         string
	cancel              context.CancelFunc
	cmd                 *exec.Cmd
	done                chan struct{}
	quicCmd             *exec.Cmd
	quicMetricsAddr     string
	trustTunnelRedirect *trustTunnelNFTLease
}

type Manager struct {
	mu         sync.Mutex
	procs      map[int]*running
	lastErrors map[int]string
}

var global = &Manager{procs: map[int]*running{}, lastErrors: map[int]string{}}

func GetManager() *Manager { return global }

func directory() string {
	path, err := filepath.Abs(filepath.Join(config.GetBinFolderPath(), "externalvpn"))
	if err != nil {
		return filepath.Join(config.GetBinFolderPath(), "externalvpn")
	}
	return path
}

func binary(protocol model.Protocol) string {
	return findBinary(protocol, true)
}

func findBinary(protocol model.Protocol, managed bool) string {
	var name string
	switch protocol {
	case model.Pingtunnel:
		name = "pingtunnel"
	case model.TrustTunnel:
		name = "trusttunnel_endpoint"
	case model.FPTN:
		name = "fptn"
	case model.VetroffProxy:
		path, _ := filepath.Abs(filepath.Join(config.GetBinFolderPath(), "vetroff-bundle", "vetroff-necko", "vetroff"))
		return path
	case model.OpenFlux:
		name = "openflux"
	default:
		return ""
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	target := filepath.Join(config.GetBinFolderPath(), name)
	candidates := []string{"/usr/local/bin/" + name, "/usr/bin/" + name}
	if path, err := exec.LookPath(name); err == nil {
		candidates = append(candidates, path)
	}
	if managed {
		candidates = append([]string{target}, candidates...)
	}
	targetAbs, _ := filepath.Abs(target)
	for _, path := range candidates {
		pathAbs, _ := filepath.Abs(path)
		if !managed && pathAbs == targetAbs {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	if managed {
		return target
	}
	return ""
}

// Do not claim removal while a separately installed system binary remains usable.
func CheckManagedRemoval(protocol model.Protocol) error {
	if path := findBinary(protocol, false); path != "" {
		return fmt.Errorf("%s is also installed outside the panel at %s; remove that installation manually first", protocol, path)
	}
	return nil
}

func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func tomlString(s string) string { return strconv.Quote(s) }

func certificate(inst Instance, folder string) (string, string, error) {
	if inst.Settings.Certificate != "" {
		pair, err := tls.LoadX509KeyPair(inst.Settings.Certificate, inst.Settings.PrivateKey)
		if err != nil {
			return "", "", err
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return "", "", err
		}
		if err := leaf.VerifyHostname(inst.Settings.Hostname); err != nil {
			return "", "", err
		}
		return inst.Settings.Certificate, inst.Settings.PrivateKey, nil
	}
	certPath, keyPath := filepath.Join(folder, "cert.pem"), filepath.Join(folder, "key.pem")
	if data, err := os.ReadFile(certPath); err == nil {
		if block, _ := pem.Decode(data); block != nil {
			if cert, err := x509.ParseCertificate(block.Bytes); err == nil && cert.VerifyHostname(inst.Settings.Hostname) == nil && time.Until(cert.NotAfter) > 30*24*time.Hour {
				if _, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
					return certPath, keyPath, nil
				}
			}
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: inst.Settings.Hostname}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	if ip := net.ParseIP(inst.Settings.Hostname); ip != nil {
		tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
	} else {
		tmpl.DNSNames = []string{inst.Settings.Hostname}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	if err := writePrivate(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})); err != nil {
		return "", "", err
	}
	if err := writePrivate(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		return "", "", err
	}
	return certPath, keyPath, nil
}

func files(inst Instance, metricsAddr string) ([]string, error) {
	if inst.Protocol == model.VetroffProxy {
		return vetroffFiles(inst)
	}
	folder := filepath.Join(directory(), strconv.Itoa(inst.ID))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return nil, err
	}
	if inst.Protocol == model.Pingtunnel {
		path := filepath.Join(folder, "server.json")
		encrypt := inst.Settings.Encrypt
		if encrypt == "" {
			encrypt = "chacha20"
		}
		timeout := inst.Settings.ConnectTimeout
		if timeout == 0 {
			timeout = 3000
		}
		// Pingtunnel v3 rejects legacy key/encrypt_key fields. Its managed
		// egress must always go through the panel's sidecar SOCKS5 proxy.
		data, err := json.Marshal(map[string]any{
			"type": "server", "password": inst.PingtunnelPassword(),
			"encrypt": encrypt, "icmp_listen": defaultListen(inst.Listen),
			"maxconn": inst.Settings.MaxConn, "conntt": timeout,
			"forward": "socks5://" + sidecaregress.Address(inst.ID),
			"nolog":   true,
		})
		if err != nil {
			return nil, err
		}
		if err := writePrivate(path, data); err != nil {
			return nil, err
		}
		args := []string{"-c", path, "-forward", "socks5://" + sidecaregress.Address(inst.ID)}
		if inst.Settings.Congestion == "none" {
			// Pingtunnel's JSON loader ignores empty strings; disable via an explicit flag.
			args = append(args, "-congestion", "")
		}
		return args, nil
	}
	cert, key, err := certificate(inst, folder)
	if err != nil {
		return nil, err
	}
	credentials := filepath.Join(folder, "credentials.toml")
	var users strings.Builder
	for _, c := range inst.Settings.Clients {
		if c.Enable {
			fmt.Fprintf(&users, "[[client]]\nusername = %s\npassword = %s\n", tomlString(c.Email), tomlString(c.Password))
		}
	}
	if err := writePrivate(credentials, []byte(users.String())); err != nil {
		return nil, err
	}
	vpn := filepath.Join(folder, "vpn.toml")
	mode := trustTunnelCombined
	if inst.Settings.TrustTunnelTCPOnly {
		mode = trustTunnelTCP
	}
	settings, err := renderTrustTunnelEndpointConfig(inst.Bind(), credentials, sidecaregress.Address(inst.ID), metricsAddr, mode)
	if err != nil {
		return nil, err
	}
	if err := writePrivate(vpn, []byte(settings)); err != nil {
		return nil, err
	}
	hosts := filepath.Join(folder, "hosts.toml")
	tls := fmt.Sprintf("[[main_hosts]]\nhostname = %s\ncert_chain_path = %s\nprivate_key_path = %s\n", tomlString(inst.Settings.Hostname), tomlString(cert), tomlString(key))
	if err := writePrivate(hosts, []byte(tls)); err != nil {
		return nil, err
	}
	return []string{vpn, hosts}, nil
}

func defaultListen(listen string) string {
	if listen == "" {
		return "0.0.0.0"
	}
	return listen
}

func fingerprint(inst Instance) string {
	data, _ := json.Marshal(inst)
	if inst.Protocol == model.VetroffProxy && vetroffOptions(inst).Security != "reality" {
		if pair, err := tls.LoadX509KeyPair(inst.Settings.Certificate, inst.Settings.PrivateKey); err == nil {
			for _, cert := range pair.Certificate {
				digest := sha256.Sum256(cert)
				data = append(data, digest[:]...)
			}
		}
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func certificateRenewalNeeded(inst Instance) bool {
	if inst.Protocol != model.TrustTunnel || inst.Settings.Certificate != "" {
		return false
	}
	path := filepath.Join(directory(), strconv.Itoa(inst.ID), "cert.pem")
	data, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return true
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	return err != nil || time.Until(cert.NotAfter) < 30*24*time.Hour
}

// Releases before 3.0 can forward TCP while sending UDP directly. Do not
// accept them for a managed cascade, even if they recognize the forward flag.
func requirePingtunnelForwardVersion(path string) error {
	version, err := binaryVersion(context.Background(), path, []string{"-version"})
	if err != nil {
		return fmt.Errorf("Pingtunnel 3.0+ is required for TCP/UDP egress: %w", err)
	}
	if !pingtunnelVersionSupported(version) {
		return fmt.Errorf("Pingtunnel 3.0+ is required for TCP/UDP egress; installed: %s", version)
	}
	return nil
}

func (m *Manager) Ensure(inst Instance) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := sidecartraffic.ValidateDesired(inst.desiredState()); err != nil {
		return err
	}
	return m.ensureLocked(inst)
}

func (m *Manager) ensureLocked(inst Instance) error {
	if err := inst.Validate(); err != nil {
		return err
	}
	old := m.procs[inst.ID]
	if old != nil {
		select {
		case <-old.done:
			old = nil
		default:
		}
	}
	err := m.startLocked(inst)
	if err == nil {
		if current := m.procs[inst.ID]; current != nil && current != old {
			err = waitInboundStartup(current)
		}
	}
	if err == nil {
		return nil
	}
	if current := m.procs[inst.ID]; current != nil && current != old {
		m.removeLocked(inst.ID)
	}
	if old != nil {
		// A successful rollback must not restore a password/client set that
		// the panel has already revoked, even if the replacement failed.
		if restoreErr := sidecartraffic.ValidateDesired(old.instance.desiredState()); restoreErr != nil {
			m.removeLocked(inst.ID)
			return errors.Join(err, fmt.Errorf("restore previous external VPN rejected: %w", restoreErr))
		}
		if m.procs[inst.ID] == old {
			// Preflight may have written part of a shared config. Restore its files
			// while preserving the still-running child.
			var cancel context.CancelFunc
			var restoreErr error
			if old.trustTunnelRedirect != nil {
				_, cancel, restoreErr = m.prepareRedirectTrustTunnelCommand(old.instance, old.metricsAddr)
			} else if old.instance.TrustTunnelQUICBind != "" {
				_, _, cancel, restoreErr = prepareTrustTunnelPair(old.instance, old.metricsAddr, old.quicMetricsAddr)
			} else {
				_, cancel, restoreErr = m.prepareInboundCommand(old.instance, old.metricsAddr)
			}
			if cancel != nil {
				cancel()
			}
			return errors.Join(err, restoreErr)
		}
		if restoreErr := m.startLockedMode(old.instance, old.trustTunnelRedirect != nil); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restore previous external VPN: %w", restoreErr))
		}
		if restored := m.procs[inst.ID]; restored != nil {
			restored.accounting = old.accounting
			err = errors.Join(err, waitInboundStartup(restored))
		}
	}
	return err
}

func waitInboundStartup(proc *running) error {
	if proc.protocol == model.VetroffProxy {
		return waitVetroffStartup(proc)
	}
	if proc.trustTunnelRedirect != nil {
		return waitTrustTunnelRedirectReady(proc)
	}
	if proc.quicCmd != nil {
		return waitTrustTunnelPairReady(proc)
	}
	if proc.protocol == model.FPTN {
		return waitFPTNReady(fmt.Sprintf("FPTN inbound %d", proc.instance.ID), proc.done, proc.cmd, func() bool {
			return fptnExecReady(containerName(proc.instance.ID), `[ -n "$(ss -H -lnt 'sport = :443')" ] && [ -n "$(ss -H -lnt 'sport = :4430')" ]`)
		})
	}
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-proc.done:
		return fmt.Errorf("%s exited during startup: %v", proc.protocol, proc.cmd.ProcessState)
	case <-timer.C:
		return nil
	}
}

func (m *Manager) startLocked(inst Instance) error {
	redirect := false
	if inst.TrustTunnelQUICBind != "" {
		var err error
		redirect, err = trustTunnelRedirectMode(context.Background())
		if err != nil {
			return err
		}
	}
	return m.startLockedMode(inst, redirect)
}

// The explicit mode is used only for restoring a previously running topology
// during a binary transaction. Ordinary reconciliation uses the current policy.
func (m *Manager) startLockedMode(inst Instance, redirect bool) error {
	fp := fingerprint(inst)
	if redirect {
		if _, err := planTrustTunnelRedirect(inst); err != nil {
			return err
		}
		fp += ":official-redirect-v1"
	}
	if old := m.procs[inst.ID]; old != nil {
		select {
		case <-old.done:
			if err := m.stopLocked(inst.ID); err != nil {
				return err
			}
		default:
			if old.trustTunnelRedirect != nil {
				if err := newTrustTunnelNFT().check(context.Background(), *old.trustTunnelRedirect); err != nil {
					// Never keep serving through a missing or changed guard.
					if stopErr := m.stopLocked(inst.ID); stopErr != nil {
						return errors.Join(err, stopErr)
					}
					return err
				}
			}
			if old.fingerprint == fp && !certificateRenewalNeeded(inst) {
				owner, err := captureTrafficOwner(inst)
				if err != nil {
					return err
				}
				if err := m.rebindTrafficOwnerLocked(old, owner); err != nil {
					return err
				}
				// Fingerprints exclude provenance: refresh it when only the
				// saved representation changed, without restarting the child.
				old.instance.Revision = inst.Revision
				old.instance.ClientRevision = inst.ClientRevision
				return nil
			}
		}
	}
	if inst.Protocol == model.VetroffProxy || inst.Protocol == model.TrustTunnel || inst.Protocol == model.FPTN || inst.Protocol == model.OpenFlux {
		active := false
		for _, c := range inst.Settings.Clients {
			active = active || c.Enable
		}
		if !active {
			m.removeLocked(inst.ID)
			return nil
		}
	}
	if redirect {
		if err := checkTrustTunnelRedirectFirewall(context.Background()); err != nil {
			return err
		}
	}
	if inst.Protocol == model.Pingtunnel {
		if err := requirePingtunnelForwardVersion(binary(inst.Protocol)); err != nil {
			return err
		}
		for id, proc := range m.procs {
			if id != inst.ID && proc.protocol == model.Pingtunnel {
				return fmt.Errorf("only one Pingtunnel listener may run per server")
			}
		}
	}
	accounting, err := captureTrafficOwner(inst)
	if err != nil {
		return err
	}
	metricsAddr, quicMetricsAddr := "", ""
	if inst.TrustTunnelQUICBind != "" && !redirect {
		// Reserve both ephemeral addresses together so the two processes
		// never receive the same metrics endpoint.
		var err error
		metricsAddr, quicMetricsAddr, err = allocateTrustTunnelMetrics()
		if err != nil {
			return err
		}
	} else if inst.Protocol == model.TrustTunnel || inst.Protocol == model.FPTN {
		listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		metricsAddr = listener.Addr().String()
		_ = listener.Close()
	}
	// Preflight can overwrite shared credential/certificate files. Read the old
	// process with its old trust material before writing any replacement files.
	if old := m.procs[inst.ID]; old != nil {
		transition := old.protocol == model.TrustTunnel && inst.Protocol == model.TrustTunnel &&
			(old.trustTunnelRedirect != nil) != redirect
		if transition {
			if err := m.checkpointTrustTunnelTransitionLocked(old); err != nil {
				return err
			}
		} else {
			m.handoffTrafficLocked(old)
		}
	}
	var cmd, quicCmd *exec.Cmd
	var cancel context.CancelFunc
	if redirect {
		cmd, cancel, err = m.prepareRedirectTrustTunnelCommand(inst, metricsAddr)
	} else if inst.TrustTunnelQUICBind != "" {
		cmd, quicCmd, cancel, err = prepareTrustTunnelPair(inst, metricsAddr, quicMetricsAddr)
	} else {
		cmd, cancel, err = m.prepareInboundCommand(inst, metricsAddr)
	}
	if err != nil {
		return err
	}
	if err := m.stopLocked(inst.ID); err != nil {
		cancel()
		return err
	}
	cleanupAdditional(inst.ID, inst.Protocol)

	var redirectLease *trustTunnelNFTLease
	if redirect {
		lease, err := prepareTrustTunnelRedirect(inst)
		if err != nil {
			cancel()
			return err
		}
		redirectLease = &lease
	}
	if err := startExternalVPNChildren(cmd, quicCmd, cancel); err != nil {
		if redirectLease != nil {
			err = errors.Join(err, newTrustTunnelNFT().removeStopped(context.Background(), inst))
		}
		return fmt.Errorf("%s: %w", inst.Protocol, err)
	}
	// Snapshot only when starting a new child; unchanged reconciles stay allocation-light.
	snapshot := inst
	data, _ := json.Marshal(inst)
	_ = json.Unmarshal(data, &snapshot)
	snapshot.Revision, snapshot.ClientRevision = inst.Revision, inst.ClientRevision
	proc := &running{accounting: accounting, instance: snapshot, protocol: inst.Protocol, fingerprint: fp, cancel: cancel, cmd: cmd, done: make(chan struct{}), metricsAddr: metricsAddr, quicCmd: quicCmd, quicMetricsAddr: quicMetricsAddr, trustTunnelRedirect: redirectLease, tag: inst.Tag, counters: map[string]trafficCounters{}}
	m.procs[inst.ID] = proc
	if redirectLease != nil {
		go watchTrustTunnelRedirect(proc)
	}
	go func() {
		err := waitExternalVPNChildren(cmd, quicCmd, cancel)
		close(proc.done)
		if !proc.stopping.Load() {
			logger.Warningf("%s inbound %d exited: %v", inst.Protocol, inst.ID, err)
		}
	}()
	return nil
}

func (m *Manager) prepareInboundCommand(inst Instance, metricsAddr string) (*exec.Cmd, context.CancelFunc, error) {
	var cmd *exec.Cmd
	var cancel context.CancelFunc
	var ctx context.Context
	if inst.Protocol == model.FPTN || inst.Protocol == model.OpenFlux {
		var err error
		cmd, cancel, err = m.additionalCommand(inst, metricsAddr)
		if err != nil {
			return nil, nil, err
		}
	} else {
		args, err := files(inst, metricsAddr)
		if err != nil {
			return nil, nil, err
		}
		ctx, cancel = context.WithCancel(context.Background())
		executable := binary(inst.Protocol)
		if inst.Protocol == model.VetroffProxy && vetroffOptions(inst).Security == "reality" {
			executable = vetroffRealityBinary()
		}
		cmd = exec.CommandContext(ctx, executable, args...)
	}
	if inst.Protocol == model.VetroffProxy {
		cmd.Dir = filepath.Dir(cmd.Path)
		cmd.Env = vetroffEnvironment()
		// Check the private server configuration before stopping the active listener.
		v := vetroffOptions(inst)
		if err := v.check(ctx, cmd.Path, v.Security == "reality"); err != nil {
			cancel()
			return nil, nil, err
		}
		var err error
		if v.Security == "reality" || (v.Transport == "vat" && v.EnableUDP) || v.hasUDPRateLimit() {
			err = checkVetroffFeatures(ctx, cmd.Path, v)
			if err != nil {
				cancel()
				return nil, nil, err
			}
		}
		if v.Security == "reality" {
			cmd.Env = append(cmd.Env, "VETROFF_PROBE_KEY="+v.ProbeKey)
		} else {
			err = checkVetroffConfig(ctx, cmd.Path, cmd.Args[2:]...)
		}
		if err != nil {
			cancel()
			return nil, nil, err
		}
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if inst.Protocol == model.VetroffProxy {
		cmd.Args = append(cmd.Args, "--events-json")
		cmd.Stdout = newVetroffStartup(inst)
	}
	prepareVetroffCommand(cmd)
	return cmd, cancel, nil
}

func (m *Manager) removeLocked(id int) {
	if proc := m.procs[id]; proc != nil {
		m.handoffTrafficLocked(proc)
	}
	if err := m.stopLocked(id); err != nil {
		logger.Warningf("external VPN inbound %d cleanup: %v", id, err)
	}
}

func (m *Manager) stopLocked(id int) error {
	if proc := m.procs[id]; proc != nil {
		proc.stopping.Store(true)
		cleanupAdditional(id, proc.protocol)
		proc.cancel()
		select {
		case <-proc.done:
		case <-time.After(2 * time.Second):
			_ = proc.cmd.Process.Kill()
			if proc.quicCmd != nil {
				_ = proc.quicCmd.Process.Kill()
			}
			<-proc.done
		}
		if proc.trustTunnelRedirect != nil {
			if err := newTrustTunnelNFT().removeStopped(context.Background(), proc.instance); err != nil {
				// Keep the reaped process record so the next reconciliation
				// can retry cleanup rather than lose ownership of the table.
				return err
			}
		}
		delete(m.procs, id)
	}
	return nil
}
func (m *Manager) Remove(id int) { m.mu.Lock(); defer m.mu.Unlock(); m.removeLocked(id) }
func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.procs {
		m.removeLocked(id)
	}
}

func (m *Manager) Reconcile(instances []Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _ = m.reconcileLocked(instances)
}

func (m *Manager) reconcileLocked(instances []Instance) ([]Instance, error) {
	requests := make([]sidecartraffic.Desired, len(instances))
	for i, inst := range instances {
		requests[i] = inst.desiredState()
	}
	allowed, err := sidecartraffic.Current(requests)
	if err != nil {
		logger.Warningf("externalvpn: reconcile skipped: %v", err)
		return nil, err
	}
	current := make([]Instance, 0, len(instances))
	for i, inst := range instances {
		if allowed[i] {
			current = append(current, inst)
		}
	}
	instances = current
	sort.Slice(instances, func(i, j int) bool { return instances[i].ID < instances[j].ID })
	desired := map[int]bool{}
	for _, inst := range instances {
		desired[inst.ID] = true
	}
	for id := range m.procs {
		if !desired[id] {
			m.removeLocked(id)
		}
	}
	for _, inst := range instances {
		if err := m.ensureLocked(inst); err != nil {
			if m.lastErrors[inst.ID] != err.Error() {
				logger.Warningf("%s inbound %d: %v", inst.Protocol, inst.ID, err)
				m.lastErrors[inst.ID] = err.Error()
			}
		} else {
			delete(m.lastErrors, inst.ID)
		}
	}
	return instances, nil
}

func ExportTrustTunnelLink(inst Instance, email, address string, port int) (string, error) {
	if inst.Protocol != model.TrustTunnel {
		return "", fmt.Errorf("not a TrustTunnel inbound")
	}
	address = strings.Trim(strings.TrimSpace(address), "[]")
	if address == "" || net.ParseIP(address) != nil && net.ParseIP(address).IsUnspecified() {
		return "", fmt.Errorf("a public address is required")
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("a valid port is required")
	}
	found := false
	for _, c := range inst.Settings.Clients {
		if c.Email == email && c.Enable {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("client is disabled or absent")
	}
	folder := filepath.Join(directory(), strconv.Itoa(inst.ID))
	vpn, hosts := filepath.Join(folder, "vpn.toml"), filepath.Join(folder, "hosts.toml")
	if _, err := os.Stat(vpn); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	target := net.JoinHostPort(address, strconv.Itoa(port))
	output, err := exec.CommandContext(ctx, binary(model.TrustTunnel), vpn, hosts, "-c", email, "-a", target, "--format", "deeplink").Output()
	if err != nil {
		return "", err
	}
	link := strings.TrimSpace(string(output))
	if !strings.HasPrefix(link, "tt://?") {
		return "", fmt.Errorf("TrustTunnel returned an invalid deep link")
	}
	return link, nil
}

type (
	trafficCounters struct{ up, down uint64 }
	TrafficDelta    struct {
		Tag, Email string
		Up, Down   int64
		Active     bool
	}
)

func (m *Manager) CollectTraffic() []TrafficDelta {
	deltas, _ := m.CollectTrafficChecked()
	return deltas
}

func (m *Manager) CollectTrafficChecked() ([]TrafficDelta, error) {
	return m.collectTrafficChecked(false)
}

// CollectTrafficPersisted accepts bytes with the immutable runtime owner before returning.
func (m *Manager) CollectTrafficPersisted() ([]TrafficDelta, error) {
	return m.collectTrafficChecked(true)
}

func (m *Manager) collectTrafficChecked(persist bool) ([]TrafficDelta, error) {
	var collectErr error
	m.mu.Lock()
	processes := make([]*running, 0, len(m.procs))
	owners := make(map[*running]*sidecartraffic.Owner, len(m.procs))
	epochs := make(map[*running]uint64, len(m.procs))
	for _, proc := range m.procs {
		processes = append(processes, proc)
		owners[proc] = proc.accounting
		epochs[proc] = proc.trafficEpoch
	}
	m.mu.Unlock()
	// Poll independent processes concurrently without blocking inbound CRUD on
	// every socket/HTTP timeout. Each process serializes its counter baseline.
	var resultMu sync.Mutex
	var wg sync.WaitGroup
	limit := make(chan struct{}, 8)
	var deltas []TrafficDelta
	for _, proc := range processes {
		limit <- struct{}{}
		wg.Add(1)
		go func(proc *running) {
			defer wg.Done()
			defer func() { <-limit }()
			proc.statsMu.Lock()
			defer proc.statsMu.Unlock()
			if proc.stopping.Load() {
				return
			}
			if persist && proc.trafficEpoch != epochs[proc] {
				resultMu.Lock()
				collectErr = errors.Join(collectErr, fmt.Errorf("%s inbound %d: accounting owner changed during metrics poll", proc.protocol, proc.instance.ID))
				resultMu.Unlock()
				return
			}
			if persist && owners[proc] == nil {
				resultMu.Lock()
				collectErr = errors.Join(collectErr, fmt.Errorf("%s inbound %d: runtime traffic owner unavailable", proc.protocol, proc.instance.ID))
				resultMu.Unlock()
				return
			}
			var previous map[string]trafficCounters
			if persist {
				previous = maps.Clone(proc.counters)
			}
			rows, err := m.collectProcessTrafficChecked(proc)
			if persist {
				samples := make([]sidecartraffic.Sample, 0, len(rows))
				for _, d := range rows {
					samples = append(samples, sidecartraffic.Sample{Email: d.Email, Up: d.Up, Down: d.Down, Active: d.Active})
				}
				accepted, storeErr := owners[proc].Store(samples)
				err = errors.Join(err, storeErr)
				if !accepted {
					proc.counters = previous
					rows = nil
				}
			}
			resultMu.Lock()
			if err != nil {
				collectErr = errors.Join(collectErr, fmt.Errorf("%s inbound %d: %w", proc.protocol, proc.instance.ID, err))
			}
			deltas = append(deltas, rows...)
			resultMu.Unlock()
		}(proc)
	}
	wg.Wait()
	return deltas, collectErr
}

var metricsHTTPClient = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil, MaxIdleConns: 32, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second}}

func (m *Manager) collectProcessTrafficChecked(proc *running) ([]TrafficDelta, error) {
	return m.collectProcessTrafficMode(proc, false)
}

func (m *Manager) collectProcessTrafficMode(proc *running, includeIdle bool) ([]TrafficDelta, error) {
	if proc.protocol == model.FPTN || proc.protocol == model.OpenFlux {
		return m.collectAdditionalTrafficMode(proc, includeIdle)
	}
	if proc.metricsAddr == "" {
		if proc.protocol == model.TrustTunnel {
			return nil, errors.New("client metrics unavailable")
		}
		return nil, nil // This protocol does not expose per-client metrics.
	}
	primary, err := readTrustTunnelMetrics(context.Background(), proc.metricsAddr)
	if err != nil {
		return nil, err
	}
	if proc.quicMetricsAddr == "" {
		return collectTrustTunnelCombinedMetrics(proc, primary, includeIdle), nil
	}
	secondary, err := readTrustTunnelMetrics(context.Background(), proc.quicMetricsAddr)
	if err != nil {
		// Both samples must succeed before either baseline advances.
		return nil, err
	}
	return collectTrustTunnelMetrics(proc, primary, secondary, includeIdle), nil
}
