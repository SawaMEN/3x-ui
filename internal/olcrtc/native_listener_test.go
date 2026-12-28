package olcrtc

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"runtime"
	"strconv"
	"testing"
)

func TestNativeStatsListenerConfigIsLoopbackOnly(t *testing.T) {
	config, err := withNativeStatsListen([]byte(`{"mode":"srv","crypto":{"key":"secret"}}`), 23456)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Stats struct {
			Listen string `json:"listen"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(config, &got); err != nil {
		t.Fatal(err)
	}
	if got.Stats.Listen != net.JoinHostPort("127.0.0.1", strconv.Itoa(23456)) {
		t.Fatalf("stats listener is not loopback-only: %q", got.Stats.Listen)
	}
	for _, invalid := range [][]byte{
		[]byte(`{"mode":"srv","stats":{"listen":"0.0.0.0:1234"}}`),
		[]byte(`{"mode":"srv","stats":null}`),
		[]byte(`{"mode":"srv","Stats":{"listen":"0.0.0.0:1234"}}`),
		[]byte(`[]`),
	} {
		if _, err := withNativeStatsListen(invalid, 23456); err == nil {
			t.Fatal("existing or invalid statistics configuration accepted")
		}
	}
	if _, err := withNativeStatsListen([]byte(`{"mode":"srv"}`), 0); err == nil {
		t.Fatal("invalid port accepted")
	}
}

func TestNativeProcessOwnsLoopbackListener(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process ownership")
	}
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	if !nativeProcessOwnsLoopbackListener(os.Getpid(), port) {
		t.Fatal("current process listener was not found in /proc")
	}
	if nativeProcessOwnsLoopbackListener(os.Getpid(), port+1) {
		t.Fatal("unowned port was attributed to this process")
	}
	if nativeProcessOwnsLoopbackListener(0, port) {
		t.Fatal("invalid process ID accepted")
	}
}
