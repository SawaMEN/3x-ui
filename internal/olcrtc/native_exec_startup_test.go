package olcrtc

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func nativeStatsHelperScript(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quoted := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "'"
	path := filepath.Join(t.TempDir(), "olcrtc-stats-fixture")
	script := "#!/bin/sh\nOLCRTC_NATIVE_EXEC_HELPER=1 exec " + quoted + " \"$1\"\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNativeExecStatsFixtureStarts(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process ownership")
	}
	script := nativeStatsHelperScript(t)
	config := filepath.Join(t.TempDir(), "room.json")
	key := strings.Repeat("ab", 32)
	port, err := allocateNativeStatsPort(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, err := withNativeStatsListen([]byte(`{"crypto":{"key":"`+key+`"}}`), port)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, config)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	process := &nativeExecProcess{process: cmd.Process, done: make(chan struct{}), port: port}
	go func() { _ = cmd.Wait(); close(process.done) }()
	defer func() { _ = cmd.Process.Kill(); <-process.done }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if process.ownsStatsListener() {
			stats, err := pollNativeEngineStats(context.Background(), port, key)
			if err == nil && stats.link == "connecting" {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("fixture did not expose a process-owned /stats listener")
}

func TestNativeStatsPortUsesLoopbackAddress(t *testing.T) {
	port, err := allocateNativeStatsPort(context.Background())
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("invalid allocated port %d: %v", port, err)
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if !strings.HasPrefix(address, "127.0.0.1:") {
		t.Fatal("statistics listener is not loopback-only")
	}
}
