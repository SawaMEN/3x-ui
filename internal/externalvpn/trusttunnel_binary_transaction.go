package externalvpn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/sidecartraffic"
)

type trustTunnelPrevious struct {
	inst     Instance
	redirect bool
}

func syncTrustTunnelDirectory(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// A hard link preserves the previous executable on the same filesystem.
// A leftover backup means a previous transaction was interrupted; do not
// overwrite it or assume which executable is safe.
func backupTrustTunnelBinary(target string) (string, bool, error) {
	backup := target + ".previous"
	if _, err := os.Lstat(backup); err == nil {
		return backup, false, errors.New("unfinished TrustTunnel binary transaction: inspect " + backup)
	} else if !os.IsNotExist(err) {
		return backup, false, err
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return backup, false, nil
	}
	if err != nil {
		return backup, false, err
	}
	if !info.Mode().IsRegular() {
		return backup, false, errors.New("TrustTunnel managed executable must be a regular file")
	}
	if err := os.Link(target, backup); err != nil {
		return backup, false, err
	}
	if err := syncTrustTunnelDirectory(backup); err != nil {
		return backup, true, err
	}
	return backup, true, nil
}

// Validate and restart only the previously live managed inbounds. The ordinary
// reconcile job handles newly enabled or inactive listeners. Never revive
// stale credentials if persistent desired state changed during the operation.
func (m *Manager) restartTrustTunnelPrevious(previous trustTunnelPrevious, restore bool) error {
	inst := previous.inst
	if err := sidecartraffic.ValidateDesired(inst.desiredState()); err != nil {
		return err
	}
	redirect := false
	if restore {
		redirect = previous.redirect
	} else if inst.TrustTunnelQUICBind != "" {
		var err error
		redirect, err = trustTunnelRedirectMode(context.Background())
		if err != nil {
			return err
		}
	}
	if err := m.startLockedMode(inst, redirect); err != nil {
		return err
	}
	proc := m.procs[inst.ID]
	if proc == nil {
		return errors.New("TrustTunnel runtime did not start")
	}
	if proc.trustTunnelRedirect != nil || proc.quicCmd != nil {
		return waitInboundStartup(proc)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-proc.done:
			return errors.New("TrustTunnel endpoint exited during update")
		case <-ctx.Done():
			return errors.New("TrustTunnel endpoint metrics not ready after update")
		case <-tick.C:
			rows, err := readTrustTunnelMetrics(ctx, proc.metricsAddr)
			if err != nil {
				continue
			}
			seen := map[string]bool{}
			for _, row := range rows {
				seen[row.Username] = true
			}
			ready := true
			for _, client := range inst.Settings.Clients {
				if client.Enable && !seen[client.Email] {
					ready = false
				}
			}
			if ready {
				select {
				case <-proc.done:
					return errors.New("TrustTunnel endpoint exited during readiness verification")
				default:
					return nil
				}
			}
		}
	}
}

// Serialize with reconciliation across the entire stop/swap/restart sequence.
// Call only after release authentication and isolated candidate preflight.
func (m *Manager) replaceTrustTunnelBinary(ctx context.Context, staged, target string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var previous []trustTunnelPrevious
	for _, proc := range m.procs {
		if proc.protocol != model.TrustTunnel {
			continue
		}
		select {
		case <-proc.done:
			return errors.New("TrustTunnel has a stopped runtime awaiting reconciliation")
		default:
		}
		if err := sidecartraffic.ValidateDesired(proc.instance.desiredState()); err != nil {
			return err
		}
		previous = append(previous, trustTunnelPrevious{inst: proc.instance, redirect: proc.trustTunnelRedirect != nil})
	}
	sort.Slice(previous, func(i, j int) bool { return previous[i].inst.ID < previous[j].inst.ID })
	backup, hadOld, err := backupTrustTunnelBinary(target)
	if err != nil {
		return err
	}
	// Final samples are required before any process is stopped.
	for _, old := range previous {
		if err := m.checkpointTrustTunnelTransitionLocked(m.procs[old.inst.ID]); err != nil {
			if hadOld {
				_ = os.Remove(backup)
			}
			return err
		}
	}
	swapped := false
	var stopped []trustTunnelPrevious
	recoverOld := func(cause error) error {
		var recoveryErr error
		if swapped {
			// Stop/reap candidate processes before replacing their executable.
			for _, old := range stopped {
				if proc := m.procs[old.inst.ID]; proc != nil {
					m.handoffTrafficLocked(proc)
					recoveryErr = errors.Join(recoveryErr, m.stopLocked(old.inst.ID))
				}
			}
			if recoveryErr != nil {
				return errors.Join(cause, fmt.Errorf("candidate cleanup failed; retained %s: %w", backup, recoveryErr))
			}
			if hadOld {
				recoveryErr = os.Rename(backup, target)
			} else {
				recoveryErr = os.Remove(target)
			}
			if recoveryErr != nil {
				return errors.Join(cause, fmt.Errorf("binary rollback failed; retained %s: %w", backup, recoveryErr))
			}
			recoveryErr = syncTrustTunnelDirectory(target)
		}
		for _, old := range stopped {
			if err := m.restartTrustTunnelPrevious(old, true); err != nil {
				recoveryErr = errors.Join(recoveryErr, fmt.Errorf("restore inbound %d: %w", old.inst.ID, err))
				if proc := m.procs[old.inst.ID]; proc != nil {
					recoveryErr = errors.Join(recoveryErr, m.stopLocked(old.inst.ID))
				}
			}
		}
		if !swapped && hadOld && recoveryErr == nil {
			recoveryErr = os.Remove(backup)
		}
		return errors.Join(cause, recoveryErr)
	}
	for _, old := range previous {
		stopped = append(stopped, old)
		if err := m.stopLocked(old.inst.ID); err != nil {
			return recoverOld(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return recoverOld(err)
	}
	if err := os.Rename(staged, target); err != nil {
		return recoverOld(err)
	}
	swapped = true
	if err := syncTrustTunnelDirectory(target); err != nil {
		return recoverOld(err)
	}
	for _, old := range previous {
		if err := ctx.Err(); err != nil {
			return recoverOld(err)
		}
		if err := m.restartTrustTunnelPrevious(old, false); err != nil {
			return recoverOld(fmt.Errorf("official TrustTunnel inbound %d failed: %w", old.inst.ID, err))
		}
	}
	if hadOld {
		if err := os.Remove(backup); err != nil {
			return fmt.Errorf("official TrustTunnel started but backup cleanup failed: %w", err)
		}
	}
	return syncTrustTunnelDirectory(target)
}
