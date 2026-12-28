package externalvpn

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"time"
)

// The core emits one ready event after binding both listeners. A port probe
// could succeed against an older process, even if this child failed to bind.
type vetroffStartup struct {
	line     []byte
	finished bool
	ready    chan bool
	tcp, udp string
}

func newVetroffStartup(inst Instance) *vetroffStartup {
	w := &vetroffStartup{ready: make(chan bool, 1), tcp: inst.Bind()}
	if v := vetroffOptions(inst); v.HTTP3 {
		w.udp = v.H3Listen
		if w.udp == "" {
			w.udp = w.tcp
		}
	}
	return w
}

// os/exec serializes writes from stdout. Consume later lifecycle records
// without blocking Wait, including when the startup deadline has passed.
func (w *vetroffStartup) Write(p []byte) (int, error) {
	if w.finished {
		return len(p), nil
	}
	part, _, complete := bytes.Cut(p, []byte{'\n'})
	if len(w.line)+len(part) > 4096 {
		w.finished = true
		w.ready <- false
		return len(p), nil
	}
	w.line = append(w.line, part...)
	if complete {
		w.finished = true
		var event struct {
			Schema   int    `json:"schema"`
			Sequence int    `json:"sequence"`
			Type     string `json:"type"`
			Role     string `json:"role"`
			TCP      string `json:"tcp_listen"`
			UDP      string `json:"udp_listen"`
		}
		w.ready <- json.Unmarshal(w.line, &event) == nil &&
			event.Schema == 1 && event.Sequence == 1 && event.Type == "ready" && event.Role == "server" &&
			vetroffBoundAddress(w.tcp, event.TCP) && vetroffBoundAddress(w.udp, event.UDP)
		w.line = nil
	}
	return len(p), nil
}

func vetroffBoundAddress(want, got string) bool {
	if want == "" {
		return got == ""
	}
	a, err := netip.ParseAddrPort(want)
	b, actualErr := netip.ParseAddrPort(got)
	if err != nil || actualErr != nil || a.Port() != b.Port() {
		return false
	}
	// A wildcard IPv4 request may produce a dual-stack IPv6 listener.
	return a.Addr().Unmap() == b.Addr().Unmap() || a.Addr().IsUnspecified() && b.Addr().IsUnspecified()
}

func waitVetroffStartup(proc *running) error {
	w, ok := proc.cmd.Stdout.(*vetroffStartup)
	if !ok {
		return errors.New("VetroffProxy startup event stream unavailable")
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-proc.done:
		return errors.New("VetroffProxy exited before confirming its TCP/UDP listeners")
	case <-timer.C:
		return errors.New("VetroffProxy timed out waiting for listener readiness")
	case ready := <-w.ready:
		if !ready {
			return errors.New("VetroffProxy reported invalid listener readiness")
		}
		select {
		case <-proc.done:
			return errors.New("VetroffProxy exited during startup")
		default:
			return nil
		}
	}
}
