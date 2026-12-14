package externalvpn

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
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

// vetroffOutboundBinary prefers the compact distribution only for explicit Go
// TLS profiles. Keep auto and NSS profiles on the full distribution so upgrades
// do not silently change the TLS implementation used by existing connections.
func vetroffOutboundBinary(full string, s OutboundSettings) string {
	if s.BrowserProfile != "" && s.BrowserProfile != "none" {
		return full
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(s.Link, "vetroff://"))
	if err != nil {
		return full
	}
	var profile struct {
		TLSBackend string `json:"tls"`
	}
	if err := json.Unmarshal(raw, &profile); err != nil || profile.TLSBackend != "go" {
		return full
	}
	compact := filepath.Join(filepath.Dir(filepath.Dir(full)), "vetroff-go", "vetroff")
	if info, err := os.Stat(compact); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return compact
	}
	return full
}

// The new QUIC options are local to the client and are not part of the link.
func vetroffQUICOptions(s OutboundSettings) []string {
	var args []string
	if s.H3Fallback == "h2" {
		args = append(args, "--engine", "builtin", "--quic-backend", "quic-go", "--h3-fallback", "h2")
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
	if s.H3Fallback != "h2" && s.QUICHandshakeTimeout == "" {
		return nil
	}
	if (transport != "h3-connect" && transport != "h3-post") || tlsBackend != "go" ||
		(s.BrowserProfile != "" && s.BrowserProfile != "none") {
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
		data, err := os.ReadFile(s.CACert)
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
	// Duplicate JSON fields are rejected by the official profile parser,
	// including case variants. Do the same before any data reaches the CLI.
	fields := json.NewDecoder(bytes.NewReader(raw))
	start, err := fields.Token()
	if err != nil || start != json.Delim('{') {
		return fmt.Errorf("%s", bad)
	}
	seen := make(map[string]bool)
	for fields.More() {
		key, err := fields.Token()
		name, ok := key.(string)
		if err != nil || !ok || name != strings.ToLower(name) || seen[name] {
			return fmt.Errorf("%s", bad)
		}
		seen[name] = true
		var value json.RawMessage
		if fields.Decode(&value) != nil {
			return fmt.Errorf("%s", bad)
		}
	}
	end, err := fields.Token()
	if err != nil || end != json.Delim('}') {
		return fmt.Errorf("%s", bad)
	}
	var extra any
	if fields.Decode(&extra) != io.EOF {
		return fmt.Errorf("%s", bad)
	}
	var profile struct {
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
	if seen["protocol_policy"] {
		if profile.ProtocolPolicy == nil || (*profile.ProtocolPolicy != "builtin" && *profile.ProtocolPolicy != "strict") {
			return fmt.Errorf("%s", bad)
		}
		policy = *profile.ProtocolPolicy
	}
	if err := validateVetroffExtensions(profile.Padding, profile.AdaptivePadding, profile.AdaptiveFragmentation, profile.TrafficShaping, profile.TimingJitter, profile.ProbeKey, policy); err != nil {
		return err
	}
	switch s.BrowserProfile {
	case "", "none":
	case "firefox-158":
		if profile.TLSBackend == "go" || (profile.Transport != "" && profile.Transport != "h2-connect" && profile.Transport != "h2-post") {
			return fmt.Errorf("VetroffProxy Firefox 158 requires H2 CONNECT/POST and auto or NSS TLS")
		}
	default:
		return fmt.Errorf("invalid VetroffProxy browser profile")
	}
	if profile.Version != 1 || len(profile.Servers) == 0 || len(profile.Servers) > 8 ||
		len(profile.Username) == 0 || len(profile.Username) > 256 ||
		strings.ContainsRune(profile.Username, ':') ||
		strings.IndexFunc(profile.Username, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		len(profile.Password) == 0 || len(profile.Password) > 1024 {
		return fmt.Errorf("%s", bad)
	}
	if _, err := vetroffServers(profile.Servers[0], profile.Servers[1:]); err != nil {
		return fmt.Errorf("%s", bad)
	}
	switch profile.Transport {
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
	if (strings.HasPrefix(profile.Transport, "h3-") && profile.TLSBackend == "nss") ||
		(policy == "strict" && (profile.Bond || profile.Discover)) ||
		(profile.Discover && (!profile.Bond || len(profile.Servers) != 1)) ||
		(profile.Bond && (!profile.Discover && len(profile.Servers) < 2 || profile.Padding || profile.AdaptivePadding || profile.Balance == "adaptive" || s.EnableUDP)) {
		return fmt.Errorf("%s", bad)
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
