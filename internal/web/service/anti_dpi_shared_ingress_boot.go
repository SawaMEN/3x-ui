package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

const (
	sharedIngressAutostartPath = sharedIngressDir + "/autostart"
	sharedIngressAutostartMark = "shared ingress autostart v1\n"
)

func sharedIngressAutostartEnabled() (bool, error) {
	raw, err := os.ReadFile(sharedIngressAutostartPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if string(raw) != sharedIngressAutostartMark {
		return false, fmt.Errorf("invalid shared ingress autostart marker")
	}
	return true, nil
}

func clearSharedIngressAutostart() error {
	err := os.Remove(sharedIngressAutostartPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func validateSharedIngressBootPlan(rows []model.Inbound, draft SharedIngressDraft, publication sharedIngressPublication, config string) (SharedIngressPreview, error) {
	plan, err := planSharedIngressRequest(rows, SharedIngressRequest{Groups: draft.Groups})
	if err != nil {
		return plan, err
	}
	if len(plan.Blockers) != 0 || plan.Config == "" || plan.Config != config || publication.Config != config ||
		!slices.Equal(plan.Routes, publication.Routes) {
		return plan, fmt.Errorf("saved shared ingress routes or config changed; restore or reconfigure before startup")
	}
	return plan, nil
}

// Validate immutable artifacts against current rows, not just syntax.
func sharedIngressBootPlan(ctx context.Context) (SharedIngressPreview, error) {
	var empty SharedIngressPreview
	db := database.GetDB()
	if db == nil {
		return empty, fmt.Errorf("database unavailable")
	}
	expected, err := os.ReadFile(sharedIngressJournal)
	if err != nil {
		return empty, err
	}
	unit, err := os.ReadFile(sharedIngressUnitPath)
	if err != nil {
		return empty, err
	}
	if string(unit) != string(expected) {
		return empty, fmt.Errorf("shared ingress unit ownership changed")
	}
	publication, err := readSharedIngressPublication()
	if err != nil {
		return empty, err
	}
	config, err := os.ReadFile(sharedIngressConfigPath)
	if err != nil {
		return empty, err
	}
	draft, err := readSharedIngressDraft(db)
	if err != nil {
		return empty, err
	}
	var rows []model.Inbound
	if err := db.WithContext(ctx).Where("node_id IS NULL").Order("id ASC").Find(&rows).Error; err != nil {
		return empty, err
	}
	plan, err := validateSharedIngressBootPlan(rows, draft, publication, string(config))
	if err != nil {
		return plan, err
	}
	state, err := readTelemtWebState()
	if err != nil {
		return plan, err
	}
	for _, group := range plan.Groups {
		if state.Enabled && group.Port == 443 {
			return plan, fmt.Errorf("Telemt already owns TCP 443")
		}
		candidate := &model.Inbound{Protocol: model.HTTP, Port: group.Port, Settings: "{}"}
		conflict, err := checkPortConflictWithSharedIngress(db, candidate, 0, true)
		if err != nil {
			return plan, err
		}
		if conflict != nil {
			return plan, errors.New(conflict.String())
		}
	}
	binary, err := exec.LookPath("haproxy")
	if err != nil {
		return plan, err
	}
	if _, err := checkSharedIngressBinary(ctx, binary, plan.Config); err != nil {
		return plan, err
	}
	return plan, nil
}

func SetSharedIngressAutostart(ctx context.Context, enabled bool) (SharedIngressRuntime, error) {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	out, err := sharedIngressRuntimeStatus()
	if err != nil {
		return out, err
	}
	if !enabled {
		err = clearSharedIngressAutostart()
	} else if !out.Managed || !out.Running {
		return out, fmt.Errorf("start and verify shared ingress before enabling autostart")
	} else if _, err = sharedIngressBootPlan(ctx); err != nil {
		return out, err
	} else if !out.Autostart {
		err = sharedIngressWriteNew(sharedIngressAutostartPath, []byte(sharedIngressAutostartMark), 0o600)
	}
	out, statusErr := sharedIngressRuntimeStatus()
	return out, errors.Join(err, statusErr)
}

// Called after the panel has started the VPN core. The unit is deliberately
// not enabled independently in systemd: current DB state is the authority.
func RecoverSharedIngressAutostart(ctx context.Context) error {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	enabled, err := sharedIngressAutostartEnabled()
	if err != nil || !enabled {
		return err
	}
	plan, err := sharedIngressBootPlan(ctx)
	if err != nil {
		return err
	}
	for _, route := range plan.Routes {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		conn, err := (&net.Dialer{}).DialContext(probe, "tcp", route.Backend)
		cancel()
		if err != nil {
			return fmt.Errorf("shared ingress backend %d unavailable: %w", route.ID, err)
		}
		_ = conn.Close()
	}
	if systemctl("is-active", "--quiet", sharedIngressUnit) == nil {
		return nil
	}
	for _, group := range plan.Groups {
		if !telemtWebPortAvailable(group.Port) {
			return fmt.Errorf("shared ingress public TCP %d is occupied", group.Port)
		}
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := systemctl("start", sharedIngressUnit); err != nil {
		return err
	}
	for _, group := range plan.Groups {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		conn, err := (&net.Dialer{}).DialContext(probe, "tcp", fmt.Sprintf("127.0.0.1:%d", group.Port))
		cancel()
		if err != nil {
			return errors.Join(err, systemctl("stop", sharedIngressUnit))
		}
		_ = conn.Close()
	}
	if systemctl("is-active", "--quiet", sharedIngressUnit) != nil {
		return fmt.Errorf("shared ingress did not stay active after recovery")
	}
	InvalidateSubData()
	TriggerFirewallSync()
	return nil
}
