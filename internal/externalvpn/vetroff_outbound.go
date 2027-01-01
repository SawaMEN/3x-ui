package externalvpn

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Local overrides must agree with the policy embedded in the link.
func vetroffQUICOptions(s OutboundSettings) []string {
	var args []string
	switch s.H3Fallback {
	case "none":
		args = append(args, "--h3-fallback", "none")
	case "h2":
		if !manualVetroffCC(s.TCPCongestion) && !manualVetroffCC(s.QUICCongestion) {
			args = append(args, "--engine", "builtin")
		}
		args = append(args, "--quic-backend", "quic-go", "--h3-fallback", "h2")
	}
	if s.QUICHandshakeTimeout != "" {
		args = append(args, "--quic-handshake-timeout", s.QUICHandshakeTimeout)
	}
	return args
}

func validateVetroffQUICOptions(s OutboundSettings, transport, tlsBackend string) error {
	if s.H3Fallback != "" && s.H3Fallback != "none" && s.H3Fallback != "h2" {
		return fmt.Errorf("invalid VetroffProxy HTTP/3 fallback option")
	}
	if s.H3Fallback == "" && s.QUICHandshakeTimeout == "" {
		return nil
	}
	if (transport != "h3-connect" && transport != "h3-post") || tlsBackend != "go" ||
		(s.BrowserProfile != "" && s.BrowserProfile != "none" && s.BrowserProfile != "auto") {
		return fmt.Errorf("VetroffProxy QUIC options require an HTTP/3 profile with explicit Go TLS and no browser profile")
	}
	if s.QUICHandshakeTimeout != "" {
		d, err := time.ParseDuration(s.QUICHandshakeTimeout)
		if err != nil || d < 100*time.Millisecond || d > 10*time.Second {
			return fmt.Errorf("VetroffProxy QUIC handshake timeout must be 100ms..10s")
		}
	}
	return nil
}

// The upstream CLI is the source of truth for full profile validation. This
// preflight rejects malformed/untrusted links without logging credentials or
// requiring a downloaded sidecar just to save an outbound configuration.
func validateVetroffOutbound(s OutboundSettings) error {
	const bad = "invalid VetroffProxy outbound connection link"
	if s.CACert != "" {
		if !filepath.IsAbs(s.CACert) {
			return fmt.Errorf("VetroffProxy CA path must be absolute")
		}
		data, err := readValidatedCACertFile(s.CACert)
		if err != nil || !x509.NewCertPool().AppendCertsFromPEM(data) {
			return fmt.Errorf("VetroffProxy CA file must contain trusted PEM certificates")
		}
	}
	if s.UDPStream && !s.EnableUDP {
		return fmt.Errorf("VetroffProxy UDP streaming requires enableUDP")
	}
	if len(s.Link) > 16<<10 || !strings.HasPrefix(s.Link, "vetroff://") {
		return fmt.Errorf("%s", bad)
	}
	encoded := strings.TrimPrefix(s.Link, "vetroff://")
	if encoded == "" || strings.ContainsAny(encoded, "/?# \t\r\n") {
		return fmt.Errorf("%s", bad)
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || !utf8.Valid(raw) {
		return fmt.Errorf("%s", bad)
	}
	seen := vetroffObjectFields(raw)
	if seen == nil {
		return fmt.Errorf("%s", bad)
	}
	var extra any
	var profile struct {
		Security       string `json:"security"`
		BrowserProfile string `json:"browser_profile"`
		Reality        *struct {
			ServerName string `json:"server_name"`
			PublicKey  string `json:"public_key"`
			ShortID    string `json:"short_id"`
		} `json:"reality"`
		Version               int      `json:"v"`
		Servers               []string `json:"servers"`
		Username              string   `json:"username"`
		Password              string   `json:"password"`
		Transport             string   `json:"transport"`
		TLSBackend            string   `json:"tls"`
		SNI                   string   `json:"sni"`
		Pin                   string   `json:"pin_sha256"`
		Encryption            string   `json:"encryption"`
		Balance               string   `json:"balance"`
		Bond                  bool     `json:"bond"`
		BondUDP               bool     `json:"bond_udp"`
		H3Fallback            string   `json:"h3_fallback"`
		Discover              bool     `json:"discover"`
		Pipeline              string   `json:"pipeline"`
		Padding               bool     `json:"padding"`
		AdaptivePadding       bool     `json:"adaptive_padding"`
		AdaptiveFragmentation bool     `json:"adaptive_fragmentation"`
		TrafficShaping        bool     `json:"traffic_shaping"`
		TimingJitter          string   `json:"timing_jitter"`
		ProbeKey              string   `json:"probe_key"`
		ConnectTimeout        string   `json:"connect_timeout"`
		AttemptTimeout        string   `json:"attempt_timeout"`
		ProtocolPolicy        *string  `json:"protocol_policy"`
		XHTTPPath             string   `json:"xhttp_path"`
		XHTTPHost             string   `json:"xhttp_host"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(&extra) != io.EOF {
		return fmt.Errorf("%s", bad)
	}
	policy := ""
	if seen["protocol_policy"] != nil {
		if profile.ProtocolPolicy == nil || (*profile.ProtocolPolicy != "builtin" && *profile.ProtocolPolicy != "strict") {
			return fmt.Errorf("%s", bad)
		}
		policy = *profile.ProtocolPolicy
	}
	if err := validateVetroffExtensions(profile.AdaptivePadding, profile.AdaptiveFragmentation, profile.TrafficShaping, profile.TimingJitter, profile.ProbeKey, policy); err != nil {
		return err
	}
	for _, name := range []string{"security", "browser_profile", "reality"} {
		if value, ok := seen[name]; ok && (profile.Version != 2 || bytes.Equal(value, []byte("null"))) {
			return fmt.Errorf("%s", bad)
		}
	}
	if profile.Version == 2 {
		switch profile.Security {
		case "tls":
			if profile.Reality != nil {
				return fmt.Errorf("%s", bad)
			}
		case "reality":
			// Links may only carry client identity fields. The installed
			// core must also verify native support before startup.
			r := profile.Reality
			if r == nil || vetroffObjectFields(seen["reality"]) == nil || profile.Discover ||
				profile.SNI != "" || profile.Pin != "" || profile.Transport == "wss" || profile.TLSBackend == "go" || s.CACert != "" ||
				!vetroffSNI(r.ServerName) || strings.ToLower(r.ServerName) != r.ServerName {
				return fmt.Errorf("%s", bad)
			}
			pub, err := base64.RawURLEncoding.Strict().DecodeString(r.PublicKey)
			id, hexErr := hex.DecodeString(r.ShortID)
			if err != nil || len(pub) != 32 || base64.RawURLEncoding.EncodeToString(pub) != r.PublicKey || hexErr != nil || len(id) != 8 || hex.EncodeToString(id) != r.ShortID {
				return fmt.Errorf("%s", bad)
			}
		default:
			return fmt.Errorf("%s", bad)
		}
	} else if profile.Version != 1 {
		return fmt.Errorf("%s", bad)
	}
	local, err := vetroffBrowserProfile(s.BrowserProfile, profile.Transport, profile.TLSBackend)
	if err != nil {
		return err
	}
	// The bundled Linux client lacks standalone Neqo. Only pass through
	// explicit QUIC profiles from links, subject to the core's check-config.
	if local != "" && vetroffQUICTransport(profile.Transport) {
		return fmt.Errorf("local Firefox overrides for HTTP/3 and VAT require a Neqo client")
	}
	if profile.BrowserProfile != "" {
		if profile.Transport == "wss" || profile.TLSBackend == "go" {
			return fmt.Errorf("%s", bad)
		}
		embedded, err := vetroffFirefoxName(profile.BrowserProfile)
		if err != nil {
			return err
		}
		if s.BrowserProfile != "auto" && local != "" && local != embedded {
			return fmt.Errorf("VetroffProxy browser profile conflicts with the connection link")
		}
	}
	if len(profile.Servers) == 0 || len(profile.Servers) > 8 ||
		len(profile.Username) == 0 || len(profile.Username) > 256 ||
		strings.ContainsRune(profile.Username, ':') ||
		strings.IndexFunc(profile.Username, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		len(profile.Password) == 0 || len(profile.Password) > 1024 {
		return fmt.Errorf("%s", bad)
	}
	if _, err := vetroffServers(profile.Servers[0], profile.Servers[1:]); err != nil {
		return fmt.Errorf("%s", bad)
	}
	if profile.BondUDP && !profile.Bond || bytes.Equal(seen["bond_udp"], []byte("null")) || bytes.Equal(seen["h3_fallback"], []byte("null")) {
		return fmt.Errorf("%s", bad)
	}
	if profile.H3Fallback != "" {
		if profile.H3Fallback != "none" && profile.H3Fallback != "h2" ||
			profile.H3Fallback == "h2" && profile.Transport != "vat" && !strings.HasPrefix(profile.Transport, "h3-") ||
			s.H3Fallback != "" && s.H3Fallback != profile.H3Fallback {
			return fmt.Errorf("invalid or conflicting VetroffProxy HTTP/3 recovery policy")
		}
	}
	switch profile.Transport {
	case "vat":
		if !profile.Bond || profile.BondUDP || profile.Padding || profile.AdaptivePadding ||
			(profile.TLSBackend == "nss" && profile.BrowserProfile == "") || profile.H3Fallback == "none" ||
			s.H3Fallback != "" || s.QUICHandshakeTimeout != "" || profile.Security == "reality" {
			return fmt.Errorf("%s", bad)
		}
	case "", "h2-connect", "h2-post", "h3-connect", "h3-post", "wss", "xhttp-stream-one", "xhttp-stream-up", "xhttp-packet-up":
	default:
		return fmt.Errorf("%s", bad)
	}
	switch profile.TLSBackend {
	case "", "auto", "go", "nss":
	default:
		return fmt.Errorf("%s", bad)
	}
	switch profile.Encryption {
	case "", "tls13":
	default:
		return fmt.Errorf("%s", bad)
	}
	switch profile.Balance {
	case "", "failover", "round-robin", "least-active", "adaptive":
	default:
		return fmt.Errorf("%s", bad)
	}
	switch profile.Pipeline {
	case "", "auto", "4", "8":
	default:
		return fmt.Errorf("%s", bad)
	}
	if (profile.Version == 1 && strings.HasPrefix(profile.Transport, "h3-") && profile.TLSBackend == "nss") ||
		(policy == "strict" && (profile.Bond || profile.Discover)) ||
		(profile.Discover && (!profile.Bond || len(profile.Servers) != 1)) ||
		(profile.Bond && (profile.Transport != "vat" && !profile.Discover && len(profile.Servers) < 2 || profile.Balance == "adaptive" || s.EnableUDP && !profile.BondUDP)) {
		return fmt.Errorf("%s", bad)
	}
	tcp := !strings.HasPrefix(profile.Transport, "h3-") || profile.H3Fallback == "h2" || s.H3Fallback == "h2"
	if err := s.VetroffCongestion.validate(tcp, vetroffQUICTransport(profile.Transport), profile.Security == "reality"); err != nil {
		return err
	}
	if err := validateVetroffQUICOptions(s, profile.Transport, profile.TLSBackend); err != nil {
		return err
	}
	if !vetroffPin(profile.Pin) || (profile.SNI != "" && !vetroffSNI(profile.SNI)) {
		return fmt.Errorf("%s", bad)
	}
	if profile.XHTTPHost != "" || profile.XHTTPPath != "" {
		if !strings.HasPrefix(profile.Transport, "xhttp-") || validateVetroffXHTTP(profile.XHTTPPath, profile.XHTTPHost) != nil {
			return fmt.Errorf("%s", bad)
		}
	}
	minAttempt := time.Nanosecond
	if profile.Bond {
		minAttempt = 100 * time.Millisecond
	}
	for _, item := range []struct {
		value    string
		min, max time.Duration
	}{
		{profile.ConnectTimeout, time.Nanosecond, 2 * time.Minute},
		{profile.AttemptTimeout, minAttempt, 30 * time.Second},
	} {
		if item.value == "" {
			continue
		}
		duration, err := time.ParseDuration(item.value)
		if err != nil || duration < item.min || duration > item.max {
			return fmt.Errorf("%s", bad)
		}
	}
	return nil
}

// Reject duplicate and mixed-case keys at both object levels before
// decoding into Go structs, where field matching is case-insensitive.
func vetroffObjectFields(data []byte) map[string]json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		token, err := d.Token()
		name, ok := token.(string)
		if err != nil || !ok || name != strings.ToLower(name) || fields[name] != nil {
			return nil
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil
		}
		fields[name] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return nil
	}
	return fields
}

func readValidatedCACertFile(path string) ([]byte, error) {
	if path == "" || strings.ContainsRune(path, 0) || !filepath.IsAbs(path) {
		return nil, fmt.Errorf("VetroffProxy CA path must be absolute")
	}
	for _, seg := range strings.Split(filepath.ToSlash(path), "/") {
		if seg == ".." {
			return nil, fmt.Errorf("VetroffProxy CA path must not contain traversal")
		}
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	resolved = filepath.Clean(resolved)
	if !filepath.IsAbs(resolved) {
		return nil, fmt.Errorf("VetroffProxy CA path must be absolute")
	}
	for _, blocked := range []string{"/proc/", "/sys/", "/dev/"} {
		if strings.HasPrefix(resolved, blocked) {
			return nil, fmt.Errorf("VetroffProxy CA path cannot point to system pseudo-filesystem")
		}
	}
	root, err := os.OpenRoot(filepath.Dir(resolved))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(filepath.Base(resolved))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const maxCertBytes int64 = 4 << 20
	if !info.Mode().IsRegular() || info.Size() > maxCertBytes {
		return nil, fmt.Errorf("VetroffProxy CA file must be a regular file smaller than 4 MiB")
	}
	return io.ReadAll(io.LimitReader(f, maxCertBytes))
}
