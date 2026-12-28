package externalvpn

import (
	"os/exec"
	"strings"
	"testing"
)

func TestVetroffStartupEvent(t *testing.T) {
	const ready = `{"schema":1,"sequence":1,"role":"server","type":"ready","tcp_listen":"[::]:8443","udp_listen":"127.0.0.1:9443"}`
	v := DefaultVetroffSettings()
	v.HTTP3, v.H3Listen = true, "127.0.0.1:9443"
	inst := Instance{Port: 8443, Settings: Settings{Vetroff: &v}}
	for _, tc := range []struct {
		name, line string
		ok         bool
	}{
		{"split-ready", ready, true},
		{"client", strings.Replace(ready, "server", "client", 1), false},
		{"other-port", strings.Replace(ready, "8443", "8444", 1), false},
		{"other-address", strings.Replace(ready, "127.0.0.1", "127.0.0.2", 1), false},
		{"wrong-schema", strings.Replace(ready, "schema\":1", "schema\":2", 1), false},
		{"missing-udp", strings.Replace(ready, "127.0.0.1:9443", "", 1), false},
		{"bad-json", "{bad}", false},
		{"oversize", strings.Repeat("x", 4097), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newVetroffStartup(inst)
			proc := &running{done: make(chan struct{}), cmd: &exec.Cmd{Stdout: w}}
			_, _ = w.Write([]byte(tc.line[:3]))
			select {
			case <-w.ready:
				t.Fatal("accepted a partial event")
			default:
			}
			_, _ = w.Write([]byte(tc.line[3:] + "\n"))
			_, _ = w.Write([]byte(ready + "\n"))
			if err := waitVetroffStartup(proc); (err == nil) != tc.ok {
				t.Fatalf("unexpected startup result: %v", err)
			}
		})
	}
}

func TestVetroffExitBeforeReady(t *testing.T) {
	w := newVetroffStartup(Instance{Port: 8443})
	proc := &running{done: make(chan struct{}), cmd: &exec.Cmd{Stdout: w}}
	close(proc.done)
	if err := waitVetroffStartup(proc); err == nil {
		t.Fatal("accepted an exited child")
	}
}
