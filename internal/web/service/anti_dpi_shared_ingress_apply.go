package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/protocolserver"
)

const sharedIngressMigrationKey = "sharedIngressMigrationV1"

type SharedIngressApplyRequest struct {
	Groups []SharedIngressRequest `json:"groups"`
	Moves  []SharedIngressMove    `json:"moves"`
}

type sharedIngressMigrationRow struct {
	SharedIngressMove
	Protocol model.Protocol          `json:"protocol"`
	Tag      string                  `json:"tag"`
	Sidecar  *telemtVPNMigrationPlan `json:"sidecar,omitempty"`
}

type sharedIngressMigrationJournal struct {
	Core  string                      `json:"core"`
	Moves []sharedIngressMigrationRow `json:"moves"`
}

func readSharedIngressMigration(db *gorm.DB) (*sharedIngressMigrationJournal, error) {
	if db == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	var setting model.Setting
	err := db.Where("key = ?", sharedIngressMigrationKey).First(&setting).Error
	if database.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var journal sharedIngressMigrationJournal
	if err := json.Unmarshal([]byte(setting.Value), &journal); err != nil {
		return nil, err
	}
	if err := validateSharedIngressMigrationJournal(&journal); err != nil {
		return nil, err
	}
	return &journal, nil
}

// Only supported TCP listeners may be moved. Authenticated REALITY and
// ShadowTLS checks are performed before changes and after activation.
func sharedIngressApplyProjection(rows []model.Inbound, req SharedIngressApplyRequest) ([]model.Inbound, *sharedIngressMigrationJournal, SharedIngressPreview, error) {
	var empty SharedIngressPreview
	if len(req.Groups) == 0 || len(req.Groups) > sharedIngressMaxGroups || len(req.Moves) == 0 || len(req.Moves) > 256 {
		return nil, nil, empty, fmt.Errorf("invalid shared ingress migration selection")
	}
	projected := append([]model.Inbound(nil), rows...)
	byID := map[int]int{}
	for i, row := range rows {
		byID[row.Id] = i
	}
	selected := map[int]SharedIngressRequest{}
	publicPorts, newPorts := map[int]bool{}, map[int]bool{}
	for _, group := range req.Groups {
		if group.Port == nil || *group.Port < 1 || *group.Port > 65535 || group.Groups != nil || publicPorts[*group.Port] {
			return nil, nil, empty, fmt.Errorf("invalid or duplicate public port")
		}
		publicPorts[*group.Port] = true
		for _, id := range group.InboundIDs {
			if _, exists := selected[id]; exists {
				return nil, nil, empty, fmt.Errorf("duplicate selected inbound %d", id)
			}
			selected[id] = group
		}
	}
	journal := &sharedIngressMigrationJournal{}
	seen := map[int]bool{}
	for _, move := range req.Moves {
		i, exists := byID[move.ID]
		group, selectedOK := selected[move.ID]
		if !exists || !selectedOK || seen[move.ID] || move.PublicPort != *group.Port || move.NewListen != "127.0.0.1" ||
			move.NewPort < 18200 || move.NewPort > 19999 || publicPorts[move.NewPort] || newPorts[move.NewPort] {
			return nil, nil, empty, fmt.Errorf("invalid migration for inbound %d", move.ID)
		}
		row := rows[i]
		if row.Listen != move.OldListen || row.Port != move.OldPort || telemtVPNMigrationRevision(row) != move.Revision {
			return nil, nil, empty, fmt.Errorf("inbound %d changed; refresh the preview", row.Id)
		}
		candidate, ok := sharedIngressMigrationCandidate(row, strings.ToLower(strings.TrimSpace(group.PublicDomain)), move.PublicPort)
		if !ok {
			return nil, nil, empty, fmt.Errorf("inbound %d cannot be migrated automatically", row.Id)
		}
		candidate.Port = move.NewPort
		_, _, _, security, err := sharedIngressProxyEndpoint(&candidate, group.PublicDomain, move.PublicPort)
		if err != nil {
			return nil, nil, empty, err
		}
		if !sharedIngressMigrationSecuritySupported(row.Protocol, security) {
			return nil, nil, empty, fmt.Errorf("inbound %d requires manual migration", row.Id)
		}
		for _, other := range rows {
			if port, _ := spansOverlap(inboundListenerSpans(&other), []listenerSpan{{move.NewPort, move.NewPort, transportTCP}}); port > 0 {
				return nil, nil, empty, fmt.Errorf("proposed backend port %d is already configured", move.NewPort)
			}
		}
		seen[move.ID], newPorts[move.NewPort] = true, true
		projected[i] = candidate
		sidecar, _, err := sharedIngressSidecarMigration(row, move.PublicPort)
		if err != nil {
			return nil, nil, empty, err
		}
		if sidecar != nil {
			sidecar.NewListen, sidecar.NewPort = move.NewListen, move.NewPort
		}
		journal.Moves = append(journal.Moves, sharedIngressMigrationRow{SharedIngressMove: move, Protocol: row.Protocol, Tag: row.Tag, Sidecar: sidecar})
	}
	plan, err := planSharedIngressRequest(projected, SharedIngressRequest{Groups: req.Groups})
	if err != nil {
		return nil, nil, empty, err
	}
	if len(plan.Blockers) != 0 || plan.Config == "" {
		return nil, nil, plan, fmt.Errorf("projected plan is not valid: %v", plan.Blockers)
	}
	return projected, journal, plan, nil
}

// Store the recovery journal and the draft in the same transaction as the
// listener changes. No credentials or full client settings are copied.
func stageSharedIngressMigration(req SharedIngressApplyRequest, coreType, expectedConfig string) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		draft, err := readSharedIngressDraft(tx)
		if err != nil {
			return err
		}
		pending, err := readSharedIngressMigration(tx)
		if err != nil {
			return err
		}
		if pending != nil || len(draft.Groups) != 0 {
			return fmt.Errorf("clear saved groups or restore the previous migration first")
		}
		var rows []model.Inbound
		if err := tx.Where("node_id IS NULL").Order("id ASC").Find(&rows).Error; err != nil {
			return err
		}
		projected, journal, plan, err := sharedIngressApplyProjection(rows, req)
		if err != nil {
			return err
		}
		if plan.Config != expectedConfig {
			return fmt.Errorf("shared ingress plan changed; refresh preview")
		}
		journal.Core = coreType
		for _, move := range journal.Moves {
			var refs int64
			if err := tx.Model(&model.InboundFallback{}).Where("master_id = ? OR child_id = ?", move.ID, move.ID).Count(&refs).Error; err != nil {
				return err
			}
			if refs != 0 {
				return fmt.Errorf("inbound %d has dependent fallbacks", move.ID)
			}
			updates := map[string]any{"listen": move.NewListen, "port": move.NewPort}
			for i := range projected {
				if projected[i].Id != move.ID {
					continue
				}
				conflict, err := checkPortConflictTx(tx, &projected[i], move.ID)
				if err != nil {
					return err
				}
				if conflict != nil {
					return errors.New(conflict.String())
				}
				if move.Sidecar != nil {
					updates["settings"] = projected[i].Settings
				}
				break
			}
			if err := tx.Model(&model.Inbound{}).Where("id = ?", move.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
		for _, group := range req.Groups {
			candidate := &model.Inbound{Protocol: model.HTTP, Port: *group.Port, Settings: "{}"}
			conflict, err := checkPortConflictWithSharedIngress(tx, candidate, 0, true)
			if err != nil {
				return err
			}
			if conflict != nil {
				return errors.New(conflict.String())
			}
		}
		raw, err := json.Marshal(journal)
		if err != nil {
			return err
		}
		if err := saveSettingIn(tx, sharedIngressMigrationKey, string(raw)); err != nil {
			return err
		}
		raw, err = json.Marshal(SharedIngressDraft{Groups: req.Groups})
		if err != nil {
			return err
		}
		return saveSettingIn(tx, sharedIngressDraftKey, string(raw))
	})
}

func restoreSharedIngressMigrationRows() error {
	return runSerializedTx(func(tx *gorm.DB) error {
		journal, err := readSharedIngressMigration(tx)
		if err != nil || journal == nil {
			return err
		}
		for _, move := range journal.Moves {
			var row model.Inbound
			if err := tx.First(&row, move.ID).Error; err != nil {
				return err
			}
			if row.NodeID != nil || row.Protocol != move.Protocol || row.Tag != move.Tag {
				return fmt.Errorf("inbound %d identity changed; recovery requires manual inspection", move.ID)
			}
			if row.Listen == move.OldListen && row.Port == move.OldPort {
				continue
			}
			if row.Listen != move.NewListen || row.Port != move.NewPort {
				return fmt.Errorf("inbound %d listener changed; refusing unsafe recovery", move.ID)
			}
			row.Listen, row.Port = move.OldListen, move.OldPort
			row.Settings, err = restoreSharedIngressSidecarSettings(row.Settings, move.Sidecar)
			if err != nil {
				return err
			}
			conflict, err := checkPortConflictWithSharedIngress(tx, &row, row.Id, true)
			if err != nil {
				return err
			}
			if conflict != nil {
				return errors.New(conflict.String())
			}
			if err := tx.Model(&model.Inbound{}).Where("id = ?", row.Id).Updates(map[string]any{"listen": row.Listen, "port": row.Port, "settings": row.Settings}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func sharedIngressVerifyOwner(ctx context.Context, port int, binaries ...string) error {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, "ss", "-lntpH", fmt.Sprintf("sport = :%d", port)).Output()
	if err != nil {
		return err
	}
	return validateTelemtVPNListenerOwners(strings.Split(string(output), "\n"), binaries, func(pid string) (string, error) {
		return os.Readlink(filepath.Join("/proc", pid, "exe"))
	})
}

// Compare certificates on local sockets only. This is a route identity
// check, not a public CA or an authenticated VPN-client test.
func sharedIngressLocalLeaf(ctx context.Context, address, sni string, expected []byte) ([]byte, error) {
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var leaf []byte
	dialer := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 3 * time.Second},
		Config: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			ServerName:         sni,
			NextProtos:         []string{"h2", "http/1.1"},
			InsecureSkipVerify: true, // local certificate identity comparison
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 {
					return fmt.Errorf("missing TLS certificate")
				}
				leaf = state.PeerCertificates[0].Raw
				if expected != nil && !bytes.Equal(leaf, expected) {
					return fmt.Errorf("TLS route certificate changed")
				}
				return nil
			},
		},
	}
	conn, err := dialer.DialContext(probe, "tcp", address)
	if err != nil {
		return nil, err
	}
	_ = conn.Close()
	return leaf, nil
}

func restoreSharedIngressMigrationLocked() error {
	journal, err := readSharedIngressMigration(database.GetDB())
	if err != nil || journal == nil {
		return err
	}
	coreType, err := (&SettingService{}).GetCoreType()
	if err != nil {
		return err
	}
	if coreType != journal.Core {
		return fmt.Errorf("select the original VPN core before restoring listeners")
	}
	managed, err := sharedIngressJournalPresent()
	if err != nil {
		return err
	}
	if managed {
		if err := removeSharedIngressRuntime(); err != nil {
			return err
		}
	}
	if err := restoreSharedIngressMigrationRows(); err != nil {
		return err
	}
	InvalidateSubData()
	TriggerFirewallSync()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := restartTelemtMigrationRuntime(ctx, NativeCore(coreType), sharedIngressSidecarMoves(journal)); err != nil {
		return err
	}
	return clearSharedIngressMigration()
}

func RestoreSharedIngressMigration() (SharedIngressRuntime, error) {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	err := restoreSharedIngressMigrationLocked()
	status, statusErr := sharedIngressRuntimeStatus()
	return status, errors.Join(err, statusErr)
}

func ApplySharedIngressMigration(ctx context.Context, req SharedIngressApplyRequest) (SharedIngressRuntime, error) {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	status, err := sharedIngressRuntimeStatus()
	if err != nil {
		return status, err
	}
	if os.Geteuid() != 0 || !status.Installed || status.Managed || status.Migrated {
		return status, fmt.Errorf("migration requires root, HAProxy and no existing managed runtime")
	}
	db := database.GetDB()
	if db == nil {
		return status, fmt.Errorf("database unavailable")
	}
	draft, err := readSharedIngressDraft(db)
	if err != nil {
		return status, err
	}
	if len(draft.Groups) != 0 {
		return status, fmt.Errorf("release existing saved groups before migration")
	}
	coreType, err := (&SettingService{}).GetCoreType()
	if err != nil {
		return status, err
	}
	if !IsNativeCore(coreType) || !NativeCore(coreType).IsRunning() {
		return status, fmt.Errorf("migration requires a running selected native core")
	}
	core := NativeCore(coreType)
	var rows []model.Inbound
	if err := db.Where("node_id IS NULL").Order("id ASC").Find(&rows).Error; err != nil {
		return status, err
	}
	_, journal, plan, err := sharedIngressApplyProjection(rows, req)
	if err != nil {
		return status, err
	}
	state, err := readTelemtWebState()
	if err != nil {
		return status, err
	}
	oldPorts := map[int]bool{}
	for _, move := range journal.Moves {
		oldPorts[move.OldPort] = true
	}
	for _, group := range req.Groups {
		if state.Enabled && *group.Port == 443 {
			return status, fmt.Errorf("Telemt already owns TCP 443")
		}
		if !oldPorts[*group.Port] && !telemtWebPortAvailable(*group.Port) {
			return status, fmt.Errorf("TCP %d is occupied", *group.Port)
		}
	}
	binary, err := exec.LookPath("haproxy")
	if err != nil {
		return status, err
	}
	if _, err := checkSharedIngressBinary(ctx, binary, plan.Config); err != nil {
		return status, err
	}
	probes := make(map[int]sharedIngressMigrationProbe)
	owners := make(map[int][]string)
	for _, move := range journal.Moves {
		allowed := []string{core.BinaryPath()}
		if move.Protocol == model.NaiveProxy {
			allowed = append(allowed, protocolserver.BinaryPath(model.NaiveProxy))
		}
		if move.Protocol == model.VetroffProxy {
			allowed = append(allowed, telemtMigrationVetroffBinary())
		}
		if move.Protocol == model.TrustTunnel {
			allowed = append(allowed, telemtMigrationTrustTunnelBinary())
		}
		if err := verifySharedIngressSidecar(ctx, move.Sidecar, false); err != nil {
			return status, fmt.Errorf("inbound %d original UDP transport: %w", move.ID, err)
		}
		if err := sharedIngressVerifyOwner(ctx, move.OldPort, allowed...); err != nil {
			return status, fmt.Errorf("inbound %d socket owner: %w", move.ID, err)
		}
		owners[move.ID] = allowed
		if !telemtWebPortAvailable(move.NewPort) {
			return status, fmt.Errorf("backend port %d is occupied", move.NewPort)
		}
		for _, route := range plan.Routes {
			if route.ID != move.ID {
				continue
			}
			var row model.Inbound
			if err := db.First(&row, move.ID).Error; err != nil {
				return status, err
			}
			if telemtVPNMigrationRevision(row) != move.Revision {
				return status, fmt.Errorf("inbound %d changed; refresh the preview", move.ID)
			}
			probe, err := newSharedIngressMigrationProbe(ctx, &row, route, coreType)
			if err != nil {
				return status, fmt.Errorf("original listener %d: %w", move.ID, err)
			}
			probes[move.ID] = probe
		}
	}
	if err := stageSharedIngressMigration(req, coreType, plan.Config); err != nil {
		return status, err
	}
	InvalidateSubData()
	TriggerFirewallSync()
	rollback := func(cause error) (SharedIngressRuntime, error) {
		err := restoreSharedIngressMigrationLocked()
		out, statusErr := sharedIngressRuntimeStatus()
		return out, errors.Join(cause, err, statusErr)
	}
	if err := restartTelemtMigrationRuntime(ctx, core, sharedIngressSidecarMoves(journal)); err != nil {
		return rollback(err)
	}
	for _, route := range plan.Routes {
		if probe, ok := probes[route.ID]; ok {
			host, portText, err := net.SplitHostPort(route.Backend)
			if err != nil {
				return rollback(err)
			}
			port, err := strconv.Atoi(portText)
			if err != nil {
				return rollback(err)
			}
			if err := sharedIngressVerifyOwner(ctx, port, owners[route.ID]...); err != nil {
				return rollback(fmt.Errorf("migrated backend %d owner: %w", route.ID, err))
			}
			if err := probe.verify(ctx, host, port, coreType); err != nil {
				return rollback(fmt.Errorf("migrated backend %d: %w", route.ID, err))
			}
		}
	}
	for _, move := range journal.Moves {
		if err := verifySharedIngressSidecar(ctx, move.Sidecar, true); err != nil {
			return rollback(fmt.Errorf("inbound %d UDP transport after migration: %w", move.ID, err))
		}
	}
	out, err := startSharedIngressLocked(ctx)
	if err != nil {
		return rollback(err)
	}
	for _, route := range plan.Routes {
		if probe, ok := probes[route.ID]; ok {
			if err := probe.verify(ctx, "127.0.0.1", route.PublicPort, coreType); err != nil {
				return rollback(fmt.Errorf("published route %d: %w", route.ID, err))
			}
		}
	}
	for _, move := range journal.Moves {
		if err := verifySharedIngressSidecar(ctx, move.Sidecar, true); err != nil {
			return rollback(fmt.Errorf("inbound %d UDP transport after HAProxy startup: %w", move.ID, err))
		}
	}
	if err := publishSharedIngress(plan); err != nil {
		return rollback(err)
	}
	return out, nil
}

func validateSharedIngressMigrationJournal(journal *sharedIngressMigrationJournal) error {
	if journal == nil || !IsNativeCore(journal.Core) || len(journal.Moves) == 0 || len(journal.Moves) > 256 {
		return fmt.Errorf("invalid shared ingress recovery journal")
	}
	ids, ports := map[int]bool{}, map[int]bool{}
	for _, move := range journal.Moves {
		if move.ID <= 0 || ids[move.ID] || move.OldPort < 1 || move.OldPort > 65535 ||
			move.PublicPort < 1 || move.PublicPort > 65535 || move.NewPort < 18200 || move.NewPort > 19999 ||
			move.NewPort == move.PublicPort || ports[move.NewPort] || move.NewListen != "127.0.0.1" ||
			move.Tag == "" || !sharedIngressMigrationSecuritySupported(move.Protocol, "tls") {
			return fmt.Errorf("invalid shared ingress recovery entry for inbound %d", move.ID)
		}
		if move.Sidecar != nil {
			s := move.Sidecar
			if (move.Protocol != model.VetroffProxy && move.Protocol != model.TrustTunnel) ||
				s.ID != move.ID || s.Protocol != string(move.Protocol) || s.OldListen != move.OldListen ||
				s.OldPort != move.OldPort || s.NewListen != move.NewListen || s.NewPort != move.NewPort {
				return fmt.Errorf("invalid shared ingress sidecar recovery entry")
			}
			if s.TrustTunnelQUICBind != "" {
				if err := validateTelemtTrustTunnelMove(*s); err != nil {
					return err
				}
			}
		}
		ids[move.ID], ports[move.NewPort] = true, true
	}
	return nil
}

func clearSharedIngressMigration() error {
	defer InvalidateSubData()
	defer TriggerFirewallSync()
	return runSerializedTx(func(tx *gorm.DB) error {
		if err := saveSettingIn(tx, sharedIngressDraftKey, `{"groups":[]}`); err != nil {
			return err
		}
		return tx.Where("key = ?", sharedIngressMigrationKey).Delete(&model.Setting{}).Error
	})
}

// Recover incomplete migrations before the VPN core starts. A committed
// publication is preserved even if the operator disabled autostart.
func RecoverInterruptedSharedIngressMigration() error {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	journal, err := readSharedIngressMigration(database.GetDB())
	if err != nil || journal == nil {
		return err
	}
	if _, err := readSharedIngressPublication(); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("invalid shared ingress publication; manual recovery required: %w", err)
	}
	core, err := (&SettingService{}).GetCoreType()
	if err != nil {
		return err
	}
	if core != journal.Core {
		return fmt.Errorf("shared ingress recovery requires original VPN core")
	}
	managed, err := sharedIngressJournalPresent()
	if err != nil {
		return err
	}
	if managed {
		if err := removeSharedIngressRuntime(); err != nil {
			return err
		}
	} else if _, err := os.Lstat(sharedIngressUnitPath); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("unowned shared ingress unit; manual recovery required")
	}
	if err := restoreSharedIngressMigrationRows(); err != nil {
		return err
	}
	return clearSharedIngressMigration()
}
