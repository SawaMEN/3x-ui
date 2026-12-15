// Package olcrtc manages the Ghostlane olcRTC engine directly in the panel.
// The legacy Manager methods remain for transition from existing deployments.
// It never modifies the panel's sing-box core or inbound configuration.
package olcrtc

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	configPath         = "/etc/olcrtc-manager/config.json"
	envPath            = "/etc/olcrtc-manager/panel.env"
	revisionPath       = "/etc/olcrtc-manager/.3x-ui-revisions"
	engineRevisionPath = "/etc/olcrtc-manager/.3x-ui-engine-revision"
	servicePath        = "/etc/systemd/system/olcrtc-manager.service"
	installLogPath     = "/var/log/3x-ui/olcrtc/install.log"
	binDir             = "/usr/local/bin"
	// Ghostlane v1.0.521 used olcRTC v0.17.0 for its compatibility gate.
	managerRepo         = "https://github.com/BigDaddy3334/olcrtc-manager-panel.git"
	serverRepo          = "https://github.com/ghostlane-project/olcrtc.git"
	managerRevision     = "df626030d21d00286304bc8ef1e990e28c247a55"
	serverRevision      = "00189effcb03c7a3ca1f5a8d0dc46b8f64283b7e"
	serverVersion       = "v0.17.0"
	ghostlaneVersion    = "v1.0.521"
	managerPatchVersion = "panel-v5"
)

type Status struct {
	Native            bool                `json:"native"`
	MigrationPending  bool                `json:"migrationPending,omitempty"`
	Installed         bool                `json:"installed"`
	Managed           bool                `json:"managed"`
	Running           bool                `json:"running"`
	InstalledVersion  string              `json:"installedVersion"`
	AvailableVersion  string              `json:"availableVersion"`
	UpdateAvailable   bool                `json:"updateAvailable"`
	Supported         bool                `json:"supported"`
	UnsupportedReason string              `json:"unsupportedReason,omitempty"`
	Busy              bool                `json:"busy"`
	Operation         string              `json:"operation,omitempty"`
	Stage             string              `json:"stage,omitempty"`
	Error             string              `json:"error,omitempty"`
	EngineVersion     string              `json:"engineVersion"`
	Revisions         *ComponentRevisions `json:"revisions,omitempty"`
	ClientVersion     string              `json:"clientVersion"`
	NeedsMigration    bool                `json:"needsMigration"`
	MigrationCheck    *MigrationCheck     `json:"migrationCheck,omitempty"`
}
type SocksProxy struct {
	Addr string `json:"addr,omitempty"`
	Port int    `json:"port,omitempty"`
	User string `json:"user,omitempty"`
	Pass string `json:"pass,omitempty"`
}
type Location struct {
	Name     string `json:"name"`
	Endpoint struct {
		RoomID string `json:"room_id"`
		Key    string `json:"key"`
	} `json:"endpoint"`
	Carrier   string `json:"carrier"`
	Transport struct {
		Type    string            `json:"type"`
		Payload map[string]string `json:"payload,omitempty"`
	} `json:"transport"`
	DNS     string      `json:"dns"`
	Link    string      `json:"link,omitempty"`
	Data    string      `json:"data,omitempty"`
	Proxy   SocksProxy  `json:"proxy,omitempty"`
	Options RoomOptions `json:"options,omitempty"`
}

func SimpleLocation(loc Location) bool {
	return len(loc.Transport.Payload) == 0 &&
		loc.Proxy == (SocksProxy{}) &&
		(loc.Link == "" || loc.Link == "direct") &&
		(loc.Data == "" || loc.Data == "data")
}

type Quota struct {
	SpeedMbps int    `json:"speed_mbps,omitempty"`
	TrafficGB int    `json:"traffic_gb,omitempty"`
	UsedGB    int    `json:"used_gb,omitempty"`
	UsedBytes uint64 `json:"used_bytes,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}
type Client struct {
	ID        string     `json:"client-id"`
	Refresh   string     `json:"refresh,omitempty"`
	Quota     Quota      `json:"quota,omitempty"`
	Locations []Location `json:"locations"`
}
type clientConfig struct {
	Clients []Client `json:"clients"`
	Port    int      `json:"port"`
}
type ClientInput struct {
	ClientID  string       `json:"client_id"`
	RoomID    string       `json:"room_id"`
	Key       string       `json:"key"`
	Carrier   string       `json:"carrier"`
	Transport string       `json:"transport"`
	DNS       string       `json:"dns"`
	Name      string       `json:"name"`
	Refresh   string       `json:"refresh,omitempty"`
	Quota     *Quota       `json:"quota,omitempty"`
	Options   *RoomOptions `json:"options,omitempty"`
}

var (
	idPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	operationMu  sync.RWMutex
	nativeEditMu sync.Mutex
	state        = struct {
		sync.Mutex
		busy         bool
		operation    string
		progressPath string
		lastError    string
	}{}
)

func Supported() (bool, string) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return false, "OlcRTC поддерживается здесь на Linux amd64/arm64"
	}
	if os.Geteuid() != 0 {
		return false, "Для установки нужны права root"
	}
	if installerPackageManager() == "" {
		return false, "Автоматическая установка доступна для Debian/Ubuntu (apt) и Arch Linux (pacman)"
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false, "Для установки необходим systemd"
	}
	return true, ""
}

// Prefer the distribution's own package manager. Do not run pacman -Sy
// from the panel: a partial Arch upgrade can leave the host inconsistent.
func installerPackageManager() string {
	data, _ := os.ReadFile("/etc/os-release")
	id := ""
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "ID=") {
			id = strings.Trim(strings.TrimPrefix(line, "ID="), "\"'")
			break
		}
	}
	if id == "arch" {
		if _, err := exec.LookPath("pacman"); err == nil {
			return "pacman"
		}
		return ""
	}
	if _, err := exec.LookPath("apt-get"); err == nil {
		return "apt"
	}
	return ""
}

func installed() bool {
	if mode := nativePanelMode(); mode != "" {
		if mode == "pending" {
			return true
		}
		if mode != "active" {
			return false
		}
		info, err := os.Stat(nativePanelEngine())
		return err == nil && info.Mode().IsRegular()
	}
	a, e := os.Stat(filepath.Join(binDir, "olcrtc"))
	if e != nil || a.IsDir() {
		return false
	}
	b, e := os.Stat(filepath.Join(binDir, "olcrtc-manager"))
	return e == nil && !b.IsDir()
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func readRevisions() string {
	data, _ := os.ReadFile(revisionPath)
	return strings.TrimSpace(string(data))
}

var (
	revisionSHA   = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)
	revisionPatch = regexp.MustCompile(`^panel-v[0-9]+$`)
)

func revisionLabel(value string) string {
	parts := strings.Split(value, "|")
	if len(parts) != 2 && len(parts) != 3 {
		return value
	}
	shorten := func(sha string) string {
		if len(sha) > 8 {
			return sha[:8]
		}
		return sha
	}
	engine := shorten(parts[1])
	if parts[1] == serverRevision {
		engine = serverVersion
	}
	label := "olcRTC " + engine + " / manager " + shorten(parts[0])
	if len(parts) == 3 {
		label += " / " + parts[2]
	}
	return label
}

// ComponentRevisions describes recorded deployment revisions, not a probe of
// the running binary. A missing or malformed legacy manifest is unknown.
type ComponentRevisions struct {
	EngineRevision         string `json:"engineRevision"`
	EngineRecordedVersion  string `json:"engineRecordedVersion"`
	EngineUpdateAvailable  bool   `json:"engineUpdateAvailable"`
	ManagerRevision        string `json:"managerRevision"`
	ManagerPatch           string `json:"managerPatch,omitempty"`
	ManagerUpdateAvailable bool   `json:"managerUpdateAvailable"`
}

func componentRevisions(value string) *ComponentRevisions {
	if !validRevisions(value) {
		return nil
	}
	parts := strings.Split(value, "|")
	result := &ComponentRevisions{
		EngineRevision:         parts[1],
		EngineRecordedVersion:  parts[1][:8],
		EngineUpdateAvailable:  parts[1] != serverRevision,
		ManagerRevision:        parts[0],
		ManagerUpdateAvailable: parts[0] != managerRevision,
	}
	if !result.EngineUpdateAvailable {
		result.EngineRecordedVersion = serverVersion
	}
	if len(parts) == 3 {
		result.ManagerPatch = parts[2]
	}
	result.ManagerUpdateAvailable = result.ManagerUpdateAvailable || result.ManagerPatch != managerPatchVersion
	return result
}

func GetStatus(ctx context.Context) Status {
	yes, reason := Supported()
	result := Status{
		Installed: installed(), Supported: yes, UnsupportedReason: reason,
		EngineVersion: serverVersion, ClientVersion: ghostlaneVersion,
	}
	// Only reviewed source and patch revisions are installable.
	latest := supportedRevision()
	result.AvailableVersion = revisionLabel(latest)
	mode := nativePanelMode()
	if mode != "" {
		result.Native = true
		result.MigrationPending = mode == "pending"
		result.Managed = mode == "active" || mode == "pending" || mode == "removed"
		result.AvailableVersion = "olcRTC " + serverVersion
		result.Running = mode == "active" && nativePanelRunning()
		result.Revisions, result.InstalledVersion = recordNativePanelEngine()
		result.UpdateAvailable = mode == "pending" || (mode == "active" && (result.Revisions == nil || result.Revisions.EngineUpdateAvailable))
		result.NeedsMigration = mode == "pending"
	} else if result.Installed {
		check, cancel := context.WithTimeout(ctx, 3*time.Second)
		output, err := run(check, "systemctl", "is-active", "olcrtc-manager")
		cancel()
		result.Running = err == nil && output == "active"
		current := readRevisions()
		result.InstalledVersion = revisionLabel(current)
		result.Revisions = componentRevisions(current)
		result.Managed = result.Revisions != nil
		if result.Managed {
			result.UpdateAvailable = result.Revisions.EngineUpdateAvailable || result.Revisions.ManagerUpdateAvailable
			result.NeedsMigration = true
		}
	}
	state.Lock()
	result.Busy = state.busy
	result.Operation = state.operation
	result.Error = state.lastError
	if mode == "invalid" && result.Error == "" {
		result.Error = "OlcRTC native mode journal is invalid; manual recovery required"
	}
	progressPath := state.progressPath
	state.Unlock()
	if result.Busy && progressPath != "" {
		if data, err := os.ReadFile(progressPath); err == nil {
			match := installerStage.FindStringSubmatch("3XUI_OLCRTC_STAGE=" + strings.TrimSpace(string(data)))
			if len(match) > 1 {
				result.Stage = match[1]
			}
		}
	}
	if mode == "" && result.Installed && result.Managed && !result.Busy {
		result.MigrationCheck = readMigrationCheck()
	}
	return result
}

// OperationBusy reports whether a native installation or service operation is active.
func OperationBusy() bool {
	state.Lock()
	defer state.Unlock()
	return state.busy
}

// Start launches a single long-running installation operation; the HTTP request
// returns immediately and the UI polls status. No user-controlled commands.
func Start(operation string) error {
	if panelRuntimeContext.Err() != nil {
		return errors.New("OlcRTC panel is shutting down")
	}
	if operation != "install" && operation != "update" && operation != "remove" && operation != "restart" && operation != "migrate" {
		return errors.New("unknown OlcRTC operation")
	}
	if operation != "remove" {
		if yes, reason := Supported(); !yes {
			return errors.New(reason)
		}
	}
	state.Lock()
	if state.busy {
		state.Unlock()
		return errors.New("OlcRTC operation is already running")
	}
	state.busy = true
	state.operation = operation
	state.lastError = ""
	state.Unlock()
	go func() {
		operationMu.Lock()
		defer operationMu.Unlock()
		ctx, cancel := context.WithTimeout(panelRuntimeContext, 35*time.Minute)
		defer cancel()
		var err error
		mode := nativePanelMode()
		if mode != "" || operation == "migrate" || ((operation == "install" || operation == "update") && !installed()) {
			// A legacy installer transaction must be recovered before any
			// cutover. Native mode never runs Manager deployment code.
			if mode == "" {
				err = recoverPending(ctx)
			}
			if err == nil {
				err = nativePanelOperation(ctx, operation)
			}
		} else if err = recoverPending(ctx); err == nil {
			switch operation {
			case "remove":
				err = remove(ctx)
			case "restart":
				if !installed() {
					err = errors.New("OlcRTC is not installed")
				} else {
					_, err = run(ctx, "systemctl", "restart", "olcrtc-manager")
					if err == nil {
						err = waitForManager(ctx)
					}
				}
			default:
				err = install(ctx) // compatibility update before explicit migration
			}
		}
		state.Lock()
		state.busy = false
		if err != nil {
			state.lastError = err.Error()
		} else {
			state.lastError = ""
		}
		state.Unlock()
	}()
	return nil
}

// Upstream logs may include freshly generated admin credentials. Never expose
// raw installer logs through the API: only allow-list executable names.
var (
	installerStage          = regexp.MustCompile(`(?m)^3XUI_OLCRTC_STAGE=(packages|toolchain|sources|dependencies-server|dependencies-manager|build-server|build-manager|deploy|config|service|health|rollback|complete)$`)
	installerMissingCommand = regexp.MustCompile(`(?m)line [0-9]+: ([A-Za-z0-9_.+-]{1,64}): command not found$`)
)

func installerFailure(err error, logPath string) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 127 {
		if output, readErr := os.ReadFile(logPath); readErr == nil {
			matches := installerMissingCommand.FindAllSubmatch(output, -1)
			for i := len(matches) - 1; i >= 0; i-- {
				command := string(matches[i][1])
				switch command {
				case "go", "git", "curl", "tar", "apt-get", "pacman", "systemctl",
					"bash", "hostname", "awk", "sed", "sort", "head", "grep", "install",
					"ln", "rm", "mkdir", "mktemp", "ss", "seq", "od", "tr", "id", "tail", "cut", "openssl",
					"chmod", "fallocate", "mkswap", "swapon", "dd", "cat", "ip", "iptables", "tc":
					return fmt.Errorf("OlcRTC installer: command %q not found (exit status 127); check PATH and packages", command)
				}
			}
		}
		return errors.New("OlcRTC installer: required command not found (exit status 127); check PATH and packages")
	}
	if output, readErr := os.ReadFile(logPath); readErr == nil {
		if matches := installerStage.FindAllSubmatch(output, -1); len(matches) > 0 {
			stage := string(matches[len(matches)-1][1])
			hint := ""
			if stage == "build-server" || stage == "build-manager" || strings.HasPrefix(stage, "dependencies-") {
				switch {
				case bytes.Contains(output, []byte("neither GOMODCACHE nor GOPATH is set")), bytes.Contains(output, []byte("GOCACHE is not defined")):
					hint = "; Go cache paths are missing in the service environment"
				case bytes.Contains(output, []byte("no space left on device")):
					hint = "; insufficient disk space for Go sources or build cache"
				case bytes.Contains(output, []byte("signal: killed")), bytes.Contains(output, []byte("cannot allocate memory")):
					hint = "; compiler was killed or could not allocate memory; check RAM, swap and service memory limits"
				}
			}
			return fmt.Errorf("OlcRTC installation failed at stage %s (%w)%s", stage, err, hint)
		}
	}
	return fmt.Errorf("OlcRTC installation failed before build initialization (%w)", err)
}

func deploymentPort() (int, error) {
	cfg, err := readConfig()
	if err == nil {
		if cfg.Port < 1 || cfg.Port > 65535 {
			return 0, errors.New("invalid OlcRTC manager port")
		}
		return cfg.Port, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("read existing OlcRTC config: %w", err)
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return 0, fmt.Errorf("select OlcRTC manager port: %w", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func checkManagedDeployment() error {
	if validRevisions(readRevisions()) {
		return nil
	}
	for _, path := range []string{servicePath, filepath.Join(binDir, "olcrtc"), filepath.Join(binDir, "olcrtc-manager")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return errors.New("an existing OlcRTC installation is not managed by 3x-ui")
		}
	}
	return nil
}

func install(ctx context.Context) error {
	if err := checkManagedDeployment(); err != nil {
		return err
	}
	port, err := deploymentPort()
	if err != nil {
		return err
	}
	workDir, err := os.MkdirTemp("", "olcrtc-install-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)
	for _, name := range []string{"manager.patch", "panel_safety.go.txt"} {
		content, err := managerPatches.ReadFile("patches/" + name)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(workDir, name), content, 0o600); err != nil {
			return err
		}
	}

	progressPath := filepath.Join(workDir, "stage")
	state.Lock()
	state.progressPath = progressPath
	state.Unlock()
	defer func() {
		state.Lock()
		state.progressPath = ""
		state.Unlock()
	}()

	cmd := installerCommand(ctx, "main")
	configureInstallerProcess(cmd)
	cmd.Env = append(cmd.Env,
		"PANEL_PORT="+strconv.Itoa(port), "OLCRTC_STAGE_FILE="+progressPath,
		"MANAGER_PATCH_PATH="+filepath.Join(workDir, "manager.patch"),
		"MANAGER_SAFETY_PATH="+filepath.Join(workDir, "panel_safety.go.txt"),
	)
	logPath := filepath.Join(workDir, "install.log")
	logFile, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Run(); err != nil {
		failure := installerFailure(err, logPath)
		// Build and service output is untrusted. Keep the full log local.
		if output, readErr := os.ReadFile(logPath); readErr == nil {
			if os.MkdirAll(filepath.Dir(installLogPath), 0o700) == nil {
				if os.WriteFile(installLogPath, output, 0o600) == nil {
					return fmt.Errorf("%w; root-only log: %s", failure, installLogPath)
				}
			}
		}
		return failure
	}
	if readRevisions() != supportedRevision() {
		return errors.New("installer did not record the expected revisions")
	}
	return nil
}

func remove(ctx context.Context) error {
	// Refuse to delete unrelated services or components.
	if _, err := os.Stat(revisionPath); err != nil {
		return errors.New("this OlcRTC installation is not managed by 3x-ui")
	}
	data, err := os.ReadFile(servicePath)
	if err != nil {
		return fmt.Errorf("cannot verify managed service: %w", err)
	}
	if !bytes.Contains(data, []byte("ExecStart=/usr/local/bin/olcrtc-manager")) {
		return errors.New("OlcRTC service was not created by the supported installer")
	}
	if _, err = run(ctx, "systemctl", "disable", "--now", "olcrtc-manager"); err != nil {
		return fmt.Errorf("stopping olcrtc-manager: %w", err)
	}
	for _, name := range []string{servicePath, "/usr/local/bin/olcrtc-manager", "/usr/local/bin/olcrtc", revisionPath, engineRevisionPath} {
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_, err = run(ctx, "systemctl", "daemon-reload")
	// Preserve client config and secrets for a future reinstall.
	return err
}

func readConfig() (clientConfig, error) {
	var doc *roomDocument
	var err error
	if nativePanelMode() != "" {
		doc, err = nativePanelDocument()
	} else {
		doc, err = loadRoomDocument(configPath)
	}
	if err != nil {
		return clientConfig{}, err
	}
	return doc.config, nil
}

func Clients() ([]Client, error) {
	if err := beginClientOperation(); err != nil {
		return nil, err
	}
	defer operationMu.RUnlock()
	if !installed() {
		return nil, errors.New("OlcRTC is not installed")
	}
	cfg, err := readConfig()
	if err != nil {
		return nil, err
	}
	return cfg.Clients, nil
}

func randomHex(n int) (string, error) {
	value := make([]byte, n)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func normalize(input *ClientInput, defaults Defaults) error {
	input.ClientID = strings.TrimSpace(input.ClientID)
	input.RoomID = strings.TrimSpace(input.RoomID)
	input.Carrier = strings.TrimSpace(input.Carrier)
	input.Transport = strings.TrimSpace(input.Transport)
	input.DNS = strings.TrimSpace(input.DNS)
	input.Name = strings.TrimSpace(input.Name)
	if !idPattern.MatchString(input.ClientID) {
		return errors.New("client ID must contain 1-64 letters, numbers, dots, underscores or hyphens")
	}
	if input.Carrier == "" {
		input.Carrier = defaults.Carrier
	}
	if input.Transport == "" && input.Carrier == defaults.Carrier {
		input.Transport = defaults.Transport
	}
	if err := setTransport(input.Carrier, &input.Transport); err != nil {
		return err
	}
	if input.RoomID == "" && input.Carrier == "jitsi" {
		suffix, err := randomHex(12)
		if err != nil {
			return err
		}
		input.RoomID = defaults.JitsiBaseURL + "/olcrtc-" + suffix
	}
	if input.RoomID != "" || input.Carrier != "salutejazz" {
		room, err := normalizeRoom(input.Carrier, input.RoomID)
		if err != nil {
			return err
		}
		input.RoomID = room
	}
	if input.Key == "" {
		var err error
		input.Key, err = randomHex(32)
		if err != nil {
			return err
		}
	}
	if len(input.Key) != 64 {
		return errors.New("key must be 64 hex characters")
	}
	if _, err := hex.DecodeString(input.Key); err != nil {
		return errors.New("invalid key")
	}
	if input.DNS == "" {
		input.DNS = defaults.DNS
	}
	if err := validateDNS(input.DNS); err != nil {
		return err
	}
	if len(input.Name) > 128 || strings.ContainsAny(input.Name, "\r\n") {
		return errors.New("location name must fit on one line (128 bytes)")
	}
	if input.Options != nil {
		if err := validateRoomOptions(input.Carrier, input.Transport, *input.Options); err != nil {
			return err
		}
	}
	if input.Name == "" {
		input.Name = "Main"
	}
	if input.Quota != nil {
		if input.Quota.SpeedMbps < 0 || input.Quota.TrafficGB < 0 {
			return errors.New("speed and traffic quotas cannot be negative")
		}
		if input.Quota.ExpiresAt != "" {
			if _, err := time.Parse("2006-01-02", input.Quota.ExpiresAt); err != nil {
				return errors.New("expiration date must be YYYY-MM-DD")
			}
		}
	}
	return nil
}

func credentials() (string, string, error) {
	data, err := os.ReadFile(envPath)
	if err != nil {
		return "", "", err
	}
	result := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		if key == "OLCRTC_MANAGER_USER" || key == "OLCRTC_MANAGER_PASS" {
			result[key] = strings.Trim(strings.TrimSpace(value), "'\"")
		}
	}
	if result["OLCRTC_MANAGER_USER"] == "" || result["OLCRTC_MANAGER_PASS"] == "" {
		return "", "", errors.New("OlcRTC manager credentials not initialized")
	}
	return result["OLCRTC_MANAGER_USER"], result["OLCRTC_MANAGER_PASS"], nil
}

func apiResponse(ctx context.Context, method, path string, payload any) ([]byte, error) {
	if !installed() {
		return nil, errors.New("OlcRTC is not installed")
	}
	output, activeErr := run(ctx, "systemctl", "is-active", "olcrtc-manager")
	if activeErr != nil || output != "active" {
		return nil, errors.New("OlcRTC manager service is not running")
	}
	cfg, err := readConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("invalid OlcRTC port")
	}
	username, password, err := credentials()
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	// The target is fixed to loopback; no user URL reaches this HTTP client.
	url := "http://127.0.0.1:" + strconv.Itoa(cfg.Port) + path
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(username, password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := managerHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("OlcRTC manager is unavailable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return io.ReadAll(io.LimitReader(response.Body, 1<<20))
	}
	msg, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
	return nil, fmt.Errorf("OlcRTC manager: HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(msg)))
}

func api(ctx context.Context, method, path string, payload any) error {
	_, err := apiResponse(ctx, method, path, payload)
	return err
}

// LiveStatus only exposes aggregate metrics and connection health. Upstream
// /api/state includes sensitive room keys and proxy credentials, which must
// never be forwarded to the browser as raw JSON.
type LiveStatus struct {
	RunningCount int          `json:"runningCount"`
	PeerCount    int          `json:"peerCount"`
	Clients      []LiveClient `json:"clients"`
}
type LiveClient struct {
	PeerCountAvailable *bool  `json:"peerCountAvailable,omitempty"`
	ID                 string `json:"id"`
	Running            bool   `json:"running"`
	PeerCount          int    `json:"peerCount"`
	LocationCount      int    `json:"locationCount"`
	FailedCount        int    `json:"failedCount"`
	Quota              *Quota `json:"quota,omitempty"`
}

func Live(ctx context.Context) (LiveStatus, error) {
	if err := beginClientOperation(); err != nil {
		return LiveStatus{}, err
	}
	defer operationMu.RUnlock()
	if nativePanelMode() != "" {
		return nativePanelLive(ctx)
	}
	body, err := apiResponse(ctx, http.MethodGet, "/api/state", nil)
	if err != nil {
		return LiveStatus{}, err
	}
	return decodeLive(body)
}

func decodeLive(body []byte) (LiveStatus, error) {
	var result LiveStatus
	var upstream struct {
		Clients []struct {
			ClientID  string `json:"client_id"`
			Quota     *Quota `json:"quota"`
			Locations []struct {
				Running *bool `json:"running"`
				Runtime struct {
					PeerCount *int `json:"peer_count"`
				} `json:"runtime"`
			} `json:"locations"`
		} `json:"clients"`
	}
	// A successful HTTP response is not proof of a complete status snapshot.
	// Missing lists must not be interpreted as zero active clients.
	if err := validateRoomDocumentKeys(body); err != nil {
		return result, errors.New("invalid OlcRTC status response")
	}
	if err := json.Unmarshal(body, &upstream); err != nil || upstream.Clients == nil {
		return result, errors.New("invalid OlcRTC status response")
	}
	result.Clients = make([]LiveClient, 0, len(upstream.Clients))
	seen := make(map[string]bool, len(upstream.Clients))
	for _, client := range upstream.Clients {
		if strings.TrimSpace(client.ClientID) == "" || seen[client.ClientID] || len(client.Locations) == 0 {
			return LiveStatus{}, errors.New("incomplete or duplicate OlcRTC client status")
		}
		seen[client.ClientID] = true
		row := LiveClient{ID: client.ClientID, LocationCount: len(client.Locations)}
		if client.Quota != nil {
			if _, err := evaluateNativeQuota(*client.Quota, time.Now()); err == nil {
				row.Quota = client.Quota
			}
		}
		for _, location := range client.Locations {
			if location.Running == nil || (location.Runtime.PeerCount != nil && *location.Runtime.PeerCount < 0) {
				return LiveStatus{}, errors.New("invalid OlcRTC room status")
			}
			if !*location.Running {
				row.FailedCount++
				continue
			}
			row.Running = true
			result.RunningCount++
			if location.Runtime.PeerCount != nil && *location.Runtime.PeerCount > 0 {
				if *location.Runtime.PeerCount > int(^uint(0)>>1)-result.PeerCount {
					return LiveStatus{}, errors.New("OlcRTC session count overflow")
				}
				row.PeerCount += *location.Runtime.PeerCount
				result.PeerCount += *location.Runtime.PeerCount
			}
		}
		result.Clients = append(result.Clients, row)
	}
	return result, nil
}

func CreateClient(ctx context.Context, input ClientInput) (ClientInput, error) {
	if err := beginClientOperation(); err != nil {
		return input, err
	}
	defer operationMu.RUnlock()
	if nativePanelMode() != "" {
		nativeEditMu.Lock()
		defer nativeEditMu.Unlock()
	}
	if err := ensureClientID(&input); err != nil {
		return input, err
	}
	defaults, err := readDefaults(defaultsPath())
	if err != nil {
		return input, err
	}
	if err := prepareRoom(ctx, &input, defaults); err != nil {
		return input, err
	}
	if nativePanelMode() != "" {
		loc, err := nativeLocationFromInput(input)
		if err != nil {
			return ClientInput{}, err
		}
		client := Client{ID: input.ClientID, Refresh: input.Refresh, Locations: []Location{loc}}
		if input.Quota != nil {
			client.Quota = *input.Quota
			client.Quota.UsedBytes = 0
			client.Quota.UsedGB = 0
		}
		err = nativePanelEdit(ctx, input.ClientID, func(d *roomDocument) (*roomDocument, error) { return d.createNativeClient(client) })
		return input, err
	}
	if err := api(ctx, http.MethodPost, "/api/clients", input); err != nil {
		return ClientInput{}, err
	}
	return input, nil
}

func UpdateClient(ctx context.Context, id string, input ClientInput) (ClientInput, error) {
	if err := beginClientOperation(); err != nil {
		return input, err
	}
	defer operationMu.RUnlock()
	if nativePanelMode() != "" {
		nativeEditMu.Lock()
		defer nativeEditMu.Unlock()
	}
	if !idPattern.MatchString(id) {
		return input, errors.New("invalid client ID")
	}
	cfg, err := readConfig()
	if err != nil {
		return input, err
	}
	input, err = mergeClientEdit(cfg.Clients, id, input)
	if err != nil {
		return input, err
	}
	defaults, err := readDefaults(defaultsPath())
	if err != nil {
		return input, err
	}
	if err := prepareRoom(ctx, &input, defaults); err != nil {
		return input, err
	}
	if nativePanelMode() != "" {
		loc, err := nativeLocationFromInput(input)
		if err != nil {
			return ClientInput{}, err
		}
		err = nativePanelEdit(ctx, id, func(d *roomDocument) (*roomDocument, error) { return d.updateNativeClient(id, loc, input.Quota) })
		return input, err
	}
	if err := api(ctx, http.MethodPut, "/api/clients/"+id, input); err != nil {
		return ClientInput{}, err
	}
	return input, nil
}

func prepareRoom(ctx context.Context, input *ClientInput, defaults Defaults) error {
	if !installed() {
		return errors.New("OlcRTC is not installed")
	}
	if err := normalizeClientInput(input, defaults); err != nil {
		return err
	}
	provider, _ := findProvider(input.Carrier)
	hasRoomOptions := input.Options != nil && *input.Options != (RoomOptions{})
	current := readRevisions() == supportedRevision()
	if nativePanelMode() != "" {
		rev, _ := recordNativePanelEngine()
		current = rev != nil && !rev.EngineUpdateAvailable && nativePanelMode() == "active"
		if !current {
			return errors.New("OlcRTC native engine is not ready; complete installation or update")
		}
	}
	if (provider.RequiresUpdate || hasRoomOptions) && !current {
		return fmt.Errorf("update OlcRTC to %s before using this provider or these room options", serverVersion)
	}
	if input.RoomID == "" {
		if nativePanelMode() == "" {
			if err := api(ctx, http.MethodGet, "/api/settings", nil); err != nil {
				return err
			}
		} else if !nativePanelRunning() {
			return errors.New("OlcRTC native runtime is not running")
		}
		room, err := generateJazzRoom(ctx, input.DNS)
		if err != nil {
			return err
		}
		input.RoomID = room
	}
	return nil
}

func DeleteClient(ctx context.Context, id string) error {
	if err := beginClientOperation(); err != nil {
		return err
	}
	defer operationMu.RUnlock()
	if nativePanelMode() != "" {
		nativeEditMu.Lock()
		defer nativeEditMu.Unlock()
	}
	if !idPattern.MatchString(id) {
		return errors.New("invalid client ID")
	}
	if nativePanelMode() != "" {
		return nativePanelEdit(ctx, id, func(d *roomDocument) (*roomDocument, error) { return d.deleteNativeClient(id) })
	}
	return api(ctx, http.MethodDelete, "/api/clients/"+id, nil)
}

func RotateKey(ctx context.Context, id string) error {
	if err := beginClientOperation(); err != nil {
		return err
	}
	defer operationMu.RUnlock()
	if nativePanelMode() != "" {
		nativeEditMu.Lock()
		defer nativeEditMu.Unlock()
	}
	if !idPattern.MatchString(id) {
		return errors.New("invalid client ID")
	}
	if nativePanelMode() != "" {
		return nativePanelEdit(ctx, id, func(d *roomDocument) (*roomDocument, error) { return d.rotateNativeClientKey(id) })
	}
	return api(ctx, http.MethodPost, "/api/actions/rotate-key", map[string]string{"client_id": id})
}

// An exported connection link is a client-side convention, not a sing-box
// inbound or a protocol recognized by sing-box itself.
func ClientLink(client Client) string {
	if len(client.Locations) == 0 {
		return ""
	}
	return RoomLink(client.Locations[0])
}

func RoomLink(loc Location) string {
	if loc.Endpoint.RoomID == "" || loc.Endpoint.Key == "" || strings.ContainsAny(loc.Endpoint.RoomID, "#\r\n") {
		return ""
	}
	payload := ""
	if len(loc.Transport.Payload) > 0 {
		keys := make([]string, 0, len(loc.Transport.Payload))
		for key := range loc.Transport.Payload {
			if key == "video-bitrate" || key == "video-hw" {
				continue
			}
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, key+"="+loc.Transport.Payload[key])
		}
		if len(parts) != 0 {
			payload = "<" + strings.Join(parts, "&") + ">"
		}
	}
	label := strings.NewReplacer("\r", " ", "\n", " ").Replace(loc.Name)
	return "olcrtc://" + loc.Carrier + "?" + loc.Transport.Type + payload + "@" + loc.Endpoint.RoomID + "#" + loc.Endpoint.Key + "$" + label
}

//go:embed installer_adapter.sh
var installerAdapter []byte

func validRevisions(value string) bool {
	parts := strings.Split(value, "|")
	return (len(parts) == 2 || (len(parts) == 3 && revisionPatch.MatchString(parts[2]))) &&
		revisionSHA.MatchString(parts[0]) && revisionSHA.MatchString(parts[1])
}

func managerHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       25 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Require both the management endpoint and a complete status snapshot.
// A reachable settings page alone does not establish monitoring readiness.
func checkManagerReadiness(ctx context.Context, read func(context.Context, string) ([]byte, error)) error {
	if _, err := read(ctx, "/api/settings"); err != nil {
		return errors.New("OlcRTC settings are unavailable")
	}
	body, err := read(ctx, "/api/state")
	if err != nil {
		return errors.New("OlcRTC monitoring is unavailable")
	}
	_, err = decodeLive(body)
	return err
}

func waitForManager(ctx context.Context) error {
	check, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var last error
	for {
		last = checkManagerReadiness(check, func(ctx context.Context, path string) ([]byte, error) {
			return apiResponse(ctx, http.MethodGet, path, nil)
		})
		if last == nil {
			return nil
		}
		select {
		case <-check.Done():
			return fmt.Errorf("OlcRTC manager did not become ready: %w", last)
		case <-time.After(time.Second):
		}
	}
}

func installerCommand(ctx context.Context, action string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "bash")
	cmd.Stdin = strings.NewReader(string(installerAdapter) + "\n" + action + "\n")
	cmd.Env = append(os.Environ(),
		"PATH=/usr/local/go/bin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"OLCRTC_PACKAGE_MANAGER="+installerPackageManager(),
		"PANEL_REPO="+managerRepo, "OLCRTC_REPO="+serverRepo,
		"PANEL_REF="+managerRevision, "OLCRTC_REF="+serverRevision, "OLCRTC_VERSION="+serverVersion,
		"MANAGER_PATCH_VERSION="+managerPatchVersion,
		"MANAGED_BIN_DIR="+binDir, "MANAGED_SERVICE_PATH="+servicePath,
		"CONFIG_DIR="+filepath.Dir(configPath), "CONFIG_PATH="+configPath, "PANEL_ENV_PATH="+envPath,
	)
	return cmd
}

//go:embed patches/*
var managerPatches embed.FS

func supportedRevision() string {
	return managerRevision + "|" + serverRevision + "|" + managerPatchVersion
}

func beginClientOperation() error {
	if !operationMu.TryRLock() {
		return errors.New("OlcRTC maintenance is running; retry after it completes")
	}
	state.Lock()
	busy := state.busy
	state.Unlock()
	if busy {
		operationMu.RUnlock()
		return errors.New("OlcRTC maintenance is running; retry after it completes")
	}
	return nil
}

func recoverPending(ctx context.Context) error {
	if _, err := os.Stat("/etc/olcrtc-manager/.3x-ui-transaction"); os.IsNotExist(err) {
		return nil
	}
	cmd := installerCommand(ctx, "transaction=\"$CONFIG_DIR/.3x-ui-transaction\"; recover_install")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("OlcRTC interrupted deployment recovery failed; snapshot retained: %w", err)
	}
	return nil
}
