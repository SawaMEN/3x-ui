package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultJitsiBase = "https://meet.handyweb.org"
	defaultDNS       = "1.1.1.1:53"
)

// Provider describes the server's guest-mode matrix and the matching lane in
// the Ghostlane app. The first transport is the default.
type Provider struct {
	ID                 string   `json:"id"`
	Transports         []string `json:"transports"`
	UDPTransports      []string `json:"udpTransports,omitempty"`
	GhostlaneTransport string   `json:"ghostlaneTransport,omitempty"`
	RoomExample        string   `json:"roomExample"`
	AutomaticRoom      bool     `json:"automaticRoom,omitempty"`
	RequiresUpdate     bool     `json:"requiresUpdate,omitempty"`
}

var providers = []Provider{
	{ID: "jitsi", Transports: []string{"datachannel", "vp8channel", "seichannel", "videochannel"}, UDPTransports: []string{"vp8channel"}, GhostlaneTransport: "datachannel", RoomExample: "https://meet.example.org/room", AutomaticRoom: true},
	{ID: "salutejazz", Transports: []string{"datachannel"}, UDPTransports: []string{"datachannel"}, GhostlaneTransport: "datachannel", RoomExample: "abcd1234:efgh5678", AutomaticRoom: true, RequiresUpdate: true},
	{ID: "vkcalls", Transports: []string{"vp8channel"}, UDPTransports: []string{"vp8channel"}, GhostlaneTransport: "vp8channel", RoomExample: "https://vk.ru/call/join/…", RequiresUpdate: true},
	{ID: "mtslink", Transports: []string{"vp8channel"}, UDPTransports: []string{"vp8channel"}, GhostlaneTransport: "vp8channel", RoomExample: "https://my.mts-link.ru/j/1234/5678", RequiresUpdate: true},
	{ID: "dion", Transports: []string{"vp8channel"}, UDPTransports: []string{"vp8channel"}, GhostlaneTransport: "vp8channel", RoomExample: "https://dion.vc/event/room", RequiresUpdate: true},
	{ID: "ktalk", Transports: []string{"datachannel"}, GhostlaneTransport: "datachannel", RoomExample: "https://team.ktalk.ru/room", RequiresUpdate: true},
	{ID: "telemost", Transports: []string{"vp8channel", "videochannel"}, UDPTransports: []string{"vp8channel"}, RoomExample: "https://telemost.yandex.ru/j/…"},
	{ID: "wbstream", Transports: []string{"vp8channel", "seichannel", "videochannel"}, UDPTransports: []string{"vp8channel"}, RoomExample: "room-id"},
}

type RoomOptions struct {
	UDP            bool `json:"udp,omitempty"`
	SessionMinutes int  `json:"sessionMinutes,omitempty"`
}

type Defaults struct {
	Carrier      string      `json:"carrier"`
	Transport    string      `json:"transport"`
	DNS          string      `json:"dns"`
	JitsiBaseURL string      `json:"jitsiBaseUrl"`
	Options      RoomOptions `json:"options"`
}

type Settings struct {
	Defaults  Defaults   `json:"defaults"`
	Providers []Provider `json:"providers"`
}

func defaultSettings() Defaults {
	return Defaults{Carrier: "jitsi", Transport: "datachannel", DNS: defaultDNS, JitsiBaseURL: defaultJitsiBase}
}

func legacyDefaultsPath() string {
	return filepath.Join(filepath.Dir(configPath), ".3x-ui-defaults.json")
}
func defaultsPath() string {
	if nativePanelMode() != "" {
		return filepath.Join(nativePanelRoot, "defaults.json")
	}
	return legacyDefaultsPath()
}

func GetSettings() (Settings, error) {
	defaults, err := readDefaults(defaultsPath())
	return Settings{Defaults: defaults, Providers: providers}, err
}

func SaveSettings(defaults Defaults) (Settings, error) {
	if err := writeDefaults(defaultsPath(), &defaults); err != nil {
		return Settings{}, err
	}
	return Settings{Defaults: defaults, Providers: providers}, nil
}

func readDefaults(path string) (Defaults, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && path == filepath.Join(nativePanelRoot, "defaults.json") {
		data, err = os.ReadFile(legacyDefaultsPath())
	}
	if errors.Is(err, os.ErrNotExist) {
		return defaultSettings(), nil
	}
	if err != nil {
		return Defaults{}, err
	}
	var defaults Defaults
	if err := json.Unmarshal(data, &defaults); err != nil {
		return Defaults{}, fmt.Errorf("read OlcRTC defaults: %w", err)
	}
	err = normalizeDefaults(&defaults)
	return defaults, err
}

func writeDefaults(path string, defaults *Defaults) error {
	if err := normalizeDefaults(defaults); err != nil {
		return err
	}
	data, err := json.Marshal(defaults)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".3x-ui-defaults-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func normalizeDefaults(defaults *Defaults) error {
	fallback := defaultSettings()
	defaults.Carrier = strings.TrimSpace(defaults.Carrier)
	defaults.Transport = strings.TrimSpace(defaults.Transport)
	defaults.DNS = strings.TrimSpace(defaults.DNS)
	defaults.JitsiBaseURL = strings.TrimSpace(defaults.JitsiBaseURL)
	if defaults.Carrier == "" {
		defaults.Carrier = fallback.Carrier
	}
	if err := setTransport(defaults.Carrier, &defaults.Transport); err != nil {
		return err
	}
	if defaults.DNS == "" {
		defaults.DNS = fallback.DNS
	}
	if err := validateDNS(defaults.DNS); err != nil {
		return err
	}
	if defaults.JitsiBaseURL == "" {
		defaults.JitsiBaseURL = fallback.JitsiBaseURL
	}
	base, err := parseHTTPS(defaults.JitsiBaseURL)
	if err != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || len(defaults.JitsiBaseURL) > 400 {
		return errors.New("Jitsi base must be an HTTPS address without query or fragment")
	}
	defaults.JitsiBaseURL = strings.TrimRight(base.String(), "/")
	return validateRoomOptions(defaults.Carrier, defaults.Transport, defaults.Options)
}

func findProvider(id string) (Provider, bool) {
	for _, provider := range providers {
		if provider.ID == id {
			return provider, true
		}
	}
	return Provider{}, false
}

func setTransport(carrier string, transport *string) error {
	provider, ok := findProvider(carrier)
	if !ok {
		return errors.New("unsupported provider")
	}
	if *transport == "" {
		*transport = provider.Transports[0]
	}
	if !slices.Contains(provider.Transports, *transport) {
		return errors.New("unsupported provider and transport combination")
	}
	return nil
}

func validateDNS(value string) error {
	host, port, err := net.SplitHostPort(value)
	if err != nil || net.ParseIP(host) == nil {
		return errors.New("DNS must be an IP:port")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return errors.New("invalid DNS port")
	}
	return nil
}

func supportsUDP(carrier, transport string) bool {
	provider, ok := findProvider(carrier)
	return ok && slices.Contains(provider.UDPTransports, transport)
}

func validateRoomOptions(carrier, transport string, options RoomOptions) error {
	if options.UDP && !supportsUDP(carrier, transport) {
		return errors.New("the selected provider and transport do not carry UDP traffic")
	}
	if options.SessionMinutes < 0 || options.SessionMinutes > 1440 {
		return errors.New("session duration must be between 0 and 1440 minutes")
	}
	return nil
}

var (
	jazzRoom = regexp.MustCompile(`^[a-z0-9]{4,16}:[a-z0-9]{4,16}$`)
	roomSlug = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	talkHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.ktalk\.ru$`)
	mtsPath  = regexp.MustCompile(`^/j/[0-9]{1,20}/[0-9]{1,20}(/session/[0-9]{1,20})?$`)
)

func parseHTTPS(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(value, "@#\\") || strings.ContainsFunc(value, unicode.IsSpace) {
		return nil, errors.New("enter an HTTPS address")
	}
	return u, nil
}

func withHTTPS(value string) string {
	if strings.Contains(value, "://") {
		return value
	}
	return "https://" + value
}

func normalizeRoom(carrier, room string) (string, error) {
	if room == "" || room == "any" || len(room) > 512 || strings.ContainsAny(room, "#@") ||
		strings.ContainsFunc(room, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", errors.New("enter an existing room ID or URL for the selected provider")
	}
	switch carrier {
	case "salutejazz":
		if !jazzRoom.MatchString(room) {
			return "", errors.New("SaluteJazz room must be in code:password format")
		}
	case "dion":
		slug := strings.TrimPrefix(room, "dion://")
		if strings.HasPrefix(room, "https://") {
			u, err := parseHTTPS(room)
			if err == nil && strings.EqualFold(u.Host, "dion.vc") {
				slug = strings.TrimSuffix(strings.TrimPrefix(u.Path, "/event/"), "/")
			}
		}
		if !roomSlug.MatchString(slug) {
			return "", errors.New("enter a DION event link or room ID")
		}
		return slug, nil
	case "jitsi", "ktalk", "vkcalls", "mtslink":
		return normalizeRoomURL(carrier, room)
	}
	return room, nil
}

func normalizeRoomURL(carrier, room string) (string, error) {
	u, err := parseHTTPS(withHTTPS(room))
	if err != nil {
		return "", errors.New("enter a valid room URL for the selected provider")
	}
	host := strings.ToLower(u.Hostname())
	// MTS Link's ICE hint is part of the room reference. Other providers here
	// need only the room path, without tracking parameters from invitation URLs.
	if carrier != "mtslink" {
		u.RawQuery = ""
		u.ForceQuery = false
	}
	path := strings.TrimRight(u.Path, "/")
	switch carrier {
	case "jitsi":
		if strings.Trim(path, "/") == "" {
			return "", errors.New("Jitsi URL must contain a room name")
		}
	case "ktalk":
		if u.Port() != "" || !talkHost.MatchString(host) || len(path) < 4 || len(path) > 65 || !roomSlug.MatchString(strings.TrimPrefix(path, "/")) {
			return "", errors.New("Kontur Talk room must be https://<space>.ktalk.ru/<room>")
		}
		u.Host = host
	case "vkcalls":
		id, _ := strings.CutPrefix(path, "/call/join/")
		if u.Port() != "" || (host != "vk.ru" && host != "vk.com") || !roomSlug.MatchString(id) {
			return "", errors.New("VK Calls room must be https://vk.ru/call/join/<id>")
		}
		u.Host = host
	case "mtslink":
		if !mtsPath.MatchString(path) {
			return "", errors.New("MTS Link room must contain /j/<owner>/<event>")
		}
	}
	u.Path = path
	u.RawPath = ""
	return u.String(), nil
}

func generateJazzRoom(ctx context.Context, dns string) (string, error) {
	config, err := os.CreateTemp("", "olcrtc-room-*.yaml")
	if err != nil {
		return "", err
	}
	defer os.Remove(config.Name())
	_, writeErr := fmt.Fprintf(config, "mode: gen\nauth:\n  provider: salutejazz\nnet:\n  dns: %q\ngen:\n  amount: 1\n", dns)
	if err := errors.Join(writeErr, config.Close()); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, filepath.Join(binDir, "olcrtc"), config.Name()).Output()
	if err != nil {
		return "", errors.New("SaluteJazz room creation failed; enter an existing room or try again")
	}
	room := strings.TrimSpace(string(out))
	if !jazzRoom.MatchString(room) {
		return "", errors.New("SaluteJazz returned an invalid room ID")
	}
	return room, nil
}
