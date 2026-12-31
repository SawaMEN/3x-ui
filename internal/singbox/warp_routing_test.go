package singbox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Exercise the packaged router with real TLS and two distinguishable exits.
// A local CONNECT-IP tunnel stands in for Cloudflare, so CI does not register
// a device, contact Google or rely on the runner's public IP or DNS.
func testGeminiHTTPSRouting(t *testing.T, binary string) {
	data, err := os.ReadFile("../web/service/warp_gemini.json")
	if err != nil {
		t.Fatal(err)
	}
	var preset struct{ Original, Additional []string }
	if err := json.Unmarshal(data, &preset); err != nil {
		t.Fatal(err)
	}
	sites := append(preset.Original, preset.Additional...)
	want := map[string]string{
		"gemini.google.com": "warp-sites", "aistudio.google.com": "warp-sites",
		"geminiweb-pa.clients6.google.com": "warp-sites", "generativelanguage.googleapis.com": "warp-sites",
		"assets.gemini.google.com": "warp-sites", "notgemini.google.com": "direct",
		"accounts.google.com": "direct", "www.google.com": "direct", "gemini.google.com.example.org": "direct",
	}
	for _, site := range sites {
		if _, ok := want[site]; !ok {
			want[site] = "warp-sites"
		}
	}
	var names []string
	for site := range want {
		names = append(names, site)
	}
	cert, key := masqueTestCertificate(t, names...)
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(pair.Leaf)
	target := func(exit string) int {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Exit", exit)
			w.WriteHeader(http.StatusNoContent)
		}))
		s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
		s.StartTLS()
		t.Cleanup(s.Close)
		return s.Listener.Addr().(*net.TCPAddr).Port
	}
	// Both routes see the same destination IP and port. Only the TLS SNI
	// can distinguish them. Rewrite the destination after the route matches.
	tunnelPort := target("warp-sites")
	route, err := normalizeRouteForRuntime(map[string]any{
		"final": "direct",
		"rules": []any{
			map[string]any{"action": "sniff", "port": []int{80, 443}, "sniffer": []string{"http", "tls", "quic"}, "comment": "panel-basic:warp-sniff"},
			map[string]any{
				"action": "route", "domain_suffix": sites, "outbound": "warp-sites", "comment": "panel-basic:warp-sites",
				"override_address": "172.31.255.1", "override_port": tunnelPort,
			},
			map[string]any{"action": "route", "inbound": "mobile", "outbound": "direct", "override_address": "127.0.0.1", "override_port": target("direct")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	port := masqueFreePort(t)
	const path = "/tunnel{?target,ipproto}"
	server, err := TranslateMASQUEEndpoint(map[string]any{
		"tag": "server", "listen": "127.0.0.1", "port": port, "settings": map[string]any{
			"version": []int{2}, "address": []string{"172.31.255.1/24"}, "path": path,
			"tls":     map[string]any{"certificatePath": cert, "keyPath": key},
			"clients": []any{map[string]any{"email": "alice", "password": "test", "enable": true}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	direct := []any{map[string]any{"type": "direct", "tag": "direct"}}
	serverLog := startMASQUETestProcess(t, binary, "server", map[string]any{
		"endpoints": []any{server}, "outbounds": direct, "route": map[string]any{"final": "direct"},
	})
	waitForGeminiListener(t, port, serverLog)
	relay := masqueFreePort(t)
	apiPort := masqueFreePort(t)
	for apiPort == relay {
		apiPort = masqueFreePort(t)
	}
	clientLog := startMASQUETestProcess(t, binary, "client", map[string]any{
		"certificate": map[string]any{"certificate_path": cert},
		"experimental": map[string]any{"clash_api": map[string]any{
			"external_controller": fmt.Sprintf("127.0.0.1:%d", apiPort), "secret": "test-secret",
		}},
		"endpoints": []any{map[string]any{
			"type": "masque-client", "tag": "warp-sites", "server": "127.0.0.1", "server_port": port,
			"path": path, "version": 2, "disable_version_fallback": true, "username": "alice", "password": "test",
			"tls": map[string]any{"enabled": true, "server_name": "localhost", "certificate_path": cert},
		}},
		"inbounds": []any{map[string]any{
			"type": "direct", "tag": "mobile", "listen": "127.0.0.1", "listen_port": relay,
			"override_address": "192.0.2.1", "override_port": 443,
		}},
		"outbounds": direct, "route": route,
	})
	address := waitForGeminiListener(t, relay, clientLog)
	client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		},
	}}
	for host, exit := range want {
		t.Run(host, func(t *testing.T) {
			resp, err := client.Get("https://" + host + "/generate_204")
			if err != nil {
				serverOutput, _ := os.ReadFile(serverLog)
				clientOutput, _ := os.ReadFile(clientLog)
				t.Fatalf("%v\nserver: %s\nclient: %s", err, serverOutput, clientOutput)
			}
			resp.Body.Close()
			if got := resp.Header.Get("X-Exit"); got != exit {
				t.Fatalf("routed via %q, want %q", got, exit)
			}
		})
	}
	// The panel's manual HTTPS check selects an endpoint directly by tag.
	t.Run("endpoint-probe", func(t *testing.T) {
		api := waitForGeminiListener(t, apiPort, clientLog)
		probe := &ClashStatsClient{client: newClashHTTPClient(), baseURL: "http://" + api, secret: "test-secret"}
		url := fmt.Sprintf("https://172.31.255.1:%d/generate_204", tunnelPort)
		result, err := probe.ProxyDelay(t.Context(), "warp-sites", url, 5*time.Second)
		if err != nil || result.Delay <= 0 {
			output, _ := os.ReadFile(clientLog)
			t.Fatalf("endpoint HTTPS probe: %v, %v\n%s", result, err, output)
		}
	})
}

func waitForGeminiListener(t *testing.T, port int, log string) string {
	t.Helper()
	address := fmt.Sprintf("127.0.0.1:%d", port)
	for deadline := time.Now().Add(10 * time.Second); ; {
		conn, err := net.DialTimeout("tcp", address, 150*time.Millisecond)
		if err == nil {
			conn.Close()
			return address
		}
		output, _ := os.ReadFile(log)
		if os.Getenv("GITHUB_ACTIONS") != "true" && strings.Contains(string(output), "create netlink socket: operation not permitted") {
			t.Skip("the local runtime does not allow the network monitor")
		}
		if time.Now().After(deadline) || strings.Contains(string(output), "FATAL") {
			t.Fatalf("listener %s: %v\n%s", address, err, output)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
