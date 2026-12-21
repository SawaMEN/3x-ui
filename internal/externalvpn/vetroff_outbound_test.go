package externalvpn

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func vetroffOutboundTestLink(raw string) string {
	return "vetroff://" + base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func TestVetroffQUICClientOptions(t *testing.T) {
	const profile = `{"v":1,"servers":["https://vpn.example.com"],"username":"alice","password":"test-password","transport":"h3-connect","tls":"go"}`
	settings := OutboundSettings{Link: vetroffOutboundTestLink(profile)}
	if err := validateVetroffOutbound(settings); err != nil {
		t.Fatal(err)
	}
	if len(vetroffQUICOptions(settings)) != 0 {
		t.Fatal("legacy profile gained new CLI arguments")
	}
	settings.H3Fallback = "h2"
	settings.QUICHandshakeTimeout = "2s"
	if err := validateVetroffOutbound(settings); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(vetroffQUICOptions(settings), " "); got != "--engine builtin --quic-backend quic-go --h3-fallback h2 --quic-handshake-timeout 2s" {
		t.Fatalf("unexpected QUIC args: %q", got)
	}
	for _, timeout := range []string{"100ms", "10s"} {
		s := settings
		s.QUICHandshakeTimeout = timeout
		if err := validateVetroffOutbound(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, timeout := range []string{"0s", "99ms", "11s", "invalid"} {
		s := settings
		s.QUICHandshakeTimeout = timeout
		if err := validateVetroffOutbound(s); err == nil {
			t.Fatalf("accepted timeout %q", timeout)
		}
	}
	for _, link := range []string{
		strings.Replace(profile, "h3-connect", "h2-connect", 1),
		strings.Replace(profile, `"tls":"go"`, `"tls":"auto"`, 1),
	} {
		s := settings
		s.Link = vetroffOutboundTestLink(link)
		if err := validateVetroffOutbound(s); err == nil {
			t.Fatal("accepted incompatible QUIC options")
		}
	}
	settings.H3Fallback = "invalid"
	if err := validateVetroffOutbound(settings); err == nil {
		t.Fatal("accepted unknown fallback")
	}
}

func TestVetroff011OutboundValidation(t *testing.T) {
	const link = `{"v":1,"servers":["https://a.example"],"username":"alice","password":"test-password","transport":"h2-post","protocol_policy":"strict","adaptive_padding":true,"adaptive_fragmentation":true,"traffic_shaping":true,"timing_jitter":"2ms","probe_key":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE"}`
	settings := OutboundSettings{Link: vetroffOutboundTestLink(link), BrowserProfile: "firefox-158"}
	if err := validateVetroffOutbound(settings); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, old, replacement string }{
		{"initial and adaptive padding", `"adaptive_padding":true`, `"adaptive_padding":true,"padding":true`},
		{"fragmentation without padding", `"adaptive_padding":true`, `"adaptive_padding":false`},
		{"zero jitter", `"2ms"`, `"0s"`},
		{"excessive jitter", `"2ms"`, `"6ms"`},
		{"probe key with builtin policy", `"strict"`, `"builtin"`},
		{"invalid probe key", `AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE`, `invalid`},
		{"Firefox with HTTP/3", `"h2-post"`, `"h3-post"`},
		{"Firefox with Go TLS", `"h2-post"`, `"h2-post","tls":"go"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalid := settings
			invalid.Link = vetroffOutboundTestLink(strings.Replace(link, test.old, test.replacement, 1))
			if err := validateVetroffOutbound(invalid); err == nil {
				t.Fatal("invalid profile was accepted")
			}
		})
	}
}

func vetroffOutboundTestConfig(link string, enableUDP bool) map[string]any {
	return map[string]any{
		"tag":      "vetroff-out",
		"protocol": "vetroff",
		"settings": map[string]any{"link": link, "enableUDP": enableUDP, "udpStream": enableUDP},
	}
}

func TestVetroffManagedOutboundProfileValidation(t *testing.T) {
	valid := `{"v":1,"servers":["https://vpn.example.com:443"],"username":"alice","password":"a-unique-secret","transport":"h2-connect"}`
	link := vetroffOutboundTestLink(valid)
	if err := ValidateAdditionalOutbound(vetroffOutboundTestConfig(link, true)); err != nil {
		t.Fatalf("valid Vetroff profile rejected: %v", err)
	}
	testCases := map[string]string{
		"bad scheme":           "https://vpn.example.com",
		"bad version":          vetroffOutboundTestLink(strings.Replace(valid, `"v":1`, `"v":2`, 1)),
		"plaintext server":     vetroffOutboundTestLink(strings.Replace(valid, "https://", "http://", 1)),
		"duplicate field":      vetroffOutboundTestLink(strings.Replace(valid, `"v":1`, `"v":1,"v":1`, 1)),
		"unknown field":        vetroffOutboundTestLink(strings.Replace(valid, `"v":1`, `"v":1,"skip_tls_verify":true`, 1)),
		"no password":          vetroffOutboundTestLink(strings.Replace(valid, `"password":"a-unique-secret"`, `"password":""`, 1)),
		"invalid transport":    vetroffOutboundTestLink(strings.Replace(valid, `"h2-connect"`, `"unknown"`, 1)),
		"noncanonical field":   vetroffOutboundTestLink(strings.Replace(valid, `"servers"`, `"Servers"`, 1)),
		"invalid username":     vetroffOutboundTestLink(strings.Replace(valid, `"alice"`, `"alice admin"`, 1)),
		"null protocol policy": vetroffOutboundTestLink(strings.Replace(valid, `"v":1`, `"v":1,"protocol_policy":null`, 1)),
		"invalid SNI":          vetroffOutboundTestLink(strings.Replace(valid, `"v":1`, `"v":1,"sni":"127.0.0.1"`, 1)),
		"XHTTP field on H2":    vetroffOutboundTestLink(strings.Replace(valid, `"v":1`, `"v":1,"xhttp_path":"/proxy/"`, 1)),
		"repeated origin":      vetroffOutboundTestLink(strings.Replace(valid, `:443"`, `:443", "https://VPN.example.com"`, 1)),
	}
	for name, candidate := range testCases {
		t.Run(name, func(t *testing.T) {
			if err := ValidateAdditionalOutbound(vetroffOutboundTestConfig(candidate, false)); err == nil {
				t.Fatal("malformed/untrusted Vetroff profile accepted")
			}
		})
	}
	bond := vetroffOutboundTestLink(`{"v":1,"servers":["https://a.example","https://b.example"],"username":"alice","password":"secret","bond":true}`)
	if err := ValidateAdditionalOutbound(vetroffOutboundTestConfig(bond, true)); err == nil {
		t.Fatal("UDP with Bond silently accepted")
	}
	invalidUDP := vetroffOutboundTestConfig(link, false)
	invalidUDP["settings"].(map[string]any)["udpStream"] = true
	if err := ValidateAdditionalOutbound(invalidUDP); err == nil {
		t.Fatal("UDP stream without UDP accepted")
	}
}

func TestVetroffManagedOutboundSidecarWiring(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("shell-based sidecar smoke test requires Linux")
	}
	dir := t.TempDir()
	t.Setenv("XUI_BIN_FOLDER", dir)
	bundle := filepath.Join(dir, "vetroff-bundle", "vetroff-necko")
	if err := os.MkdirAll(bundle, 0o700); err != nil {
		t.Fatal(err)
	}
	// The stub records CLI arguments and stays alive; the actual Vetroff
	// protocol handshake is tested upstream, not simulated here.
	// Run a minimal SOCKS5 test helper as the sidecar so apply verifies the
	// listener handshake rather than only checking that a process exists.
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_TEST_VETROFF_BINARY", binary)
	script := "#!/bin/sh\n" + `if [ "$1" = check-config ]; then
 echo '{"schema":1,"role":"client","ok":true,"checks":[{"code":"client_profile","ok":true}]}'
 exit 0
fi
` + "printf '%s\\n' \"$@\" > \"$PWD/argv.txt\"\nlisten=''\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = '--listen' ]; then shift; listen=\"$1\"; fi\n  shift\ndone\nexport XUI_TEST_VETROFF_LISTEN=\"$listen\"\nexec \"$XUI_TEST_VETROFF_BINARY\" -test.run=^TestVetroffFakeSocksSidecar$\n"
	if err := os.WriteFile(filepath.Join(bundle, "vetroff"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	oldPlans, oldProcesses := outboundPlans, outboundProcesses
	outboundPlans = map[string]*managedOutbound{}
	outboundProcesses = map[string]*managedOutbound{}
	t.Cleanup(func() {
		KeepOutbounds(nil)
		outboundPlans, outboundProcesses = oldPlans, oldProcesses
	})
	profile := `{"v":1,"servers":["https://vpn.example.com"],"username":"alice","password":"secret"}`
	raw := vetroffOutboundTestConfig(vetroffOutboundTestLink(profile), true)
	if !IsAdditionalOutbound(raw) {
		t.Fatal("Vetroff not recognized as managed outbound")
	}
	planned, err := PlanOutbound(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := outboundProcesses["vetroff-out"]; ok {
		t.Fatal("config preview started a sidecar")
	}
	finish, err := ApplyOutbounds([]map[string]any{raw})
	if err != nil {
		t.Fatal(err)
	}
	if err := finish(true); err != nil {
		t.Fatal(err)
	}
	bridge := planned
	if !OutboundsApplied([]map[string]any{raw}) {
		t.Fatal("Vetroff outbound sidecar not tracked")
	}
	b, err := json.Marshal(bridge)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"protocol":"socks"`) ||
		!strings.Contains(string(b), `"address":"127.0.0.1"`) {
		t.Fatalf("managed outbound not bridged to loopback SOCKS: %s", b)
	}
	plannedJSON, _ := json.Marshal(planned)
	if string(b) != string(plannedJSON) {
		t.Fatal("preview bridge address differs from applied address")
	}
	argsPath := filepath.Join(bundle, "argv.txt")
	var args []byte
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		args, err = os.ReadFile(argsPath)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("Vetroff CLI was not started: %v", err)
	}
	linkPath := ""
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	for i, v := range lines {
		if v == "--link-file" && i+1 < len(lines) {
			linkPath = lines[i+1]
		}
	}
	if len(lines) < 6 || lines[0] != "client" || linkPath == "" ||
		!strings.Contains(string(args), "--listen\n127.0.0.1:") ||
		!strings.Contains(string(args), "--enable-udp\n--udp-stream") {
		t.Fatalf("unexpected Vetroff client flags: %q", string(args))
	}
	info, err := os.Stat(linkPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("connection link file must be owner-only: %v %v", info, err)
	}
	stored, err := os.ReadFile(linkPath)
	if err != nil || strings.TrimSpace(string(stored)) != raw["settings"].(map[string]any)["link"] {
		t.Fatal("client profile file was not written safely")
	}
	RemoveOutboundProtocol("vetroff")
	if _, ok := outboundProcesses["vetroff-out"]; ok {
		t.Fatal("removal left the Vetroff client running")
	}
	if _, ok := outboundPlans["vetroff-out"]; ok {
		t.Fatal("removal left a restart plan")
	}
	if OutboundsApplied([]map[string]any{raw}) {
		t.Fatal("removed client incorrectly reported as applied")
	}
}

func TestVetroffFakeSocksSidecar(t *testing.T) {
	address := os.Getenv("XUI_TEST_VETROFF_LISTEN")
	if address == "" {
		return
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		go func(conn net.Conn) {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			hello := make([]byte, 3)
			if _, err := io.ReadFull(conn, hello); err != nil {
				return
			}
			if string(hello) == string([]byte{5, 1, 0}) {
				_, _ = conn.Write([]byte{5, 0})
			}
		}(client)
	}
}

func TestVetroffV2LinkValidation(t *testing.T) {
	const prefix = `{"v":2,"servers":["https://vpn.example.com"],"username":"alice","password":"do-not-log",`
	const identity = `"reality":{"server_name":"vpn.example.com","public_key":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE","short_id":"0011223344556677"}`
	const browser = `"security":"tls","browser_profile":"firefox-162"`
	for _, fields := range []string{
		browser,
		`"security":"tls","browser_profile":"firefox-162.0.1","transport":"h2-post"`,
		`"security":"tls","browser_profile":"firefox-158","transport":"xhttp-stream-up"`,
		browser + `,"transport":"h3-connect","tls":"nss"`,
		`"security":"reality",` + identity,
	} {
		if err := validateVetroffOutbound(OutboundSettings{Link: vetroffOutboundTestLink(prefix + fields + "}")}); err != nil {
			t.Fatal(err)
		}
	}
	for name, fields := range map[string]string{
		"missing security":     `"browser_profile":"firefox-162"`,
		"noncanonical":         `"Security":"tls"`,
		"unknown browser":      `"security":"tls","browser_profile":"firefox-999"`,
		"null browser":         `"security":"tls","browser_profile":null`,
		"duplicate":            browser + `,"security":"tls"`,
		"Go with Firefox":      browser + `,"tls":"go"`,
		"WSS with Firefox":     browser + `,"transport":"wss"`,
		"mixed security":       browser + "," + identity,
		"absent identity":      `"security":"reality"`,
		"duplicate nested key": `"security":"reality",` + strings.Replace(identity, `"server_name":`, `"server_name":"duplicate.test","server_name":`, 1),
		"private field":        `"security":"reality",` + strings.Replace(identity, `"public_key"`, `"private_key"`, 1),
		"bad key":              `"security":"reality",` + strings.Replace(identity, `AQEBAQ`, `x`, 1),
		"bad short id":         `"security":"reality",` + strings.Replace(identity, `0011223344556677`, `0011`, 1),
		"local SNI":            `"security":"reality","sni":"other.test",` + identity,
	} {
		t.Run(name, func(t *testing.T) {
			err := validateVetroffOutbound(OutboundSettings{Link: vetroffOutboundTestLink(prefix + fields + "}")})
			if err == nil || strings.Contains(err.Error(), "do-not-log") || strings.Contains(err.Error(), "vetroff://") {
				t.Fatal("invalid link accepted or sensitive error")
			}
		})
	}
	settings := OutboundSettings{Link: vetroffOutboundTestLink(prefix + browser + "}"), BrowserProfile: "firefox-158"}
	if validateVetroffOutbound(settings) == nil {
		t.Fatal("accepted conflicting local profile")
	}
	settings.BrowserProfile = "firefox-162.0.1"
	if err := validateVetroffOutbound(settings); err != nil {
		t.Fatal(err)
	}
	settings.Link = vetroffOutboundTestLink(strings.Replace(prefix, `"v":2`, `"v":1`, 1) + browser + "}")
	if validateVetroffOutbound(settings) == nil {
		t.Fatal("v2-only fields allowed in v1")
	}
}

func TestVetroffChecksFailClosedWithoutLeakingOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell fixtures")
	}
	path := filepath.Join(t.TempDir(), "vetroff")
	for _, report := range []string{
		"do-not-log",
		`{"schema":1,"role":"server","ok":true,"checks":[{"code":"other","ok":true}]}`,
		`{"schema":1,"role":"client","ok":true,"checks":[{"code":"server_config","ok":true}]}`,
		`{"schema":2,"role":"server","ok":true,"checks":[{"code":"engine","ok":true}]}`,
		`{"schema":1,"role":"server","ok":true,"checks":[]}`,
		`{"schema":1,"role":"server","ok":true,"checks":[{"code":"do-not-log","ok":false}]}`,
		`{"schema":1,"role":"server","ok":false,"checks":[{"code":"engine","ok":false,"message":"do-not-log"}]}`,
	} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho do-not-log >&2\necho '"+report+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		err := checkVetroffConfig(t.Context(), path, "--config", "do-not-log")
		if err == nil || strings.Contains(err.Error(), "do-not-log") {
			t.Fatal("failed preflight accepted or sensitive error")
		}
	}
}
