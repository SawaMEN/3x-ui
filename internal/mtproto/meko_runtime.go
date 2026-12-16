package mtproto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/SawaMEN/3x-ui/v3/internal/logger"
	"github.com/SawaMEN/3x-ui/v3/internal/zapret2"
)

const mekoHelperPath = "/usr/local/x-ui/telemt-meko-fix.sh"

var mekoSync struct {
	sync.Mutex
	timer *time.Timer
	run   sync.Mutex
}

// scheduleMekoSync coalesces rapid MTProto lifecycle changes (for example an
// inbound restart that stops the old Telemt process and immediately starts a
// new one). The helper discovers ports from the final generated TOML set and
// reads the panel-managed MEKO settings itself.
func scheduleMekoSync() {
	if _, err := os.Stat(mekoHelperPath); err != nil {
		return
	}
	mekoSync.Lock()
	defer mekoSync.Unlock()
	if mekoSync.timer != nil {
		mekoSync.timer.Stop()
	}
	mekoSync.timer = time.AfterFunc(300*time.Millisecond, applyMekoRules)
}

func normalizeMekoProfile(value string) string {
	switch value {
	case "auto", "meko-v3", zapret2.MTProtoProfileV2, zapret2.MTProtoProfileV3, zapret2.MTProtoProfileV31, zapret2.MTProtoProfileV6:
		return value
	case "":
		return "meko-v3"
	default:
		// Never interpolate raw user input into generated TOML comments.
		return "invalid"
	}
}

// DesiredMekoProfiles reads only explicitly marked generated sidecars, not
// WEB or arbitrary TCP listeners. Legacy configs retain V3.
func DesiredMekoProfiles() (map[int]string, error) {
	return readMekoProfiles(configDir())
}

func readMekoProfiles(dir string) (map[int]string, error) {
	result := make(map[int]string)
	files, err := filepath.Glob(filepath.Join(dir, "telemt-*.toml"))
	if err != nil {
		return nil, err
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data := string(raw)
		if !strings.HasPrefix(data, "# x-ui-meko-fix=1\n") {
			continue
		}
		var cfg struct {
			Server struct {
				Port int `toml:"port"`
			} `toml:"server"`
		}
		if err := toml.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("read MTProto MEKO config %s: %w", filepath.Base(path), err)
		}
		port := cfg.Server.Port
		if port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid MEKO TCP port %d", port)
		}
		profile := "meko-v3"
		for _, line := range strings.Split(data, "\n") {
			if strings.HasPrefix(line, "[") {
				break
			}
			if value, ok := strings.CutPrefix(line, "# x-ui-meko-profile="); ok {
				profile = normalizeMekoProfile(value)
				switch profile {
				case "meko-v3", "auto", zapret2.MTProtoProfileV2, zapret2.MTProtoProfileV3, zapret2.MTProtoProfileV31, zapret2.MTProtoProfileV6:
				default:
					return nil, fmt.Errorf("unknown MEKO profile %q on TCP port %d", profile, port)
				}
			}
		}
		if previous, ok := result[port]; ok && previous != profile {
			return nil, fmt.Errorf("conflicting MEKO profiles on TCP port %d", port)
		}
		result[port] = profile
	}
	return result, nil
}

// ReconcileMekoProfiles runs before the existing V3 reconcile. Failed
// advanced starts leave the committed V3/advanced kernel generation intact.
// Auto is a local compatibility policy, not a measurement of reachability
// from a client's network. Prefer v6 without changing conntrack accounting.
func resolveMekoProfile(profile string, ready bool) string {
	if profile == "auto" {
		if ready {
			return zapret2.MTProtoProfileV6
		}
		return "meko-v3"
	}
	return profile
}

var profileRetry struct {
	sync.Mutex
	key  string
	next time.Time
	err  error
}

func availableMekoPorts(plans []zapret2.MTProtoProfile) []int {
	ports := make([]int, 0, len(plans))
	for _, p := range plans {
		ports = append(ports, p.Ports[0])
	}
	sort.Ints(ports)
	return ports
}

func ReconcileMekoProfiles(ctx context.Context) error {
	return reconcileMekoProfiles(ctx, false)
}

// ReconcileMekoProfilesNow bypasses the periodic failure cooldown for an
// explicit user retry, while retaining the same reconciliation lock.
func ReconcileMekoProfilesNow(ctx context.Context) error {
	return reconcileMekoProfiles(ctx, true)
}

func reconcileMekoProfiles(ctx context.Context, force bool) error {
	profileRetry.Lock()
	defer profileRetry.Unlock()
	desired, err := DesiredMekoProfiles()
	if err != nil {
		return err
	}
	needsAdvanced := false
	for _, p := range desired {
		if p != "meko-v3" {
			needsAdvanced = true
			break
		}
	}
	ready := false
	var dependencyErr error
	if needsAdvanced {
		status := zapret2.MTProtoProvisionStatus()
		if status.State == "installed" {
			ready = true
		} else if status.Error != "" {
			dependencyErr = errors.New(status.Error)
		} else {
			dependencyErr = fmt.Errorf("Zapret2 component: %s", status.State)
		}
	}
	plans := make([]zapret2.MTProtoProfile, 0, len(desired))
	var unavailable []error
	for port, requested := range desired {
		profile := resolveMekoProfile(requested, ready)
		if profile == "meko-v3" {
			continue
		}
		if !ready {
			unavailable = append(unavailable, fmt.Errorf("MTProto port %d: %w", port, dependencyErr))
			continue
		}
		if profile == zapret2.MTProtoProfileV3 || profile == zapret2.MTProtoProfileV31 {
			if accountingErr := zapret2.EnsureMTProtoConntrackAccounting(); accountingErr != nil {
				unavailable = append(unavailable, fmt.Errorf("MTProto port %d: %w", port, accountingErr))
				continue
			}
		}
		plans = append(plans, zapret2.MTProtoProfile{Profile: profile, Ports: []int{port}})
	}
	// A changed inbound or newly installed component bypasses cooldown.
	keyData, _ := json.Marshal(struct {
		Desired   map[int]string
		Ready     bool
		Available []int
	}{desired, ready, availableMekoPorts(plans)})
	key := string(keyData)
	if !force && profileRetry.key == key && profileRetry.err != nil && time.Now().Before(profileRetry.next) {
		return errors.Join(profileRetry.err, errors.Join(unavailable...))
	}
	err = zapret2.ReconcileMTProtoProfiles(ctx, mekoHelperPath, plans)
	profileRetry.key = key
	profileRetry.err = err
	if err != nil {
		profileRetry.next = time.Now().Add(time.Minute)
	} else {
		profileRetry.next = time.Time{}
	}
	return errors.Join(err, errors.Join(unavailable...))
}

func applyMekoRules() {
	mekoSync.Lock()
	mekoSync.timer = nil
	mekoSync.Unlock()

	// iptables updates are transactional only per command. Never let two
	// sidecar lifecycle events rebuild the managed chains concurrently.
	mekoSync.run.Lock()
	defer mekoSync.run.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	if err := ReconcileMekoProfiles(ctx); err != nil {
		logger.Warningf("mtproto: advanced profile reconcile failed: %v", err)
	}
	cancel()
	// Give legacy recovery its own time budget even when worker startup timed out.
	ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", mekoHelperPath, "reconcile")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			logger.Warningf("mtproto: MEKO V3 reconcile timed out: %v", ctx.Err())
			return
		}
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		logger.Warningf("mtproto: MEKO V3 reconcile failed: %v: %s", err, string(out))
	}
}
