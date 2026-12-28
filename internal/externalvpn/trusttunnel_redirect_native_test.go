package externalvpn

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/coremodel"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/dbtest"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/sidecaregress"
)

// The authenticated client is in a separate disposable namespace. Its
// packets traverse the real generated NAT/guard and an unmodified endpoint.
// The SOCKS server is a local echo fixture, never an Internet relay.
func TestTrustTunnelOfficialRedirectNamespace(t *testing.T) {
	action := os.Getenv("XUI_TEST_TRUSTTUNNEL_NATIVE")
	if action == "" {
		t.Skip("disposable network namespace only")
	}
	work := os.Getenv("XUI_TEST_TRUSTTUNNEL_WORK")
	if work == "" {
		t.Fatal("missing fixture directory")
	}
	inst := redirectFixture()
	// Use a different internal port from the preceding Python echo server.
	// Its closed TCP connection may still have a TIME_WAIT tuple.
	inst.Port = 18201
	inst.Tag = "official-redirect-test"
	inst.Settings.Hostname = "example.test"
	inst.Settings.Clients = []Client{{Email: "alice", Password: "secret", Enable: true}}
	inst.TrustTunnelQUICBind = trustTunnelNamespaceBind()
	inst.Settings.TrustTunnelQUICBind = inst.TrustTunnelQUICBind
	t.Setenv("XUI_BIN_FOLDER", work)
	if action == "client" {
		testTrustTunnelHTTP3PayloadAddress(t, filepath.Join(directory(), "42", "cert.pem"), inst.Settings.Hostname, inst.TrustTunnelQUICBind)
		return
	}
	if action != "server" {
		t.Fatal("invalid fixture action")
	}
	endpoint := os.Getenv("TRUSTTUNNEL_TEST_BINARY")
	if endpoint == "" {
		t.Fatal("official fixture binary is required")
	}
	t.Setenv("XUI_DB_FOLDER", work)
	t.Setenv("XUI_TRUSTTUNNEL_REDIRECT_EXPERIMENTAL", "")
	dbtest.InitDB(t, filepath.Join(work, "x-ui.db"))
	if err := os.Symlink(endpoint, filepath.Join(work, "trusttunnel_endpoint")); err != nil {
		t.Fatal(err)
	}
	settings, err := json.Marshal(inst.Settings)
	if err != nil {
		t.Fatal(err)
	}
	row := model.Inbound{Id: inst.ID, Tag: inst.Tag, Protocol: inst.Protocol, Enable: true, Listen: inst.Listen, Port: inst.Port, Settings: string(settings)}
	if err := database.GetDB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Create(&coremodel.ClientTraffic{InboundId: row.Id, Email: "alice", Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	inst, err = FromInbound(&row)
	if err != nil {
		t.Fatal(err)
	}
	socks, err := net.Listen("tcp", sidecaregress.Address(inst.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer socks.Close()
	go func() {
		for {
			conn, err := socks.Accept()
			if err != nil {
				return
			}
			go serveTrustTunnelEcho(conn)
		}
	}()
	m := &Manager{procs: map[int]*running{}, lastErrors: map[int]string{}}
	t.Cleanup(m.StopAll)
	if err := m.restartTrustTunnelPrevious(trustTunnelPrevious{inst: inst}, false); err != nil {
		t.Fatal(err)
	}
	proc := m.procs[inst.ID]
	if proc == nil || proc.trustTunnelRedirect == nil || proc.quicCmd != nil || proc.quicMetricsAddr != "" {
		t.Fatal("expected one combined process")
	}
	publicConfig, err := os.ReadFile(filepath.Join(directory(), "42", "vpn.toml"))
	if err != nil || !strings.Contains(string(publicConfig), inst.TrustTunnelQUICBind) {
		t.Fatal("client config lost public bind", err)
	}
	runtimeConfig, err := os.ReadFile(filepath.Join(directory(), "42", "vpn-redirect.toml"))
	planCheck, planErr := planTrustTunnelRedirect(inst)
	if err != nil || planErr != nil || !strings.Contains(string(runtimeConfig), planCheck.InternalBind) {
		t.Fatal("runtime config lost internal bind", err, planErr)
	}
	if err := os.WriteFile(filepath.Join(work, "ready"), []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(45 * time.Second)
	for {
		select {
		case <-proc.done:
			t.Fatal("official endpoint exited")
		default:
		}
		if _, err := os.Stat(filepath.Join(work, "stop")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("client fixture timed out")
		}
		time.Sleep(100 * time.Millisecond)
	}
	metricsDeadline := time.Now().Add(5 * time.Second)
	for {
		rows, err := readTrustTunnelMetrics(context.Background(), proc.metricsAddr)
		if err != nil {
			t.Fatal(err)
		}
		ready := false
		for _, row := range rows {
			if row.Username == "alice" && row.Inbound > 0 && row.Outbound > 0 {
				ready = true
			}
		}
		if ready {
			break
		}
		if time.Now().After(metricsDeadline) {
			t.Fatal("redirected QUIC traffic missing from combined metrics")
		}
		time.Sleep(100 * time.Millisecond)
	}
	m.StopAll()
	plan, err := planTrustTunnelRedirect(inst)
	if err != nil {
		t.Fatal(err)
	}
	state, err := newTrustTunnelNFT().inspectFamily(context.Background(), plan.Family, plan.Table)
	if err != nil || state.present {
		t.Fatal("owned rules remained after stop", err)
	}
}

func serveTrustTunnelEcho(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	var hello [2]byte
	if _, err := io.ReadFull(conn, hello[:]); err != nil || hello[0] != 5 {
		return
	}
	if _, err := io.CopyN(io.Discard, conn, int64(hello[1])); err != nil {
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return
	}
	var header [4]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[1] != 1 {
		return
	}
	var size int
	switch header[3] {
	case 1:
		size = 6
	case 4:
		size = 18
	case 3:
		var length [1]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil {
			return
		}
		size = int(length[0]) + 2
	default:
		return
	}
	if _, err := io.CopyN(io.Discard, conn, int64(size)); err != nil {
		return
	}
	if _, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
		return
	}
	_, _ = io.Copy(conn, conn)
}
