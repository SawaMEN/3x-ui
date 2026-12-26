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

func vatInstance(t *testing.T, dir string) Instance {
	t.Helper()
	t.Setenv("XUI_BIN_FOLDER", dir)
	opts := DefaultVetroffSettings()
	opts.Transport, opts.Bond, opts.BondHub, opts.EnableUDP = "vat", true, true, false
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
		func(v *VetroffSettings) { v.EnableUDP = true }, func(v *VetroffSettings) { v.Transport = "h2-connect" },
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

// Set VETROFF_VAT_BUNDLE to an absolute directory containing vetroff-necko/vetroff.
func TestVetroffVATNative(t *testing.T) {
	bundle := os.Getenv("VETROFF_VAT_BUNDLE")
	if bundle == "" {
		t.Skip("requires a VAT-enabled Vetroff binary")
	}
	dir := t.TempDir()
	inst := vatInstance(t, dir)
	// Exercise the same revision and authorization checks as a saved inbound.
	t.Setenv("XUI_DB_FOLDER", dir)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
	saved, err := json.Marshal(inst.Settings)
	if err != nil {
		t.Fatal(err)
	}
	row := model.Inbound{Id: inst.ID, Tag: inst.Tag, Protocol: inst.Protocol, Enable: true, Listen: inst.Listen, Port: inst.Port, Settings: string(saved)}
	if err := database.GetDB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	inst, err = FromInbound(&row)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bundle, filepath.Join(dir, "vetroff-bundle")); err != nil {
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
	settings := map[string]any{"link": link, "caCert": inst.Settings.Certificate, "enableUDP": false}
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
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(proc.port))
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
