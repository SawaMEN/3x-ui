package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

const (
	sharedIngressStockUnit = "haproxy.service"
	sharedIngressStockMask = "/etc/systemd/system/" + sharedIngressStockUnit
	sharedIngressMaskOwner = "/etc/x-ui/shared-ingress-package-mask"
	sharedIngressMaskMark  = "3x-ui shared ingress owns fresh HAProxy package service mask\n"
)

// Only distribution-managed packages; never fetch or run external scripts.
// Arch deliberately uses the existing package index, avoiding partial upgrades.
func sharedIngressInstallCommands(manager string) ([][]string, error) {
	switch manager {
	case "apt-get":
		return [][]string{{"apt-get", "update"}, {"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "haproxy"}}, nil
	case "dnf", "yum":
		return [][]string{{manager, "install", "-y", "haproxy"}}, nil
	case "pacman":
		return [][]string{{"pacman", "-S", "--needed", "--noconfirm", "haproxy"}}, nil
	case "zypper":
		return [][]string{{"zypper", "--non-interactive", "install", "haproxy"}}, nil
	default:
		return nil, fmt.Errorf("HAProxy automatic installation requires a supported systemd distribution")
	}
}

// A persistent mask prevents package post-install scripts and reboots from
// activating a fresh stock service. Never mask a previously existing unit.
// The independent 3x-ui unit uses the installed binary, not the stock service.
func sharedIngressEnsurePackageMask() error {
	mark, err := os.ReadFile(sharedIngressMaskOwner)
	switch {
	case err == nil:
		target, linkErr := os.Readlink(sharedIngressStockMask)
		if string(mark) != sharedIngressMaskMark || linkErr != nil || target != "/dev/null" {
			return fmt.Errorf("HAProxy package mask ownership changed; inspect it manually")
		}
	case errors.Is(err, os.ErrNotExist):
		state, err := sharedIngressUnitLoadState(sharedIngressStockUnit)
		if err != nil {
			return err
		}
		if state != "not-found" {
			return fmt.Errorf("existing HAProxy unit (%s) must be managed manually", state)
		}
		if _, err := os.Lstat(sharedIngressStockMask); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("existing HAProxy service file must be managed manually")
		}
		if _, err := os.Lstat("/etc/haproxy"); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("existing HAProxy configuration must be managed manually")
		}
		if err := os.MkdirAll("/etc/x-ui", 0o700); err != nil {
			return err
		}
		if err := sharedIngressWriteNew(sharedIngressMaskOwner, []byte(sharedIngressMaskMark), 0o600); err != nil {
			return err
		}
		if err := os.Symlink("/dev/null", sharedIngressStockMask); err != nil {
			return errors.Join(err, os.Remove(sharedIngressMaskOwner))
		}
	default:
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	state, err := sharedIngressUnitLoadState(sharedIngressStockUnit)
	if err != nil {
		return err
	}
	if state != "masked" {
		return fmt.Errorf("fresh stock HAProxy unit is not masked: %s", state)
	}
	return nil
}

// Install only when explicitly requested. Existing binaries, services and
// configuration are untouched. A failed package installation leaves the
// panel-owned mask in place for safe retries rather than starting stock HAProxy.
func InstallSharedIngressHAProxy(ctx context.Context) (SharedIngressRuntime, error) {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	out, err := sharedIngressRuntimeStatus()
	if err != nil || out.Installed {
		return out, err
	}
	if out.Managed {
		return out, fmt.Errorf("stop or recover shared ingress before installing HAProxy")
	}
	if os.Geteuid() != 0 {
		return out, fmt.Errorf("HAProxy installation requires root")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return out, fmt.Errorf("HAProxy installation requires systemd: %w", err)
	}
	commands, err := sharedIngressInstallCommands(telemtWebPackageManager())
	if err != nil {
		return out, err
	}
	if _, err := exec.LookPath(commands[0][0]); err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if err := sharedIngressEnsurePackageMask(); err != nil {
		return out, err
	}
	for _, command := range commands {
		if err := runTelemtWebCommand(ctx, command...); err != nil {
			return out, fmt.Errorf("HAProxy package installation failed; stock service remains masked: %w", err)
		}
	}
	out, err = sharedIngressRuntimeStatus()
	if err != nil {
		return out, err
	}
	if !out.Installed {
		return out, fmt.Errorf("package command completed but HAProxy binary is unavailable")
	}
	state, err := sharedIngressUnitLoadState(sharedIngressStockUnit)
	if err != nil {
		return out, err
	}
	if state != "masked" {
		return out, fmt.Errorf("stock HAProxy service mask changed during installation; inspect systemd")
	}
	return out, nil
}
