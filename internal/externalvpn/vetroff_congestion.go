package externalvpn

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// This is an update hint for local status. Query the actual sender catalog
// before startup, since custom builds and kernel support can differ.
const vetroffCongestionVersion = "0.1.8"

// VetroffCongestion belongs to a local sender. Never serialize it in a share link.
type VetroffCongestion struct {
	TCPCongestion  string `json:"tcpCongestion,omitempty"`
	QUICCongestion string `json:"quicCongestion,omitempty"`
	BrutalMbps     int    `json:"brutalMbps,omitempty"`
}

func manualVetroffCC(id string) bool { return id != "" && id != "auto" }

func (c VetroffCongestion) validate(tcp, quic, neqo bool) error {
	switch c.TCPCongestion {
	case "", "auto":
	case "bbr", "bbr3", "cubic", "reno", "vegas", "westwood", "htcp":
		if !tcp {
			return fmt.Errorf("VetroffProxy TCP congestion needs a TCP transport or HTTP/2 recovery")
		}
	default:
		return fmt.Errorf("invalid VetroffProxy TCP congestion profile")
	}
	if manualVetroffCC(c.QUICCongestion) && !quic {
		return fmt.Errorf("VetroffProxy QUIC congestion requires HTTP/3 or VAT")
	}
	if c.BrutalMbps < 0 || c.BrutalMbps > 10000 {
		return fmt.Errorf("invalid VetroffProxy Brutal target")
	}
	switch c.QUICCongestion {
	case "", "auto", "newreno", "bbr", "bbr-conservative", "bbr-aggressive", "vegas":
	case "brutal", "brutal-fixed":
		if c.BrutalMbps == 0 {
			return fmt.Errorf("VetroffProxy Brutal requires 1..10000 Mbps per QUIC connection")
		}
	case "cubic", "cubic-hystart", "cubic-search", "newreno-hystart", "newreno-search":
		if !neqo {
			return fmt.Errorf("this VetroffProxy QUIC profile requires Neqo")
		}
	case "prague":
		if neqo {
			return fmt.Errorf("VetroffProxy Prague requires quic-go")
		}
	default:
		return fmt.Errorf("invalid VetroffProxy QUIC congestion profile")
	}
	return nil
}

func (c VetroffCongestion) requiresRate() bool {
	return c.QUICCongestion == "brutal" || c.QUICCongestion == "brutal-fixed"
}

func (c VetroffCongestion) quicValue() string {
	if c.requiresRate() {
		return c.QUICCongestion + ":" + strconv.Itoa(c.BrutalMbps)
	}
	return c.QUICCongestion
}

func (c VetroffCongestion) configureServer(conf map[string]any) {
	if manualVetroffCC(c.TCPCongestion) {
		conf["tcp_congestion"] = c.TCPCongestion
	}
	if manualVetroffCC(c.QUICCongestion) {
		conf["quic_congestion"] = c.quicValue()
	}
}

func (c VetroffCongestion) clientArgs() []string {
	var args []string
	if manualVetroffCC(c.TCPCongestion) {
		args = append(args, "--tcp-congestion", c.TCPCongestion)
	}
	if manualVetroffCC(c.QUICCongestion) {
		args = append(args, "--quic-congestion", c.quicValue())
	}
	return args
}

// Check the actual binary and kernel on the selected node before replacing
// an active server. Auto must continue to work on older releases.
func (c VetroffCongestion) check(parent context.Context, binary string, neqo bool) error {
	if !manualVetroffCC(c.TCPCongestion) && !manualVetroffCC(c.QUICCongestion) {
		return nil
	}
	if err := c.validate(true, true, neqo); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "congestion", "--json")
	cmd.Dir, cmd.Env = filepath.Dir(binary), vetroffEnvironment()
	data, err := cmd.Output()
	var catalog []struct {
		Transport string   `json:"transport"`
		ID        string   `json:"id"`
		Available bool     `json:"available"`
		Rate      bool     `json:"requires_mbps"`
		Backends  []string `json:"backends"`
	}
	if err != nil || json.Unmarshal(data, &catalog) != nil || len(catalog) == 0 {
		return fmt.Errorf("update VetroffProxy to %s or newer on the selected node to use congestion profiles or select Auto", vetroffCongestionVersion)
	}
	backend := "quic-go"
	if neqo {
		backend = "neqo"
	}
	tcpOK, quicOK := !manualVetroffCC(c.TCPCongestion), !manualVetroffCC(c.QUICCongestion)
	for _, p := range catalog {
		if !p.Available {
			continue
		}
		if p.Transport == "tcp" && p.ID == c.TCPCongestion {
			tcpOK = true
		}
		if p.Transport == "quic" && p.ID == c.QUICCongestion && p.Rate == c.requiresRate() && slices.Contains(p.Backends, backend) {
			quicOK = true
		}
	}
	if !tcpOK {
		return fmt.Errorf("VetroffProxy TCP profile %s unavailable on this node, check kernel support or select Auto", c.TCPCongestion)
	}
	if !quicOK {
		return fmt.Errorf("VetroffProxy QUIC profile %s unavailable on this node, update the core or select Auto", c.QUICCongestion)
	}
	return nil
}
