package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
)

const antiDPIBackendKey = "antiDPIBackendV1"

type antiDPILegacyTools struct {
	iptables [2]string
	restore  [2]string
	ipset    string
}

func findAntiDPILegacyTools() (antiDPILegacyTools, error) {
	var tools antiDPILegacyTools
	var err error
	// Use explicit legacy binaries, never mix iptables-nft and native nft.
	for i, name := range []string{"iptables-legacy", "ip6tables-legacy"} {
		tools.iptables[i], err = exec.LookPath(name)
		if err != nil {
			return tools, err
		}
		tools.restore[i], err = exec.LookPath(name + "-restore")
		if err != nil {
			return tools, err
		}
	}
	tools.ipset, err = exec.LookPath("ipset")
	return tools, err
}

// A persisted backend prevents silently moving rules to another subsystem.
func antiDPIBackend(mode string) (string, error) {
	saved, err := firewallSetting(antiDPIBackendKey, "")
	if err != nil {
		return "", err
	}
	if saved == "iptables-legacy" || saved == "nftables" {
		return saved, nil
	}
	if saved != "" {
		return "", fmt.Errorf("invalid saved Anti-DPI backend")
	}
	if _, err := exec.LookPath("nft"); err == nil {
		return "nftables", nil
	}
	if mode != "off" {
		return "", fmt.Errorf("previous nftables backend unavailable; restore nft before switching")
	}
	if _, err := findAntiDPILegacyTools(); err == nil {
		return "iptables-legacy", nil
	}
	return "unsupported", nil
}

type antiDPILegacyState struct {
	present      bool
	hookPosition int
	rules        []string
	sets         []string
	hash         string
	mode         string
	packets      uint64
	bytes        uint64
	geoPackets   uint64
	geoBytes     uint64
	geoRules     []bool
}

func legacyHookRule() string {
	return "-A INPUT -m comment --comment " + antidpi.LegacyHook + " -j " + antidpi.LegacyChain
}

func legacyRuleComment(args []string) string {
	for i := 2; i+1 < len(args); i++ {
		if args[i] == "--comment" {
			return args[i+1]
		}
	}
	return ""
}

// Only recognized generated rules and an exact owned jump may be changed.
// Unexpected references or a foreign chain with the same name are errors.
func parseAntiDPILegacyState(raw string, family int) (antiDPILegacyState, error) {
	var state antiDPILegacyState
	inputPosition := 0
	for line := range strings.SplitSeq(raw, "\n") {
		args, err := firewallRuleWords(line)
		if err != nil {
			return state, err
		}
		if len(args) < 2 {
			continue
		}
		if args[0] == "-N" && args[1] == antidpi.LegacyChain {
			state.present = true
			continue
		}
		if args[0] != "-A" {
			continue
		}
		if args[1] == "INPUT" {
			inputPosition++
		}
		if args[1] != antidpi.LegacyChain {
			for i := 2; i+1 < len(args); i++ {
				if (args[i] == "-j" || args[i] == "-g") && args[i+1] == antidpi.LegacyChain {
					if state.hookPosition != 0 || !slices.Equal(args, strings.Fields(legacyHookRule())) {
						return state, fmt.Errorf("foreign Anti-DPI chain reference")
					}
					state.hookPosition = inputPosition
				}
			}
			continue
		}
		comment := legacyRuleComment(args)
		parts := strings.Split(comment, ":")
		geo := len(parts) == 4 && parts[3] == "geo"
		if (len(parts) != 3 && !geo) || parts[0]+":" != antidpi.NFTOwner || len(parts[1]) != 64 || (parts[2] != "observe" && parts[2] != "filter") {
			return state, fmt.Errorf("foreign Anti-DPI chain rule")
		}
		if _, err := hex.DecodeString(parts[1]); err != nil {
			return state, err
		}
		if state.hash != "" && (state.hash != parts[1] || state.mode != parts[2]) {
			return state, fmt.Errorf("mixed Anti-DPI rule generation")
		}
		state.hash, state.mode = parts[1], parts[2]
		deny := antidpi.LegacySetName(state.hash, family, false)
		allow := antidpi.LegacySetName(state.hash, family, true)
		// Compare the complete token sequence after extracting the port group.
		// iptables -S may quote the comment; the tokenizer removes those quotes.
		ports := ""
		for i := 2; i+1 < len(args); i++ {
			if args[i] == "--dports" {
				ports = args[i+1]
			}
		}
		portList := strings.Split(ports, ",")
		if len(portList) < 1 || len(portList) > 15 {
			return state, fmt.Errorf("invalid legacy port group")
		}
		for _, value := range portList {
			port, err := strconv.Atoi(value)
			if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != value {
				return state, fmt.Errorf("invalid legacy port")
			}
		}
		prefix := "-A " + antidpi.LegacyChain + " ! -i lo -p tcp -m tcp --tcp-flags RST RST -m multiport --dports " + ports + " -m set --match-set " + deny + " src"
		if geo {
			deny = antidpi.LegacyGeoSetName(state.hash, family)
			prefix = "-A " + antidpi.LegacyChain + " ! -i lo -p tcp -m tcp --tcp-flags FIN,SYN,RST,ACK SYN -m multiport --dports " + ports + " -m conntrack --ctstate NEW -m set --match-set " + deny + " src"
		}
		suffix := " -m comment --comment " + comment
		if state.mode == "filter" {
			suffix += " -j DROP"
		}
		if !slices.Equal(args, strings.Fields(prefix+suffix)) && !slices.Equal(args, strings.Fields(prefix+" -m set ! --match-set "+allow+" src"+suffix)) {
			return state, fmt.Errorf("unexpected Anti-DPI rule layout")
		}
		if !slices.Contains(state.sets, deny) {
			state.sets = append(state.sets, deny)
		}
		if slices.Contains(args, allow) && !slices.Contains(state.sets, allow) {
			state.sets = append(state.sets, allow)
		}
		state.rules = append(state.rules, strings.Join(args, " "))
		state.geoRules = append(state.geoRules, geo)
	}
	if state.present != (state.hookPosition != 0) || state.present != (len(state.rules) != 0) {
		return state, fmt.Errorf("incomplete or foreign Anti-DPI chain")
	}
	return state, nil
}

func inspectAntiDPILegacyFamily(ctx context.Context, binary string, family int, counters bool) (antiDPILegacyState, error) {
	raw, err := runFirewallCommand(ctx, binary, "-w", "5", "-S")
	if err != nil {
		return antiDPILegacyState{}, err
	}
	state, err := parseAntiDPILegacyState(raw, family)
	if err != nil || !state.present || !counters {
		return state, err
	}
	out, err := runFirewallCommand(ctx, binary, "-w", "5", "-L", antidpi.LegacyChain, "-n", "-v", "-x")
	if err != nil {
		return state, err
	}
	count := 0
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		p, pe := strconv.ParseUint(fields[0], 10, 64)
		b, be := strconv.ParseUint(fields[1], 10, 64)
		if pe == nil && be == nil {
			if count >= len(state.geoRules) {
				return state, fmt.Errorf("unexpected legacy counter")
			}
			if state.geoRules[count] {
				state.geoPackets += p
				state.geoBytes += b
			} else {
				state.packets += p
				state.bytes += b
			}
			count++
		}
	}
	if count != len(state.rules) {
		return state, fmt.Errorf("legacy counters do not match rules")
	}
	return state, nil
}

func legacyRestoreScript(old antiDPILegacyState, rules []string, position int) string {
	if !old.present && len(rules) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("*filter\n")
	if old.present {
		b.WriteString(strings.Replace(legacyHookRule(), "-A ", "-D ", 1) + "\n")
		b.WriteString("-F " + antidpi.LegacyChain + "\n")
	} else {
		b.WriteString("-N " + antidpi.LegacyChain + "\n")
	}
	if len(rules) == 0 {
		b.WriteString("-X " + antidpi.LegacyChain + "\n")
	} else {
		for _, rule := range rules {
			b.WriteString(rule + "\n")
		}
		if position < 1 {
			position = 1
		}
		b.WriteString(strings.Replace(legacyHookRule(), "-A INPUT ", fmt.Sprintf("-I INPUT %d ", position), 1) + "\n")
	}
	b.WriteString("COMMIT\n")
	return b.String()
}

func antiDPILegacyCommand(ctx context.Context, binary, input string, args ...string) error {
	commandCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(commandCtx, binary, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(out))
		if len(message) > 1024 {
			message = message[:1024]
		}
		return fmt.Errorf("%s: %w: %s", binary, err, message)
	}
	return nil
}

func applyAntiDPILegacyRestore(ctx context.Context, binary, script string, test bool) error {
	if script == "" {
		return nil
	}
	args := []string{"--wait", "5", "--noflush"}
	if test {
		args = append(args, "--test")
	}
	return antiDPILegacyCommand(ctx, binary, script, args...)
}

func createAntiDPILegacySet(ctx context.Context, binary string, set antidpi.LegacySet) (bool, error) {
	// No -exist: never reuse an unexpected set with a colliding name.
	maxelem := strconv.Itoa(max(65536, len(set.Entries)+1024))
	if err := antiDPILegacyCommand(ctx, binary, "", "create", set.Name, "hash:net", "family", set.Family, "maxelem", maxelem); err != nil {
		return false, err
	}
	var data strings.Builder
	for _, entry := range set.Entries {
		fmt.Fprintf(&data, "add %s %s\n", set.Name, entry)
	}
	return true, antiDPILegacyCommand(ctx, binary, data.String(), "restore")
}

func reconcileAntiDPILegacy(ctx context.Context, mode string, requireActive bool, policy antidpi.Policy) error {
	tools, err := findAntiDPILegacyTools()
	if err != nil {
		return err
	}
	var old [2]antiDPILegacyState
	for i, binary := range tools.iptables {
		old[i], err = inspectAntiDPILegacyFamily(ctx, binary, 4+2*i, false)
		if err != nil {
			return err
		}
	}
	var next [2]antidpi.LegacyFamily
	hash := ""
	var planErr error
	if mode != "off" {
		plan, err := antiDPIPlan(mode, policy)
		if err == nil && (len(plan.Ports) == 0 || len(plan.Networks) == 0) {
			err = fmt.Errorf("no eligible TCP inbounds or validated networks")
		}
		if err == nil {
			next, hash, err = antidpi.LegacyPlan(plan)
		}
		if err != nil {
			if requireActive {
				return err
			}
			planErr = err
			next = [2]antidpi.LegacyFamily{}
			hash = ""
		}
	}
	var scripts [2]string
	var created []string
	var changed [2]bool
	cleanup := func(names []string) error {
		c, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var failures []error
		for _, name := range names {
			if err := antiDPILegacyCommand(c, tools.ipset, "", "destroy", name); err != nil {
				failures = append(failures, err)
			}
		}
		return errors.Join(failures...)
	}
	for i := range next {
		if old[i].present && old[i].hash == hash && old[i].mode == mode && old[i].hookPosition == 1 && slices.Equal(old[i].rules, next[i].Rules) {
			continue
		}
		if !old[i].present && len(next[i].Rules) == 0 {
			continue
		}
		changed[i] = true
		for _, set := range next[i].Sets {
			if slices.Contains(old[i].sets, set.Name) {
				continue
			}
			made, err := createAntiDPILegacySet(ctx, tools.ipset, set)
			if made {
				created = append(created, set.Name)
			}
			if err != nil {
				return errors.Join(err, cleanup(created))
			}
		}
		scripts[i] = legacyRestoreScript(old[i], next[i].Rules, 1)
		if err := applyAntiDPILegacyRestore(ctx, tools.restore[i], scripts[i], true); err != nil {
			return errors.Join(err, cleanup(created))
		}
	}
	var applied []int
	for i := range scripts {
		if !changed[i] {
			continue
		}
		if err := applyAntiDPILegacyRestore(ctx, tools.restore[i], scripts[i], false); err != nil {
			// A restore may have committed even if the caller was cancelled.
			// Re-inspect both affected families before attempting scoped rollback.
			c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			var failures []error
			for _, j := range append(applied, i) {
				state, inspectErr := inspectAntiDPILegacyFamily(c, tools.iptables[j], 4+2*j, false)
				if inspectErr != nil {
					failures = append(failures, inspectErr)
					continue
				}
				if state.present == old[j].present && state.hash == old[j].hash && state.hookPosition == old[j].hookPosition && slices.Equal(state.rules, old[j].rules) {
					continue
				}
				if e := applyAntiDPILegacyRestore(c, tools.restore[j], legacyRestoreScript(state, old[j].rules, old[j].hookPosition), false); e != nil {
					failures = append(failures, e)
				}
			}
			// Referenced sets cannot be destroyed; retain them if rollback failed.
			if len(failures) == 0 {
				failures = append(failures, cleanup(created))
			}
			return errors.Join(append(failures, err)...)
		}
		applied = append(applied, i)
	}
	var obsolete []string
	for i := range old {
		if !changed[i] {
			continue
		}
		for _, name := range old[i].sets {
			keep := false
			for _, set := range next[i].Sets {
				if set.Name == name {
					keep = true
					break
				}
			}
			if !keep {
				obsolete = append(obsolete, name)
			}
		}
	}
	// Rules have already committed in both families. Failure to destroy an
	// obsolete set must not make the caller persist the old rule mode.
	if len(obsolete) != 0 {
		if cleanupErr := cleanup(obsolete); cleanupErr != nil {
			recordAntiDPIWarning(fmt.Errorf("obsolete ipset cleanup: %w", cleanupErr))
			logger.Debug("Anti-DPI obsolete ipset cleanup:", cleanupErr)
		} else {
			recordAntiDPIWarning(nil)
		}
	}
	return planErr
}

func getAntiDPILegacyRuntime(ctx context.Context) (AntiDPIRuntime, error) {
	state := AntiDPIRuntime{Backend: "iptables-legacy", Actual: "off"}
	tools, err := findAntiDPILegacyTools()
	if err != nil {
		state.Actual = "unknown"
		return state, err
	}
	for i, binary := range tools.iptables {
		s, err := inspectAntiDPILegacyFamily(ctx, binary, 4+2*i, true)
		if err != nil {
			state.Actual = "unknown"
			return state, err
		}
		if !s.present {
			continue
		}
		if state.present && (state.hash != s.hash || state.Actual != s.mode) {
			state.Actual = "unknown"
			return state, fmt.Errorf("IPv4/IPv6 Anti-DPI generations differ")
		}
		state.present, state.hash, state.Actual = true, s.hash, s.mode
		if i == 0 {
			state.IPv4 = true
		} else {
			state.IPv6 = true
		}
		state.Packets += s.packets
		state.Bytes += s.bytes
		state.GeoPackets += s.geoPackets
		state.GeoBytes += s.geoBytes
		state.GeoActive = state.GeoActive || slices.Contains(s.geoRules, true)
	}
	return state, nil
}
