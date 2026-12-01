package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
)

const antiDPIModeKey = "antiDPIModeV1"

type AntiDPIRuntime struct {
	Mode string `json:"mode"`
	Actual string `json:"actual"`
	Backend string `json:"backend"`
	Packets uint64 `json:"packets"`
	Bytes uint64 `json:"bytes"`
	Error string `json:"error,omitempty"`
	hash string
	present bool
}

func antiDPIMode() (string, error) {
	mode, err := firewallSetting(antiDPIModeKey, "off")
	if err != nil { return "", err }
	if mode != "off" && mode != "observe" && mode != "filter" { return "", fmt.Errorf("invalid saved Anti-DPI mode") }
	return mode, nil
}

// Restrict protection to actual local TCP inbound ports. Administrative,
// manual and shared port ranges take precedence, even if an inbound overlaps.
func antiDPIPorts(rules []FirewallRule) []int {
	var ports []int
	for _, rule := range rules {
		if rule.Source != "inbound" || rule.Protocol != "tcp" || rule.PortRange != "" || rule.Port < 1 || rule.Port > 65535 { continue }
		blocked := false
		for _, other := range rules {
			if other.Source == "inbound" || other.Protocol != "tcp" { continue }
			lo, hi := other.Port, other.Port
			if other.PortRange != "" {
				parts := strings.FieldsFunc(other.PortRange, func(r rune) bool { return r == '-' || r == ':' })
				if len(parts) != 2 { blocked = true; break }
				var e1, e2 error
				lo, e1 = strconv.Atoi(parts[0])
				hi, e2 = strconv.Atoi(parts[1])
				if e1 != nil || e2 != nil { blocked = true; break }
			}
			if lo <= rule.Port && rule.Port <= hi { blocked = true; break }
		}
		if !blocked { ports = append(ports, rule.Port) }
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

func antiDPIPlan(mode string) (antidpi.NFTPlan, error) {
	plan := antidpi.NFTPlan{Mode: mode}
	rules, err := (&FirewallService{}).managedDesiredRules(true, rememberedFirewallSafetyPort())
	if err != nil { return plan, err }
	plan.Ports = antiDPIPorts(rules)
	settings, err := readAntiDPISourceSettings()
	if err != nil { return plan, err }
	for _, source := range antidpi.Sources() {
		if (source.ID == "tspublock" && !settings.TSPU) || (source.ID == "govips" && !settings.Gov) { continue }
		cache, err := readAntiDPICache(source.ID)
		if err != nil { return plan, err }
		if len(cache.Entries) == 0 { return plan, fmt.Errorf("%s has no validated cache; update sources first", source.ID) }
		plan.Networks = append(plan.Networks, cache.Entries...)
	}
	return plan, nil
}

// Only accept our marked rule layout. An unrelated table using the reserved
// name must not be overwritten. Counters reflect the current rule generation.
func parseAntiDPINFTState(raw string) (AntiDPIRuntime, error) {
	state := AntiDPIRuntime{Backend: "nftables", Actual: "unknown", present: true}
	var doc struct { Nftables []map[string]json.RawMessage `json:"nftables"` }
	if err := json.Unmarshal([]byte(raw), &doc); err != nil { return state, err }
	count := 0
	chainSeen := false
	for _, item := range doc.Nftables {
		if raw, ok := item["chain"]; ok {
			var chain struct { Family, Table, Name, Hook, Policy string; Prio int }
			if err := json.Unmarshal(raw, &chain); err != nil || chain.Family != "inet" || chain.Table != antidpi.NFTTable || chain.Name != antidpi.NFTChain || chain.Hook != "input" || chain.Policy != "accept" || chain.Prio != 90 {
				return state, fmt.Errorf("unexpected Anti-DPI chain")
			}
			chainSeen = true
		}
		if raw, ok := item["rule"]; ok {
			var rule struct { Family, Table, Chain, Comment string; Expr []map[string]json.RawMessage }
			if err := json.Unmarshal(raw, &rule); err != nil { return state, err }
			parts := strings.Split(rule.Comment, ":")
			if rule.Family != "inet" || rule.Table != antidpi.NFTTable || rule.Chain != antidpi.NFTChain || len(parts) != 3 || parts[0]+":" != antidpi.NFTOwner || len(parts[1]) != 64 || (parts[2] != "observe" && parts[2] != "filter") {
				return state, fmt.Errorf("unrecognized rule in Anti-DPI table")
			}
			if _, err := hex.DecodeString(parts[1]); err != nil { return state, err }
			if count != 0 && (state.hash != parts[1] || state.Actual != parts[2]) { return state, fmt.Errorf("inconsistent Anti-DPI generation") }
			hasDrop, hasCounter := false, false
			for _, expr := range rule.Expr {
				if _, ok := expr["drop"]; ok { hasDrop = true }
				if v, ok := expr["counter"]; ok {
					var c struct { Packets, Bytes uint64 }
					if err := json.Unmarshal(v, &c); err != nil { return state, err }
					state.Packets += c.Packets
					state.Bytes += c.Bytes
					hasCounter = true
				}
			}
			if !hasCounter || hasDrop != (parts[2] == "filter") { return state, fmt.Errorf("unexpected Anti-DPI verdict or counter") }
			state.hash, state.Actual = parts[1], parts[2]
			count++
		}
	}
	if !chainSeen || count < 1 || count > 2 { return state, fmt.Errorf("unrecognized Anti-DPI table layout") }
	return state, nil
}

func inspectAntiDPINFT(ctx context.Context, binary string) (AntiDPIRuntime, error) {
	state := AntiDPIRuntime{Backend: "nftables", Actual: "off"}
	tables, err := runFirewallCommand(ctx, binary, "list", "tables")
	if err != nil { state.Actual = "unknown"; return state, err }
	if !gatewayTablePresent(tables, "inet", antidpi.NFTTable) { return state, nil }
	raw, err := runFirewallCommand(ctx, binary, "-j", "list", "chain", "inet", antidpi.NFTTable, antidpi.NFTChain)
	if err != nil { state.Actual = "unknown"; state.present = true; return state, err }
	return parseAntiDPINFTState(raw)
}

func applyAntiDPINFT(ctx context.Context, binary, script string) error {
	for _, args := range [][]string{{"-c", "-f", "-"}, {"-f", "-"}} {
		cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(cmdCtx, binary, args...)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			message := strings.TrimSpace(string(out))
			if len(message) > 1024 { message = message[:1024] }
			return fmt.Errorf("Anti-DPI nft transaction: %w: %s", err, message)
		}
	}
	return nil
}

// Caller holds firewallMu. Changing mode does not rewrite other tables.
func reconcileAntiDPIModeLocked(ctx context.Context, mode string) error {
	binary, err := exec.LookPath("nft")
	if err != nil {
		if mode == "off" { return nil }
		return fmt.Errorf("native nftables is required")
	}
	state, err := inspectAntiDPINFT(ctx, binary)
	if err != nil { return err }
	remove := func() error {
		if !state.present { return nil }
		return applyAntiDPINFT(ctx, binary, "delete table inet "+antidpi.NFTTable+"\n")
	}
	if mode == "off" { return remove() }
	plan, err := antiDPIPlan(mode)
	if err != nil { return err }
	if len(plan.Ports) == 0 || len(plan.Networks) == 0 { return remove() }
	script, hash, err := antidpi.NFTScript(plan, state.present)
	if err != nil { return err }
	if state.hash == hash && state.Actual == mode { return nil }
	return applyAntiDPINFT(ctx, binary, script)
}

func SetAntiDPIMode(ctx context.Context, mode string) error {
	if mode != "off" && mode != "observe" && mode != "filter" { return fmt.Errorf("invalid Anti-DPI mode") }
	firewallMu.Lock()
	defer firewallMu.Unlock()
	old, err := antiDPIMode()
	if err != nil { return err }
	if err := reconcileAntiDPIModeLocked(ctx, mode); err != nil { return err }
	if err := (&SettingService{}).setString(antiDPIModeKey, mode); err != nil {
		rollback, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if rollbackErr := reconcileAntiDPIModeLocked(rollback, old); rollbackErr != nil {
			return fmt.Errorf("save mode: %w; rollback: %v", err, rollbackErr)
		}
		return err
	}
	return nil
}

func ReconcileAntiDPI(ctx context.Context) error {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	mode, err := antiDPIMode()
	if err != nil { return err }
	return reconcileAntiDPIModeLocked(ctx, mode)
}

func GetAntiDPIRuntime() AntiDPIRuntime {
	mode, err := antiDPIMode()
	status := AntiDPIRuntime{Mode: mode, Actual: "unknown"}
	if err != nil { status.Error = err.Error(); return status }
	binary, err := exec.LookPath("nft")
	if err != nil {
		status.Backend = "unsupported"
		if mode == "off" { status.Actual = "off" } else { status.Error = "native nftables is required" }
		return status
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err = inspectAntiDPINFT(ctx, binary)
	status.Mode = mode
	if err != nil { status.Error = err.Error() }
	return status
}
