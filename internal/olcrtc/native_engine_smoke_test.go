//go:build linux

package olcrtc

import (
	"context"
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
