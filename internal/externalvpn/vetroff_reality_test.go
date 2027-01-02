package externalvpn

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func realityTestInstance(t *testing.T) Instance {
	t.Helper()
	v := DefaultVetroffSettings()
	v.Security, v.HTTP3, v.AllowPrivate = "reality", true, true
	if err := v.PrepareReality(nil); err != nil {
		t.Fatal(err)
	}
	return Instance{
		ID: 91, Tag: "test-vetroff-reality", Protocol: model.VetroffProxy, Listen: "127.0.0.1", Port: stage8Port(t),
		Settings: Settings{Hostname: "independent.test", Vetroff: &v, Clients: []Client{
			{Email: "alice", Password: strings.Repeat("p", 32), Enable: true},
		}},
	}
}

func TestVetroffRealityIsolation(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	inst := realityTestInstance(t)
	v := inst.Settings.Vetroff
	v.Transport, v.BrowserProfile = "h3-connect", "none"
	args, err := vetroffFiles(inst)
	if err != nil {
		t.Fatal(err)
	}
	flags := strings.Join(args, " ")
	if args[1] != "--reality-config" || !strings.Contains(flags, "--h3-listen") || !strings.Contains(flags, "--users-state") ||
		strings.Contains(flags, v.RealityPrivateKey) || strings.Contains(flags, "--cert") || strings.Contains(flags, inst.Settings.Clients[0].Password) {
		t.Fatal("invalid REALITY command or exposed secret")
	}
	if info, err := os.Stat(args[2]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("insecure REALITY config")
	}
	link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateVetroffOutbound(OutboundSettings{Link: link}); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "vetroff://"))
	var profile map[string]any
	if err != nil || json.Unmarshal(raw, &profile) != nil || strings.Contains(string(raw), v.RealityPrivateKey) ||
		profile["security"] != "reality" || profile["v"] != float64(2) || profile["pin_sha256"] != nil ||
		profile["sni"] != nil || profile["tls"] != "auto" || profile["browser_profile"] != nil {
		t.Fatal("wrong client security parameters")
	}
	for _, change := range []func(*VetroffSettings){
		func(o *VetroffSettings) { o.Transport = "vat" },
		func(o *VetroffSettings) { o.Transport = "wss" },
		func(o *VetroffSettings) { o.TLSBackend = "go" },
		func(o *VetroffSettings) { o.RealityShortID = "00" },
		func(o *VetroffSettings) { o.RealityPrivateKey = "invalid" },
		func(o *VetroffSettings) { o.WebRoot = "/tmp" },
		func(o *VetroffSettings) { o.EgressProxy = "socks5://user:pass@127.0.0.1:1080" },
		func(o *VetroffSettings) { o.Security = "unknown" },
	} {
		options := *v
		change(&options)
		inst.Settings.Vetroff = &options
		if inst.Validate() == nil {
			t.Fatal("accepted incompatible security settings")
		}
	}
}

func TestVetroffVATRequiresMatchingRuntime(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	inst := realityTestInstance(t)
	v := inst.Settings.Vetroff
	v.Transport, v.Bond, v.BondHub, v.EnableUDP = "vat", true, true, true
	args, err := vetroffFiles(inst)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--enable-udp", "--bond-hub", "--h3-listen", "--reality-config"} {
		if !strings.Contains(strings.Join(args, " "), flag) {
			t.Fatal("missing", flag)
		}
	}
	link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateVetroffOutbound(OutboundSettings{Link: link, EnableUDP: true, UDPStream: true}); err != nil {
		t.Fatal(err)
	}
	features := map[string]string{}
	for _, feature := range []string{"nss-reality", "neqo-reality-quic-v1", "vat-reality", "vat-udp"} {
		if requireVetroffFeatures(*v, features) == nil {
			t.Fatal("accepted incomplete build")
		}
		features[feature] = "experimental"
	}
	if err := requireVetroffFeatures(*v, features); err != nil {
		t.Fatal(err)
	}
	for f := range features {
		delete(features, f)
		if requireVetroffFeatures(*v, features) == nil {
			t.Fatalf("missing %s", f)
		}
		features[f] = "experimental"
	}
}

// Use the panel's actual process manager, exported links and outbound bridge.
// No DNS lookup, external target, certificate or pre-existing credential.
func TestVetroffRealityNative(t *testing.T) {
	bundle := os.Getenv("XUI_TEST_VETROFF_REALITY")
	if bundle == "" {
		t.Skip("requires qualified VetroffProxy Mozilla REALITY bundle")
	}
	dir := t.TempDir()
	t.Setenv("XUI_BIN_FOLDER", dir)
	if err := os.Symlink(bundle, filepath.Join(dir, "vetroff-reality")); err != nil {
		t.Fatal(err)
	}
	initVetroffTestDB(t)
	inst := saveVetroffTestInbound(t, realityTestInstance(t))
	manager := &Manager{procs: map[int]*running{}, lastErrors: map[int]string{}}
	t.Cleanup(manager.StopAll)
	if err := manager.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; {
		conn, err := net.DialTimeout("tcp", inst.Bind(), 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(end) {
			t.Fatal("REALITY server did not start", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "loopback-ok")
	}))
	t.Cleanup(target.Close)
	oldPlans, oldProcesses := outboundPlans, outboundProcesses
	outboundPlans, outboundProcesses = map[string]*managedOutbound{}, map[string]*managedOutbound{}
	t.Cleanup(func() { KeepOutbounds(nil); outboundPlans = oldPlans; outboundProcesses = oldProcesses })
	for _, mode := range []string{"h2-connect", "h2-post", "h3-connect", "h3-post", "xhttp-stream-one", "xhttp-stream-up", "xhttp-packet-up"} {
		t.Run(mode, func(t *testing.T) {
			client := inst
			v := *inst.Settings.Vetroff
			v.Transport = mode
			client.Settings.Vetroff = &v
			link, err := exportVetroffLink(client, "alice", "127.0.0.1", inst.Port)
			if err != nil {
				t.Fatal(err)
			}
			raw := map[string]any{"tag": "reality-client", "protocol": "vetroff", "settings": map[string]any{"link": link}}
			finish, err := ApplyOutbounds([]map[string]any{raw})
			if err != nil {
				t.Fatal(err)
			}
			if err := finish(true); err != nil {
				t.Fatal(err)
			}
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(outboundProcesses["reality-client"].port))
			dialer, err := proxy.SOCKS5("tcp", addr, nil, &net.Dialer{Timeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			transport := &http.Transport{DialContext: dialer.(proxy.ContextDialer).DialContext, DisableKeepAlives: true}
			resp, err := (&http.Client{Transport: transport, Timeout: 12 * time.Second}).Get(target.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || string(body) != "loopback-ok" {
				t.Fatal("REALITY payload mismatch", err)
			}
		})
	}
}
