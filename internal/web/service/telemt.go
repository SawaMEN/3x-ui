package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/githubrelease"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
	"github.com/SawaMEN/3x-ui/v3/internal/mtproto"
)

var telemtLatestCache struct {
	sync.Mutex
	latest  string
	checked time.Time
	current string
}

var telemtLifecycleMu sync.Mutex

const (
	defaultTelemtSNI = "petrovich.ru"

	telemtConfigPath      = "/etc/x-ui/telemt.toml"
	telemtServiceName     = "telemt.service"
	telemtMekoServiceName = "telemt-meko-fix.service"
	telemtUpdateTimer     = "telemt-update.timer"
	telemtUpdateLockPath  = "/etc/x-ui/telemt-update.lock"
	telemtBinaryPath      = "/usr/local/x-ui/bin/telemt"
)

type TelemtConfig struct {
	Enabled      bool   `json:"enabled"`
	Port         int    `json:"port"`
	Secret       string `json:"secret"`
	IPv4         bool   `json:"ipv4"`
	IPv6         bool   `json:"ipv6"`
	FastMode     bool   `json:"fastMode"`
	Classic      bool   `json:"classic"`
	Secure       bool   `json:"secure"`
	TLS          bool   `json:"tls"`
	SNI          string `json:"sni"`
	UpstreamType string `json:"upstreamType"`
}

type TelemtStatus struct {
	Supported         bool                 `json:"supported"`
	UnsupportedReason string               `json:"unsupportedReason,omitempty"`
	Installed         bool                 `json:"installed"`
	Active            bool                 `json:"active"`
	Enabled           bool                 `json:"enabled"`
	Configured        bool                 `json:"configured"`
	Version           string               `json:"version"`
	LatestVersion     string               `json:"latestVersion"`
	UpdateAvailable   bool                 `json:"updateAvailable"`
	MekoEnabled       bool                 `json:"mekoEnabled"`
	WebProxy          TelemtWebProxyStatus `json:"webProxy"`
}

type TelemtProxy struct {
	Name   string `json:"name"`
	Secret string `json:"secret"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	TLS    bool   `json:"tls"`
	Link   string `json:"link"`
}

type TelemtCreateRequest struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

type TelemtService struct{}

func defaultTelemtConfig() TelemtConfig {
	return TelemtConfig{Port: 8443, IPv4: true, IPv6: true, FastMode: true, TLS: true, UpstreamType: "direct"}
}

func renderTelemtConfig(c TelemtConfig) (string, error) {
	if c.Port < 1 || c.Port > 65535 {
		return "", errors.New("telemt: invalid port")
	}
	if !c.IPv4 && !c.IPv6 {
		return "", errors.New("telemt: enable IPv4 or IPv6")
	}
	if len(c.Secret) != 32 {
		return "", errors.New("telemt: secret must contain exactly 32 hexadecimal characters")
	}
	if _, err := hex.DecodeString(c.Secret); err != nil {
		return "", errors.New("telemt: secret must be hexadecimal")
	}
	// The panel only manages direct upstreams. Normalize legacy values instead
	// of rejecting an otherwise valid SNI/settings update.
	c.UpstreamType = "direct"

	sni := strings.TrimSpace(c.SNI)
	if c.TLS && sni == "" {
		sni = defaultTelemtSNI
	}
	if sni != "" && !mtproto.ValidDomain(sni) {
		return "", errors.New("telemt: invalid SNI")
	}

	listeners := ""
	webState, webStateErr := readTelemtWebState()
	if webStateErr != nil {
		return "", webStateErr
	}
	if webState.ManagedInboundID > 0 {
		if webState.BackendPort <= 0 {
			return "", errors.New("telemt: managed WEB backend has no local control port")
		}
		// The HTTPS frontend alone owns a public listener. The auxiliary
		// MTProto listener is confined to loopback and cannot collide with
		// ordinary public MTProto inbounds.
		c.Port = webState.BackendPort
		listeners = fmt.Sprintf("[[server.listeners]]\nip = %s\n\n", strconv.Quote("127.0.0.1"))
	}
	if c.IPv4 && webState.ManagedInboundID == 0 {
		listeners += "[[server.listeners]]\nip = \"0.0.0.0\"\n\n"
	}
	if c.IPv6 && webState.ManagedInboundID == 0 {
		listeners += "[[server.listeners]]\nip = \"::\"\n\n"
	}

	censorship := ""
	if c.TLS {
		censorship = fmt.Sprintf("[censorship]\ntls_domain = %s\nmask = true\ntls_emulation = true\ntls_front_dir = \"tlsfront\"\n\n", strconv.Quote(sni))
	}

	api, err := telemtAPISettingsForRender(c.Port)
	if err != nil {
		return "", err
	}
	base := fmt.Sprintf("[general]\nfast_mode = %t\nuse_middle_proxy = false\nlog_level = \"normal\"\n\n[general.modes]\nclassic = %t\nsecure = %t\ntls = %t\n\n[general.links]\nshow = \"*\"\n\n[server.api]\nenabled = true\nlisten = \"127.0.0.1:9091\"\nwhitelist = [\"127.0.0.1/32\", \"::1/128\"]\nread_only = false\n\n[network]\nipv4 = %t\nipv6 = %t\n\n[server]\nport = %d\n\n%s%s[access]\nreplay_check_len = 65536\nignore_time_skew = false\n\n[access.users]\nxui = \"%s\"\n\n[[upstreams]]\ntype = \"direct\"\nweight = 1\nenabled = true\n", c.FastMode, c.Classic, c.Secure, c.TLS, c.IPv4, c.IPv6, c.Port, listeners, censorship, strings.ToLower(c.Secret))
	base = strings.Replace(base, "listen = \"127.0.0.1:9091\"", "listen = "+strconv.Quote(api.Listen)+"\nauth_header = "+strconv.Quote(api.Auth), 1)
	base = preserveTelemtUsers(base)
	state, err := readTelemtWebState()
	if err != nil {
		return "", err
	}
	return appendTelemtWebProxyConfig(base, state)
}

func preserveTelemtUsers(base string) string {
	old, err := os.ReadFile(telemtConfigPath)
	if err != nil {
		return base
	}
	text := string(old)
	section := "[access.users]"
	idx := strings.Index(text, section)
	if idx < 0 {
		return base
	}
	sectionStart := idx + len(section)
	sectionEnd := len(text)
	if next := strings.Index(text[sectionStart:], "\n["); next >= 0 {
		sectionEnd = sectionStart + next
	}
	lines := strings.Split(text[sectionStart:sectionEnd], "\n")
	preserved := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "xui = ") || strings.HasPrefix(trimmed, telemtWebUser+" = ") || strings.HasPrefix(trimmed, "\"mtweb_") {
			continue
		}
		preserved = append(preserved, line)
	}
	if len(preserved) == 0 {
		return base
	}
	baseIdx := strings.Index(base, section)
	if baseIdx < 0 {
		return base
	}
	baseStart := baseIdx + len(section)
	return base[:baseStart] + "\n" + strings.Join(preserved, "\n") + base[baseStart:]
}

func ensureTelemtSNI() error {
	b, err := os.ReadFile(telemtConfigPath)
	if err != nil {
		return err
	}

	var raw struct {
		General struct {
			Modes struct {
				TLS bool `toml:"tls"`
			} `toml:"modes"`
		} `toml:"general"`
		Censorship struct {
			TLSDomain string `toml:"tls_domain"`
		} `toml:"censorship"`
	}
	if err := toml.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("telemt: parse config: %w", err)
	}
	if !raw.General.Modes.TLS || strings.TrimSpace(raw.Censorship.TLSDomain) != "" {
		return nil
	}

	text := string(b)
	const section = "[censorship]"
	if idx := strings.Index(text, section); idx >= 0 {
		sectionStart := idx + len(section)
		next := strings.Index(text[sectionStart:], "\n[")
		insertAt := len(text)
		if next >= 0 {
			insertAt = sectionStart + next + 1
		}
		entry := fmt.Sprintf("\ntls_domain = \"%s\"\n", defaultTelemtSNI)
		text = text[:insertAt] + entry + text[insertAt:]
	} else {
		text = strings.TrimRight(text, "\n") + fmt.Sprintf("\n\n[censorship]\ntls_domain = \"%s\"\nmask = true\ntls_emulation = true\ntls_front_dir = \"tlsfront\"\n", defaultTelemtSNI)
	}
	if err := os.WriteFile(telemtConfigPath, []byte(text), 0o600); err != nil {
		return fmt.Errorf("telemt: apply default SNI: %w", err)
	}
	return nil
}

func ensureTelemtConfig() error {
	if err := os.MkdirAll(filepath.Dir(telemtConfigPath), 0o700); err != nil {
		return fmt.Errorf("telemt: create config directory: %w", err)
	}
	if _, err := os.Stat(telemtConfigPath); err == nil {
		return ensureTelemtSNI()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	secretBytes := make([]byte, 16)
	if _, err := rand.Read(secretBytes); err != nil {
		return fmt.Errorf("telemt: generate secret: %w", err)
	}
	c := defaultTelemtConfig()
	c.Secret = hex.EncodeToString(secretBytes)
	c.SNI = defaultTelemtSNI
	data, err := renderTelemtConfig(c)
	if err != nil {
		return err
	}
	if err := os.WriteFile(telemtConfigPath, []byte(data), 0o600); err != nil {
		return fmt.Errorf("telemt: create config: %w", err)
	}
	return nil
}

func (TelemtService) IsInstalled() bool {
	info, err := os.Stat(telemtBinaryPath)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func (TelemtService) Status() TelemtStatus {
	installed := (TelemtService{}).IsInstalled()
	_, cfgErr := os.Stat(telemtConfigPath)
	version := ""
	if installed {
		version = telemtVersion()
	}
	latest, available := telemtLatestVersion(version)
	// A present but non-reporting executable may be corrupt or incompatible.
	// Offer an explicit repair through the regular update action.
	if installed && version == "" {
		available = true
	}
	supported := runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
	reason := ""
	if !supported {
		reason = "Официальный Telemt поддерживается на Linux amd64 и arm64."
	}
	return TelemtStatus{Installed: installed, Supported: supported, UnsupportedReason: reason, Active: systemctl("is-active", "--quiet", telemtServiceName) == nil, Enabled: systemctl("is-enabled", "--quiet", telemtServiceName) == nil, Configured: cfgErr == nil, Version: version, LatestVersion: latest, UpdateAvailable: available, MekoEnabled: systemctl("is-enabled", "--quiet", telemtMekoServiceName) == nil}
}

// telemtNeedsUpdate compares the official stable version numerically. It also
// migrates legacy +3xui builds to the unmodified upstream binary without ever
// offering a downgrade from a newer installed Telemt.
func telemtNeedsUpdate(current, latest string) bool {
	if current == "" || latest == "" {
		return false
	}
	parts := func(value string) ([]int, bool) {
		match := telemtVersionPattern.FindStringSubmatch(value)
		if len(match) < 2 {
			return nil, false
		}
		v := strings.Split(strings.SplitN(strings.SplitN(match[1], "+", 2)[0], "-", 2)[0], ".")
		if len(v) != 3 {
			return nil, false
		}
		out := make([]int, 3)
		for i, part := range v {
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil, false
			}
			out[i] = n
		}
		return out, true
	}
	installed, okInstalled := parts(current)
	upstream, okLatest := parts(latest)
	if !okInstalled || !okLatest {
		return false
	}
	for i := range installed {
		if installed[i] < upstream[i] {
			return true
		}
		if installed[i] > upstream[i] {
			return false
		}
	}
	return strings.Contains(strings.ToLower(current), "+3xui")
}

func telemtLatestVersion(current string) (string, bool) {
	telemtLatestCache.Lock()
	defer telemtLatestCache.Unlock()

	// Include failed lookups in the cache. Otherwise a GitHub outage can
	// block every settings refresh for another eight seconds.
	ttl := 10 * time.Minute
	if telemtLatestCache.latest == "" {
		ttl = 2 * time.Minute
	}
	if telemtLatestCache.current == current &&
		time.Since(telemtLatestCache.checked) < ttl {
		latest := telemtLatestCache.latest
		return latest, telemtNeedsUpdate(current, latest)
	}

	// One bounded request rather than the updater's GitHub request followed
	// by another identical fallback request on failure.
	latest := fetchTelemtLatestRelease()
	telemtLatestCache.latest = latest
	telemtLatestCache.checked = time.Now()
	telemtLatestCache.current = current
	return latest, telemtNeedsUpdate(current, latest)
}

var telemtVersionPattern = regexp.MustCompile(`(?i)v?(\d+\.\d+\.\d+(?:[-+][0-9a-z.-]+)?)`)

func normalizeTelemtVersion(value string) string {
	value = strings.TrimSpace(value)
	if match := telemtVersionPattern.FindStringSubmatch(value); len(match) > 1 {
		return match[1]
	}
	return strings.TrimPrefix(value, "v")
}

func fetchTelemtLatestRelease() string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	release, err := githubrelease.Fetch(ctx, &http.Client{Timeout: 8 * time.Second}, "https://api.github.com/repos/telemt/telemt/releases/latest")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(release.TagName)
}

const (
	telemtUpdaterPath = "/usr/local/x-ui/telemt-update.sh"
	telemtUpdaterURL  = "https://raw.githubusercontent.com/SawaMEN/3x-ui/main/internal/Telemt/telemt-update.sh"
)

func telemtUpdaterCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	// Bash can read a previously installed 0644 script even before its mode is
	// repaired. It also works when an old archive lost the executable bit.
	cmd := exec.CommandContext(ctx, "/bin/bash", append([]string{path}, args...)...)
	// Let Bash's signal trap restore a partially replaced engine on timeout.
	// SIGKILL would bypass both the transaction rollback and cleanup traps.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = time.Minute
	return cmd
}

func repairTelemtUpdaterMode(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("telemt: updater is not a regular file: %s", path)
	}
	if info.Mode().Perm() == 0o755 {
		return nil
	}
	if err := os.Chmod(path, 0o755); err != nil {
		return fmt.Errorf("telemt: repair updater permissions: %w", err)
	}
	return nil
}

func ensureTelemtUpdater() error {
	if _, err := os.Lstat(telemtUpdaterPath); err == nil {
		return repairTelemtUpdaterMode(telemtUpdaterPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("telemt: check updater: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, telemtUpdaterURL, nil)
	if err != nil {
		return fmt.Errorf("telemt: create updater request: %w", err)
	}
	req.Header.Set("User-Agent", "3x-ui")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("telemt: download updater: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("telemt: download updater: HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("telemt: read updater: %w", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" || !strings.HasPrefix(text, "#!/") || !strings.Contains(text, "get_latest_tag()") {
		return errors.New("telemt: downloaded updater has invalid content")
	}

	if err := os.MkdirAll(filepath.Dir(telemtUpdaterPath), 0o755); err != nil {
		return fmt.Errorf("telemt: create updater directory: %w", err)
	}
	tmpPath := telemtUpdaterPath + ".new"
	if err := os.WriteFile(tmpPath, data, 0o755); err != nil {
		return fmt.Errorf("telemt: write updater: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("telemt: chmod updater: %w", err)
	}
	if err := os.Rename(tmpPath, telemtUpdaterPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("telemt: install updater: %w", err)
	}
	return repairTelemtUpdaterMode(telemtUpdaterPath)
}

func telemtUpdate(args ...string) error {
	if err := ensureTelemtUpdater(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	out, err := telemtUpdaterCommand(ctx, telemtUpdaterPath, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("telemt: update failed: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func enableTelemtAutoUpdates() {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return
	}
	if err := systemctl("enable", "--now", telemtUpdateTimer); err != nil {
		logger.Warningf("telemt: could not enable automatic updates: %v", err)
	}
}

func lockTelemtUpdate(path string) (*os.File, error) {
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "flock", "-w", "60", "3")
	// flock locks the shared open file description, which the panel retains
	// through removal even after the helper exits.
	cmd.ExtraFiles = []*os.File{lock}
	if err := cmd.Run(); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return lock, nil
}

func telemtVersion() string {
	for _, arg := range []string{"--version", "-V"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := exec.CommandContext(ctx, telemtBinaryPath, arg).CombinedOutput()
		cancel()
		if err == nil && strings.TrimSpace(string(out)) != "" {
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}

// fix by meko
func (TelemtService) GetConfig() (TelemtConfig, error) {
	if err := ensureTelemtConfig(); err != nil {
		return TelemtConfig{}, err
	}
	b, err := os.ReadFile(telemtConfigPath)
	if err != nil {
		return TelemtConfig{}, err
	}

	// Parse the real TOML structure so panel values match the file on disk.
	var raw struct {
		General struct {
			FastMode bool `toml:"fast_mode"`
			Modes    struct {
				Classic bool `toml:"classic"`
				Secure  bool `toml:"secure"`
				TLS     bool `toml:"tls"`
			} `toml:"modes"`
		} `toml:"general"`
		Network struct {
			IPv4 bool `toml:"ipv4"`
			IPv6 bool `toml:"ipv6"`
		} `toml:"network"`
		Server struct {
			Port int `toml:"port"`
		} `toml:"server"`
		Censorship struct {
			TLSDomain string `toml:"tls_domain"`
		} `toml:"censorship"`
		Access struct {
			Users map[string]string `toml:"users"`
		} `toml:"access"`
		Upstreams []struct {
			Type string `toml:"type"`
		} `toml:"upstreams"`
	}
	if err := toml.Unmarshal(b, &raw); err != nil {
		return TelemtConfig{}, fmt.Errorf("telemt: parse config: %w", err)
	}

	c := defaultTelemtConfig()
	c.Port = raw.Server.Port
	c.IPv4 = raw.Network.IPv4
	c.IPv6 = raw.Network.IPv6
	c.FastMode = raw.General.FastMode
	c.Classic = raw.General.Modes.Classic
	c.Secure = raw.General.Modes.Secure
	c.TLS = raw.General.Modes.TLS
	c.SNI = strings.TrimSpace(raw.Censorship.TLSDomain)
	if c.SNI == "" && c.TLS {
		c.SNI = defaultTelemtSNI
	}
	c.Secret = strings.TrimSpace(raw.Access.Users["xui"])
	// Upstream selection is not exposed by the panel; always report the supported direct mode.
	c.UpstreamType = "direct"
	c.Enabled = systemctl("is-enabled", "--quiet", telemtServiceName) == nil

	// Prefer Telemt live configuration while the service is running. The TOML
	// file remains the fallback for fields hidden by /v1/config.
	if c.Enabled && systemctl("is-active", "--quiet", telemtServiceName) == nil {
		if live, err := fetchTelemtRuntimeConfig(); err == nil {
			if live.General.FastMode != nil {
				c.FastMode = *live.General.FastMode
			}
			if live.General.Modes.Classic != nil {
				c.Classic = *live.General.Modes.Classic
			}
			if live.General.Modes.Secure != nil {
				c.Secure = *live.General.Modes.Secure
			}
			if live.General.Modes.TLS != nil {
				c.TLS = *live.General.Modes.TLS
			}
			if live.Censorship.TLSDomain != "" {
				c.SNI = live.Censorship.TLSDomain
			}
		}
	}
	return c, nil
}

type telemtRuntimeConfigResponse struct {
	General struct {
		FastMode *bool `json:"fast_mode"`
		Modes    struct {
			Classic *bool `json:"classic"`
			Secure  *bool `json:"secure"`
			TLS     *bool `json:"tls"`
		} `json:"modes"`
	} `json:"general"`
	Censorship struct {
		TLSDomain string `json:"tls_domain"`
	} `json:"censorship"`
}

func fetchTelemtRuntimeConfig() (telemtRuntimeConfigResponse, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := telemtAPIRequest(http.MethodGet, "/v1/config")
	if err != nil {
		return telemtRuntimeConfigResponse{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return telemtRuntimeConfigResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return telemtRuntimeConfigResponse{}, fmt.Errorf("telemt: config API returned HTTP %d", resp.StatusCode)
	}
	var envelope struct {
		OK   bool                        `json:"ok"`
		Data telemtRuntimeConfigResponse `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return telemtRuntimeConfigResponse{}, fmt.Errorf("telemt: decode runtime config: %w", err)
	}
	if !envelope.OK {
		return telemtRuntimeConfigResponse{}, errors.New("telemt: runtime config API rejected request")
	}
	return envelope.Data, nil
}

func (TelemtService) SaveConfig(c TelemtConfig) error {
	data, err := renderTelemtConfig(c)
	if err != nil {
		return err
	}
	return withMtprotoWebTrafficConfig(context.Background(), data, true, func() (bool, error) {
		reset := false
		err := func() error {
			if err := ensureTelemtConfig(); err != nil {
				return err
			}
			old, oldErr := os.ReadFile(telemtConfigPath)
			wasActive := systemctl("is-active", "--quiet", telemtServiceName) == nil
			reset = !wasActive
			if err := os.WriteFile(telemtConfigPath, []byte(data), 0o600); err != nil {
				return err
			}
			if err := systemctl("daemon-reload"); err != nil {
				return err
			}
			if wasActive {
				if err := systemctl("restart", telemtServiceName); err != nil {
					if oldErr == nil {
						_ = os.WriteFile(telemtConfigPath, old, 0o600)
						_ = systemctl("daemon-reload")
						if systemctl("restart", telemtServiceName) == nil {
							reset = true
						}
					}
					return fmt.Errorf("telemt: new configuration was rejected: %w", err)
				}
				reset = true
			}
			return nil
		}()
		return reset, err
	})
}

func (TelemtService) CreateProxy(req TelemtCreateRequest) (TelemtProxy, error) {
	name := strings.TrimSpace(req.Name)
	host := strings.TrimSpace(req.Host)
	if name == "" {
		return TelemtProxy{}, errors.New("telemt: proxy name is required")
	}
	if host == "" {
		return TelemtProxy{}, errors.New("telemt: public host is required")
	}
	if strings.ContainsAny(name, "=\n\r\"") || strings.ContainsAny(host, " \t\n\r\"") {
		return TelemtProxy{}, errors.New("telemt: invalid proxy name or host")
	}
	if err := ensureTelemtConfig(); err != nil {
		return TelemtProxy{}, err
	}
	b, err := os.ReadFile(telemtConfigPath)
	if err != nil {
		return TelemtProxy{}, err
	}

	secretBytes := make([]byte, 16)
	if _, err := rand.Read(secretBytes); err != nil {
		return TelemtProxy{}, err
	}
	secret := hex.EncodeToString(secretBytes)

	username := strings.ToLower(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return '_'
	}, name))
	username = strings.Trim(username, "_-")
	if username == "" {
		username = "proxy"
	}

	text := string(b)
	section := "[access.users]"
	idx := strings.Index(text, section)
	if idx < 0 {
		return TelemtProxy{}, errors.New("telemt: access.users section is missing")
	}
	insertAt := len(text)
	if next := strings.Index(text[idx+len(section):], "\n["); next >= 0 {
		insertAt = idx + len(section) + next + 1
	}
	for i := 2; strings.Contains(text[idx:insertAt], username+" = "); i++ {
		username = fmt.Sprintf("%s-%d", username, i)
	}

	entry := fmt.Sprintf("%s = \"%s\"\n", username, secret)
	old := append([]byte(nil), b...)
	text = text[:insertAt] + entry + text[insertAt:]
	if err := os.WriteFile(telemtConfigPath, []byte(text), 0o600); err != nil {
		return TelemtProxy{}, err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return TelemtProxy{}, err
	}

	if systemctl("is-active", "--quiet", telemtServiceName) == nil {
		if err := systemctl("restart", telemtServiceName); err != nil {
			_ = os.WriteFile(telemtConfigPath, old, 0o600)
			_ = systemctl("daemon-reload")
			_ = systemctl("restart", telemtServiceName)
			return TelemtProxy{}, fmt.Errorf("telemt: proxy configuration was rejected: %w", err)
		}
	} else {
		if err := systemctl("start", telemtServiceName); err != nil {
			_ = os.WriteFile(telemtConfigPath, old, 0o600)
			_ = systemctl("daemon-reload")
			return TelemtProxy{}, fmt.Errorf("telemt: failed to start service: %w", err)
		}
	}

	cfg, err := TelemtService{}.GetConfig()
	if err != nil {
		return TelemtProxy{}, err
	}

	link, err := telemtGeneratedLink(username, cfg.TLS)
	if err != nil {
		return TelemtProxy{}, fmt.Errorf("telemt: failed to obtain generated link: %w", err)
	}
	if u, err := url.Parse(link); err == nil && u.Query().Get("server") != "" {
		q := u.Query()
		q.Set("server", host)
		u.RawQuery = q.Encode()
		link = u.String()
	}

	return TelemtProxy{Name: name, Secret: secret, Host: host, Port: cfg.Port, TLS: cfg.TLS, Link: link}, nil
}

func (TelemtService) ListProxies() ([]TelemtProxy, error) {
	if err := ensureTelemtConfig(); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(telemtConfigPath)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Server struct {
			Port int `toml:"port"`
		} `toml:"server"`
		Censorship struct {
			TLSDomain string `toml:"tls_domain"`
		} `toml:"censorship"`
		Access struct {
			Users map[string]string `toml:"users"`
		} `toml:"access"`
		General struct {
			Modes struct {
				TLS bool `toml:"tls"`
			} `toml:"modes"`
		} `toml:"general"`
	}
	if err := toml.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("telemt: parse config: %w", err)
	}
	out := make([]TelemtProxy, 0, len(raw.Access.Users))
	for username, secret := range raw.Access.Users {
		if username == "xui" || username == telemtWebUser || isTelemtSubscriptionUsername(username) {
			continue
		}
		link, linkErr := telemtGeneratedLink(username, raw.General.Modes.TLS)
		if linkErr != nil {
			continue
		}
		host := ""
		if u, err := url.Parse(link); err == nil {
			host = u.Query().Get("server")
		}
		if host == "" {
			host = "—"
		}
		out = append(out, TelemtProxy{Name: username, Secret: secret, Host: host, Port: raw.Server.Port, TLS: raw.General.Modes.TLS, Link: link})
	}

	// A Telemt user must be represented only once in the panel. This also
	// protects the UI from duplicate entries if an old config contains
	// repeated/generated users that resolve to the same client link.
	seen := make(map[string]struct{}, len(out))
	unique := out[:0]
	for _, item := range out {
		key := item.Link
		if key == "" {
			key = item.Name
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, item)
	}
	return unique, nil
}

func (TelemtService) DeleteProxy(username string) error {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	username = strings.TrimSpace(username)
	if username == "" || username == "xui" || username == telemtWebUser || strings.ContainsAny(username, "/\\\r\n") {
		return errors.New("telemt: invalid proxy username")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	endpoint := "/v1/users/" + url.PathEscape(username)
	req, err := telemtAPIRequest(http.MethodDelete, endpoint)
	if err != nil {
		return fmt.Errorf("telemt: create delete request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("telemt: delete proxy: %w", err)
	}
	defer resp.Body.Close()
	var envelope map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return fmt.Errorf("telemt: decode delete response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if data, ok := envelope["error"].(map[string]interface{}); ok {
			if msg, ok := data["message"].(string); ok && msg != "" {
				return fmt.Errorf("telemt: delete proxy: %s", msg)
			}
		}
		return fmt.Errorf("telemt: delete proxy: HTTP %d", resp.StatusCode)
	}
	if ok, exists := envelope["ok"].(bool); exists && !ok {
		return errors.New("telemt: delete proxy rejected by API")
	}
	return nil
}

func telemtGeneratedLink(username string, tls bool) (string, error) {
	return telemtGeneratedLinkContext(context.Background(), username, tls)
}

func telemtGeneratedLinkContext(ctx context.Context, username string, tls bool) (string, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	endpoint := "/v1/users/" + url.PathEscape(username)
	var lastErr error
	for i := 0; i < 10; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		req, err := telemtAPIRequest(http.MethodGet, endpoint)
		if err != nil {
			lastErr = err
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		resp, err := client.Do(req.WithContext(ctx))
		if err != nil {
			lastErr = err
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		var envelope map[string]interface{}
		err = json.NewDecoder(resp.Body).Decode(&envelope)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		ok, _ := envelope["ok"].(bool)
		if !ok {
			lastErr = errors.New("Telemt API returned an error")
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		data, _ := envelope["data"].(map[string]interface{})
		linksObj, _ := data["links"].(map[string]interface{})
		key := "classic"
		if tls {
			key = "tls"
		} else if _, ok := linksObj["secure"]; ok {
			key = "secure"
		}
		links, _ := linksObj[key].([]interface{})
		if len(links) > 0 {
			if link, ok := links[0].(string); ok && link != "" {
				return link, nil
			}
		}
		lastErr = errors.New("Telemt API returned no client link")
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	if lastErr == nil {
		lastErr = errors.New("Telemt API is unavailable")
	}
	return "", lastErr
}

func (TelemtService) Apply(action string) error {
	switch action {
	case "install", "update", "remove":
		telemtLifecycleMu.Lock()
		defer telemtLifecycleMu.Unlock()
	}
	switch action {
	case "install":
		if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
			return errors.New("telemt: unsupported platform (requires Linux amd64 or arm64)")
		}
		if (TelemtService{}).IsInstalled() {
			return errors.New("telemt: component is already installed")
		}
		if err := telemtUpdate(); err != nil {
			return err
		}
		if !(TelemtService{}).IsInstalled() {
			return errors.New("telemt: installer finished without an executable binary")
		}
		enableTelemtAutoUpdates()
		return nil
	case "remove":
		telemtWebOperationMu.Lock()
		defer telemtWebOperationMu.Unlock()
		// The single MTProto protocol runs through Telemt sidecars. A disabled
		// inbound still references this engine and may be re-enabled later, so
		// prevent uninstall even when there are no generated TOML files.
		db := database.GetDB()
		if db == nil {
			return errors.New("telemt: database unavailable; refusing unsafe removal")
		}
		var inboundCount int64
		if err := db.Model(&model.Inbound{}).
			Where("protocol = ? AND node_id IS NULL", model.MTProto).
			Count(&inboundCount).Error; err != nil {
			return fmt.Errorf("telemt: check MTProto inbound dependencies: %w", err)
		}
		if inboundCount > 0 {
			return fmt.Errorf("telemt: %d MTProto inbound(s) still use Telemt; delete them before uninstalling", inboundCount)
		}
		web, err := readTelemtWebState()
		if err != nil {
			return fmt.Errorf("telemt: check WEB Proxy dependency: %w", err)
		}
		if web.Enabled {
			return errors.New("telemt: disable WEB Proxy before uninstalling the runtime")
		}
		lock, err := lockTelemtUpdate(telemtUpdateLockPath)
		if err != nil {
			return fmt.Errorf("telemt: acquire update lock before removal: %w", err)
		}
		defer lock.Close()
		if mtproto.GetManager().HasRunning() {
			return errors.New("telemt: managed MTProto processes are still running; refusing removal")
		}
		// Preserve files/configuration; only uninstall the binary when unused.
		configs, err := filepath.Glob(filepath.Join(filepath.Dir(telemtBinaryPath), "mtproto", "telemt-*.toml"))
		if err != nil {
			return err
		}
		if len(configs) != 0 {
			return errors.New("telemt: remove MTProto inbounds before uninstalling the runtime")
		}
		if systemctl("is-active", "--quiet", telemtServiceName) == nil {
			if err := systemctl("stop", telemtServiceName); err != nil {
				return err
			}
		}
		if systemctl("is-enabled", "--quiet", telemtServiceName) == nil {
			if err := systemctl("disable", telemtServiceName); err != nil {
				return err
			}
		}
		// The optional updater must not reinstall Telemt after removal.
		if systemctl("is-enabled", "--quiet", telemtUpdateTimer) == nil ||
			systemctl("is-active", "--quiet", telemtUpdateTimer) == nil {
			if err := systemctl("disable", "--now", telemtUpdateTimer); err != nil {
				return err
			}
		}
		if err := os.Remove(telemtBinaryPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_ = os.Remove("/etc/x-ui/telemt.version")
		return nil
	case "start", "stop", "restart", "enable", "disable":
		return systemctl(action, telemtServiceName)
	case "update":
		if !(TelemtService{}).IsInstalled() {
			return errors.New("telemt: not installed; use install")
		}
		if err := telemtUpdate("--update-only"); err != nil {
			return err
		}
		enableTelemtAutoUpdates()
		return nil
	case "meko-enable", "meko-disable":
		cfg := TelemtService{}.GetMekoConfig()
		cfg.Enabled = action == "meko-enable"
		return TelemtService{}.SaveMekoConfig(cfg)
	default:
		return errors.New("telemt: unsupported action")
	}
}

func systemctl(args ...string) error {
	return systemctlContext(context.Background(), args...)
}

func systemctlContext(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", args...).Run()
}
