// Package olcrtc manages the Ghostlane olcRTC engine directly in the panel.
// Existing Manager installations are supported only as one-way migration sources.
// It never modifies the panel's sing-box core or inbound configuration.
package olcrtc

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	configPath         = "/etc/olcrtc-manager/config.json"
	revisionPath       = "/etc/olcrtc-manager/.3x-ui-revisions"
	engineRevisionPath = "/etc/olcrtc-manager/.3x-ui-engine-revision"
	servicePath        = "/etc/systemd/system/olcrtc-manager.service"
	binDir             = "/usr/local/bin"
	// Ghostlane v1.0.521 used olcRTC v0.17.0 for its compatibility gate.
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
	Disabled  bool       `json:"panel_disabled,omitempty"`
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
	Enable    *bool        `json:"enable,omitempty"`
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
		stage        string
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

func GetStatus(_ context.Context) Status {
	yes, reason := Supported()
	result := Status{
		Installed: installed(), Supported: yes, UnsupportedReason: reason,
		EngineVersion: serverVersion, ClientVersion: ghostlaneVersion,
	}
	// Only reviewed source and patch revisions are installable.
	result.AvailableVersion = "olcRTC " + serverVersion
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
		current := readRevisions()
		result.InstalledVersion = revisionLabel(current)
		result.Revisions = componentRevisions(current)
		result.Managed = result.Revisions != nil
		if result.Managed {
			result.UpdateAvailable = true
			result.NeedsMigration = true
		}
	}
	state.Lock()
	result.Busy = state.busy
	result.Operation = state.operation
	if result.Busy {
		result.Stage = state.stage
	}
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
func setOperationStage(stage string) {
	state.Lock()
	defer state.Unlock()
	state.stage = stage
}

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
	state.stage = ""
	state.lastError = ""
	state.Unlock()
	go func() {
		operationMu.Lock()
		defer operationMu.Unlock()
		ctx, cancel := context.WithTimeout(panelRuntimeContext, 35*time.Minute)
		defer cancel()
		err := nativePanelOperation(ctx, operation)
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
	installerStage          = regexp.MustCompile(`(?m)^3XUI_OLCRTC_STAGE=(packages|toolchain|sources|dependencies-server|build-server|deploy|config|service|health|rollback|complete)$`)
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
			if stage == "build-server" || strings.HasPrefix(stage, "dependencies-") {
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

// LiveStatus only exposes aggregate metrics and connection health.
// Sensitive room keys and proxy credentials never appear in these metrics.
type LiveStatus struct {
	RunningCount int          `json:"runningCount"`
	PeerCount    int          `json:"peerCount"`
	Clients      []LiveClient `json:"clients"`
}
type LiveClient struct {
	SpeedUp            float64 `json:"speedUp"`
	SpeedDown          float64 `json:"speedDown"`
	SpeedAvailable     bool    `json:"speedAvailable"`
	PeerCountAvailable *bool   `json:"peerCountAvailable,omitempty"`
	ID                 string  `json:"id"`
	Running            bool    `json:"running"`
	PeerCount          int     `json:"peerCount"`
	LocationCount      int     `json:"locationCount"`
	FailedCount        int     `json:"failedCount"`
	Quota              *Quota  `json:"quota,omitempty"`
}

func Live(ctx context.Context) (LiveStatus, error) {
	if err := beginClientOperation(); err != nil {
		return LiveStatus{}, err
	}
	defer operationMu.RUnlock()
	if nativePanelMode() != "active" {
		return LiveStatus{}, errors.New("OlcRTC migration or installation is required")
	}
	return nativePanelLive(ctx)
}

func CreateClient(ctx context.Context, input ClientInput) (ClientInput, error) {
	if err := beginClientOperation(); err != nil {
		return input, err
	}
	defer operationMu.RUnlock()
	nativeEditMu.Lock()
	defer nativeEditMu.Unlock()
	if nativePanelMode() != "active" {
		return input, errors.New("OlcRTC migration or installation is required")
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
	loc, err := nativeLocationFromInput(input)
	if err != nil {
		return ClientInput{}, err
	}
	client := Client{ID: input.ClientID, Refresh: input.Refresh, Locations: []Location{loc}}
	if input.Enable != nil {
		client.Disabled = !*input.Enable
	}
	if input.Quota != nil {
		client.Quota = *input.Quota
		client.Quota.UsedBytes = 0
		client.Quota.UsedGB = 0
	}
	err = nativePanelEdit(ctx, input.ClientID, func(d *roomDocument) (*roomDocument, error) { return d.createNativeClient(client) })
	return input, err
}

func UpdateClient(ctx context.Context, id string, input ClientInput) (ClientInput, error) {
	if err := beginClientOperation(); err != nil {
		return input, err
	}
	defer operationMu.RUnlock()
	nativeEditMu.Lock()
	defer nativeEditMu.Unlock()
	if nativePanelMode() != "active" {
		return input, errors.New("OlcRTC migration or installation is required")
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
	loc, err := nativeLocationFromInput(input)
	if err != nil {
		return ClientInput{}, err
	}
	err = nativePanelEdit(ctx, id, func(d *roomDocument) (*roomDocument, error) {
		next, err := d.updateNativeClient(id, loc, input.Quota)
		if err != nil || input.Enable == nil {
			return next, err
		}
		return next.setNativeClientEnabled(id, *input.Enable)
	})
	return input, err
}

func prepareRoom(ctx context.Context, input *ClientInput, defaults Defaults) error {
	if nativePanelMode() != "active" || !installed() {
		return errors.New("OlcRTC native installation is required")
	}
	if err := normalizeClientInput(input, defaults); err != nil {
		return err
	}
	rev, _ := recordNativePanelEngine()
	provider, _ := findProvider(input.Carrier)
	if (provider.RequiresUpdate || (input.Options != nil && *input.Options != (RoomOptions{}))) &&
		(rev == nil || rev.EngineUpdateAvailable) {
		return fmt.Errorf("update OlcRTC to %s before using this provider or these room options", serverVersion)
	}
	if input.RoomID == "" {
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
	nativeEditMu.Lock()
	defer nativeEditMu.Unlock()
	if nativePanelMode() != "active" {
		return errors.New("OlcRTC migration or installation is required")
	}
	if !idPattern.MatchString(id) {
		return errors.New("invalid client ID")
	}
	return nativePanelEdit(ctx, id, func(d *roomDocument) (*roomDocument, error) { return d.deleteNativeClient(id) })
}

// SetClientEnabled changes desired admission, not merely the engine's
// current process status. Disabling preserves keys, settings and quotas.
func SetClientEnabled(ctx context.Context, id string, enabled bool) error {
	if err := beginClientOperation(); err != nil {
		return err
	}
	defer operationMu.RUnlock()
	nativeEditMu.Lock()
	defer nativeEditMu.Unlock()
	if nativePanelMode() != "active" || !idPattern.MatchString(id) {
		return errors.New("invalid or inactive OlcRTC client")
	}
	return nativePanelEdit(ctx, id, func(d *roomDocument) (*roomDocument, error) {
		return d.setNativeClientEnabled(id, enabled)
	})
}

func RotateKey(ctx context.Context, id string) error {
	if err := beginClientOperation(); err != nil {
		return err
	}
	defer operationMu.RUnlock()
	nativeEditMu.Lock()
	defer nativeEditMu.Unlock()
	if nativePanelMode() != "active" {
		return errors.New("OlcRTC migration or installation is required")
	}
	if !idPattern.MatchString(id) {
		return errors.New("invalid client ID")
	}
	return nativePanelEdit(ctx, id, func(d *roomDocument) (*roomDocument, error) { return d.rotateNativeClientKey(id) })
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

func installerCommand(ctx context.Context, action string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "bash")
	cmd.Stdin = strings.NewReader(string(installerAdapter) + "\n" + action + "\n")
	cmd.Env = append(os.Environ(),
		"PATH=/usr/local/go/bin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"OLCRTC_PACKAGE_MANAGER="+installerPackageManager(),
		"OLCRTC_REPO="+serverRepo, "OLCRTC_REF="+serverRevision, "OLCRTC_VERSION="+serverVersion,
	)
	return cmd
}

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
