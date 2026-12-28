//go:build linux

package olcrtc

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The installed, pinned executable must parse the native panel's own
// configuration, not just the Manager's generated YAML. The test only
// references a loopback room and does not require a live provider account.
func TestNativeRoomConfigAcceptedByPinnedEngine(t *testing.T) {
	engine := os.Getenv("OLCRTC_SMOKE_ENGINE")
	if engine == "" {
		t.Skip("set OLCRTC_SMOKE_ENGINE to the installed engine")
	}
	root := t.TempDir()
	loc := testNativeRoomDocument(t).config.Clients[0].Locations[0]
	loc.Endpoint.RoomID = "https://127.0.0.1:1/olcrtc-test"
	loc.Options.UDP = true
	loc.Options.SessionMinutes = 45
	config, err := renderNativeRoom(loc, root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	port, err := allocateNativeStatsPort(ctx)
	if err != nil {
		t.Fatal(err)
	}
	config, err = withNativeStatsListen(config, port)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "room.json")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, engine, path)
	cmd.Dir = root
	output, _ := cmd.CombinedOutput()
	// Attempting the local connection proves the configuration was parsed
	// and validated. It does not prove that a real room has been joined.
	if !strings.Contains(string(output), "Connecting transport=vp8channel provider=jitsi") {
		t.Fatal("pinned engine did not accept the native room configuration")
	}
}

// Keep a synthetic local TLS connection pending so the actual engine has
// time to expose its statistics endpoint. No real room is joined and no
// traffic is relayed. This checks only local process lifecycle and metrics.
func TestNativePinnedEngineLocalLifecycle(t *testing.T) {
	engine := os.Getenv("OLCRTC_SMOKE_ENGINE")
	if engine == "" {
		t.Skip("set OLCRTC_SMOKE_ENGINE to the installed engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	root := t.TempDir()
	loc := testNativeRoomDocument(t).config.Clients[0].Locations[0]
	loc.Endpoint.RoomID = "https://" + listener.Addr().String() + "/olcrtc-test"
	config, err := renderNativeRoom(loc, root)
	if err != nil {
		t.Fatal(err)
	}
	driver := nativeExecDriver{engine: engine, root: filepath.Join(root, "runtime")}
	process, err := driver.Start(ctx, nativeRoomPlan{clientID: "smoke", config: config})
	if process != nil {
		t.Cleanup(func() {
			if err := process.Stop(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	measured, ok := process.(nativeMeasuredRoomProcess)
	if !ok || !measured.ownsStatsListener() {
		t.Fatal("pinned engine did not establish its owned local statistics listener")
	}
	_, port := measured.measurementIdentity()
	stats, err := pollNativeEngineStats(ctx, port, loc.Endpoint.Key)
	if err != nil {
		t.Fatal(err)
	}
	if (stats.link != "connecting" && stats.link != "down") || stats.bytes != 0 {
		t.Fatal("unexpected statistics for a synthetic local room")
	}
	if err := process.Stop(ctx); err != nil || process.Running() {
		t.Fatal("pinned engine did not stop")
	}
	entries, err := os.ReadDir(driver.root)
	if err != nil || len(entries) != 0 {
		t.Fatal("pinned engine left temporary configuration files")
	}
}

// Runs only on the disposable root CI VM. An empty native installation
// must build, start and retire without fetching or launching any Manager.
func TestNativeManagedInstallationSmoke(t *testing.T) {
	if os.Getenv("OLCRTC_RUN_INSTALL_SMOKE") != "1" {
		t.Skip("requires disposable root systemd VM")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	if err := nativePanelOperation(ctx, "install"); err != nil {
		t.Fatal(err)
	}
	if !installed() || !nativePanelRunning() || nativePanelMode() != "active" {
		t.Fatal("native runtime was not initialized")
	}
	assertEngineArtifactRecord(t, nativePanelRecord, nativePanelEngine())
	if err := stopPanelNative(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(servicePath); !os.IsNotExist(err) {
		t.Fatal("legacy Manager was installed")
	}
}
