package externalvpn

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/config"
)

// The panel owns one identity per inbound. Reopening the form or changing
// SNI must not invalidate previously issued public keys.
func (v *VetroffSettings) PrepareReality(previous *VetroffSettings) error {
	v.AutoTLS, v.AutoPin, v.Pin = false, false, ""
	if v.RealityPrivateKey == "" && v.RealityShortID == "" {
		if previous != nil && previous.Security == "reality" {
			v.RealityPrivateKey, v.RealityShortID = previous.RealityPrivateKey, previous.RealityShortID
		} else {
			key, err := ecdh.X25519().GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			var id [8]byte
			if _, err := rand.Read(id[:]); err != nil {
				return err
			}
			v.RealityPrivateKey = base64.RawURLEncoding.EncodeToString(key.Bytes())
			v.RealityShortID = hex.EncodeToString(id[:])
		}
	}
	_, err := v.realityPublicKey()
	return err
}

func (v VetroffSettings) realityPublicKey() (string, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(v.RealityPrivateKey)
	if err != nil || len(raw) != 32 || base64.RawURLEncoding.EncodeToString(raw) != v.RealityPrivateKey || string(raw) == strings.Repeat("\x00", 32) {
		return "", fmt.Errorf("invalid VetroffProxy REALITY private key")
	}
	id, err := hex.DecodeString(v.RealityShortID)
	if err != nil || len(id) != 8 || hex.EncodeToString(id) != v.RealityShortID {
		return "", fmt.Errorf("invalid VetroffProxy REALITY short ID")
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

func validateVetroffReality(s Settings) error {
	v := s.Vetroff
	if !vetroffSNI(s.Hostname) || strings.ToLower(s.Hostname) != s.Hostname {
		return fmt.Errorf("VetroffProxy REALITY requires a DNS name for SNI")
	}
	if v.AutoTLS || v.AutoPin || v.Pin != "" || s.Certificate != "" || s.PrivateKey != "" || v.WebRoot != "" {
		return fmt.Errorf("VetroffProxy REALITY does not use a TLS certificate, pin or web root")
	}
	if v.Transport == "wss" || v.TLSBackend == "go" || v.Discover {
		return fmt.Errorf("VetroffProxy REALITY requires H2, H3, VAT or XHTTP with Auto/NSS and no discovery")
	}
	// The native REALITY server only accepts CLI flags. Never put SOCKS
	// credentials on the process command line.
	if proxy, err := url.Parse(v.EgressProxy); err != nil || proxy.User != nil {
		return fmt.Errorf("VetroffProxy REALITY requires an egress proxy without credentials")
	}
	_, err := v.realityPublicKey()
	return err
}

func vetroffRealityBinary() string {
	path, _ := filepath.Abs(filepath.Join(config.GetBinFolderPath(), "vetroff-reality", "vetroff"))
	return path
}

// Server --config requires PKI. REALITY has a separate owner-only file
// and uses the same users, quotas, state and listener options as TLS.
func vetroffRealityArgs(folder, hostname string, v VetroffSettings, conf map[string]any) ([]string, error) {
	path := filepath.Join(folder, "vetroff-reality.json")
	raw, err := json.Marshal(map[string]any{
		"version": 1, "server_name": hostname, "private_key": v.RealityPrivateKey,
		"short_ids": []string{v.RealityShortID},
	})
	if err != nil {
		return nil, err
	}
	if err := writePrivate(path, raw); err != nil {
		return nil, err
	}
	args := []string{"server", "--reality-config", path}
	for _, name := range []string{
		"listen", "users_file", "users_state", "max_tunnels", "max_connections", "protocol_policy",
		"tcp_congestion", "quic_congestion", "h3_listen", "enable_udp", "allow_private", "xhttp_path", "xhttp_host", "egress_proxy", "egress_dns",
		"padding", "adaptive_padding", "adaptive_fragmentation", "traffic_shaping", "timing_jitter",
		"bond_hub", "cluster_file", "bond_upstream", "bond_ca", "bond_sni", "bond_pin_sha256",
	} {
		flag := "--" + strings.ReplaceAll(name, "_", "-")
		if name == "bond_ca" {
			flag = "--bond-ca-cert"
		}
		switch value := conf[name].(type) {
		case bool:
			if value {
				args = append(args, flag)
			}
		case string:
			args = append(args, flag, value)
		case int:
			args = append(args, flag, strconv.Itoa(value))
		}
	}
	return args, nil
}

func checkVetroffFeatures(parent context.Context, binary string, v VetroffSettings) error {
	features, err := readVetroffFeatures(parent, binary)
	if err != nil {
		return err
	}
	return requireVetroffFeatures(v, features)
}

func readVetroffFeatures(parent context.Context, binary string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version", "--json")
	cmd.Env, cmd.Dir = vetroffEnvironment(), filepath.Dir(binary)
	output, err := cmd.Output()
	var version struct {
		Features map[string]string `json:"feature_stability"`
	}
	if err != nil || json.Unmarshal(output, &version) != nil {
		return nil, fmt.Errorf("cannot read VetroffProxy capabilities")
	}
	return version.Features, nil
}

func (v VetroffSettings) hasUDPRateLimit() bool {
	if v.UserPolicy.UDPPacketsPerSecond > 0 {
		return true
	}
	for _, p := range v.UserPolicies {
		if p.UDPPacketsPerSecond > 0 {
			return true
		}
	}
	return false
}

func requireVetroffUDPFeatures(vat, rate bool, features map[string]string) error {
	if rate && features["udp-user-rate"] == "" {
		return fmt.Errorf("update VetroffProxy on this node to enable per-user UDP rate limits")
	}
	if vat && features["vat-udp"] == "" {
		return fmt.Errorf("update VetroffProxy on this node to enable VAT UDP")
	}
	return nil
}

func requireVetroffFeatures(v VetroffSettings, features map[string]string) error {
	if err := requireVetroffUDPFeatures(v.Transport == "vat" && v.EnableUDP, v.hasUDPRateLimit(), features); err != nil {
		return err
	}
	if v.Security != "reality" {
		return nil
	}
	if v.Transport == "vat" && features["vat-reality"] == "" {
		return fmt.Errorf("update VetroffProxy on this node to enable VAT REALITY")
	}
	if features["nss-reality"] == "" {
		return fmt.Errorf("VetroffProxy REALITY requires the NSS REALITY bundle on the selected node (bin/vetroff-reality)")
	}
	if v.HTTP3 && features["neqo-reality-quic-v1"] == "" {
		return fmt.Errorf("VetroffProxy REALITY HTTP/3 requires Neqo REALITY QUIC v1 on the selected node")
	}
	return nil
}
