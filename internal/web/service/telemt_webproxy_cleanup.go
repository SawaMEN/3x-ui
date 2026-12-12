package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	telemtWebBootUnitName = "3x-ui-telemt-web.service"
	telemtWebBootUnitPath = "/etc/systemd/system/3x-ui-telemt-web.service"
)

type telemtConfigSnapshot struct {
	data   []byte
	exists bool
	mode   os.FileMode
	active bool
}

type WebProxyEnableSnapshot struct {
	renewalPath  string
	renewalData  []byte
	renewalMode  os.FileMode
	state        TelemtWebProxyState
	stateExisted bool
	config       telemtConfigSnapshot
}

func captureTelemtConfigSnapshot() (telemtConfigSnapshot, error) {
	snapshot := telemtConfigSnapshot{
		mode:   0o600,
		active: systemctl("is-active", "--quiet", telemtServiceName) == nil,
	}
	info, err := os.Stat(telemtConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		return snapshot, nil
	}
	if err != nil {
		return telemtConfigSnapshot{}, err
	}
	data, err := os.ReadFile(telemtConfigPath)
	if err != nil {
		return telemtConfigSnapshot{}, err
	}
	snapshot.data = data
	snapshot.exists = true
	snapshot.mode = info.Mode().Perm()
	return snapshot, nil
}

func restoreTelemtConfigSnapshot(snapshot telemtConfigSnapshot) error {
	unchanged := false
	if snapshot.exists {
		if current, err := os.ReadFile(telemtConfigPath); err == nil && bytes.Equal(current, snapshot.data) {
			unchanged = true
		}
	} else if _, err := os.Stat(telemtConfigPath); errors.Is(err, os.ErrNotExist) {
		unchanged = true
	}
	// A byte-identical configuration does not imply the service is in its
	// original running/stopped state after a failed setup.
	if unchanged {
		active := systemctl("is-active", "--quiet", telemtServiceName) == nil
		if active == snapshot.active {
			return nil
		}
		if snapshot.active {
			return systemctl("start", telemtServiceName)
		}
		return systemctl("stop", telemtServiceName)
	}

	if snapshot.exists {
		if err := os.MkdirAll(filepath.Dir(telemtConfigPath), 0o700); err != nil {
			return err
		}
		mode := snapshot.mode
		if mode == 0 {
			mode = 0o600
		}
		if err := os.WriteFile(telemtConfigPath, snapshot.data, mode); err != nil {
			return err
		}
	} else if err := os.Remove(telemtConfigPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	_ = systemctl("daemon-reload")
	if snapshot.active {
		if err := systemctl("restart", telemtServiceName); err != nil {
			return fmt.Errorf("restore Telemt service: %w", err)
		}
		return nil
	}
	if systemctl("is-active", "--quiet", telemtServiceName) == nil {
		if err := systemctl("stop", telemtServiceName); err != nil {
			return fmt.Errorf("restore stopped Telemt service: %w", err)
		}
	}
	return nil
}

func withTelemtRollbackError(operationErr, rollbackErr error) error {
	if rollbackErr == nil {
		return operationErr
	}
	return fmt.Errorf("%w; configuration rollback failed: %w", operationErr, rollbackErr)
}

func (s TelemtService) SaveConfigAtomic(c TelemtConfig) error {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	snapshot, err := captureTelemtConfigSnapshot()
	if err != nil {
		return fmt.Errorf("telemt: capture configuration before save: %w", err)
	}
	if err := s.SaveConfig(c); err != nil {
		return withTelemtRollbackError(err, restoreTelemtConfigSnapshot(snapshot))
	}
	return nil
}

func (s TelemtService) CreateProxyAtomic(req TelemtCreateRequest) (TelemtProxy, error) {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	snapshot, err := captureTelemtConfigSnapshot()
	if err != nil {
		return TelemtProxy{}, fmt.Errorf("telemt: capture configuration before proxy creation: %w", err)
	}
	proxy, err := s.CreateProxy(req)
	if err != nil {
		return TelemtProxy{}, withTelemtRollbackError(err, restoreTelemtConfigSnapshot(snapshot))
	}
	return proxy, nil
}

func (TelemtService) CaptureWebProxyEnableSnapshot(domains ...string) (WebProxyEnableSnapshot, error) {
	state, err := readTelemtWebState()
	if err != nil {
		return WebProxyEnableSnapshot{}, err
	}
	config, err := captureTelemtConfigSnapshot()
	if err != nil {
		return WebProxyEnableSnapshot{}, err
	}
	_, statErr := os.Stat(telemtWebStatePath)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return WebProxyEnableSnapshot{}, statErr
	}
	snapshot := WebProxyEnableSnapshot{state: state, stateExisted: statErr == nil, config: config}
	domain := state.Domain
	if len(domains) > 0 {
		domain = domains[0]
	}
	if telemtWebDomainPattern.MatchString(domain) {
		path := "/etc/letsencrypt/renewal/" + domain + ".conf"
		info, err := os.Stat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return WebProxyEnableSnapshot{}, err
		}
		if err == nil {
			data, err := os.ReadFile(path)
			if err != nil {
				return WebProxyEnableSnapshot{}, err
			}
			snapshot.renewalPath, snapshot.renewalData, snapshot.renewalMode = path, data, info.Mode().Perm()
		}
	}
	return snapshot, nil
}

func (TelemtService) WebProxyNginxInstalled() bool {
	return telemtWebCommandExists("nginx")
}

func (TelemtService) WebProxyTelemtActive() bool {
	return systemctl("is-active", "--quiet", telemtServiceName) == nil
}

func ensureWebProxyBootUnit() error {
	state, err := readTelemtWebState()
	if err != nil {
		return err
	}
	unit := `[Unit]
Description=3X-UI Telemt WEB Proxy dependencies
Requires=nginx.service telemt.service
After=network-online.target nginx.service telemt.service
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/bin/true
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
`
	if telemtWebFrontend(state) != "nginx" {
		unit = strings.ReplaceAll(unit, "nginx.service", telemtWebFrontUnit)
	}
	if telemtIngressUsesRouter(state) {
		unit = strings.ReplaceAll(unit, "telemt.service\n", "telemt.service "+telemtIngressRouterUnit+"\n")
	}
	if current, err := os.ReadFile(telemtWebBootUnitPath); err == nil && string(current) == unit &&
		systemctl("is-enabled", "--quiet", telemtWebBootUnitName) == nil {
		return nil
	}
	if err := os.WriteFile(telemtWebBootUnitPath, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("telemt: write WEB Proxy boot unit: %w", err)
	}
	if err := systemctl("daemon-reload"); err != nil {
		_ = os.Remove(telemtWebBootUnitPath)
		return fmt.Errorf("telemt: reload WEB Proxy boot unit: %w", err)
	}
	if err := systemctl("enable", telemtWebBootUnitName); err != nil {
		_ = os.Remove(telemtWebBootUnitPath)
		_ = systemctl("daemon-reload")
		return fmt.Errorf("telemt: enable WEB Proxy boot unit: %w", err)
	}
	return nil
}

func cleanupWebProxyBootUnit() error {
	_ = systemctl("disable", "--now", telemtWebBootUnitName)
	if err := os.Remove(telemtWebBootUnitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("telemt: remove WEB Proxy boot unit: %w", err)
	}
	if err := systemctl("daemon-reload"); err != nil {
		return fmt.Errorf("telemt: reload systemd after WEB Proxy boot cleanup: %w", err)
	}
	return nil
}

func (s TelemtService) EnsureWebProxyBackend() error {
	return s.ensureWebProxyBackend(context.Background())
}

func (TelemtService) ensureWebProxyBackend(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	state, err := readTelemtWebState()
	if err != nil {
		return err
	}
	if !state.Enabled {
		return errors.New("telemt: WEB Proxy is not configured")
	}
	if err := ensureWebProxyBootUnit(); err != nil {
		return err
	}
	_ = systemctlContext(ctx, "reset-failed", telemtServiceName)
	if err := systemctlContext(ctx, "start", telemtServiceName); err != nil {
		// The configured boot dependency must survive transient startup
		// failures. The enable transaction owns rollback of a new setup.
		return fmt.Errorf("telemt: failed to start WEB Proxy backend: %w%s", err, telemtBackendServiceState())
	}

	return telemtWebWaitBackendReady(ctx, state, 30*time.Second)
}

// Check the HTTP backend and its proxy runtime independently of TLS termination.
func telemtWebWaitBackendReady(ctx context.Context, state TelemtWebProxyState, timeout time.Duration) error {
	addr := net.JoinHostPort(telemtWebListenIP, strconv.Itoa(state.ListenPort))
	client := &http.Client{
		Timeout:       2 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var lastErr error
	for {
		if err := deadline.Err(); err != nil {
			lastErr = errors.Join(lastErr, err)
			break
		}
		if systemctlContext(deadline, "is-active", "--quiet", telemtServiceName) == nil {
			lastErr = telemtWebProbeBackendHosts(deadline, state, addr, client)
			if lastErr == nil {
				lastErr = telemtWebProbeRuntime(deadline, addr, client)
			}
			if lastErr == nil {
				return nil
			}
		} else {
			lastErr = errors.New("service is not active")
		}
		select {
		case <-deadline.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	return fmt.Errorf("telemt: WEB Proxy backend %s is not ready: %w%s; see journalctl -u telemt.service -n 50 --no-pager", addr, lastErr, telemtBackendServiceState())
}

func telemtWebProbeRuntime(ctx context.Context, addr string, client *http.Client) error {
	request, err := telemtAPIRequest(http.MethodGet, "/v1/runtime/web/status")
	if err != nil {
		return err
	}
	status, err := readTelemtWebRuntimeDiagnostics(client, request.WithContext(ctx))
	if errors.Is(err, errTelemtWebRuntimeUnsupported) {
		// Older Telemt releases only support the HTTP vhost probe.
		return nil
	}
	if err != nil {
		return err
	}
	return verifyTelemtWebRuntime(status, addr)
}

func telemtWebProbeBackendHosts(ctx context.Context, state TelemtWebProxyState, addr string, client *http.Client) error {
	for _, host := range telemtWebHosts(state) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/", nil)
		if err != nil {
			return err
		}
		request.Host = host
		response, err := client.Do(request)
		if err != nil {
			return fmt.Errorf("backend %s: %w", host, err)
		}
		probeErr := telemtWebVerifySiteResponse(state, response)
		_ = response.Body.Close()
		if probeErr != nil {
			return fmt.Errorf("backend %s: %w", host, probeErr)
		}
	}
	return nil
}

func telemtBackendServiceState() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "systemctl", "show", telemtServiceName,
		"-p", "Result", "-p", "ExecMainStatus", "-p", "SubState", "--no-pager").Output()
	if err != nil {
		return ""
	}
	return "; " + strings.Join(strings.Fields(string(output)), " ")
}

func (TelemtService) RestoreFailedWebProxyEnable(snapshot WebProxyEnableSnapshot) error {
	return restoreTelemtConfigSnapshot(snapshot.config)
}

func (s TelemtService) RestoreWebProxyEnableSnapshot(snapshot WebProxyEnableSnapshot) error {
	var rollbackErr error
	if current, _ := os.ReadFile(snapshot.renewalPath); snapshot.renewalPath != "" && !bytes.Equal(current, snapshot.renewalData) {
		if err := os.WriteFile(snapshot.renewalPath, snapshot.renewalData, snapshot.renewalMode); err != nil {
			rollbackErr = err
		}
	}
	if err := disableTelemtWebProxy(); err != nil {
		rollbackErr = fmt.Errorf("disable failed WEB Proxy: %w", err)
	}

	if snapshot.stateExisted {
		if err := writeTelemtWebState(snapshot.state); err != nil && rollbackErr == nil {
			rollbackErr = fmt.Errorf("restore WEB Proxy state: %w", err)
		}
	} else if err := clearTelemtWebState(); err != nil && rollbackErr == nil {
		rollbackErr = fmt.Errorf("clear WEB Proxy state: %w", err)
	}

	if err := restoreTelemtConfigSnapshot(snapshot.config); err != nil && rollbackErr == nil {
		rollbackErr = fmt.Errorf("restore Telemt configuration: %w", err)
	}

	if !snapshot.state.Enabled || telemtWebFrontend(snapshot.state) != "nginx" {
		removeTelemtWebAcmeConfig()
	}
	if snapshot.state.Enabled {
		if err := installTelemtWebRenewalHook(snapshot.state); err != nil && rollbackErr == nil {
			rollbackErr = err
		}
		if err := writeTelemtWebFrontendConfig(snapshot.state); err != nil && rollbackErr == nil {
			rollbackErr = fmt.Errorf("restore WEB Proxy frontend config: %w", err)
		}
		if err := telemtWebEnsureFrontendRunning(snapshot.state); err != nil && rollbackErr == nil {
			rollbackErr = fmt.Errorf("restore WEB Proxy frontend: %w", err)
		}
		if err := telemtWebReloadFrontend(snapshot.state); err != nil && rollbackErr == nil {
			rollbackErr = fmt.Errorf("reload restored WEB Proxy frontend: %w", err)
		}
		if err := ensureWebProxyBootUnit(); err != nil && rollbackErr == nil {
			rollbackErr = err
		}
		if rollbackErr == nil && snapshot.state.SharedIngress != nil && snapshot.state.SharedIngress.Enabled {
			// Restore the public subscription endpoint registry as well as the
			// configuration; disableTelemtWebProxy clears the registry.
			if err := refreshTelemtIngress(snapshot.state); err != nil {
				rollbackErr = fmt.Errorf("restore shared ingress routes: %w", err)
			}
		}
	} else if err := cleanupWebProxyBootUnit(); err != nil && rollbackErr == nil {
		rollbackErr = err
	}
	return rollbackErr
}

func (TelemtService) CleanupWebProxyBackendDependency() error {
	return cleanupWebProxyBootUnit()
}

func (TelemtService) CleanupFailedWebProxyEnable() {
	state, err := readTelemtWebState()
	if err != nil || state.Enabled {
		return
	}
	_ = cleanupWebProxyBootUnit()
	_ = removeTelemtWebNginxConfig()
	removeTelemtWebAcmeConfig()
	if telemtWebCommandExists("nginx") {
		_ = telemtWebStopNginx(true)
	}
}
