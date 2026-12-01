package zapret2

// Dedicated NFQUEUE runtime: only traffic emitted by the generated marked
// direct outbounds is observed. No global OUTPUT/PREROUTING interception.
import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"
)

const nftTable = "xui_zapret2"

type instance struct {
	cmd    *exec.Cmd
	done   chan struct{}
	cancel context.CancelFunc
}

var runtimeState struct {
	sync.Mutex
	instances []*instance
	plans     []Plan
	epoch     uint64
}

func ActiveOutbounds() int {
	runtimeState.Lock()
	defer runtimeState.Unlock()
	return len(runtimeState.plans)
}

func Running() bool {
	runtimeState.Lock()
	defer runtimeState.Unlock()
	for _, p := range runtimeState.instances {
		select {
		case <-p.done:
		default:
			return true
		}
	}
	return false
}

func strategyArgs(p Plan) ([]string, error) {
	opts := p.Options
	args := []string{
		fmt.Sprintf("--qnum=%d", p.Queue),
		"--lua-init=@" + filepath.Join(Directory(), "lua", "zapret-lib.lua"),
		"--lua-init=@" + filepath.Join(Directory(), "lua", "zapret-antidpi.lua"),
	}
	if opts.Profile == "auto" && opts.Calibration != nil {
		extra, err := calibratedProfiles(opts)
		if err != nil {
			return nil, err
		}
		return append(args, extra...), nil
	}
	if opts.TCP {
		switch opts.Profile {
		case "safe":
			args = append(args, "--filter-tcp=80,443", "--filter-l7=tls,http", "--payload=tls_client_hello,http_req", "--lua-desync=multisplit:pos=1")
		case "auto", "balanced":
			// The default preset is upstream's conservative example; the auto mode
			// is eligible for blockcheck2 calibration, never silently changes all routes.
			args = append(args,
				"--filter-tcp=443", "--filter-l7=tls", "--payload=tls_client_hello",
				"--lua-desync=fake:blob=fake_default_tls:tcp_md5:tcp_seq=-10000",
				"--lua-desync=multidisorder:pos=1,midsld",
				"--new", "--filter-tcp=80", "--filter-l7=http", "--payload=http_req",
				"--lua-desync=fake:blob=fake_default_http:tcp_md5",
			)
		case "aggressive":
			args = append(args,
				"--filter-tcp=80,443", "--filter-l7=tls,http",
				"--payload=tls_client_hello",
				"--lua-desync=fake:blob=fake_default_tls:tcp_md5:tls_mod=rnd,rndsni,dupsid",
				"--lua-desync=multidisorder:pos=1,midsld",
				"--payload=http_req",
				"--lua-desync=fake:blob=fake_default_http:tcp_md5",
			)
		default:
			return nil, fmt.Errorf("invalid zapret2 strategy %q", opts.Profile)
		}
	}
	if opts.UDP {
		if opts.TCP {
			args = append(args, "--new")
		}
		args = append(args, "--filter-udp=443", "--filter-l7=quic", "--payload=quic_initial",
			"--lua-desync=fake:blob=fake_default_quic:repeats=6")
	}
	return args, nil
}

// calibratedProfiles builds separate protocol and IP-family nfqws2 groups.
// A calibration for HTTPS must never be applied to unrelated HTTP or QUIC.
// Missing groups retain the pre-existing default preset as a safe fallback.
func calibratedProfiles(opts Options) ([]string, error) {
	if err := ValidateCalibration(opts.Calibration); err != nil {
		return nil, err
	}
	var result []string
	type proto struct {
		kind, transport, port, l7 string
		enabled                   bool
	}
	protocols := []proto{
		{kind: "https", transport: "tcp", port: "443", l7: "tls", enabled: opts.TCP},
		{kind: "http", transport: "tcp", port: "80", l7: "http", enabled: opts.TCP},
		{kind: "quic", transport: "udp", port: "443", l7: "quic", enabled: opts.UDP},
	}
	for _, protocol := range protocols {
		if !protocol.enabled {
			continue
		}
		for _, ip := range []string{"4", "6"} {
			selected := CalibratedArgs(opts.Calibration, protocol.kind, ip)
			if len(selected) == 0 {
				switch protocol.kind {
				case "https":
					selected = []string{
						"--payload=tls_client_hello",
						"--lua-desync=fake:blob=fake_default_tls:tcp_md5:tcp_seq=-10000",
						"--lua-desync=multidisorder:pos=1,midsld",
					}
				case "http":
					selected = []string{"--payload=http_req", "--lua-desync=fake:blob=fake_default_http:tcp_md5"}
				case "quic":
					selected = []string{"--payload=quic_initial", "--lua-desync=fake:blob=fake_default_quic:repeats=6"}
				}
			}
			if err := validateStrategyArgs(selected); err != nil {
				return nil, fmt.Errorf("%s ipv%s: %w", protocol.kind, ip, err)
			}
			if len(result) > 0 {
				result = append(result, "--new")
			}
			family := "ipv4"
			if ip == "6" {
				family = "ipv6"
			}
			result = append(result, "--filter-l3="+family, "--filter-"+protocol.transport+"="+protocol.port, "--filter-l7="+protocol.l7)
			result = append(result, selected...)
		}
	}
	return result, nil
}

func firewallRules(plans []Plan) string {
	var b strings.Builder
	b.WriteString("table inet " + nftTable + " {\n chain output { type filter hook output priority mangle; policy accept;\n")
	for _, p := range plans {
		if p.Options.TCP {
			fmt.Fprintf(&b, " meta mark 0x%x tcp dport { 80, 443 } queue num %d bypass\n", p.Mark, p.Queue)
		}
		if p.Options.UDP {
			fmt.Fprintf(&b, " meta mark 0x%x udp dport 443 queue num %d bypass\n", p.Mark, p.Queue)
		}
	}
	b.WriteString(" }\n}\n")
	return b.String()
}

func nft(ctx context.Context, args []string, input string) error {
	cmd := exec.CommandContext(ctx, "nft", args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("nft %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(output.String()))
	}
	return nil
}

// Query the complete table list so permission/transport failures are not
// mistaken for an absent managed table.
func ownedTableExists(ctx context.Context) (bool, error) {
	out, err := exec.CommandContext(ctx, "nft", "list", "tables").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("list nftables tables: %w: %s", err, strings.TrimSpace(string(out)))
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Join(strings.Fields(line), " ") == "table inet "+nftTable {
			return true, nil
		}
	}
	return false, nil
}

func firewallBatch(exists bool, plans []Plan) string {
	var batch strings.Builder
	if exists {
		batch.WriteString("delete table inet " + nftTable + "\n")
	}
	if len(plans) > 0 {
		batch.WriteString(firewallRules(plans))
	}
	return batch.String()
}

func changeRules(ctx context.Context, plans []Plan, checkOnly bool) error {
	exists, err := ownedTableExists(ctx)
	if err != nil {
		// With no managed runtime or nft installed, there is nothing to stop.
		if len(plans) == 0 && errors.Is(err, exec.ErrNotFound) {
			return nil
		}
		return err
	}
	batch := firewallBatch(exists, plans)
	if batch == "" {
		return nil
	}
	args := []string{"-f", "-"}
	if checkOnly {
		args = append([]string{"-c"}, args...)
	}
	// A rejected transaction leaves the entire previous table intact.
	return nft(ctx, args, batch)
}

func dropRules(ctx context.Context) error {
	return changeRules(ctx, nil, false)
}

func installRules(ctx context.Context, plans []Plan) error {
	return changeRules(ctx, plans, false)
}

func stopInstance(p *instance) {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	defer p.cancel()
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(1500 * time.Millisecond):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

func stopAll(instances []*instance) {
	for _, p := range instances {
		stopInstance(p)
	}
}

func launch(ctx context.Context, plans []Plan) ([]*instance, error) {
	out := make([]*instance, 0, len(plans))
	for _, p := range plans {
		args, err := strategyArgs(p)
		if err != nil {
			stopAll(out)
			return nil, err
		}
		// Test native parameters and referenced Lua files before changing firewall.
		check := exec.CommandContext(ctx, BinaryPath(), append([]string{"--dry-run"}, args...)...)
		check.Dir = Directory()
		if data, err := check.CombinedOutput(); err != nil {
			stopAll(out)
			return nil, fmt.Errorf("invalid zapret2 strategy %q: %w: %s", p.Tag, err, strings.TrimSpace(string(data)))
		}
		runCtx, cancel := context.WithCancel(context.Background())
		proc := exec.CommandContext(runCtx, BinaryPath(), args...)
		proc.Dir = Directory()
		logDir := filepath.Join(Directory(), "logs")
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			cancel()
			stopAll(out)
			return nil, err
		}
		log, err := os.OpenFile(filepath.Join(logDir, fmt.Sprintf("queue-%d.log", p.Queue)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			cancel()
			stopAll(out)
			return nil, err
		}
		proc.Stdout = log
		proc.Stderr = log
		if err := proc.Start(); err != nil {
			cancel()
			_ = log.Close()
			stopAll(out)
			return nil, err
		}
		_ = log.Close()
		instance := &instance{cmd: proc, done: make(chan struct{}), cancel: cancel}
		go func() { _ = proc.Wait(); cancel(); close(instance.done) }()
		out = append(out, instance)
		// Fail on immediate exits; no rule should be applied to a dead queue.
		select {
		case <-instance.done:
			stopAll(out)
			return nil, fmt.Errorf("nfqws2 queue %d exited during startup; inspect %s", p.Queue, logDir)
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			stopAll(out)
			return nil, ctx.Err()
		}
	}
	return out, nil
}

func replace(ctx context.Context, plans []Plan) error {
	oldPlans := runtimeState.plans
	oldInstances := runtimeState.instances
	if len(plans) > 0 && reflect.DeepEqual(oldPlans, plans) && len(oldInstances) == len(plans) {
		alive := true
		for _, p := range oldInstances {
			select {
			case <-p.done:
				alive = false
			default:
			}
		}
		if alive {
			exists, err := ownedTableExists(ctx)
			if err != nil {
				return err
			}
			if !exists {
				return installRules(ctx, plans)
			}
			return nil
		}
	}
	if len(plans) > 0 {
		if !Installed() {
			return fmt.Errorf("zapret2 is not installed")
		}
		if os.Geteuid() != 0 {
			return fmt.Errorf("zapret2 NFQUEUE requires root/CAP_NET_ADMIN")
		}
		if _, err := exec.LookPath("nft"); err != nil {
			return fmt.Errorf("nftables is required by zapret2: %w", err)
		}
	}
	if len(plans) == 0 {
		// Unprivileged panel runs without a configured Zapret2 runtime must
		// not fail ordinary core operations merely because nft is installed.
		if len(oldPlans) == 0 && len(oldInstances) == 0 && os.Geteuid() != 0 {
			return nil
		}
		if err := dropRules(ctx); err != nil {
			return err
		}
		stopAll(oldInstances)
		runtimeState.instances = nil
		runtimeState.plans = nil
		return nil
	}
	// Validate native arguments and the full nft transaction before stopping
	// any healthy worker. Existing queues use bypass during the short handoff.
	if err := Preflight(ctx, plans); err != nil {
		return err
	}
	if err := changeRules(ctx, plans, true); err != nil {
		return err
	}
	stopAll(oldInstances)
	runtimeState.instances = nil
	runtimeState.plans = nil
	fresh, err := launch(ctx, plans)
	if err != nil {
		return errors.Join(err, recoverPrevious(oldPlans))
	}
	if err := installRules(ctx, plans); err != nil {
		stopAll(fresh)
		return errors.Join(err, recoverPrevious(oldPlans))
	}
	runtimeState.instances = fresh
	runtimeState.plans = plans
	return nil
}

// Rollback is a separate transaction: a canceled or expired request must not
// prevent us from restoring the working configuration.
func recoverPrevious(previous []Plan) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := restore(ctx, previous); err != nil {
		return fmt.Errorf("restore previous zapret2 configuration: %w", err)
	}
	return nil
}

func restore(ctx context.Context, previous []Plan) error {
	if len(previous) == 0 {
		return dropRules(ctx)
	}
	fresh, err := launch(ctx, previous)
	if err != nil {
		return err
	}
	if err := installRules(ctx, previous); err != nil {
		stopAll(fresh)
		return err
	}
	runtimeState.instances = fresh
	runtimeState.plans = previous
	return nil
}

// Apply participates in the core's provisional restart transaction.
// finish(false) restores the last active NFQUEUE plan on a failed restart.
func Apply(ctx context.Context, plans []Plan) (func(bool) error, error) {
	normalized, err := AssignQueues(plans)
	if err != nil {
		return nil, err
	}
	// Serialize process startup with the component installer. The lock order
	// matches installOfficial (component lock, then runtime state).
	if len(normalized) > 0 {
		if !installMu.TryLock() {
			return nil, errors.New("Zapret2 component installation or update in progress")
		}
		defer installMu.Unlock()
	}
	runtimeState.Lock()
	previous := append([]Plan(nil), runtimeState.plans...)
	changed := !reflect.DeepEqual(previous, normalized)
	err = replace(ctx, normalized)
	if err == nil {
		runtimeState.epoch++
	}
	committedEpoch := runtimeState.epoch
	runtimeState.Unlock()
	if err != nil {
		return nil, err
	}
	return func(commit bool) error {
		if commit || !changed {
			return nil
		}
		recovery, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if len(previous) > 0 {
			installMu.Lock()
			defer installMu.Unlock()
		}
		runtimeState.Lock()
		defer runtimeState.Unlock()
		if runtimeState.epoch != committedEpoch {
			return fmt.Errorf("zapret2 changed during restart; refusing to restore stale NFQUEUE plan")
		}
		err := replace(recovery, previous)
		if err == nil {
			runtimeState.epoch++
		}
		return err
	}, nil
}

// SuspendForDiagnostics briefly disables only panel-managed NFQUEUE rules.
// Blockcheck2 explicitly requires the bypass mechanism to be disabled while
// it measures routes. The returned callback skips restoration if the active
// core was restarted or changed in the meantime.
func SuspendForDiagnostics(ctx context.Context) (func(context.Context) error, error) {
	runtimeState.Lock()
	previous := append([]Plan(nil), runtimeState.plans...)
	if len(previous) == 0 {
		runtimeState.Unlock()
		return func(context.Context) error { return nil }, nil
	}
	if err := replace(ctx, nil); err != nil {
		runtimeState.Unlock()
		return nil, err
	}
	runtimeState.epoch++
	suspendedEpoch := runtimeState.epoch
	runtimeState.Unlock()
	return func(ctx context.Context) error {
		runtimeState.Lock()
		defer runtimeState.Unlock()
		if runtimeState.epoch != suspendedEpoch {
			return fmt.Errorf("zapret2 configuration changed during diagnostics; previous NFQUEUE plan was not restored")
		}
		err := replace(ctx, previous)
		if err == nil {
			runtimeState.epoch++
		}
		return err
	}, nil
}

func StopAll(ctx context.Context) error {
	finish, err := Apply(ctx, nil)
	if err != nil {
		return err
	}
	return finish(true)
}

// Ensure nft is installed before giving access to a virtual route.
func Preflight(ctx context.Context, plans []Plan) error {
	if len(plans) == 0 {
		return nil
	}
	if !Installed() {
		return errors.New("install zapret2 from official releases first")
	}
	if os.Geteuid() != 0 {
		return errors.New("zapret2 requires root privileges")
	}
	if _, err := exec.LookPath("nft"); err != nil {
		return err
	}
	for _, p := range plans {
		args, err := strategyArgs(p)
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, BinaryPath(), append([]string{"--dry-run"}, args...)...)
		cmd.Dir = Directory()
		if data, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("zapret2 %q: %w: %s", p.Tag, err, data)
		}
	}
	return nil
}
