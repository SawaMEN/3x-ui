package singbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Run a real UDP listener in a child, with rule loading delayed beyond the
// old 500 ms startup window. Only the test process knows this environment key.
func init() {
	addr := os.Getenv("XUI_TEST_TUIC_UDP")
	if addr == "" || len(os.Args) < 2 {
		return
	}
	switch os.Args[1] {
	case "version":
		fmt.Println("test-core 1")
		os.Exit(0)
	case "check":
		os.Exit(0)
	case "srun":
		data, err := os.ReadFile(os.Args[3])
		if err != nil {
			panic(err)
		}
		time.Sleep(800 * time.Millisecond)
		if bytes.Contains(data, []byte("late-failure")) {
			fmt.Fprintln(os.Stderr, "TUIC bind: address already in use")
			os.Exit(1)
		}
		conn, err := net.ListenPacket("udp4", addr)
		if err != nil {
			panic(err)
		}
		var packet [32]byte
		for {
			if _, _, err := conn.ReadFrom(packet[:]); err != nil {
				panic(err)
			}
		}
	}
}

func TestProcessWaitsForTUICListenerOnRestart(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux socket ownership check")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	addr := pc.LocalAddr().String()
	port := pc.LocalAddr().(*net.UDPAddr).Port
	t.Setenv("XUI_TEST_TUIC_UDP", addr)
	cfg := filepath.Join(t.TempDir(), "config.json")
	proc := NewProcessWithOptions(cfg, ProcessOptions{Binary: exe, RunCommand: "srun", VersionPrefix: "test-core "}, true)
	t.Cleanup(func() { _ = proc.Stop() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	listener := fmt.Sprintf(`{"type":"tuic","tag":"vpn","listen":"127.0.0.1","listen_port":%d}`, port)
	write := func(inbounds string) {
		t.Helper()
		if err := os.WriteFile(cfg, []byte(`{"inbounds":[`+inbounds+`]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(listener)
	if err := proc.Start(ctx); !errors.Is(err, syscall.EADDRINUSE) || !strings.Contains(err.Error(), "vpn") || proc.IsRunning() {
		t.Fatalf("foreign UDP listener was not reported before launch: %v", err)
	}
	_ = pc.Close()
	for i := 0; i < 2; i++ {
		if err := proc.Restart(ctx); err != nil {
			t.Fatal(err)
		}
		if probe, err := net.ListenPacket("udp4", addr); err == nil {
			_ = probe.Close()
			t.Fatal("restart returned before the child bound its UDP socket")
		} else if !errors.Is(err, syscall.EADDRINUSE) {
			t.Fatal(err)
		}
	}
	stable := proc.AppliedConfig()
	id, err := proc.RuntimeID()
	if err != nil {
		t.Fatal(err)
	}
	duplicate := strings.NewReplacer("127.0.0.1", "0.0.0.0", "vpn", "duplicate").Replace(listener)
	write(listener + "," + duplicate)
	if err := proc.Restart(ctx); err == nil || !strings.Contains(err.Error(), "duplicate") || !strings.Contains(err.Error(), "vpn") {
		t.Fatalf("overlapping TUIC listeners accepted: %v", err)
	}
	if after, err := proc.RuntimeID(); err != nil || after != id {
		t.Fatal("duplicate candidate stopped the running process")
	}
	write(strings.ReplaceAll(listener, "vpn", "late-failure"))
	if err := proc.Restart(ctx); err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("missed delayed bind failure: %v", err)
	}
	if proc.IsRunning() || !bytes.Equal(stable, proc.AppliedConfig()) {
		t.Fatal("failed candidate became the applied configuration")
	}
}
