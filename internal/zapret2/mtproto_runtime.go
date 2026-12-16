package zapret2

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const mtprotoTable = "xui_telemt_zapret2"

// nft -n can print conntrack direction enum values numerically.
var nftMTProtoDirections = strings.NewReplacer(
	"ct direction 0 ", "ct direction original ",
	"ct direction 1 ", "ct direction reply ",
	"ct direction 0x00 ", "ct direction original ",
	"ct direction 0x01 ", "ct direction reply ",
)

type mtprotoWorker struct {
	*instance
	port    int
	queue   int
	profile string
}

var mtprotoState struct {
	sync.Mutex
	workers []mtprotoWorker
	plans   []MTProtoProfile
	stage   string
	bank    int
	helper  string
}

func MTProtoActiveProfiles() map[int]string {
	mtprotoState.Lock()
	defer mtprotoState.Unlock()
	result := make(map[int]string)
	for _, worker := range mtprotoState.workers {
		select {
		case <-worker.done:
		default:
			result[worker.port] = worker.profile
		}
	}
	return result
}

// The component installer must not replace files used by either runtime.
func MTProtoVerifiedProfiles(ctx context.Context) map[int]string {
	mtprotoState.Lock()
	defer mtprotoState.Unlock()
	result := make(map[int]string)
	if len(mtprotoState.workers) == 0 {
		return result
	}
	out, err := exec.CommandContext(ctx, "nft", "-n", "list", "table", "inet", mtprotoTable).CombinedOutput()
	if err != nil {
		return result
	}
	return verifiedMTProtoWorkers(string(out), mtprotoState.workers)
}

func verifiedMTProtoWorkers(rules string, workers []mtprotoWorker) map[int]string {
	result := make(map[int]string)
	// Verify the entire firewall layout first, then evaluate each process
	// independently. A dead worker must not hide another healthy port.
	if !verifyMTProtoRules(rules, workers) {
		return result
	}
	for _, w := range workers {
		select {
		case <-w.done:
		default:
			if w.profile == MTProtoProfileV3 || w.profile == MTProtoProfileV31 {
				raw, err := os.ReadFile(conntrackAccountingPath)
				if err != nil || strings.TrimSpace(string(raw)) != "1" {
					continue
				}
			}
			result[w.port] = w.profile
		}
	}
	return result
}

func MTProtoRunning() bool {
	return len(MTProtoActiveProfiles()) != 0
}

func normalizeMTProtoPlans(plans []MTProtoProfile) ([]MTProtoProfile, error) {
	out := append([]MTProtoProfile(nil), plans...)
	for _, p := range out {
		if len(p.Ports) != 1 || p.Ports[0] < 1 || p.Ports[0] > 65535 {
			return nil, errors.New("each MTProto worker requires one valid TCP port")
		}
	}
	if len(out) > 32 {
		return nil, errors.New("at most 32 advanced MTProto ports are supported")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ports[0] < out[j].Ports[0] })
	for i := 1; i < len(out); i++ {
		if out[i-1].Ports[0] == out[i].Ports[0] {
			return nil, fmt.Errorf("duplicate advanced MTProto port %d", out[i].Ports[0])
		}
	}
	return out, nil
}

func mtprotoTableExists(ctx context.Context) (bool, error) {
	out, err := exec.CommandContext(ctx, "nft", "list", "tables").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("inspect MTProto nftables: %w: %s", err, strings.TrimSpace(string(out)))
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Join(strings.Fields(line), " ") == "table inet "+mtprotoTable {
			return true, nil
		}
	}
	return false, nil
}

func mtprotoFirewallBatch(exists bool, workers []mtprotoWorker) string {
	var b strings.Builder
	if exists {
		fmt.Fprintf(&b, "delete table inet %s\n", mtprotoTable)
	}
	if len(workers) == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "add table inet %s\nadd set inet %s ports { type inet_service; }\n", mtprotoTable, mtprotoTable)
	ports := make([]string, 0, len(workers))
	for _, w := range workers {
		ports = append(ports, strconv.Itoa(w.port))
	}
	fmt.Fprintf(&b, "add element inet %s ports { %s }\n", mtprotoTable, strings.Join(ports, ", "))
	// Local listener traffic only: never forward traffic or process unrelated
	// egress. Synthetic packets must not loop back through the NFQUEUE.
	fmt.Fprintf(&b, "add chain inet %s input { type filter hook input priority mangle; policy accept; }\n", mtprotoTable)
	fmt.Fprintf(&b, "add chain inet %s output { type filter hook output priority mangle; policy accept; }\n", mtprotoTable)
	fmt.Fprintf(&b, "add chain inet %s generated { type filter hook output priority -401; policy accept; }\n", mtprotoTable)
	for _, w := range workers {
		// Only synthetic packets for new, explicitly selected local ports
		// skip conntrack; no global NOTRACK rule is installed.
		if w.profile == MTProtoProfileV6 || w.profile == MTProtoProfileV31 {
			fmt.Fprintf(&b, "add rule inet %s generated tcp sport %d meta mark & 0x40000000 != 0 counter notrack\n", mtprotoTable, w.port)
		}
		for _, direction := range []struct{ chain, port, ct string }{
			{"input", "dport", "original"}, {"output", "sport", "reply"},
		} {
			for _, match := range mtprotoQueueMatches(w, direction.port, direction.ct) {
				fmt.Fprintf(&b, "add rule inet %s %s meta mark & 0x40000000 == 0 %s queue num %d bypass\n", mtprotoTable, direction.chain, match, w.queue)
			}
		}
	}
	return b.String()
}

// Return the exact expected queue rules for a direction. v6 never queues
// incoming packets or established traffic; v3.1 bounds the data path and
// retains SYN/FIN/RST visibility for tracked local connections.
func mtprotoQueueMatches(w mtprotoWorker, port, direction string) []string {
	base := fmt.Sprintf("tcp %s %d ct direction %s", port, w.port, direction)
	switch w.profile {
	case MTProtoProfileV6:
		if direction != "reply" {
			return nil
		}
		return []string{base + " tcp flags & (syn | ack) == syn,ack counter"}
	case MTProtoProfileV31:
		limit := 4096
		if direction == "reply" {
			limit = 8192
		}
		return []string{
			base + " tcp flags & (fin | syn | rst) != 0 counter",
			fmt.Sprintf("%s tcp flags & (fin | syn | rst) == 0 ct %s bytes 0-%d ct %s packets 1-16 counter", base, direction, limit, direction),
		}
	default:
		return []string{mtprotoQueueMatch(w, port, direction)}
	}
}

func mtprotoQueueMatch(w mtprotoWorker, port, direction string) string {
	packetLimit := ""
	if w.profile == MTProtoProfileV3 {
		packetLimit = " ct " + direction + " packets 1-40"
	}
	return fmt.Sprintf("tcp %s %d ct direction %s%s counter", port, w.port, direction, packetLimit)
}

func stopMTProtoWorkers(workers []mtprotoWorker) {
	for _, w := range workers {
		stopInstance(w.instance)
	}
}

// The generated Lua contains only profile logic and numeric settings, no secrets.
// nfqws2 drops root privileges even during --dry-run. Keep the staging
// directory root-owned and non-writable to workers, but allow traversal.
func newMTProtoStage(root string) (string, error) {
	stage, err := os.MkdirTemp(root, ".mtproto-stage-")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(stage, 0o711); err != nil {
		_ = os.RemoveAll(stage)
		return "", fmt.Errorf("allow unprivileged Lua traversal: %w", err)
	}
	return stage, nil
}

func writeMTProtoLua(path, lua string) error {
	if err := os.WriteFile(path, []byte(lua), 0o600); err != nil {
		return err
	}
	// Explicit chmod also works with a restrictive panel umask.
	return os.Chmod(path, 0o644)
}

const conntrackAccountingPath = "/proc/sys/net/netfilter/nf_conntrack_acct"

// EnsureMTProtoConntrackAccounting is only called for explicitly requested
// Zapret2 V3. It enables the kernel's packet counters in the current network
// namespace, without modifying persistent sysctl files or flushing connections.
func EnsureMTProtoConntrackAccounting() error {
	if err := ensureMTProtoConntrackModule(conntrackAccountingPath, loadMTProtoConntrackModules); err != nil {
		return err
	}
	return ensureMTProtoConntrackAccounting(conntrackAccountingPath)
}

// A fresh Linux host may not expose the sysctl until conntrack is loaded.
// Never install packages, change persistent sysctl files, or unload modules.
func ensureMTProtoConntrackModule(path string, load func() error) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("Zapret2 v3: check conntrack availability: %w", err)
	}
	loadErr := load()
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("Zapret2 v3: conntrack unavailable: %w", errors.Join(err, loadErr))
	}
	return nil
}

func loadMTProtoConntrackModules() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var result error
	for _, module := range []string{"nf_conntrack", "nf_conntrack_netlink"} {
		if _, err := os.Stat(conntrackAccountingPath); err == nil {
			return nil
		}
		if out, err := exec.CommandContext(ctx, "modprobe", module).CombinedOutput(); err != nil {
			result = errors.Join(result, fmt.Errorf("modprobe %s: %w: %s", module, err, strings.TrimSpace(string(out))))
		}
	}
	return result
}

func ensureMTProtoConntrackAccounting(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("Zapret2 v3: read nf_conntrack_acct: %w", err)
	}
	switch strings.TrimSpace(string(raw)) {
	case "1":
		return nil
	case "0":
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return fmt.Errorf("Zapret2 v3: enable nf_conntrack_acct: %w", err)
		}
		_, writeErr := f.WriteString("1\n")
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return fmt.Errorf("Zapret2 v3: enable nf_conntrack_acct: %w", err)
		}
	default:
		return fmt.Errorf("Zapret2 v3: unexpected nf_conntrack_acct value %q", strings.TrimSpace(string(raw)))
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("Zapret2 v3: verify nf_conntrack_acct: %w", err)
	}
	if strings.TrimSpace(string(raw)) != "1" {
		return errors.New("Zapret2 v3: kernel did not enable nf_conntrack_acct")
	}
	return nil
}

func startMTProtoWorker(ctx context.Context, c MTProtoCandidate, port, queue int) (mtprotoWorker, error) {
	var empty mtprotoWorker
	root, err := filepath.Abs(Directory())
	if err != nil {
		return empty, err
	}
	binary := filepath.Join(root, "bin", "nfqws2")
	check := exec.CommandContext(ctx, binary, append([]string{"--dry-run"}, c.Args...)...)
	check.Dir = root
	if out, err := check.CombinedOutput(); err != nil {
		return empty, fmt.Errorf("MTProto %d profile validation: %w: %s", port, err, strings.TrimSpace(string(out)))
	}
	logDir := filepath.Join(Directory(), "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return empty, err
	}
	log, err := os.OpenFile(filepath.Join(logDir, fmt.Sprintf("mtproto-%d.log", port)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return empty, err
	}
	defer log.Close()
	runCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(runCtx, binary, c.Args...)
	cmd.Dir = root
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		cancel()
		return empty, err
	}
	w := mtprotoWorker{instance: &instance{cmd: cmd, done: make(chan struct{}), cancel: cancel}, port: port, queue: queue, profile: c.Profile.Profile}
	go func() { _ = cmd.Wait(); cancel(); close(w.done) }()
	select {
	case <-w.done:
		return empty, fmt.Errorf("MTProto %d NFQUEUE worker exited during startup", port)
	case <-ctx.Done():
		stopInstance(w.instance)
		return empty, ctx.Err()
	case <-time.After(150 * time.Millisecond):
		return w, nil
	}
}

func mtprotoWorkersHealthy(ctx context.Context, workers []mtprotoWorker) bool {
	for _, w := range workers {
		select {
		case <-w.done:
			return false
		default:
		}
	}
	out, err := exec.CommandContext(ctx, "nft", "-n", "list", "table", "inet", mtprotoTable).CombinedOutput()
	if err != nil {
		return false
	}
	return verifyMTProtoRules(string(out), workers)
}

// nft may reorder TCP flags and render the same numeric range in an
// equivalent form. Canonicalize only those known representations.
func canonicalMTProtoRule(line string) string {
	line = strings.Join(strings.Fields(line), " ")
	line = strings.NewReplacer(
		"(syn | fin | rst)", "(fin | syn | rst)",
		// nft -n prints flags numerically and simplifies mask comparisons.
		"tcp flags & (0x2 | 0x10) == 0x2 | 0x10 ", "tcp flags & (syn | ack) == syn,ack ",
		"tcp flags & (0x2 | 0x10) == 0x12 ", "tcp flags & (syn | ack) == syn,ack ",
		"tcp flags ! 0x1,0x2,0x4 ", "tcp flags & (fin | syn | rst) == 0 ",
		"tcp flags 0x1,0x2,0x4 ", "tcp flags & (fin | syn | rst) != 0 ",
		"tcp flags ! fin,syn,rst ", "tcp flags & (fin | syn | rst) == 0 ",
		"tcp flags fin,syn,rst ", "tcp flags & (fin | syn | rst) != 0 ",
		"syn | ack counter", "syn,ack counter",
		"syn, ack counter", "syn,ack counter",
		") == 0x0 ", ") == 0 ",
		") != 0x0 ", ") != 0 ",
		"bytes <= 4096", "bytes 0-4096",
		"bytes <= 8192", "bytes 0-8192",
		"meta mark & 0x40000000 == 0x00000000", "meta mark & 0x40000000 == 0",
		"meta mark & 0x40000000 != 0x00000000", "meta mark & 0x40000000 != 0",
	).Replace(line)
	return line
}

func verifyMTProtoRules(rules string, workers []mtprotoWorker) bool {
	rules = nftMTProtoDirections.Replace(rules)
	if !strings.Contains(rules, "hook input") || !strings.Contains(rules, "hook output") {
		return false
	}
	expected := 0
	for _, w := range workers {
		expected += len(mtprotoQueueMatches(w, "dport", "original")) + len(mtprotoQueueMatches(w, "sport", "reply"))
	}
	if len(regexp.MustCompile(`\bqueue\s`).FindAllString(rules, -1)) != expected {
		return false
	}
	for _, w := range workers {
		q := regexp.MustCompile(`\bqueue (?:num ` + strconv.Itoa(w.queue) + ` bypass|flags bypass to ` + strconv.Itoa(w.queue) + `|to ` + strconv.Itoa(w.queue) + ` bypass)(?:\s|$)`)
		inMatches := mtprotoQueueMatches(w, "dport", "original")
		outMatches := mtprotoQueueMatches(w, "sport", "reply")
		if len(q.FindAllString(rules, -1)) != len(inMatches)+len(outMatches) {
			return false
		}
		modern := w.profile == MTProtoProfileV6 || w.profile == MTProtoProfileV31
		if modern {
			// Verify the owned NOTRACK rule as well as the queue itself.
			found := false
			for _, raw := range strings.Split(rules, "\n") {
				line := canonicalMTProtoRule(raw)
				if strings.Contains(line, fmt.Sprintf("tcp sport %d meta mark & 0x40000000 != 0 counter ", w.port)) && strings.HasSuffix(line, "notrack") {
					found = true
				}
			}
			if !found || !regexp.MustCompile(`hook output priority (-401|raw - 101);`).MatchString(rules) {
				return false
			}
		}
		for _, match := range append(inMatches, outMatches...) {
			found := false
			for _, raw := range strings.Split(rules, "\n") {
				line := canonicalMTProtoRule(raw)
				if q.MatchString(line) && strings.Contains(line, match+" ") && (!modern || strings.Contains(line, "meta mark & 0x40000000 == 0 ")) {
					found = true
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

// ReconcileMTProtoProfiles stages a fresh generation on an alternate queue
// bank, then delegates the single firewall transaction to the existing MEKO
// helper. Old workers stay alive until the kernel accepts the entire switch.
func ReconcileMTProtoProfiles(ctx context.Context, helper string, plans []MTProtoProfile) (resultErr error) {
	plans, err := normalizeMTProtoPlans(plans)
	if err != nil {
		return err
	}
	// A download must not stall client traffic accounting or a lifecycle poll.
	if !installMu.TryLock() {
		return errors.New("Zapret2 component installation or update in progress")
	}
	defer installMu.Unlock()
	mtprotoState.Lock()
	defer mtprotoState.Unlock()
	return reconcileMTProtoProfilesLocked(ctx, helper, plans)
}

// The caller holds installMu and mtprotoState. This allows component
// maintenance to reuse the existing lifecycle without recursive locking.
func reconcileMTProtoProfilesLocked(ctx context.Context, helper string, plans []MTProtoProfile) (resultErr error) {
	if len(plans) == 0 && len(mtprotoState.workers) == 0 {
		if _, err := exec.LookPath("nft"); err != nil {
			return nil
		}
		if os.Geteuid() != 0 {
			return nil
		}
	}
	exists, err := mtprotoTableExists(ctx)
	if err != nil {
		return err
	}
	if len(plans) == 0 && len(mtprotoState.workers) == 0 && !exists {
		return nil
	}
	// A stale table after panel/worker failure must not permanently suppress
	// the legacy limiter. Recovery has its own context and keeps a healthy
	// previous generation if there is one.
	defer func() {
		if resultErr == nil {
			return
		}
		recovery, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if len(mtprotoState.workers) > 0 && workersMatchRequestedPorts(mtprotoState.workers, plans) && mtprotoWorkersHealthy(recovery, mtprotoState.workers) {
			return
		}
		present, err := mtprotoTableExists(recovery)
		if err != nil {
			resultErr = errors.Join(resultErr, err)
			return
		}
		if present {
			if err := commitMTProtoFirewall(recovery, helper, true, nil); err != nil {
				resultErr = errors.Join(resultErr, fmt.Errorf("restore MEKO V3: %w", err))
				return
			}
		}
		stopMTProtoWorkers(mtprotoState.workers)
		if mtprotoState.stage != "" {
			_ = os.RemoveAll(mtprotoState.stage)
		}
		mtprotoState.workers = nil
		mtprotoState.plans = nil
		mtprotoState.stage = ""
	}()
	if len(plans) > 0 && !Installed() {
		return errors.New("install Zapret2 using the existing component manager first")
	}
	for _, p := range plans {
		if p.Profile == MTProtoProfileV3 || p.Profile == MTProtoProfileV31 {
			if err := EnsureMTProtoConntrackAccounting(); err != nil {
				return err
			}
			break
		}
	}
	if reflect.DeepEqual(plans, mtprotoState.plans) && len(plans) > 0 && exists && mtprotoWorkersHealthy(ctx, mtprotoState.workers) {
		return nil
	}
	var fresh []mtprotoWorker
	stage := ""
	committed := false
	defer func() {
		if !committed {
			stopMTProtoWorkers(fresh)
			if stage != "" {
				_ = os.RemoveAll(stage)
			}
		}
	}()
	bank := 1 - mtprotoState.bank
	if len(plans) > 0 {
		root, absErr := filepath.Abs(Directory())
		if absErr != nil {
			return absErr
		}
		stage, err = newMTProtoStage(root)
		if err != nil {
			return err
		}
		for i, p := range plans {
			port, queue := p.Ports[0], MTProtoQueueStart+bank*32+i
			lua := filepath.Join(stage, fmt.Sprintf("%d.lua", port))
			c, err := PrepareMTProtoProfile(p, queue, lua)
			if err != nil {
				return err
			}
			if err = writeMTProtoLua(lua, c.Lua); err != nil {
				return err
			}
			w, err := startMTProtoWorker(ctx, c, port, queue)
			if err != nil {
				return err
			}
			fresh = append(fresh, w)
		}
	}
	if err := commitMTProtoFirewall(ctx, helper, exists, fresh); err != nil {
		return err
	}
	// Check the committed generation before freeing the previous queue bank.
	if len(fresh) > 0 && !mtprotoWorkersHealthy(ctx, fresh) {
		recovery, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		previous := mtprotoState.workers
		if !workersMatchRequestedPorts(previous, plans) {
			previous = nil
		}
		if err := commitMTProtoFirewall(recovery, helper, true, previous); err != nil {
			return errors.Join(errors.New("new MTProto generation failed verification"), err)
		}
		return errors.New("new MTProto generation failed verification; previous rules restored")
	}
	old, oldStage := mtprotoState.workers, mtprotoState.stage
	mtprotoState.workers, mtprotoState.plans, mtprotoState.stage, mtprotoState.bank = fresh, plans, stage, bank
	mtprotoState.helper = helper
	committed = true
	stopMTProtoWorkers(old)
	if oldStage != "" {
		_ = os.RemoveAll(oldStage)
	}
	return nil
}

func commitMTProtoFirewall(ctx context.Context, helper string, exists bool, workers []mtprotoWorker) error {
	ports := make([]string, 0, len(workers))
	for _, w := range workers {
		ports = append(ports, strconv.Itoa(w.port))
	}
	cmd := exec.CommandContext(ctx, "/bin/bash", helper, "switch-nft")
	// Never inherit administrative port overrides into the transaction.
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TELEMT_PORTS=") && !strings.HasPrefix(e, "TELEMT_MEKO_SWITCH_PORTS=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "TELEMT_MEKO_SWITCH_PORTS="+strings.Join(ports, ","))
	cmd.Stdin = strings.NewReader(mtprotoFirewallBatch(exists, workers))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("MTProto profile switch rejected: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// A removed or downgraded port must never retain an old advanced rule just
// because another candidate fails. Fall back to the currently desired V3 set.
func workersMatchRequestedPorts(workers []mtprotoWorker, plans []MTProtoProfile) bool {
	ports := make(map[int]bool, len(plans))
	for _, p := range plans {
		ports[p.Ports[0]] = true
	}
	for _, w := range workers {
		if !ports[w.port] {
			return false
		}
	}
	return true
}

// StopMTProtoProfiles releases only owned MTProto workers and rules. Avoid
// touching the host firewall when the advanced runtime was never activated.
func StopMTProtoProfiles(ctx context.Context, helper string) error {
	mtprotoState.Lock()
	defer mtprotoState.Unlock()
	if len(mtprotoState.workers) == 0 {
		return nil
	}
	present, err := mtprotoTableExists(ctx)
	if err == nil && present {
		err = commitMTProtoFirewall(ctx, helper, true, nil)
	}
	stopMTProtoWorkers(mtprotoState.workers)
	if mtprotoState.stage != "" {
		_ = os.RemoveAll(mtprotoState.stage)
	}
	mtprotoState.workers = nil
	mtprotoState.plans = nil
	mtprotoState.stage = ""
	return err
}
