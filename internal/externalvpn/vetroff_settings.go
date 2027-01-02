package externalvpn

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type VetroffNode struct {
	URL      string `json:"url"`
	Weight   int    `json:"weight"`
	Disabled bool   `json:"disabled"`
	SNI      string `json:"sni"`
	Pin      string `json:"pin"`
}

type VetroffUserPolicy struct {
	UDPPacketsPerSecond int     `json:"udpPacketsPerSecond,omitempty"`
	Email               string  `json:"email"`
	MaxRequests         int     `json:"maxRequests"`
	MaxTunnels          int     `json:"maxTunnels"`
	RequestsPerSecond   float64 `json:"requestsPerSecond"`
	Burst               int     `json:"burst"`
	QuotaBytes          int64   `json:"quotaBytes"`
}

type VetroffSettings struct {
	VetroffCongestion
	Security              string              `json:"security"`
	RealityPrivateKey     string              `json:"realityPrivateKey,omitempty"`
	RealityShortID        string              `json:"realityShortId,omitempty"`
	AutoTLS               bool                `json:"autoTLS"`
	AutoPin               bool                `json:"autoPin"`
	Transport             string              `json:"transport"`
	TLSBackend            string              `json:"tlsBackend"`
	BrowserProfile        string              `json:"browserProfile,omitempty"`
	HTTP3                 bool                `json:"http3"`
	EnableUDP             bool                `json:"enableUDP"`
	H3Fallback            string              `json:"h3Fallback,omitempty"`
	H3Listen              string              `json:"h3Listen"`
	XHTTPPath             string              `json:"xhttpPath"`
	XHTTPHost             string              `json:"xhttpHost"`
	ProtocolPolicy        string              `json:"protocolPolicy"`
	Padding               bool                `json:"padding"`
	AdaptivePadding       bool                `json:"adaptivePadding,omitempty"`
	AdaptiveFragmentation bool                `json:"adaptiveFragmentation,omitempty"`
	TrafficShaping        bool                `json:"trafficShaping,omitempty"`
	TimingJitter          string              `json:"timingJitter,omitempty"`
	ProbeKey              string              `json:"probeKey,omitempty"`
	MaxTunnels            int                 `json:"maxTunnels"`
	MaxConnections        int                 `json:"maxConnections"`
	WebRoot               string              `json:"webRoot"`
	AllowPrivate          bool                `json:"allowPrivate"`
	EgressProxy           string              `json:"egressProxy"`
	EgressDNS             string              `json:"egressDNS"`
	PublicServer          string              `json:"publicServer"`
	FallbackServers       []string            `json:"fallbackServers"`
	Pin                   string              `json:"pin"`
	Balance               string              `json:"balance"`
	Bond                  bool                `json:"bond"`
	Discover              bool                `json:"discover"`
	Pipeline              string              `json:"pipeline"`
	ConnectTimeout        string              `json:"connectTimeout"`
	AttemptTimeout        string              `json:"attemptTimeout"`
	BondHub               bool                `json:"bondHub"`
	BondUpstream          string              `json:"bondUpstream"`
	BondCA                string              `json:"bondCA"`
	BondSNI               string              `json:"bondSNI"`
	BondPin               string              `json:"bondPin"`
	Nodes                 []VetroffNode       `json:"nodes"`
	AttemptsPerSecond     float64             `json:"attemptsPerSecond"`
	AttemptBurst          int                 `json:"attemptBurst"`
	AccessMaxRequests     int                 `json:"accessMaxRequests"`
	UserPolicy            VetroffUserPolicy   `json:"userPolicy"`
	UserPolicies          []VetroffUserPolicy `json:"userPolicies"`
}

func DefaultVetroffSettings() VetroffSettings {
	return VetroffSettings{
		Security: "tls", AutoTLS: true, AutoPin: true, Transport: "h2-connect", TLSBackend: "auto", BrowserProfile: "auto",
		EnableUDP: true, ProtocolPolicy: "builtin", MaxTunnels: 256, MaxConnections: 512,
		Balance: "failover", Pipeline: "auto", ConnectTimeout: "15s", AttemptTimeout: "5s",
		FallbackServers: []string{}, Nodes: []VetroffNode{},
		AttemptsPerSecond: 200, AttemptBurst: 400, AccessMaxRequests: 1024,
		UserPolicy:   VetroffUserPolicy{MaxRequests: 128, MaxTunnels: 32, RequestsPerSecond: 100, Burst: 200},
		UserPolicies: []VetroffUserPolicy{},
	}
}

func (v *VetroffSettings) UnmarshalJSON(data []byte) error {
	type plain VetroffSettings
	value := plain(DefaultVetroffSettings())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*v = VetroffSettings(value)
	return nil
}

func vetroffOptions(inst Instance) VetroffSettings {
	if inst.Settings.Vetroff != nil {
		return *inst.Settings.Vetroff
	}
	return DefaultVetroffSettings()
}

func vetroffOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(u.Host, " \x00\r\n\t") {
		return "", fmt.Errorf("VetroffProxy requires root HTTPS server URLs")
	}
	if u.Port() != "" {
		if ap, err := netip.ParseAddrPort(net.JoinHostPort("127.0.0.1", u.Port())); err != nil || ap.Port() == 0 {
			return "", fmt.Errorf("invalid VetroffProxy server port")
		}
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	port := 443
	if u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	u.Path = ""
	return u.String(), nil
}

func vetroffSNI(name string) bool {
	if name == "" || len(name) > 253 || net.ParseIP(name) != nil {
		return false
	}
	for _, label := range strings.Split(strings.ToLower(name), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

func vetroffServers(primary string, fallback []string) ([]string, error) {
	servers := make([]string, 0, len(fallback)+1)
	seen := map[string]bool{}
	for _, raw := range append([]string{primary}, fallback...) {
		normalized, err := vetroffOrigin(raw)
		if err != nil {
			return nil, err
		}
		if seen[normalized] {
			return nil, fmt.Errorf("duplicate VetroffProxy server")
		}
		seen[normalized] = true
		servers = append(servers, raw)
	}
	return servers, nil
}

func vetroffPin(pin string) bool {
	if pin == "" {
		return true
	}
	if !strings.HasPrefix(pin, "sha256/") {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(pin, "sha256/"))
	return err == nil && len(raw) == 32 && "sha256/"+base64.StdEncoding.EncodeToString(raw) == pin
}

func vetroffQUICTransport(transport string) bool {
	return transport == "h3-connect" || transport == "h3-post" || transport == "vat"
}

// Keep automatic QUIC links portable. A user can explicitly target a client
// with NSS and Neqo, independently of the server's own client capabilities.
func vetroffBrowserProfile(name, transport, backend string) (string, error) {
	tcp := transport == "" || transport == "h2-connect" || transport == "h2-post" || strings.HasPrefix(transport, "xhttp-")
	switch name {
	case "", "none":
		return "", nil
	case "auto":
		if tcp && backend != "go" {
			return "firefox-162", nil
		}
		return "", nil
	}
	if backend == "go" || (!tcp && !vetroffQUICTransport(transport)) {
		return "", fmt.Errorf("VetroffProxy Firefox requires H2, H3, VAT or XHTTP with auto or NSS TLS")
	}
	return vetroffFirefoxName(name)
}

func vetroffFirefoxName(name string) (string, error) {
	switch name {
	case "firefox-162.0.1", "firefox-162":
		return "firefox-162", nil
	case "firefox-158":
		return name, nil
	default:
		return "", fmt.Errorf("invalid VetroffProxy browser profile")
	}
}

func validateVetroffOptions(inst Instance) error {
	v := vetroffOptions(inst)
	if err := v.validate(true, v.HTTP3, v.Security == "reality"); err != nil {
		return err
	}
	if v.ProtocolPolicy != "builtin" && v.ProtocolPolicy != "strict" {
		return fmt.Errorf("invalid VetroffProxy protocol policy")
	}
	if err := validateVetroffExtensions(v.AdaptivePadding, v.AdaptiveFragmentation, v.TrafficShaping, v.TimingJitter, v.ProbeKey, v.ProtocolPolicy); err != nil {
		return err
	}
	switch v.Transport {
	case "vat":
		if !v.HTTP3 || !v.Bond || v.Padding || v.AdaptivePadding || (!v.BondHub && v.BondUpstream == "") || (v.H3Listen != "" && v.H3Listen != inst.Bind()) {
			return fmt.Errorf("VAT requires a Bond hub or relay and HTTP/3 on the TCP listener address and port")
		}
	case "h2-connect", "h2-post", "wss", "h3-post", "h3-connect", "xhttp-stream-one", "xhttp-stream-up", "xhttp-packet-up":
	default:
		return fmt.Errorf("invalid VetroffProxy transport")
	}
	if v.TLSBackend != "auto" && v.TLSBackend != "go" && v.TLSBackend != "nss" {
		return fmt.Errorf("invalid VetroffProxy TLS backend")
	}
	h3 := strings.HasPrefix(v.Transport, "h3-")
	if (h3 || v.Transport == "vat") && (!v.HTTP3 || v.TLSBackend == "nss") {
		return fmt.Errorf("HTTP/3 and VAT require their listener and auto/Go TLS")
	}
	if v.H3Fallback != "" && (!h3 || (v.H3Fallback != "h2" && v.H3Fallback != "none")) {
		return fmt.Errorf("invalid VetroffProxy HTTP/3 fallback")
	}
	if v.H3Fallback == "h2" && v.H3Listen != "" && v.H3Listen != inst.Bind() {
		return fmt.Errorf("HTTP/2 recovery requires a shared TCP and UDP listener")
	}
	if v.Bond && !v.BondHub && v.BondUpstream == "" {
		return fmt.Errorf("VetroffProxy Bond needs a hub or an upstream relay")
	}
	if v.BondUpstream == "" && (v.BondCA != "" || v.BondSNI != "" || v.BondPin != "") {
		return fmt.Errorf("VetroffProxy relay trust settings require an upstream")
	}
	if _, err := vetroffBrowserProfile(v.BrowserProfile, v.Transport, v.TLSBackend); err != nil {
		return err
	}
	if v.H3Listen != "" {
		host, port, err := net.SplitHostPort(v.H3Listen)
		if err != nil || net.ParseIP(host) == nil {
			return fmt.Errorf("invalid HTTP/3 listen IP:port")
		}
		if ap, err := netip.ParseAddrPort(net.JoinHostPort(host, port)); err != nil || ap.Port() == 0 {
			return fmt.Errorf("invalid HTTP/3 port")
		}
	}
	if v.MaxTunnels < 1 || v.MaxTunnels > 65536 || v.MaxConnections < 1 || v.MaxConnections > 65536 {
		return fmt.Errorf("VetroffProxy connection limits must be 1..65536")
	}
	for _, path := range []string{v.WebRoot, v.BondCA} {
		if path != "" && !filepath.IsAbs(path) {
			return fmt.Errorf("VetroffProxy file paths must be absolute")
		}
	}
	if err := validateVetroffXHTTP(v.XHTTPPath, v.XHTTPHost); err != nil {
		return err
	}
	if !vetroffPin(v.Pin) || !vetroffPin(v.BondPin) {
		return fmt.Errorf("invalid VetroffProxy SPKI pin")
	}
	if v.BondSNI != "" && !vetroffSNI(v.BondSNI) {
		return fmt.Errorf("invalid Bond SNI")
	}
	for _, row := range []struct {
		value string
		max   time.Duration
	}{{v.ConnectTimeout, 2 * time.Minute}, {v.AttemptTimeout, 30 * time.Second}} {
		d, err := time.ParseDuration(row.value)
		if err != nil || d <= 0 || d > row.max {
			return fmt.Errorf("invalid VetroffProxy timeout")
		}
		if v.Bond && row.value == v.AttemptTimeout && d < 100*time.Millisecond {
			return fmt.Errorf("Bond attempt timeout must be at least 100ms")
		}
	}
	if v.Balance != "failover" && v.Balance != "round-robin" && v.Balance != "least-active" && v.Balance != "adaptive" {
		return fmt.Errorf("invalid VetroffProxy balance mode")
	}
	if v.Pipeline != "auto" && v.Pipeline != "4" && v.Pipeline != "8" {
		return fmt.Errorf("invalid VetroffProxy pipeline")
	}
	if len(v.FallbackServers) > 7 || len(v.Nodes) > 8 {
		return fmt.Errorf("VetroffProxy supports up to eight servers")
	}
	if v.Discover && (!v.Bond || !v.BondHub || len(v.FallbackServers) > 0) || v.Bond && (v.Balance == "adaptive" || v.Transport != "vat" && !v.Discover && len(v.FallbackServers) == 0) {
		return fmt.Errorf("invalid VetroffProxy Bond/discovery combination")
	}
	if v.BondHub && v.BondUpstream != "" || v.ProtocolPolicy == "strict" && (v.BondHub || v.BondUpstream != "" || v.Bond || v.Discover) {
		return fmt.Errorf("strict policy and Bond/discovery cannot be combined")
	}
	primary := vetroffPrimaryServer(inst)
	if _, err := vetroffServers(primary, v.FallbackServers); err != nil {
		return err
	}
	if v.BondUpstream != "" {
		if _, err := vetroffOrigin(v.BondUpstream); err != nil {
			return err
		}
	}
	active := 0
	seen := map[string]bool{}
	for _, n := range v.Nodes {
		origin, err := vetroffOrigin(n.URL)
		if err != nil {
			return err
		}
		if seen[strings.ToLower(origin)] || n.Weight < 1 || n.Weight > 100 || !vetroffPin(n.Pin) || n.SNI != "" && !vetroffSNI(n.SNI) {
			return fmt.Errorf("invalid VetroffProxy cluster node")
		}
		seen[strings.ToLower(origin)] = true
		if !n.Disabled {
			active++
		}
	}
	if len(v.Nodes) > 0 && (!v.BondHub || active == 0) {
		return fmt.Errorf("cluster nodes require a hub and at least one active node")
	}
	if v.EgressProxy == "" {
		if v.EgressDNS != "" {
			return fmt.Errorf("egress DNS requires a SOCKS5 proxy")
		}
	} else {
		u, err := url.Parse(v.EgressProxy)
		if err != nil || u.Scheme != "socks5" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("invalid SOCKS5 egress")
		}
		if ap, err := netip.ParseAddrPort(u.Host); err != nil || ap.Port() == 0 || ap.Addr().IsUnspecified() || ap.Addr().IsMulticast() || ap.Addr().Zone() != "" {
			return fmt.Errorf("SOCKS5 egress requires a numeric IP:port")
		}
		if u.User != nil {
			password, ok := u.User.Password()
			if !ok || u.User.Username() == "" || len(u.User.Username()) > 255 || password == "" || len(password) > 255 {
				return fmt.Errorf("invalid SOCKS5 credentials")
			}
		}
		if v.EgressDNS != "" {
			if ap, err := netip.ParseAddrPort(v.EgressDNS); err != nil || ap.Port() == 0 || ap.Addr().IsUnspecified() || ap.Addr().IsMulticast() || ap.Addr().Zone() != "" {
				return fmt.Errorf("egress DNS requires a numeric IP:port")
			}
		}
	}
	if v.AttemptsPerSecond < 0.1 || v.AttemptsPerSecond > 10000 || v.AttemptBurst < 1 || v.AttemptBurst > 20000 || v.AccessMaxRequests < 1 || v.AccessMaxRequests > 65536 {
		return fmt.Errorf("invalid VetroffProxy access limits")
	}
	clients := map[string]bool{}
	for _, c := range inst.Settings.Clients {
		clients[c.Email] = true
	}
	overrides := map[string]bool{}
	for i, p := range append([]VetroffUserPolicy{v.UserPolicy}, v.UserPolicies...) {
		if p.UDPPacketsPerSecond < 0 || p.UDPPacketsPerSecond > 1000000 || p.MaxRequests < 1 || p.MaxRequests > 4096 || p.MaxTunnels < 1 || p.MaxTunnels > 4096 || p.RequestsPerSecond < 0.1 || p.RequestsPerSecond > 10000 || p.Burst < 1 || p.Burst > 20000 || p.QuotaBytes < 0 || p.QuotaBytes > 1<<60 || v.BondUpstream != "" && p.QuotaBytes > 0 {
			return fmt.Errorf("invalid VetroffProxy user access policy")
		}
		if i > 0 {
			if !clients[p.Email] || overrides[p.Email] {
				return fmt.Errorf("user policy must name one unique inbound client")
			}
			overrides[p.Email] = true
		}
	}
	return nil
}

func validateVetroffXHTTP(path, host string) error {
	if path != "" {
		route := strings.TrimSuffix(path, "/")
		if len(route) >= 256 || !strings.HasPrefix(route, "/") {
			return fmt.Errorf("invalid XHTTP path")
		}
		for _, part := range strings.Split(route[1:], "/") {
			if part == "" || part == "." || part == ".." {
				return fmt.Errorf("invalid XHTTP path")
			}
			for _, c := range part {
				if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune("-_.~", c) {
					return fmt.Errorf("invalid XHTTP path")
				}
			}
		}
	}
	if host != "" {
		if len(host) > 259 || strings.HasSuffix(host, ":") || strings.ContainsAny(host, " \r\n\t\\%") {
			return fmt.Errorf("invalid XHTTP Host")
		}
		u, err := url.Parse("https://" + host)
		if err != nil || u.Host != host || u.ForceQuery {
			return fmt.Errorf("invalid XHTTP Host")
		}
		name := u.Hostname()
		if net.ParseIP(name) == nil && (strings.HasPrefix(host, "[") || !vetroffSNI(name)) ||
			strings.Contains(name, ":") && !strings.HasPrefix(host, "[") {
			return fmt.Errorf("invalid XHTTP Host")
		}
		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
				return fmt.Errorf("invalid XHTTP Host port")
			}
		}
	}
	return nil
}

func validateVetroffExtensions(adaptive, fragmentation, shaping bool, timing, probeKey, policy string) error {
	if !adaptive && (fragmentation || shaping || timing != "") {
		return fmt.Errorf("VetroffProxy fragmentation, shaping and timing jitter require adaptive padding")
	}
	if timing != "" {
		delay, err := time.ParseDuration(timing)
		if err != nil || delay <= 0 || delay > 5*time.Millisecond {
			return fmt.Errorf("VetroffProxy timing jitter must be positive and at most 5ms")
		}
	}
	if probeKey != "" {
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(probeKey)
		if policy != "strict" || len(probeKey) != 43 || err != nil || len(decoded) != 32 {
			return fmt.Errorf("VetroffProxy probe key requires strict policy and 32 bytes encoded as unpadded base64url")
		}
	}
	return nil
}

func addVetroffExtensions(config map[string]any, v VetroffSettings) {
	if v.AdaptivePadding {
		config["adaptive_padding"] = true
	}
	if v.AdaptiveFragmentation {
		config["adaptive_fragmentation"] = true
	}
	if v.TrafficShaping {
		config["traffic_shaping"] = true
	}
	if v.TimingJitter != "" {
		config["timing_jitter"] = v.TimingJitter
	}
	if v.ProbeKey != "" {
		config["probe_key"] = v.ProbeKey
	}
}

// Discovery must advertise the same listener as the exported client profile.
func vetroffPrimaryServer(inst Instance) string {
	v := vetroffOptions(inst)
	if v.PublicServer != "" {
		return v.PublicServer
	}
	port := strconv.Itoa(inst.Port)
	if strings.HasPrefix(v.Transport, "h3-") && v.H3Listen != "" {
		_, port, _ = net.SplitHostPort(v.H3Listen)
	}
	return "https://" + net.JoinHostPort(inst.Settings.Hostname, port)
}
