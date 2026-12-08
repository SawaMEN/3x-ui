package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
)

const (
	sharedIngressDir      = "/etc/x-ui/shared-ingress"
	sharedIngressUnitPath = "/etc/systemd/system/" + sharedIngressUnit
	sharedIngressJournal  = sharedIngressDir + "/unit.expected"
)

type SharedIngressRuntime struct {
	Installed bool `json:"installed"`
	Managed   bool `json:"managed"`
	Running   bool `json:"running"`
	Migrated  bool `json:"migrated"`
	Autostart bool `json:"autostart"`
}

func sharedIngressJournalPresent() (bool, error) {
	_, err := os.Lstat(sharedIngressJournal)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func sharedIngressRuntimeStatus() (SharedIngressRuntime, error) {
	_, err := exec.LookPath("haproxy")
	out := SharedIngressRuntime{Installed: err == nil}
	out.Managed, err = sharedIngressJournalPresent()
	if err != nil {
		return out, err
	}
	out.Running = out.Managed && systemctl("is-active", "--quiet", sharedIngressUnit) == nil
	out.Autostart, err = sharedIngressAutostartEnabled()
	if err != nil {
		return out, err
	}
	if db := database.GetDB(); db != nil {
		journal, err := readSharedIngressMigration(db)
		if err != nil {
			return out, err
		}
		out.Migrated = journal != nil
	}
	return out, nil
}

func SharedIngressRuntimeStatus() (SharedIngressRuntime, error) {
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	return sharedIngressRuntimeStatus()
}

// Exclusive writes avoid replacing a user's pre-existing unit or config.
func sharedIngressWriteNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

func sharedIngressLoadState() (string, error) {
	return sharedIngressUnitLoadState(sharedIngressUnit)
}

func sharedIngressUnitLoadState(unit string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "show", "--property=LoadState", "--value", unit).CombinedOutput()
	state := strings.TrimSpace(string(out))
	if state == "not-found" && ctx.Err() == nil {
		return state, nil
	}
	return state, err
}

func sharedIngressActiveState() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "show", "--property=ActiveState", "--value", sharedIngressUnit).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// Stop only an exclusively created unit matching the ownership journal.
// Keep the journal and reservations if stop or cleanup fails.
func removeSharedIngressRuntime() error {
	expected, err := os.ReadFile(sharedIngressJournal)
	if err != nil {
		return err
	}
	actual, err := os.ReadFile(sharedIngressUnitPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		state, stateErr := sharedIngressActiveState()
		if stateErr != nil || (state != "inactive" && state != "failed") {
			return fmt.Errorf("missing unit file with unconfirmed inactive runtime; manual recovery required")
		}
	}
	if err == nil {
		if string(expected) != string(actual) {
			return fmt.Errorf("shared ingress unit changed outside the panel; manual recovery required")
		}
		if err := systemctl("stop", sharedIngressUnit); err != nil {
			return err
		}
		state, err := sharedIngressActiveState()
		if err != nil || (state != "inactive" && state != "failed") {
			return fmt.Errorf("shared ingress is not confirmed stopped: %s: %w", state, err)
		}
		if err := os.Remove(sharedIngressUnitPath); err != nil {
			return err
		}
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	state, err := sharedIngressLoadState()
	if err != nil || state != "not-found" {
		return fmt.Errorf("shared ingress unit still exists: %s: %w", state, err)
	}
	if err := clearSharedIngressAutostart(); err != nil {
		return err
	}
	if err := unpublishSharedIngress(); err != nil {
		return err
	}
	if err := os.Remove(sharedIngressConfigPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(sharedIngressJournal); err != nil {
		return err
	}
	return os.Remove(sharedIngressDir)
}

// Start only an already saved, conflict-free plan with live loopback
// backends. Do not migrate listeners, install packages or enable at boot.
func StartSharedIngress(ctx context.Context) (SharedIngressRuntime, error) {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	out, err := sharedIngressRuntimeStatus()
	if err != nil {
		return out, err
	}
	if out.Migrated {
		return out, fmt.Errorf("restore the interrupted or active shared ingress migration first")
	}
	out, err = startSharedIngressLocked(ctx)
	if err != nil {
		return out, err
	}
	return out, nil
}

func startSharedIngressLocked(ctx context.Context) (SharedIngressRuntime, error) {
	out, err := sharedIngressRuntimeStatus()
	if err != nil {
		return out, err
	}
	if out.Managed {
		return out, fmt.Errorf("stop or recover the existing shared ingress before starting")
	}
	draft, err := GetSharedIngressDraft()
	if err != nil {
		return out, err
	}
	if len(draft.Groups) == 0 {
		return out, fmt.Errorf("save port groups before starting")
	}
	req := SharedIngressRequest{Groups: draft.Groups}
	validation, err := ValidateSharedIngress(ctx, req)
	if err != nil {
		return out, err
	}
	if !validation.Valid || !validation.Systemd || len(validation.Preview.Blockers) != 0 || len(validation.Preview.Migrations) != 0 {
		return out, fmt.Errorf("shared ingress is not ready: %s %v", validation.Diagnostic, validation.Preview.Blockers)
	}
	for _, route := range validation.Preview.Routes {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		conn, err := (&net.Dialer{}).DialContext(probe, "tcp", route.Backend)
		cancel()
		if err != nil {
			return out, fmt.Errorf("backend %d is not listening: %w", route.ID, err)
		}
		_ = conn.Close()
	}
	state, err := sharedIngressLoadState()
	if err != nil || state != "not-found" {
		return out, fmt.Errorf("refusing to replace existing systemd unit: %s: %w", state, err)
	}
	if _, err := os.Lstat(sharedIngressUnitPath); !errors.Is(err, os.ErrNotExist) {
		return out, fmt.Errorf("refusing to replace existing unit file")
	}
	if err := os.MkdirAll(filepath.Dir(sharedIngressDir), 0o700); err != nil {
		return out, err
	}
	if err := os.Mkdir(sharedIngressDir, 0o700); err != nil {
		return out, fmt.Errorf("shared ingress directory already exists or cannot be created: %w", err)
	}
	if err := sharedIngressWriteNew(sharedIngressJournal, []byte(validation.Unit), 0o600); err != nil {
		return out, errors.Join(err, os.Remove(sharedIngressDir))
	}
	rollback := func(cause error) (SharedIngressRuntime, error) {
		cleanup := removeSharedIngressRuntime()
		status, statusErr := sharedIngressRuntimeStatus()
		return status, errors.Join(cause, cleanup, statusErr)
	}
	if err := sharedIngressWriteNew(sharedIngressConfigPath, []byte(validation.Preview.Config), 0o600); err != nil {
		return rollback(err)
	}
	if err := sharedIngressWriteNew(sharedIngressUnitPath, []byte(validation.Unit), 0o644); err != nil {
		return rollback(err)
	}
	if err := systemctl("daemon-reload"); err != nil {
		return rollback(err)
	}
	if err := systemctl("start", sharedIngressUnit); err != nil {
		return rollback(err)
	}
	for _, group := range draft.Groups {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		conn, err := (&net.Dialer{}).DialContext(probe, "tcp", fmt.Sprintf("127.0.0.1:%d", *group.Port))
		cancel()
		if err != nil {
			return rollback(fmt.Errorf("public port %d not listening: %w", *group.Port, err))
		}
		_ = conn.Close()
	}
	out, err = sharedIngressRuntimeStatus()
	if err != nil || !out.Running {
		return rollback(fmt.Errorf("HAProxy service failed to stay active: %w", err))
	}
	if !out.Migrated {
		if err := publishSharedIngress(validation.Preview); err != nil {
			return rollback(err)
		}
	}
	return out, nil
}

func StopSharedIngress() (SharedIngressRuntime, error) {
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	out, err := sharedIngressRuntimeStatus()
	if err != nil {
		return out, err
	}
	if out.Migrated {
		return out, fmt.Errorf("restore migrated listeners instead of stopping the frontend alone")
	}
	if !out.Managed {
		return out, nil
	}
	err = removeSharedIngressRuntime()
	out, statusErr := sharedIngressRuntimeStatus()
	return out, errors.Join(err, statusErr)
}
