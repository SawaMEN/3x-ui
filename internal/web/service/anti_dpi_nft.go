package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
)

const antiDPIModeKey = "antiDPIModeV1"

var (
	antiDPIErrorMu     sync.Mutex
	antiDPILastError   string
	antiDPILastWarning string
	antiDPILastCheck   time.Time
	antiDPILastSuccess time.Time
)

func recordAntiDPIWarning(err error) {
	antiDPIErrorMu.Lock()
	defer antiDPIErrorMu.Unlock()
	antiDPILastWarning = ""
	if err != nil {
		antiDPILastWarning = err.Error()
	}
}

func lastAntiDPIWarning() string {
	antiDPIErrorMu.Lock()
	defer antiDPIErrorMu.Unlock()
	return antiDPILastWarning
}

func recordAntiDPIError(err error) {
	antiDPIErrorMu.Lock()
	defer antiDPIErrorMu.Unlock()
	antiDPILastCheck = time.Now().UTC()
	antiDPILastError = ""
	if err != nil {
		antiDPILastError = err.Error()
	} else {
		antiDPILastSuccess = antiDPILastCheck
	}
}

func lastAntiDPIError() string {
	antiDPIErrorMu.Lock()
	defer antiDPIErrorMu.Unlock()
	return antiDPILastError
}

type AntiDPIRuntime struct {
	Mode        string    `json:"mode"`
	Actual      string    `json:"actual"`
	Backend     string    `json:"backend"`
	Packets     uint64    `json:"packets"`
	Bytes       uint64    `json:"bytes"`
	Error       string    `json:"error,omitempty"`
	Warning     string    `json:"warning,omitempty"`
	GeoPackets  uint64    `json:"geoPackets"`
	GeoBytes    uint64    `json:"geoBytes"`
	GeoActive   bool      `json:"geoActive"`
	IPv4        bool      `json:"ipv4"`
	IPv6        bool      `json:"ipv6"`
	LastCheck   time.Time `json:"lastCheck"`
	LastSuccess time.Time `json:"lastSuccess"`
	Generation  string    `json:"generation,omitempty"`
	hash        string
	present     bool
}

func antiDPIMode() (string, error) {
	mode, err := firewallSetting(antiDPIModeKey, "off")
	if err != nil {
		return "", err
	}
	if mode != "off" && mode != "observe" && mode != "filter" {
		return "", fmt.Errorf("invalid saved Anti-DPI mode")
	}
	return mode, nil
}

// Restrict protection to actual local TCP inbound ports. Administrative,
// manual and shared port ranges take precedence, even if an inbound overlaps.
func antiDPIPorts(rules []FirewallRule) []int {
	// Difference array marks all excluded port ranges in linear time.
	// Avoid scanning every firewall rule for every local inbound.
	var excluded [65537]int
	for _, rule := range rules {
		if rule.Source == "inbound" || rule.Protocol != "tcp" {
			continue
		}
		lo, hi := rule.Port, rule.Port
		if rule.PortRange != "" {
			parts := strings.FieldsFunc(rule.PortRange, func(r rune) bool { return r == '-' || r == ':' })
			if len(parts) != 2 {
				return nil
			}
			var e1, e2 error
			lo, e1 = strconv.Atoi(parts[0])
			hi, e2 = strconv.Atoi(parts[1])
			if e1 != nil || e2 != nil {
				return nil
			}
		}
		if lo < 1 || hi > 65535 || lo > hi {
			return nil
		}
		excluded[lo]++
		excluded[hi+1]--
	}
	for p := 1; p <= 65535; p++ {
		excluded[p] += excluded[p-1]
	}
	var ports []int
	for _, rule := range rules {
		if rule.Source == "inbound" && rule.Protocol == "tcp" && rule.PortRange == "" && rule.Port >= 1 && rule.Port <= 65535 && excluded[rule.Port] == 0 {
			ports = append(ports, rule.Port)
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

func antiDPIPlan(mode string, policy antidpi.Policy) (antidpi.NFTPlan, error) {
	plan := antidpi.NFTPlan{Mode: mode, Allow: policy.Allow, Networks: slices.Clone(policy.Deny)}
	rules, err := (&FirewallService{}).managedDesiredRules(true, rememberedFirewallSafetyPort())
	if err != nil {
		return plan, err
	}
	plan.Ports = antidpi.RestrictPorts(antiDPIPorts(rules), policy.Ports)
	settings, err := readAntiDPISourceSettings()
	if err != nil {
		return plan, err
	}
	if settings.GeoNew && len(policy.Ports) == 0 {
		return plan, fmt.Errorf("GeoIP new connections require explicitly selected inbound ports")
	}
	for _, source := range allAntiDPISources(settings) {
		if !antiDPISourceEnabled(settings, source.ID) {
			continue
		}
		cache, err := readAntiDPICache(source.ID)
		if err != nil {
			return plan, err
		}
		if len(cache.Entries) == 0 {
			return plan, fmt.Errorf("%s has no validated cache; update sources first", source.ID)
		}
		if antidpi.CountrySourceFamily(source.ID) != 0 && settings.GeoAction == "allow" {
			plan.Allow = append(plan.Allow, cache.Entries...)
		} else {
			plan.Networks = append(plan.Networks, cache.Entries...)
			if settings.GeoNew && antidpi.CountrySourceFamily(source.ID) != 0 {
				plan.GeoNew = append(plan.GeoNew, cache.Entries...)
			}
		}
		if len(plan.Networks) > 2*antidpi.MaxSourceEntries+antidpi.MaxPolicyEntries || len(plan.Allow) > 2*antidpi.MaxSourceEntries+antidpi.MaxPolicyEntries {
			return plan, fmt.Errorf("combined source limit exceeded")
		}
	}
	return plan, nil
}

// Only accept our marked rule layout. An unrelated table using the reserved
// name must not be overwritten. Counters reflect the current rule generation.
func parseAntiDPINFTState(raw string) (state AntiDPIRuntime, err error) {
	state = AntiDPIRuntime{Backend: "nftables", Actual: "unknown", present: true}
	defer func() {
		if err != nil {
			// A partially parsed rule layout must never be shown as active.
			state = AntiDPIRuntime{Backend: "nftables", Actual: "unknown", present: true}
		}
	}()
	var doc struct {
		Nftables []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return state, err
	}
	count, geoCount := 0, 0
	chainSeen, tableSeen := false, false
	sets := map[string]bool{}
	for _, item := range doc.Nftables {
		for kind := range item {
			switch kind {
			case "metainfo", "table", "chain", "set", "rule":
			default:
				return state, fmt.Errorf("unexpected object in Anti-DPI table")
			}
		}
		if raw, ok := item["table"]; ok {
			var table struct{ Family, Name string }
			if err := json.Unmarshal(raw, &table); err != nil || tableSeen || table.Family != "inet" || table.Name != antidpi.NFTTable {
				return state, fmt.Errorf("unexpected Anti-DPI table")
			}
			tableSeen = true
		}
		if raw, ok := item["set"]; ok {
			var set struct{ Family, Table, Name, Type string }
			if err := json.Unmarshal(raw, &set); err != nil || set.Family != "inet" || set.Table != antidpi.NFTTable || sets[set.Name] {
				return state, fmt.Errorf("unexpected Anti-DPI set")
			}
			validIPv4Set := set.Type == "ipv4_addr" && (set.Name == "networks4" || set.Name == "allow4" || set.Name == "geo4")
			validIPv6Set := set.Type == "ipv6_addr" && (set.Name == "networks6" || set.Name == "allow6" || set.Name == "geo6")
			if !validIPv4Set && !validIPv6Set {
				return state, fmt.Errorf("unexpected Anti-DPI set")
			}
			sets[set.Name] = true
		}
		if raw, ok := item["chain"]; ok {
			var chain struct {
				Family, Table, Name, Hook, Policy string
				Prio                              int
			}
			if err := json.Unmarshal(raw, &chain); err != nil || chainSeen || chain.Family != "inet" || chain.Table != antidpi.NFTTable || chain.Name != antidpi.NFTChain || chain.Hook != "input" || chain.Policy != "accept" || chain.Prio != 90 {
				return state, fmt.Errorf("unexpected Anti-DPI chain")
			}
			chainSeen = true
		}
		if raw, ok := item["rule"]; ok {
			var rule struct {
				Family, Table, Chain, Comment string
				Expr                          []map[string]json.RawMessage
			}
			if err := json.Unmarshal(raw, &rule); err != nil {
				return state, err
			}
			parts := strings.Split(rule.Comment, ":")
			geo := len(parts) == 4 && parts[3] == "geo"
			if rule.Family != "inet" || rule.Table != antidpi.NFTTable || rule.Chain != antidpi.NFTChain || (len(parts) != 3 && !geo) || parts[0]+":" != antidpi.NFTOwner || len(parts[1]) != 64 || (parts[2] != "observe" && parts[2] != "filter") {
				return state, fmt.Errorf("unrecognized rule in Anti-DPI table")
			}
			if _, err := hex.DecodeString(parts[1]); err != nil {
				return state, err
			}
			if count+geoCount != 0 && (state.hash != parts[1] || state.Actual != parts[2]) {
				return state, fmt.Errorf("inconsistent Anti-DPI generation")
			}
			hasDrop, hasCounter := false, false
			for _, expr := range rule.Expr {
				if _, ok := expr["drop"]; ok {
					hasDrop = true
				}
				if v, ok := expr["counter"]; ok {
					var c struct{ Packets, Bytes uint64 }
					if err := json.Unmarshal(v, &c); err != nil {
						return state, err
					}
					if geo {
						state.GeoPackets += c.Packets
						state.GeoBytes += c.Bytes
					} else {
						state.Packets += c.Packets
						state.Bytes += c.Bytes
					}
					hasCounter = true
				}
			}
			if !hasCounter || hasDrop != (parts[2] == "filter") {
				return state, fmt.Errorf("unexpected Anti-DPI verdict or counter")
			}
			state.hash, state.Actual = parts[1], parts[2]
			if geo {
				geoCount++
			} else {
				count++
			}
		}
	}
	networkSets := 0
	state.IPv4, state.IPv6 = sets["networks4"], sets["networks6"]
	if state.IPv4 {
		networkSets++
	}
	if state.IPv6 {
		networkSets++
	}
	expectedGeo := 0
	if sets["geo4"] {
		expectedGeo++
	}
	if sets["geo6"] {
		expectedGeo++
	}
	state.GeoActive = geoCount > 0
	if geoCount != expectedGeo || (sets["geo4"] && !state.IPv4) || (sets["geo6"] && !state.IPv6) {
		return state, fmt.Errorf("unrecognized GeoIP layout")
	}
	if !tableSeen || !chainSeen || count < 1 || count > 2 || count != networkSets || (sets["allow4"] && !sets["networks4"]) || (sets["allow6"] && !sets["networks6"]) {
		return state, fmt.Errorf("unrecognized Anti-DPI table layout")
	}
	return state, nil
}

func inspectAntiDPINFT(ctx context.Context, binary string) (AntiDPIRuntime, error) {
	state := AntiDPIRuntime{Backend: "nftables", Actual: "off"}
	tables, err := runFirewallCommand(ctx, binary, "list", "tables")
	if err != nil {
		state.Actual = "unknown"
		return state, err
	}
	if !gatewayTablePresent(tables, "inet", antidpi.NFTTable) {
		return state, nil
	}
	raw, err := runFirewallCommand(ctx, binary, "-j", "-t", "list", "table", "inet", antidpi.NFTTable)
	if err != nil {
		state.Actual = "unknown"
		state.present = true
		return state, err
	}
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
			if len(message) > 1024 {
				message = message[:1024]
			}
			return fmt.Errorf("Anti-DPI nft transaction: %w: %s", err, message)
		}
	}
	return nil
}

// Caller holds firewallMu. Changing mode does not rewrite other tables.
func reconcileAntiDPIModeLocked(ctx context.Context, mode string, requireActive bool) error {
	if mode == "off" {
		return reconcileAntiDPIPolicyLocked(ctx, mode, requireActive, antidpi.Policy{})
	}
	policy, err := readAntiDPIPolicy()
	if err != nil {
		return err
	}
	return reconcileAntiDPIPolicyLocked(ctx, mode, requireActive, policy.Current)
}

func reconcileAntiDPIPolicyLocked(ctx context.Context, mode string, requireActive bool, policy antidpi.Policy) error {
	currentMode, err := antiDPIMode()
	if err != nil {
		return err
	}
	backend, err := antiDPIBackend(currentMode)
	if err != nil {
		return err
	}
	if backend == "unsupported" {
		if mode == "off" {
			return nil
		}
		return fmt.Errorf("no supported Anti-DPI backend")
	}
	if mode != "off" {
		saved, err := firewallSetting(antiDPIBackendKey, "")
		if err != nil {
			return err
		}
		if saved != backend {
			if err := (&SettingService{}).setString(antiDPIBackendKey, backend); err != nil {
				return err
			}
		}
	}
	if backend == "iptables-legacy" {
		return reconcileAntiDPILegacy(ctx, mode, requireActive, policy)
	}
	return reconcileAntiDPINFT(ctx, mode, requireActive, policy)
}

func reconcileAntiDPINFT(ctx context.Context, mode string, requireActive bool, policy antidpi.Policy) error {
	binary, err := exec.LookPath("nft")
	if err != nil {
		return fmt.Errorf("native nftables is required: %w", err)
	}
	state, err := inspectAntiDPINFT(ctx, binary)
	if err != nil {
		return err
	}
	remove := func() error {
		if !state.present {
			return nil
		}
		return applyAntiDPINFT(ctx, binary, "delete table inet "+antidpi.NFTTable+"\n")
	}
	if mode == "off" {
		return remove()
	}
	plan, err := antiDPIPlan(mode, policy)
	if err != nil {
		if requireActive {
			return err
		}
		// The cached data normally survives download errors. If the plan itself
		// is invalid, do not retain rules targeting potentially repurposed ports.
		return errors.Join(err, remove())
	}
	if len(plan.Ports) == 0 || len(plan.Networks) == 0 {
		err := fmt.Errorf("no eligible TCP inbounds or validated networks")
		if requireActive {
			return err
		}
		return errors.Join(err, remove())
	}
	script, hash, err := antidpi.NFTScript(plan, state.present)
	if err != nil {
		if requireActive {
			return err
		}
		return errors.Join(err, remove())
	}
	if state.hash == hash && state.Actual == mode {
		return nil
	}
	return applyAntiDPINFT(ctx, binary, script)
}

func SetAntiDPIMode(ctx context.Context, mode string) (result error) {
	defer func() { recordAntiDPIError(result) }()
	if mode != "off" && mode != "observe" && mode != "filter" {
		return fmt.Errorf("invalid Anti-DPI mode")
	}
	firewallMu.Lock()
	defer firewallMu.Unlock()
	old, err := antiDPIMode()
	if err != nil {
		return err
	}
	if err := reconcileAntiDPIModeLocked(ctx, mode, true); err != nil {
		return err
	}
	if err := (&SettingService{}).setString(antiDPIModeKey, mode); err != nil {
		rollback, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if rollbackErr := reconcileAntiDPIModeLocked(rollback, old, false); rollbackErr != nil {
			return fmt.Errorf("save mode: %w; rollback: %w", err, rollbackErr)
		}
		return err
	}
	// Only an explicit, successful disable releases the backend pin.
	if mode == "off" {
		if err := (&SettingService{}).setString(antiDPIBackendKey, ""); err != nil {
			return fmt.Errorf("rules disabled, but backend preference could not be cleared: %w", err)
		}
	}
	return nil
}

func ReconcileAntiDPI(ctx context.Context) (result error) {
	defer func() { recordAntiDPIError(result) }()
	firewallMu.Lock()
	defer firewallMu.Unlock()
	mode, err := antiDPIMode()
	if err != nil {
		return err
	}
	return reconcileAntiDPIModeLocked(ctx, mode, false)
}

func GetAntiDPIRuntime() (status AntiDPIRuntime) {
	// Avoid reading one family during a two-family legacy transaction.
	// Status callers do not own firewallMu; a busy reconciliation is
	// reported explicitly rather than blocking the UI behind an update.
	if !firewallMu.TryLock() {
		mode, err := antiDPIMode()
		status := AntiDPIRuntime{Mode: mode, Actual: "unknown", Warning: "firewall reconciliation in progress"}
		if err != nil {
			status.Error = err.Error()
		}
		return status
	}
	defer firewallMu.Unlock()
	defer func() {
		antiDPIErrorMu.Lock()
		status.LastCheck, status.LastSuccess = antiDPILastCheck, antiDPILastSuccess
		antiDPIErrorMu.Unlock()
		if status.Actual != "unknown" {
			status.Generation = status.hash
		}
	}()
	mode, err := antiDPIMode()
	status = AntiDPIRuntime{Mode: mode, Actual: "unknown"}
	if err != nil {
		status.Error = err.Error()
		return status
	}
	backend, err := antiDPIBackend(mode)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	if backend == "iptables-legacy" {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		status, err = getAntiDPILegacyRuntime(ctx)
		status.Mode = mode
		status.Warning = lastAntiDPIWarning()
		if err != nil {
			status.Error = err.Error()
		} else {
			status.Error = lastAntiDPIError()
		}
		return status
	}
	binary, err := exec.LookPath("nft")
	if err != nil {
		status.Backend = backend
		if mode == "off" && backend == "unsupported" {
			status.Actual = "off"
		} else {
			status.Error = "native nftables is required"
		}
		return status
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err = inspectAntiDPINFT(ctx, binary)
	status.Mode = mode
	status.Warning = lastAntiDPIWarning()
	if err != nil {
		status.Error = err.Error()
	} else {
		status.Error = lastAntiDPIError()
	}
	return status
}
