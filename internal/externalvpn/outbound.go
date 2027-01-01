package externalvpn

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
	"github.com/SawaMEN/3x-ui/v3/internal/sudoku"
)

type OutboundSettings struct {
	VetroffCongestion
	CACert               string              `json:"caCert,omitempty"`
	BrowserProfile       string              `json:"browserProfile,omitempty"`
	H3Fallback           string              `json:"h3Fallback,omitempty"`
	QUICHandshakeTimeout string              `json:"quicHandshakeTimeout,omitempty"`
	Link                 string              `json:"link"`
	EnableUDP            bool                `json:"enableUDP"`
	UDPStream            bool                `json:"udpStream"`
	Token                string              `json:"token"`
	MTU                  int                 `json:"mtu"`
	SNI                  string              `json:"sni"`
	Bypass               string              `json:"bypass"`
	Secret               string              `json:"secret"`
	Context              string              `json:"context"`
	Transports           []OpenFluxTransport `json:"transports"`
}

type managedOutbound struct {
	probe       bool
	raw         map[string]any
	fingerprint string
	port        int
	password    string
	cmd         *exec.Cmd
	cancel      context.CancelFunc
	done        chan struct{}
	container   string
	nextRetry   time.Time
	failures    int
}

var (
	outboundMu        = newOutboundMutex()
	outboundProcesses = map[string]*managedOutbound{}
	outboundPlans     = map[string]*managedOutbound{}
)

func IsAdditionalOutbound(raw map[string]any) bool {
	p, _ := raw["protocol"].(string)
	return strings.EqualFold(p, "fptn") || strings.EqualFold(p, "openflux") || strings.EqualFold(p, "vetroff") || strings.EqualFold(p, "sudoku")
}

func ValidateAdditionalOutbound(raw map[string]any) error {
	data, err := json.Marshal(raw["settings"])
	if err != nil {
		return err
	}
	var s OutboundSettings
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	p, _ := raw["protocol"].(string)
	if strings.EqualFold(p, "vetroff") {
		return validateVetroffOutbound(s)
	}
	if strings.EqualFold(p, "sudoku") {
		return validateSudokuOutbound(s)
	}
	if strings.EqualFold(p, "fptn") {
		if !strings.HasPrefix(s.Token, "fptn:") {
			return fmt.Errorf("FPTN outbound requires an upstream access token")
		}
		if s.MTU != 0 && (s.MTU < 576 || s.MTU > 9000) {
			return fmt.Errorf("invalid FPTN MTU")
		}
		if s.SNI != "" && !domainPattern.MatchString(s.SNI) {
			return fmt.Errorf("invalid FPTN SNI")
		}
		if s.Bypass != "" && s.Bypass != "obfuscation" && s.Bypass != "sni-spoofing" {
			return fmt.Errorf("unsupported FPTN bypass preset")
		}
		_, err := DecodeFPTNToken(s.Token)
		return err
	}
	inst := Instance{Protocol: model.OpenFlux, Port: 443, Settings: Settings{Context: s.Context, Transports: s.Transports, Clients: []Client{{Email: "outbound", Password: s.Secret, Enable: true}}}}
	if err := inst.Validate(); err != nil {
		return err
	}
	for _, t := range s.Transports {
		if t.Type == "oneme" && !validOpenFluxMAXUID(t.UID) {
			return fmt.Errorf("MAX outbound requires the server account ID")
		}
		if t.Type == "direct" {
			host, port, err := net.SplitHostPort(t.Dial)
			n, e := strconv.Atoi(port)
			if err != nil || e != nil || host == "" || strings.ContainsAny(t.Dial, "\r\n\x00#; \t") || n < 1 || n > 65535 {
				return fmt.Errorf("OpenFlux direct outbound requires host:port")
			}
		}
	}
	return nil
}

// PlanOutbound allocates a stable bridge identity without starting/stopping a
// child or rewriting its files. Preview and candidate checks use this path.
func PlanOutbound(raw map[string]any) (map[string]any, error) {
	if err := ValidateAdditionalOutbound(raw); err != nil {
		return nil, err
	}
	tag, _ := raw["tag"].(string)
	if strings.TrimSpace(tag) == "" {
		return nil, fmt.Errorf("managed outbound requires tag")
	}
	outboundMu.Lock()
	defer outboundMu.Unlock()
	plan, err := planOutboundLocked(tag, raw)
	if err != nil {
		return nil, err
	}
	return outboundBridge(tag, plan), nil
}

func outboundFingerprint(data []byte) string {
	key, err := pbkdf2.Key(sha256.New, string(data), []byte("3x-ui-outbound-fp"), 4096, sha256.Size)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(key)
}

func outboundDirSuffix(tag string) string {
	key, err := pbkdf2.Key(sha256.New, tag, []byte("3x-ui-outbound-dir"), 4096, 8)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(key)
}

func planOutboundLocked(tag string, raw map[string]any) (*managedOutbound, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	fingerprint := outboundFingerprint(data)
	if plan := outboundPlans[tag]; plan != nil && plan.fingerprint == fingerprint {
		if active := outboundProcesses[tag]; active != nil {
			plan.port, plan.password = active.port, active.password
		}
		return plan, nil
	}
	plan := &managedOutbound{fingerprint: fingerprint}
	if err := json.Unmarshal(data, &plan.raw); err != nil {
		return nil, err
	}
	old := outboundProcesses[tag]
	if old == nil {
		old = outboundPlans[tag]
	}
	if old != nil {
		plan.port, plan.password = old.port, old.password
	}
	if plan.port == 0 {
		listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		plan.port = listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
	}
	if plan.password == "" {
		plan.password = uuid.NewString()
	}
	outboundPlans[tag] = plan
	return plan, nil
}

// OutboundsApplied includes the sidecar configuration behind stable bridge
// addresses: identical native JSON does not imply identical VPN credentials.
func OutboundsApplied(raws []map[string]any) bool {
	outboundMu.Lock()
	defer outboundMu.Unlock()
	tags := map[string]bool{}
	for _, raw := range raws {
		tag, _ := raw["tag"].(string)
		tags[tag] = true
		data, err := json.Marshal(raw)
		if err != nil {
			return false
		}
		fingerprint := outboundFingerprint(data)
		proc := outboundProcesses[tag]
		if proc == nil || proc.fingerprint != fingerprint || proc.done == nil {
			return false
		}
		select {
		case <-proc.done:
			return false
		default:
		}
	}
	for tag, proc := range outboundProcesses {
		if !proc.probe && !tags[tag] {
			return false
		}
	}
	return true
}

// ApplyOutbounds stages desired sidecars only after the candidate has passed
// validation. Finish(true) retires obsolete children; Finish(false) restores
// replaced ones and removes newly started children. Callers serialize applies.
func ApplyOutbounds(raws []map[string]any) (finish func(bool) error, err error) {
	// Reject an invalid desired set before touching any live sidecar.
	seen := make(map[string]bool, len(raws))
	for _, raw := range raws {
		if err := ValidateAdditionalOutbound(raw); err != nil {
			return nil, err
		}
		tag, _ := raw["tag"].(string)
		if strings.TrimSpace(tag) == "" || seen[tag] {
			return nil, fmt.Errorf("managed outbounds require unique nonempty tags")
		}
		seen[tag] = true
	}
	previous := map[string]*managedOutbound{}
	tags := map[string]bool{}
	outboundMu.Lock()
	for _, raw := range raws {
		tag, _ := raw["tag"].(string)
		tags[tag] = true
		previous[tag] = outboundProcesses[tag]
	}
	outboundMu.Unlock()
	var once sync.Once
	var finishErr error
	finish = func(commit bool) error {
		once.Do(func() {
			if commit {
				KeepOutbounds(tags)
				return
			}
			for tag, old := range previous {
				if old != nil {
					_, restoreErr := EnsureOutbound(old.raw)
					if restoreErr == nil {
						outboundMu.Lock()
						restored := outboundProcesses[tag]
						outboundMu.Unlock()
						if restored != old {
							restoreErr = waitOutboundStartup(tag, restored)
						}
					}
					finishErr = errors.Join(finishErr, restoreErr)
				} else {
					outboundMu.Lock()
					if proc := outboundProcesses[tag]; proc != nil {
						stopOutbound(proc)
						delete(outboundProcesses, tag)
					}
					outboundMu.Unlock()
				}
			}
		})
		return finishErr
	}
	for _, raw := range raws {
		if _, err := EnsureOutbound(raw); err != nil {
			return nil, errors.Join(err, finish(false))
		}
		tag, _ := raw["tag"].(string)
		outboundMu.Lock()
		proc := outboundProcesses[tag]
		outboundMu.Unlock()
		if proc != previous[tag] {
			if err := waitOutboundStartup(tag, proc); err != nil {
				return nil, errors.Join(err, finish(false))
			}
		}
	}
	return finish, nil
}

func waitOutboundStartup(tag string, proc *managedOutbound) error {
	return waitOutboundStartupContext(context.Background(), tag, proc)
}

func waitOutboundStartupContext(ctx context.Context, tag string, proc *managedOutbound) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if proc == nil || proc.done == nil {
		return fmt.Errorf("managed outbound %q disappeared during apply", tag)
	}
	protocol, _ := proc.raw["protocol"].(string)
	if strings.EqualFold(protocol, "fptn") {
		return waitFPTNReadyContext(ctx, fmt.Sprintf("FPTN outbound %q", tag), proc.done, proc.cmd, func() bool {
			return fptnExecReadyContext(ctx, proc.container, `ip -4 -o addr show dev fptn0 | grep -q ' inet ' && [ -n "$(ss -H -lnt 'sport = :1080')" ]`)
		})
	}
	if !strings.EqualFold(protocol, "vetroff") && !strings.EqualFold(protocol, "sudoku") {
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-proc.done:
			return fmt.Errorf("managed outbound %q exited during startup: %s", tag, proc.cmd.ProcessState)
		case <-timer.C:
			return nil
		}
	}
	// Vetroff prepares its TLS/Necko runtime before listening, and a Sudoku
	// container needs time to initialize. A live process is not yet a usable
	// SOCKS bridge. The old 10s budget spuriously failed slow Necko starts.
	label := "VetroffProxy"
	if strings.EqualFold(protocol, "sudoku") {
		label = "Sudoku"
	}
	const startupTimeout = 60 * time.Second
	deadline := time.NewTimer(startupTimeout)
	defer deadline.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-proc.done:
			return fmt.Errorf("%s outbound %q exited before SOCKS was ready: %s (inspect sidecar logs)", label, tag, proc.cmd.ProcessState)
		case <-deadline.C:
			return fmt.Errorf("%s outbound %q did not start its loopback SOCKS listener within %s (inspect sidecar logs for initialization errors)", label, tag, startupTimeout)
		case <-poll.C:
			if vetroffSocksReadyContext(ctx, proc.port) {
				return nil
			}
		}
	}
}

// Docker's host proxy accepts TCP before the container listener is ready.
// Check the actual private runtime and stop waiting when its owner exits.
func waitFPTNReady(label string, done <-chan struct{}, cmd *exec.Cmd, ready func() bool) error {
	return waitFPTNReadyContext(context.Background(), label, done, cmd, ready)
}

func waitFPTNReadyContext(ctx context.Context, label string, done <-chan struct{}, cmd *exec.Cmd, ready func() bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	deadline := time.NewTimer(90 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(500 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return fmt.Errorf("%s exited before its private VPN runtime was ready: %s", label, cmd.ProcessState)
		case <-deadline.C:
			return fmt.Errorf("%s did not start its private VPN runtime", label)
		case <-poll.C:
			if ready() {
				return nil
			}
		}
	}
}

func fptnExecReady(container, command string) bool {
	return fptnExecReadyContext(context.Background(), container, command)
}

func fptnExecReadyContext(parent context.Context, container, command string) bool {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "docker", "exec", container, "/bin/sh", "-c", command).Run() == nil
}

// A SOCKS5 no-auth greeting checks the local bridge, without attempting to
// reach a third-party site or transmitting the outbound's connection secret.
func vetroffSocksReadyContext(ctx context.Context, port int) bool {
	conn, err := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		return false
	}
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return false
	}
	response := make([]byte, 2)
	if _, err := io.ReadFull(conn, response); err != nil {
		return false
	}
	return response[0] == 0x05 && response[1] == 0x00
}

func EnsureOutbound(raw map[string]any) (map[string]any, error) { return ensureOutbound(raw, false) }

func ensureOutbound(raw map[string]any, probe bool) (map[string]any, error) {
	if err := ValidateAdditionalOutbound(raw); err != nil {
		return nil, err
	}
	tag, _ := raw["tag"].(string)
	if strings.TrimSpace(tag) == "" {
		return nil, fmt.Errorf("managed outbound requires tag")
	}
	outboundMu.Lock()
	defer outboundMu.Unlock()
	return ensureOutboundLocked(context.Background(), raw, probe)
}

func ensureOutboundLocked(ctx context.Context, raw map[string]any, probe bool) (map[string]any, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	tag, _ := raw["tag"].(string)
	data, _ := json.Marshal(raw)
	fingerprint := outboundFingerprint(data)
	old := outboundProcesses[tag]
	if old != nil {
		alive := true
		select {
		case <-old.done:
			alive = false
		default:
		}
		if old.fingerprint == fingerprint && alive {
			return outboundBridge(tag, old), nil
		}
		stopOutbound(old)
	}
	proc := &managedOutbound{fingerprint: fingerprint, probe: probe}
	if !probe {
		if plan := outboundPlans[tag]; plan != nil && plan.fingerprint == fingerprint {
			proc.port, proc.password = plan.port, plan.password
		}
	}
	if err := json.Unmarshal(data, &proc.raw); err != nil {
		return nil, err
	}
	if old != nil {
		proc.port, proc.password = old.port, old.password
	}
	if proc.port == 0 {
		listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		proc.port = listener.Addr().(*net.TCPAddr).Port
		listener.Close()
	}
	if proc.password == "" {
		proc.password = uuid.NewString()
	}
	if err := startOutboundContext(ctx, tag, proc); err != nil {
		delete(outboundProcesses, tag)
		return nil, err
	}
	outboundProcesses[tag] = proc
	return outboundBridge(tag, proc), nil
}

func outboundBridge(tag string, proc *managedOutbound) map[string]any {
	server := map[string]any{"address": "127.0.0.1", "port": proc.port}
	// OpenFlux exposes an unauthenticated SOCKS listener, restricted to loopback.
	p, _ := proc.raw["protocol"].(string)
	if strings.EqualFold(p, "fptn") {
		return map[string]any{"tag": tag, "protocol": "vless", "settings": map[string]any{"vnext": []any{map[string]any{"address": "127.0.0.1", "port": proc.port, "users": []any{map[string]any{"id": proc.password, "encryption": "none"}}}}}, "streamSettings": map[string]any{"network": "tcp", "security": "none"}}
	}
	return map[string]any{"tag": tag, "protocol": "socks", "settings": map[string]any{"servers": []any{server}}}
}

func startOutbound(tag string, proc *managedOutbound) error {
	return startOutboundContext(context.Background(), tag, proc)
}

func startOutboundContext(parent context.Context, tag string, proc *managedOutbound) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	p, _ := proc.raw["protocol"].(string)
	data, _ := json.Marshal(proc.raw["settings"])
	var s OutboundSettings
	_ = json.Unmarshal(data, &s)
	suffix := outboundDirSuffix(tag)
	folder := filepath.Join(directory(), "outbound-"+suffix)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	runParent := context.Background()
	if proc.probe {
		runParent = parent
	}
	ctx, cancel := context.WithCancel(runParent)
	proc.cancel = cancel
	if strings.EqualFold(p, "sudoku") {
		// Upstream Sudoku listens on every interface. Never launch it on the
		// host: Docker publishes just the selected loopback SOCKS bridge.
		cfg, err := sudokuOutboundConfig(s.Link)
		if err != nil {
			cancel()
			return err
		}
		path := filepath.Join(folder, "sudoku.json")
		if err := writePrivate(path, cfg); err != nil {
			cancel()
			return err
		}
		executable, err := filepath.Abs(sudoku.GetBinaryPath(config.GetBinFolderPath()))
		if err != nil {
			cancel()
			return err
		}
		if !sudoku.IsInstalled(config.GetBinFolderPath()) {
			cancel()
			return fmt.Errorf("Sudoku node routing requires the installed official Sudoku component")
		}
		// Debian supports both statically and dynamically linked official Go releases.
		const image = "debian:bookworm-slim"
		checkCtx, checkCancel := context.WithTimeout(parent, 10*time.Second)
		checkErr := exec.CommandContext(checkCtx, "docker", "image", "inspect", image).Run()
		checkCancel()
		if checkErr != nil {
			cancel()
			return fmt.Errorf("Sudoku node routing needs a running Docker daemon and the local %s image (docker pull %s): %w", image, image, checkErr)
		}
		proc.container = containerName(0) + "-out-" + suffix
		cleanupCtx, cleanupCancel := context.WithTimeout(parent, 5*time.Second)
		_ = exec.CommandContext(cleanupCtx, "docker", "rm", "-f", proc.container).Run()
		cleanupCancel()
		proc.cmd = exec.CommandContext(ctx, "docker", "run", "--rm",
			"--name", proc.container, "--read-only", "--cap-drop=ALL",
			"--security-opt=no-new-privileges", "--pids-limit=128",
			"--publish", fmt.Sprintf("127.0.0.1:%d:1080/tcp", proc.port),
			"--mount", "type=bind,src="+executable+",dst=/usr/local/bin/sudoku-tunnel,readonly",
			"--mount", "type=bind,src="+path+",dst=/run/sudoku.json,readonly",
			image, "/usr/local/bin/sudoku-tunnel", "-c", "/run/sudoku.json")
	} else if strings.EqualFold(p, "vetroff") {
		connection := filepath.Join(folder, "connection.txt")
		if err := writePrivate(connection, []byte(s.Link+"\n")); err != nil {
			cancel()
			return err
		}
		command := binary(model.VetroffProxy)
		// Choose a runtime from the already validated client profile.
		var profile struct {
			Transport string `json:"transport"`
			Security  string `json:"security"`
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(s.Link, "vetroff://"))
		if err != nil || json.Unmarshal(raw, &profile) != nil {
			cancel()
			return fmt.Errorf("invalid VetroffProxy connection profile")
		}
		if profile.Security == "reality" {
			command = vetroffRealityBinary()
		}
		if _, err := os.Stat(command); err != nil {
			cancel()
			return fmt.Errorf("VetroffProxy outbound requires an installed VetroffProxy bundle: %w", err)
		}
		if err := s.VetroffCongestion.check(parent, command, profile.Security == "reality"); err != nil {
			cancel()
			return err
		}
		profileArgs := []string{"--link-file", connection}
		if s.CACert != "" {
			profileArgs = append(profileArgs, "--ca-cert", s.CACert)
		}
		// The bundled TLS client uses quic-go. Explicit sender profiles bypass
		// the managed Necko transport, which owns its congestion controller.
		if profile.Security != "reality" && strings.HasPrefix(profile.Transport, "h3-") &&
			(manualVetroffCC(s.TCPCongestion) || manualVetroffCC(s.QUICCongestion)) {
			profileArgs = append(profileArgs, "--engine", "builtin")
		}
		checkCC := s.VetroffCongestion
		// check-config reads the link's fallback only. Local --h3-fallback
		// takes effect at client start. The TCP option was probed above.
		if s.H3Fallback == "h2" {
			checkCC.TCPCongestion = ""
		}
		var runtimeProfile vetroffRuntimeProfile
		if err := checkVetroffRuntime(parent, command, &runtimeProfile, append(profileArgs, checkCC.clientArgs()...)...); err != nil {
			cancel()
			return err
		}
		args := append([]string{"client"}, profileArgs...)
		args = append(args, "--listen", net.JoinHostPort("127.0.0.1", strconv.Itoa(proc.port)))
		if s.BrowserProfile != "" && s.BrowserProfile != "none" && s.BrowserProfile != "auto" {
			args = append(args, "--browser-profile", s.BrowserProfile)
		}
		if s.EnableUDP {
			args = append(args, "--enable-udp")
		} else {
			// A bond_udp link otherwise enables both UDP and streaming implicitly.
			args = append(args, "--enable-udp=false")
		}
		if s.UDPStream {
			args = append(args, "--udp-stream")
		}
		// VAT manages its own scheduling.
		if runtimeProfile.Bond && runtimeProfile.Transport != "vat" {
			args = append(args, "--bond-adaptive", "--bond-autotune", "--bond-traffic", "auto")
		}
		args = append(args, vetroffQUICOptions(s)...)
		args = append(args, s.VetroffCongestion.clientArgs()...)
		proc.cmd = exec.CommandContext(ctx, command, args...)
		proc.cmd.Dir = filepath.Dir(command)
		// The core uses a local unauthenticated SOCKS bridge. Do not inherit
		// unrelated host SOCKS credentials, and never expose this listener on LAN.
		proc.cmd.Env = vetroffEnvironment()
		prepareVetroffCommand(proc.cmd)
	} else if strings.EqualFold(p, "openflux") {
		secret := filepath.Join(folder, "secret")
		if strings.ContainsAny(secret, "\r\n#;") {
			cancel()
			return fmt.Errorf("unsupported runtime directory")
		}
		if err := writePrivate(secret, []byte(s.Secret)); err != nil {
			cancel()
			return err
		}
		var conf strings.Builder
		fmt.Fprintf(&conf, "[Interface]\nRole = client\nInbound = socks5\nSocks5 = 127.0.0.1:%d\nCodec = batched\nEncryptionKeyFile = %s\nSessionContext = %s\nCookieStore = %s\n", proc.port, secret, openFluxINIContext(s.Context), filepath.Join(folder, "cookies.json"))
		for _, carrier := range s.Transports {
			writeOpenFluxTransport(&conf, carrier, carrier.Dial, false)
		}
		path := filepath.Join(folder, "client.conf")
		if err := writePrivate(path, []byte(conf.String())); err != nil {
			cancel()
			return err
		}
		proc.cmd = exec.CommandContext(ctx, binary(model.OpenFlux), "--config", path, "--session-context", s.Context, "--negotiate")
	} else {
		checkCtx, checkCancel := context.WithTimeout(parent, 10*time.Second)
		checkErr := exec.CommandContext(checkCtx, "docker", "image", "inspect", "3x-ui-fptn-client:0.4.6").Run()
		checkCancel()
		if checkErr != nil {
			cancel()
			return fmt.Errorf("FPTN outbound requires a running Docker daemon and the installed FPTN client image: %w", checkErr)
		}
		if err := writePrivate(filepath.Join(folder, "token"), []byte(s.Token)); err != nil {
			cancel()
			return err
		}
		if s.MTU == 0 {
			s.MTU = 1400
		}
		if s.SNI == "" {
			s.SNI = "www.bing.com"
		}
		if s.Bypass == "" {
			s.Bypass = "sni-spoofing"
		}
		// The VLESS bridge can dial only via fptn0; DNS takes the same outbound.
		// A dead tunnel therefore fails closed instead of falling back to eth0.
		socks := fptnBridgeConfig(proc.password)
		cfg, _ := json.Marshal(socks)
		if err := writePrivate(filepath.Join(folder, "socks.json"), cfg); err != nil {
			cancel()
			return err
		}

		if err := writePrivate(filepath.Join(folder, "run.sh"), []byte(fptnOutboundScript)); err != nil {
			cancel()
			return err
		}
		sb, err := filepath.Abs(config.OwnerCoreBinaryPath())
		if err != nil {
			cancel()
			return err
		}
		if _, err := os.Stat(sb); err != nil {
			cancel()
			return fmt.Errorf("FPTN outbound requires installed owner hiddify-core: %w", err)
		}
		proc.container = containerName(0) + "-out-" + suffix
		cleanupCtx, done := context.WithTimeout(parent, 5*time.Second)
		_ = exec.CommandContext(cleanupCtx, "docker", "rm", "-f", proc.container).Run()
		done()
		proc.cmd = exec.CommandContext(ctx, "docker", "run", "--rm", "--name", proc.container, "--cap-add", "NET_ADMIN", "--device", "/dev/net/tun:/dev/net/tun", "--publish", fmt.Sprintf("127.0.0.1:%d:1080/tcp", proc.port), "--mount", "type=bind,src="+folder+",dst=/run/panel,readonly", "--mount", "type=bind,src="+sb+",dst=/usr/bin/panel-core,readonly", "3x-ui-fptn-client:0.4.6", "/bin/sh", "/run/panel/run.sh", strconv.Itoa(s.MTU), s.SNI, s.Bypass)
	}
	prepareVetroffCommand(proc.cmd)
	// Diagnostic children may print provider URLs or account IDs; never mirror
	// their output into global panel logs. Production sidecars retain logging.
	if proc.probe && strings.EqualFold(p, "openflux") {
		proc.cmd.Stdout, proc.cmd.Stderr = io.Discard, io.Discard
	} else {
		proc.cmd.Stdout, proc.cmd.Stderr = os.Stdout, os.Stderr
	}
	if parent.Err() != nil {
		cancel()
		return parent.Err()
	}
	if err := proc.cmd.Start(); err != nil {
		cancel()
		return err
	}
	proc.done = make(chan struct{})
	go func() { _ = proc.cmd.Wait(); close(proc.done) }()
	return nil
}

func stopOutbound(proc *managedOutbound) {
	if proc.container != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = exec.CommandContext(ctx, "docker", "rm", "-f", proc.container).Run()
		cancel()
	}
	if proc.cancel != nil {
		proc.cancel()
	}
	if proc.done != nil {
		select {
		case <-proc.done:
		case <-time.After(3 * time.Second):
		}
	}
}

func KeepOutbounds(tags map[string]bool) {
	outboundMu.Lock()
	defer outboundMu.Unlock()
	for tag := range outboundPlans {
		if !tags[tag] {
			delete(outboundPlans, tag)
		}
	}
	for tag, proc := range outboundProcesses {
		if !tags[tag] && (!proc.probe || tags == nil) {
			stopOutbound(proc)
			delete(outboundProcesses, tag)
		}
	}
}

func RefreshOutbounds() {
	outboundMu.Lock()
	defer outboundMu.Unlock()
	for tag, proc := range outboundProcesses {
		if proc.probe {
			continue
		}
		select {
		case <-proc.done:
		default:
			continue
		}
		if time.Now().Before(proc.nextRetry) {
			continue
		}
		stopOutbound(proc)
		if err := startOutbound(tag, proc); err != nil {
			logger.Warningf("managed VPN outbound %q: %v", tag, err)
		}
		// Do not run a tight restart loop for an invalid config or unreachable
		// runtime. Keep the same bridge address through every recovery attempt.
		proc.failures++
		if proc.failures > 6 {
			proc.failures = 6
		}
		proc.nextRetry = time.Now().Add(time.Duration(1<<proc.failures) * time.Second)
	}
}

// RemoveOutboundProtocol stops an uninstalled sidecar and drops its plans
// so the periodic supervisor cannot resurrect it while its executable is
// being removed. Other managed outbound protocols are unaffected.
func RemoveOutboundProtocol(protocol model.Protocol) {
	outboundMu.Lock()
	defer outboundMu.Unlock()
	for tag, proc := range outboundProcesses {
		p, _ := proc.raw["protocol"].(string)
		if strings.EqualFold(p, string(protocol)) {
			stopOutbound(proc)
			delete(outboundProcesses, tag)
		}
	}
	for tag, plan := range outboundPlans {
		p, _ := plan.raw["protocol"].(string)
		if strings.EqualFold(p, string(protocol)) {
			delete(outboundPlans, tag)
		}
	}
}

func stopOutboundProtocol(protocol model.Protocol) {
	outboundMu.Lock()
	defer outboundMu.Unlock()
	for _, proc := range outboundProcesses {
		p, _ := proc.raw["protocol"].(string)
		if strings.EqualFold(p, string(protocol)) {
			stopOutbound(proc)
			proc.nextRetry = time.Time{}
		}
	}
}

// Probe processes use separate identities so a temporary test cannot replace
// the live tunnel or be restarted indefinitely by the regular supervisor.
func EnsureProbeOutbound(raw map[string]any) (map[string]any, func(), error) {
	return EnsureProbeOutboundContext(context.Background(), raw)
}

// EnsureProbeOutboundContext owns only an isolated temporary child. Canceling
// its setup never touches an existing production tunnel with the same user tag.
func EnsureProbeOutboundContext(ctx context.Context, raw map[string]any) (map[string]any, func(), error) {
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, nil, err
	}
	var isolated map[string]any
	if err := json.Unmarshal(data, &isolated); err != nil {
		return nil, nil, err
	}
	if err := ValidateAdditionalOutbound(isolated); err != nil {
		return nil, nil, err
	}
	tag, _ := raw["tag"].(string)
	probeTag := "__probe_" + uuid.NewString()
	isolated["tag"] = probeTag
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			outboundMu.Lock()
			defer outboundMu.Unlock()
			if proc := outboundProcesses[probeTag]; proc != nil {
				stopOutbound(proc)
				delete(outboundProcesses, probeTag)
			}
			_ = os.RemoveAll(filepath.Join(directory(), "outbound-"+outboundDirSuffix(probeTag)))
		})
	}
	if err := outboundMu.LockContext(ctx); err != nil {
		return nil, nil, err
	}
	bridge, err := ensureOutboundLocked(ctx, isolated, true)
	proc := outboundProcesses[probeTag]
	outboundMu.Unlock()
	if err == nil {
		err = waitOutboundStartupContext(ctx, probeTag, proc)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	bridge["tag"] = tag
	return bridge, cleanup, nil
}

func fptnBridgeConfig(password string) map[string]any {
	return map[string]any{"log": map[string]any{"level": "warn"}, "inbounds": []any{map[string]any{"type": "vless", "tag": "panel-in", "listen": "0.0.0.0", "listen_port": 1080, "users": []any{map[string]any{"name": "panel", "uuid": password}}}}, "outbounds": []any{map[string]any{"type": "direct", "tag": "vpn-out", "bind_interface": "fptn0"}}, "dns": map[string]any{"servers": []any{map[string]any{"type": "udp", "tag": "vpn-dns", "server": "1.1.1.1", "detour": "vpn-out"}}, "final": "vpn-dns", "strategy": "ipv4_only"}, "route": map[string]any{"final": "vpn-out", "default_domain_resolver": "vpn-dns"}}
}

const fptnOutboundScript = `#!/bin/sh
set -eu
/usr/bin/fptn-client-cli --access-token "$(cat /run/panel/token)" --tun-interface-name fptn0 --mtu-size "$1" --sni "$2" --bypass-method "$3" --enable-ad-block false &
client=$!
trap 'kill "$client" 2>/dev/null || true' EXIT INT TERM
n=0
while ! ip link show fptn0 >/dev/null 2>&1; do
 kill -0 "$client" || exit 1
 n=$((n+1)); [ "$n" -le 60 ] || exit 1
 sleep 1
done
/usr/bin/panel-core srun -c /run/panel/socks.json &
socks=$!
while kill -0 "$client" 2>/dev/null && kill -0 "$socks" 2>/dev/null; do sleep 1; done
kill "$client" "$socks" 2>/dev/null || true
exit 1
`
