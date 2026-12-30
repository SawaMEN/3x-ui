package singbox

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestMASQUEBinaryConfig(t *testing.T) {
	binary := os.Getenv("SINGBOX_TEST_BINARY")
	if binary == "" {
		t.Skip("set SINGBOX_TEST_BINARY for native MASQUE config checks")
	}
	certPath, keyPath := masqueTestCertificate(t)
	dir := t.TempDir()
	for _, version := range []int{1, 2, 3} {
		endpoint, err := TranslateMASQUEEndpoint(map[string]any{"protocol": "masque", "tag": "masque", "listen": "127.0.0.1", "port": 18443, "settings": map[string]any{"version": []int{version}, "advanced": map[string]any{"udp_timeout": "5m", "initial_packet_size": 1200, "disable_path_mtu_discovery": true, "stream_receive_window": 1048576, "connection_receive_window": "64 MB", "keep_alive_period": "30s"}, "tls": map[string]any{"certificatePath": certPath, "keyPath": keyPath}, "clients": []any{map[string]any{"email": "alice", "password": "secret", "enable": true}}}})
		if err != nil {
			t.Fatal(err)
		}
		configs := map[string]any{
			"server": map[string]any{"endpoints": []any{endpoint}, "outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}}, "route": map[string]any{"final": "direct"}},
			"client": map[string]any{"endpoints": []any{map[string]any{"type": "masque-client", "tag": "proxy", "server": "127.0.0.1", "server_port": 18443, "version": version, "username": "alice", "password": "secret", "tls": map[string]any{"enabled": true, "server_name": "localhost", "certificate_path": certPath}}}, "route": map[string]any{"final": "proxy"}},
		}
		for name, cfg := range configs {
			data, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, name+".json")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "check", "-c", path)
			cmd.Dir = filepath.Dir(binary)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("HTTP/%d %s check: %v: %s", version, name, err, output)
			}
		}
	}
}

func masqueTestCertificate(t *testing.T, names ...string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames:    append([]string{"localhost"}, names...),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("172.31.255.1")},
		NotBefore:   time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func TestWARPMASQUEBinaryConfig(t *testing.T) {
	binary := os.Getenv("SINGBOX_TEST_BINARY")
	if binary == "" {
		t.Skip("set SINGBOX_TEST_BINARY for WARP MASQUE config checks")
	}
	for _, http2 := range []bool{false, true} {
		data, err := json.Marshal(map[string]any{"outbounds": []any{map[string]any{"type": "masque", "tag": "warp-masque", "use_http2": http2, "use_ipv6": false, "profile": map[string]any{"recreate": false}}}, "experimental": map[string]any{"cache_file": map[string]any{"enabled": true, "store_masque_config": true}}})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "warp.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "check", "-c", path)
		cmd.Dir = filepath.Dir(binary)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("WARP HTTP/2=%v check: %v: %s", http2, err, output)
		}
	}
}

// TestVetrOFFWARPEndpointBinaryConfig verifies the new registration schema.
// It does not replace the legacy test or attempt live device enrollment.
func TestVetrOFFWARPEndpointBinaryConfig(t *testing.T) {
	binary := os.Getenv("VETROFF_TEST_BINARY")
	if binary == "" {
		t.Skip("set VETROFF_TEST_BINARY to test WARP endpoint configuration")
	}
	for _, scenario := range []string{"auto", "h2", "h3", "selected-sites"} {
		t.Run(scenario, func(t *testing.T) {
			version := scenario
			if scenario == "selected-sites" {
				version = "auto"
			}
			cfg := map[string]any{
				"endpoints": []any{map[string]any{
					"type": "warp", "tag": "warp-masque", "mode": "masque",
					"profile": map[string]any{"recreate": false},
					"masque":  map[string]any{"enabled": true, "vhttp": version, "use_ipv6": false},
				}},
				"route": map[string]any{"final": "warp-masque"},
				"experimental": map[string]any{"cache_file": map[string]any{
					"enabled": true, "store_warp_config": true,
				}},
			}
			if scenario == "selected-sites" {
				route, err := normalizeRouteForRuntime(map[string]any{
					"final": "direct",
					"rules": []any{
						map[string]any{"comment": "panel-basic:warp-sniff", "enabled": true, "action": "sniff", "port": []int{80, 443}},
						map[string]any{"comment": "panel-basic:warp-sites", "enabled": true, "action": "route", "outbound": "warp-masque", "domain_suffix": []string{"gemini.google.com", "aistudio.google.com", "example.org"}},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				cfg["route"] = route
				cfg["outbounds"] = []any{map[string]any{"type": "direct", "tag": "direct"}}
			}
			data, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "warp.json")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "check", "-c", path)
			cmd.Dir = filepath.Dir(binary)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("WARP endpoint %s: %v: %s", version, err, output)
			}
		})
	}
	t.Run("gemini-https", func(t *testing.T) { testGeminiHTTPSRouting(t, binary) })
}
