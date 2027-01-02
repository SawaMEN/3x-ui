package externalvpn

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/dbtest"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

// Each native test owns a fresh panel database, including when a previous
// test has closed its database handle. Exercise the normal revision checks.
func initVetroffTestDB(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
}

func saveVetroffTestInbound(t *testing.T, inst Instance) Instance {
	t.Helper()
	saved, err := json.Marshal(inst.Settings)
	if err != nil {
		t.Fatal(err)
	}
	row := model.Inbound{Id: inst.ID, Tag: inst.Tag, Protocol: inst.Protocol, Enable: true, Listen: inst.Listen, Port: inst.Port, Settings: string(saved)}
	if err := database.GetDB().Save(&row).Error; err != nil {
		t.Fatal(err)
	}
	inst, err = FromInbound(&row)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func vatInstance(t *testing.T, dir string) Instance {
	t.Helper()
	t.Setenv("XUI_BIN_FOLDER", dir)
	opts := DefaultVetroffSettings()
	opts.Transport, opts.Bond, opts.BondHub, opts.EnableUDP = "vat", true, true, false
	opts.HTTP3 = true
	opts.AllowPrivate = true
	inst := Instance{ID: 911, Tag: "vat-local", Protocol: model.VetroffProxy, Listen: "127.0.0.1", Port: stage8Port(t), Settings: Settings{
		Hostname: "example.test", Vetroff: &opts,
		Clients: []Client{{Email: "alice", Password: strings.Repeat("x", 32), Enable: true}},
	}}
	folder := filepath.Join(dir, "cert")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	cert, key, err := certificate(inst, folder)
	if err != nil {
		t.Fatal(err)
	}
	inst.Settings.Certificate, inst.Settings.PrivateKey = cert, key
	return inst
}

func TestVetroffVATConfigAndLink(t *testing.T) {
	inst := vatInstance(t, t.TempDir())
	args, err := vetroffFiles(inst)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(args[2])
	if err != nil {
		t.Fatal(err)
	}
	var conf map[string]any
	if err := json.Unmarshal(raw, &conf); err != nil {
		t.Fatal(err)
	}
	if conf["listen"] != inst.Bind() || conf["h3_listen"] != inst.Bind() || conf["bond_hub"] != true || conf["enable_udp"] != false {
		t.Fatal("VAT needs a single dual-protocol server with a shared hub")
	}
	link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateVetroffOutbound(OutboundSettings{Link: link}); err != nil {
		t.Fatal(err)
	}
	raw, err = base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "vetroff://"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Transport      string
		Bond, Discover bool
		Servers        []string
		Pin            string `json:"pin_sha256"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Transport != "vat" || !p.Bond || p.Discover || len(p.Servers) != 1 || p.Servers[0] != "https://"+inst.Bind() || p.Pin == "" {
		t.Fatal("incorrect VAT link or missing certificate pin")
	}
	for _, settings := range []OutboundSettings{{Link: link, EnableUDP: true}, {Link: link, H3Fallback: "h2"}, {Link: link, QUICHandshakeTimeout: "1s"}} {
		if validateVetroffOutbound(settings) == nil {
			t.Fatal("incompatible outbound accepted")
		}
	}
	for _, modify := range []func(*VetroffSettings){
		func(v *VetroffSettings) { v.HTTP3 = false }, func(v *VetroffSettings) { v.H3Listen = "127.0.0.1:1" },
		func(v *VetroffSettings) { v.BondHub = false }, func(v *VetroffSettings) { v.Bond = false },
		func(v *VetroffSettings) { v.AdaptivePadding = true }, func(v *VetroffSettings) { v.Transport = "h2-connect" },
		func(v *VetroffSettings) { v.ProtocolPolicy = "strict" }, func(v *VetroffSettings) { v.Padding = true },
	} {
		bad := inst
		v := *inst.Settings.Vetroff
		modify(&v)
		bad.Settings.Vetroff = &v
		if err := validateVetroffOptions(bad); err == nil {
			t.Fatal("invalid VAT settings or one-node non-VAT Bond accepted")
		}
	}
}

func TestVetroffVATUDPOptIn(t *testing.T) {
	inst := vatInstance(t, t.TempDir())
	inst.Settings.Vetroff.EnableUDP = true
	inst.Settings.Vetroff.UserPolicy.UDPPacketsPerSecond = 1000001
	if validateVetroffOptions(inst) == nil {
		t.Fatal("oversized limit accepted")
	}
	inst.Settings.Vetroff.UserPolicy.UDPPacketsPerSecond = 2500
	if requireVetroffFeatures(*inst.Settings.Vetroff, map[string]string{"vat-udp": "experimental"}) == nil {
		t.Fatal("missing limit capability")
	}
	if err := requireVetroffFeatures(*inst.Settings.Vetroff, map[string]string{"vat-udp": "experimental", "udp-user-rate": "experimental"}); err != nil {
		t.Fatal(err)
	}
	if err := validateVetroffOptions(inst); err != nil {
		t.Fatal(err)
	}
	args, err := vetroffFiles(inst)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(args[2])
	var conf map[string]any
	if err != nil || json.Unmarshal(raw, &conf) != nil || conf["enable_udp"] != true || conf["bond_hub"] != true {
		t.Fatal("VAT hub lost UDP permission", err)
	}
	users, err := os.ReadFile(conf["users_file"].(string))
	var limits struct {
		Users []struct {
			Rate int `json:"udp_packets_per_second"`
		} `json:"users"`
	}
	if err != nil || json.Unmarshal(users, &limits) != nil || len(limits.Users) == 0 || limits.Users[0].Rate != 2500 {
		t.Fatal("lost UDP rate policy", err)
	}
	link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateVetroffOutbound(OutboundSettings{Link: link, EnableUDP: true, UDPStream: true}); err != nil {
		t.Fatal(err)
	}
	wire, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "vetroff://"))
	var fields map[string]any
	if err != nil || json.Unmarshal(wire, &fields) != nil || fields["bond_udp"] != true || fields["transport"] != "vat" || fields["h3_fallback"] != nil {
		t.Fatal("incorrect VAT UDP profile")
	}
}

// Set VETROFF_VAT_BUNDLE to an absolute directory containing vetroff-necko/vetroff.
func TestVetroffVATNative(t *testing.T) {
	testVetroffVAT(t, os.Getenv("VETROFF_VAT_BUNDLE"), vatTestOptions{})
}

func TestVetroffCongestionVATNative(t *testing.T) {
	testVetroffVAT(t, os.Getenv("VETROFF_CONGESTION_BUNDLE"), vatTestOptions{congestion: true})
}

func TestVetroffVATUDPNative(t *testing.T) {
	testVetroffVAT(t, os.Getenv("VETROFF_VAT_UDP_BUNDLE"), vatTestOptions{udp: true})
}

func TestVetroffVATRealityNative(t *testing.T) {
	testVetroffVAT(t, os.Getenv("XUI_TEST_VETROFF_VAT_REALITY"), vatTestOptions{udp: true, reality: true})
}

type vatTestOptions struct{ congestion, udp, reality bool }

func testVetroffVAT(t *testing.T, bundle string, opts vatTestOptions) {
	t.Helper()
	congestion, udp := opts.congestion, opts.udp
	if bundle == "" {
		t.Skip("requires a VAT-enabled Vetroff binary")
	}
	dir := t.TempDir()
	var inst Instance
	bundleName := "vetroff-bundle"
	if opts.reality {
		t.Setenv("XUI_BIN_FOLDER", dir)
		inst = realityTestInstance(t)
		v := inst.Settings.Vetroff
		v.Transport, v.Bond, v.BondHub = "vat", true, true
		bundleName = "vetroff-reality"
	} else {
		inst = vatInstance(t, dir)
	}
	if udp {
		inst.Settings.Vetroff.EnableUDP = true
		inst.Settings.Vetroff.UserPolicy.UDPPacketsPerSecond = 1000
	}
	if congestion {
		inst.Settings.Vetroff.VetroffCongestion = VetroffCongestion{QUICCongestion: "brutal-fixed", BrutalMbps: 20, TCPCongestion: "reno"}
	}
	initVetroffTestDB(t)
	inst = saveVetroffTestInbound(t, inst)
	if err := os.Symlink(bundle, filepath.Join(dir, bundleName)); err != nil {
		t.Fatal(err)
	}
	manager := &Manager{procs: map[int]*running{}, lastErrors: map[int]string{}}
	t.Cleanup(manager.StopAll)
	if err := manager.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		c, err := echo.Accept()
		if err == nil {
			defer c.Close()
			io.Copy(c, c)
		}
	}()
	oldPlans, oldProcesses := outboundPlans, outboundProcesses
	outboundPlans, outboundProcesses = map[string]*managedOutbound{}, map[string]*managedOutbound{}
	t.Cleanup(func() { KeepOutbounds(nil); outboundPlans, outboundProcesses = oldPlans, oldProcesses })
	link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
	if err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{"link": link, "caCert": inst.Settings.Certificate, "enableUDP": udp, "udpStream": udp}
	if congestion {
		settings["quicCongestion"], settings["tcpCongestion"] = "bbr-conservative", "reno"
	}
	raw := map[string]any{"tag": "vat-client", "protocol": "vetroff", "settings": settings}
	finish, err := ApplyOutbounds([]map[string]any{raw})
	if err != nil {
		t.Fatal(err)
	}
	if err := finish(true); err != nil {
		t.Fatal(err)
	}
	proc := outboundProcesses["vat-client"]
	if proc == nil {
		t.Fatal("no VAT client process")
	}
	if congestion && !strings.Contains(strings.Join(proc.cmd.Args, " "), "--tcp-congestion reno --quic-congestion bbr-conservative") {
		t.Fatal("local sender options missing on running VAT client")
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(proc.port))
	if udp {
		target, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer target.Close()
		go func() {
			var buf [2048]byte
			n, from, err := target.ReadFrom(buf[:])
			if err == nil {
				_, _ = target.WriteTo(buf[:n], from)
			}
		}()
		stage8SocksUDP(t, addr, target.LocalAddr().(*net.UDPAddr).Port)
	}
	dial, err := proxy.SOCKS5("tcp", addr, nil, &net.Dialer{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	c, err := dial.Dial("tcp", echo.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	payload := bytes.Repeat([]byte("vat-panel-test"), 16384)
	if _, err := c.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(payload, got) {
		t.Fatal("VAT SOCKS payload mismatch", err)
	}
}

func TestVetroff017LinkModes(t *testing.T) {
	inst := vatInstance(t, t.TempDir())
	for _, tc := range []struct {
		name, transport, listen, fallback, wantTLS, wantFallback string
		bond, udp                                                bool
	}{
		{"shared", "h3-connect", "", "", "go", "h2", false, true},
		{"separate", "h3-post", "127.0.0.1:9443", "", "auto", "none", false, true},
		{"explicit-off", "h3-post", "", "none", "auto", "none", false, false},
		{"bond-udp", "h2-connect", "", "", "auto", "", true, true},
		{"combined", "h3-connect", "", "h2", "go", "h2", true, true},
		{"vat", "vat", "", "", "auto", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := DefaultVetroffSettings()
			v.Transport, v.HTTP3, v.H3Listen, v.H3Fallback = tc.transport, true, tc.listen, tc.fallback
			v.Bond, v.BondHub, v.Discover, v.EnableUDP = tc.bond, tc.bond, tc.bond && tc.transport != "vat", tc.udp
			if tc.name == "combined" {
				v.Padding, v.AdaptivePadding = true, true
			}
			inst.Settings.Vetroff = &v
			link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "vetroff://"))
			var profile struct {
				TLS      string `json:"tls"`
				Fallback string `json:"h3_fallback"`
				UDP      bool   `json:"bond_udp"`
				Padding  bool   `json:"padding"`
				Adaptive bool   `json:"adaptive_padding"`
			}
			if err != nil || json.Unmarshal(raw, &profile) != nil || profile.TLS != tc.wantTLS || profile.Fallback != tc.wantFallback || profile.UDP != (tc.bond && tc.udp) || profile.Padding != v.Padding || profile.Adaptive != v.AdaptivePadding {
				t.Fatal("incorrect transport policy")
			}
			if err := validateVetroffOutbound(OutboundSettings{Link: link, EnableUDP: tc.udp, UDPStream: tc.udp}); err != nil {
				t.Fatal(err)
			}
			if binary := os.Getenv("VETROFF_TEST_BINARY"); binary != "" {
				path := filepath.Join(t.TempDir(), "link")
				if err := os.WriteFile(path, []byte(link), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := checkVetroffConfig(t.Context(), binary, "--link-file", path, "--ca-cert", inst.Settings.Certificate); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestVetroffQUICBrowserLinks(t *testing.T) {
	inst := vatInstance(t, t.TempDir())
	for _, mode := range []string{"h3-connect", "h3-post", "vat"} {
		for _, browser := range []string{"auto", "none", "firefox-158", "firefox-162"} {
			t.Run(mode+"/"+browser, func(t *testing.T) {
				v := DefaultVetroffSettings()
				v.Transport, v.HTTP3, v.BrowserProfile = mode, true, browser
				v.Bond, v.BondHub, v.EnableUDP = mode == "vat", mode == "vat", false
				inst.Settings.Vetroff = &v
				if err := validateVetroffOptions(inst); err != nil {
					t.Fatal(err)
				}
				link, err := exportVetroffLink(inst, "alice", "127.0.0.1", inst.Port)
				if err != nil {
					t.Fatal(err)
				}
				if err := validateVetroffOutbound(OutboundSettings{Link: link}); err != nil {
					t.Fatal(err)
				}
				raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "vetroff://"))
				var p map[string]any
				if err != nil || json.Unmarshal(raw, &p) != nil || p["transport"] != mode || p["pin_sha256"] == nil {
					t.Fatal("invalid transport or missing pin")
				}
				if mode == "vat" {
					if p["bond"] != true || p["h3_fallback"] != nil {
						t.Fatal("VAT requires Bond and implicit recovery")
					}
				} else if p["h3_fallback"] != "h2" {
					t.Fatal("missing HTTP/2 recovery on the shared port")
				}
				if browser == "auto" || browser == "none" {
					if p["v"] != float64(1) || p["security"] != nil || p["browser_profile"] != nil {
						t.Fatal("portable QUIC link must remain v1")
					}
					return
				}
				if p["v"] != float64(2) || p["security"] != "tls" || p["browser_profile"] != browser || p["tls"] != "auto" {
					t.Fatal("lost the explicit Firefox profile or forced Go TLS")
				}
				v.TLSBackend = "go"
				if validateVetroffOptions(inst) == nil {
					t.Fatal("Firefox must reject explicit Go TLS")
				}
			})
		}
	}
}

func TestVetroff017IncompatibleLinks(t *testing.T) {
	const prefix = `{"v":1,"servers":["https://vpn.test"],"username":"alice","password":"private-test-only",`
	for _, fields := range []string{
		`"bond_udp":true`, `"bond_udp":null`, `"h3_fallback":null`,
		`"transport":"vat","bond_udp":true`,
		`"transport":"vat","bond":true,"padding":true`,
		`"transport":"vat","bond":true,"tls":"nss"`,
		`"transport":"vat","bond":true,"h3_fallback":"none"`,
		`"transport":"h2-post","h3_fallback":"h2"`,
		`"transport":"h3-post","h3_fallback":"invalid"`,
	} {
		if validateVetroffOutbound(OutboundSettings{Link: vetroffOutboundTestLink(prefix + fields + "}")}) == nil {
			t.Fatalf("accepted %s", fields)
		}
	}
	link := vetroffOutboundTestLink(prefix + `"transport":"h3-post","tls":"go","h3_fallback":"none"}`)
	if validateVetroffOutbound(OutboundSettings{Link: link, H3Fallback: "h2"}) == nil {
		t.Fatal("overrode a pinned recovery policy")
	}
}
