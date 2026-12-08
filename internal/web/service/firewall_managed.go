package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

const (
	firewallManualLabelsKey = "firewallManualRuleLabels"
	managedNftTable         = "xui_firewall"
	managedNftChain         = "input"
	managedIPTablesChain    = "XUI-FIREWALL"
)

var firewallSyncTrigger = make(chan struct{}, 1)

type FirewallManualRuleView struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Label    string `json:"label,omitempty"`
}

type FirewallManagedStatus struct {
	ExternalRules   []FirewallExternalRule   `json:"externalRules"`
	InspectionError string                   `json:"inspectionError,omitempty"`
	RecoveryCode    string                   `json:"recoveryCode,omitempty"`
	KernelRelease   string                   `json:"kernelRelease,omitempty"`
	Supported       bool                     `json:"supported"`
	Backend         string                   `json:"backend"`
	Enabled         bool                     `json:"enabled"`
	AutoSync        bool                     `json:"autoSync"`
	SyncInterval    int                      `json:"syncInterval"`
	Rules           []FirewallRule           `json:"rules"`
	ManualRules     []FirewallManualRuleView `json:"manualRules"`
	Message         string                   `json:"message,omitempty"`
}

func TriggerFirewallSync() {
	select {
	case firewallSyncTrigger <- struct{}{}:
	default:
	}
}

func normalizeFirewallLabel(label string) string {
	label = strings.TrimSpace(label)
	if len(label) > 120 {
		label = label[:120]
	}
	return label
}

func loadFirewallManualLabels() (map[string]string, error) {
	labels := map[string]string{}
	raw, err := firewallSetting(firewallManualLabelsKey, "{}")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return labels, nil
	}
	if err := json.Unmarshal([]byte(raw), &labels); err != nil {
		return nil, err
	}
	return labels, nil
}

func saveFirewallManualLabels(labels map[string]string) error {
	return saveFirewallJSON(firewallManualLabelsKey, labels)
}

func manualRuleViews(rules []FirewallManualRule, labels map[string]string) []FirewallManualRuleView {
	out := make([]FirewallManualRuleView, 0, len(rules))
	for _, rule := range rules {
		out = append(out, FirewallManualRuleView{
			Port:     rule.Port,
			Protocol: rule.Protocol,
			Label:    labels[firewallRuleKey(rule.Port, rule.Protocol)],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Port < out[j].Port || (out[i].Port == out[j].Port && out[i].Protocol < out[j].Protocol)
	})
	return out
}

func managedExtraProtocols(protocol model.Protocol) []string {
	if protocol == model.Shadowsocks {
		return []string{"tcp", "udp"}
	}
	return nil
}

func (s *FirewallService) managedDesiredRules(auto bool, safetyPort int) ([]FirewallRule, error) {
	rules, err := s.desiredRules(auto, safetyPort)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]FirewallRule, len(rules)+8)
	for _, rule := range rules {
		if key := firewallRuleSpec(rule); key != "" {
			byKey[key] = rule
		}
	}

	labels, err := loadFirewallManualLabels()
	if err != nil {
		return nil, err
	}
	for key, rule := range byKey {
		if rule.Source == "manual" {
			if label := normalizeFirewallLabel(labels[key]); label != "" {
				rule.Label = label
				byKey[key] = rule
			}
		}
	}

	// Shadowsocks can serve TCP and UDP on the same inbound port. Transport
	// hints are often absent for it, so explicitly keep both reachable instead
	// of silently defaulting to TCP only.
	if auto {
		selected, err := sharedIngressFirewallSelection()
		if err != nil {
			return nil, err
		}
		var inbounds []model.Inbound
		if err := database.GetDB().Model(&model.Inbound{}).
			Select("id", "listen", "port", "protocol", "remark", "enable", "node_id").
			Where("enable = ? AND node_id IS NULL AND protocol = ?", true, model.Shadowsocks).
			Find(&inbounds).Error; err != nil {
			return nil, err
		}
		for _, inbound := range inbounds {
			if sharedIngressPrivateFirewallInbound(&inbound, selected) || inbound.Port < 1 || inbound.Port > 65535 {
				continue
			}
			label := strings.TrimSpace(inbound.Remark)
			if label == "" {
				label = string(inbound.Protocol)
			}
			for _, proto := range managedExtraProtocols(inbound.Protocol) {
				rule := FirewallRule{Port: inbound.Port, Protocol: proto, Source: "inbound", Label: label}
				key := firewallRuleSpec(rule)
				if old, ok := byKey[key]; !ok || firewallSourcePriority(rule.Source) > firewallSourcePriority(old.Source) {
					byKey[key] = rule
				}
			}
		}
	}

	// Match translated packets only if public UDP 443 is already permitted.
	// This derived rule never grants direct access to an internal listener.
	if rule, ok := byKey["443/udp"]; ok && database.GetDB() != nil {
		var rows []model.Inbound
		if err := database.GetDB().Where("enable = ? AND node_id IS NULL AND protocol = ?", true, model.TrustTunnel).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			if udp := trustTunnelSeparateUDPListener(&row); udp != nil && udp.Port == 443 && row.Port > 0 && row.Port < 65536 && row.Port != 443 {
				rule.TrustTunnelRedirectPorts = append(rule.TrustTunnelRedirectPorts, row.Port)
			}
		}
		sort.Ints(rule.TrustTunnelRedirectPorts)
		byKey["443/udp"] = rule
	}
	out := make([]FirewallRule, 0, len(byKey))
	for _, rule := range byKey {
		out = append(out, rule)
	}
	sortFirewallRules(out)
	return out, nil
}

func nativeFirewallBackend(name, binary string, enabled func(context.Context) (bool, error)) firewallBackend {
	return firewallBackend{name: name, binary: binary, enabled: enabled}
}

func detectOwnedNativeFirewallBackend(ctx context.Context) (firewallBackend, bool) {
	if path, err := exec.LookPath("nft"); err == nil {
		b := nativeFirewallBackend("nftables", path, func(ctx context.Context) (bool, error) {
			_, err := runFirewallCommand(ctx, path, "list", "table", "inet", managedNftTable)
			if err != nil {
				return false, nil
			}
			return true, nil
		})
		if on, _ := b.enabled(ctx); on {
			return b, true
		}
	}
	for _, name := range []string{"iptables-nft", "iptables", "iptables-legacy"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		b := nativeFirewallBackend("iptables", path, func(ctx context.Context) (bool, error) {
			cmd := exec.CommandContext(ctx, path, "-C", "INPUT", "-j", managedIPTablesChain)
			cmd.Env = append(os.Environ(), "LC_ALL=C")
			if err := cmd.Run(); err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					return false, nil
				}
				return false, err
			}
			return true, nil
		})
		if on, _ := b.enabled(ctx); on {
			return b, true
		}
	}
	return firewallBackend{}, false
}

func probeManagedIPTablesBackend(ctx context.Context, binary string) error {
	// Prove the backend works in the running kernel for both families before
	// accepting it. A present binary or successful --version is insufficient.
	if _, err := runFirewallCommand(ctx, binary, "-S", "INPUT"); err != nil {
		return err
	}
	ip6, err := managedIP6TablesPath(binary)
	if err != nil {
		return err
	}
	if ip6 != "" {
		if _, err := runFirewallCommand(ctx, ip6, "-S", "INPUT"); err != nil {
			return fmt.Errorf("%s IPv6 preflight: %w", ip6, err)
		}
	}
	return nil
}

func detectManagedFirewallBackend(ctx context.Context) (firewallBackend, error) {
	return detectManagedFirewallBackendWithRecovery(ctx, true)
}

func detectManagedFirewallBackendWithRecovery(ctx context.Context, allowRecovery bool) (firewallBackend, error) {
	legacy, legacyErr := detectFirewallBackend(ctx)
	if legacyErr != nil && tryLoadLegacyIPTablesModules(ctx, legacyErr) {
		// Re-check UFW/firewalld after loading available kernel modules.
		legacy, legacyErr = detectFirewallBackend(ctx)
	}
	if legacyErr == nil {
		if on, _ := legacy.enabled(ctx); on {
			return legacy, nil
		}
	}
	// UFW with enabled persistent policy must be repaired by the host operator;
	// silently bypassing it with another filtering layer can block panel access.
	if legacyErr != nil && isFirewallKernelCompatibilityError(legacyErr) && ufwConfiguredEnabled() {
		if allowRecovery && tryRecoverManagedFirewallKernel(ctx, []error{legacyErr}) {
			return detectManagedFirewallBackendWithRecovery(ctx, false)
		}
		return firewallBackend{}, fmt.Errorf("UFW is configured enabled but its firewall backend cannot read the kernel ruleset. 3x-ui will not bypass UFW or change active firewall alternatives automatically: restore matching kernel modules or configure supported nft/iptables alternatives for both IPv4 and IPv6, then reload UFW using provider console access: %w", legacyErr)
	}
	if legacyErr != nil && !isFirewallKernelCompatibilityError(legacyErr) && !strings.Contains(legacyErr.Error(), "no supported firewall") {
		return firewallBackend{}, legacyErr
	}
	if native, ok := detectOwnedNativeFirewallBackend(ctx); ok {
		return native, nil
	}
	if legacyErr == nil {
		return legacy, nil
	}

	var probeErrors []error
	if path, err := exec.LookPath("nft"); err == nil {
		safe, err := nftablesSafeForManagedFirewall(ctx, path)
		if err == nil && safe {
			return nativeFirewallBackend("nftables", path, func(ctx context.Context) (bool, error) {
				_, err := runFirewallCommand(ctx, path, "list", "table", "inet", managedNftTable)
				return err == nil, nil
			}), nil
		}
		if err == nil {
			return firewallBackend{}, errors.New("existing nftables input hooks detected; install/use UFW or firewalld, or remove the conflicting native input hook before enabling 3x-ui firewall")
		}
		if !isFirewallKernelCompatibilityError(err) {
			return firewallBackend{}, err
		}
		probeErrors = append(probeErrors, err)
	}
	for _, name := range []string{"iptables-nft", "iptables", "iptables-legacy"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		// Verify the actual IPv4 and IPv6 rulesets, not --version.
		if err := probeManagedIPTablesBackend(ctx, path); err != nil {
			probeErrors = append(probeErrors, err)
			// An explicitly named backend without its matching IPv6 binary
			// is incomplete, but another candidate may still be usable.
			if !isFirewallKernelCompatibilityError(err) &&
				!strings.Contains(err.Error(), "is required alongside") {
				return firewallBackend{}, err
			}
			continue
		}
		return nativeFirewallBackend("iptables", path, func(ctx context.Context) (bool, error) {
			return managedIPTablesJumpExists(ctx, path)
		}), nil
	}
	if len(probeErrors) > 0 {
		if allowRecovery && tryRecoverManagedFirewallKernel(ctx, probeErrors) {
			return detectManagedFirewallBackendWithRecovery(ctx, false)
		}
		return firewallBackend{}, fmt.Errorf("no usable firewall backend (the installed firewall tools cannot access kernel rulesets; install a compatible nftables backend or matching kernel modules): %w", errors.Join(probeErrors...))
	}
	if legacyErr != nil && !strings.Contains(legacyErr.Error(), "no supported firewall") {
		return firewallBackend{}, legacyErr
	}
	return firewallBackend{}, errors.New("no supported firewall found (install ufw, firewalld, nftables, or iptables)")
}

func nftablesSafeForManagedFirewall(ctx context.Context, binary string) (bool, error) {
	out, err := runFirewallCommand(ctx, binary, "-j", "-t", "list", "ruleset")
	if err != nil {
		return false, fmt.Errorf("inspect nftables ruleset: %w", err)
	}
	var doc struct {
		Nftables []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return false, fmt.Errorf("decode nftables ruleset: %w", err)
	}
	ownedTrustTunnel := trustTunnelOwnedFirewallTables(doc.Nftables)
	for _, item := range doc.Nftables {
		raw, ok := item["chain"]
		if !ok {
			continue
		}
		var chain struct {
			Family string `json:"family"`
			Table  string `json:"table"`
			Name   string `json:"name"`
			Hook   string `json:"hook"`
			Policy string `json:"policy"`
			Prio   int    `json:"prio"`
		}
		if json.Unmarshal(raw, &chain) != nil || chain.Hook != "input" {
			continue
		}
		if chain.Family == "inet" && chain.Table == antidpi.NFTTable && chain.Name == antidpi.NFTChain && chain.Policy == "accept" && chain.Prio == 90 {
			continue
		}
		if chain.Family == "inet" && chain.Table == managedNftTable && chain.Name == managedNftChain {
			continue
		}
		if ownedTrustTunnel[chain.Family+"/"+chain.Table] && chain.Name == "guard_internal" &&
			chain.Policy == "accept" && chain.Prio == -10 {
			continue
		}
		return false, nil
	}
	return true, nil
}

func (s *FirewallService) GetManagedStatus(ctx context.Context, safetyPort int) (FirewallManagedStatus, error) {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	return s.managedStatusLocked(ctx, safetyPort)
}

func (s *FirewallService) managedStatusLocked(ctx context.Context, safetyPort int) (FirewallManagedStatus, error) {
	auto, err := firewallAutoSync()
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	manual, err := loadManualFirewallRules()
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	labels, err := loadFirewallManualLabels()
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	status := FirewallManagedStatus{AutoSync: auto, SyncInterval: int(firewallSyncInterval().Seconds()), ManualRules: manualRuleViews(manual, labels)}
	backend, err := detectManagedFirewallBackend(ctx)
	if err != nil {
		status.Message = err.Error()
		status.RecoveryCode, status.KernelRelease = firewallRecoveryDiagnosis(err)
		return status, nil
	}
	status.Supported = true
	status.Backend = backend.name
	external, inspectErr := listExternalFirewallRules(ctx, backend)
	if inspectErr != nil {
		status.InspectionError = inspectErr.Error()
	} else {
		status.ExternalRules = externalRuleViews(external)
	}
	status.Enabled, _ = backend.enabled(ctx)
	desired, err := s.managedDesiredRules(auto, safetyPort)
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	managed, err := loadManagedFirewallRules()
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	owned := map[string]bool{}
	for _, rule := range managed {
		if key := firewallRuleSpec(rule); key != "" {
			owned[key] = rule.Owned
		}
	}

	if backend.name == "nftables" || backend.name == "iptables" {
		if !auto {
			desired = appendFrozenInboundRules(desired, managed)
		}
		present := map[string]bool{}
		if status.Enabled {
			var inspectErr error
			present, inspectErr = observedNativePorts(ctx, backend)
			if inspectErr != nil {
				status.InspectionError = inspectErr.Error()
			}
		}
		for i := range desired {
			key := firewallRuleSpec(desired[i])
			desired[i].Owned = owned[key] || status.Enabled
			desired[i].Exists = status.Enabled && present[key]
		}
		status.Rules = desired
		return status, nil
	}

	existing, err := listFirewallRules(ctx, backend)
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	seen := make(map[string]bool, len(desired))
	for i := range desired {
		key := firewallRuleSpec(desired[i])
		seen[key] = true
		desired[i].Exists = existing[key]
		desired[i].Owned = owned[key]
	}
	if !auto {
		for _, rule := range managed {
			key := firewallRuleSpec(rule)
			if key == "" || rule.Source != "inbound" || seen[key] {
				continue
			}
			rule.Exists = existing[key]
			desired = append(desired, rule)
			seen[key] = true
		}
		sortFirewallRules(desired)
	}
	status.Rules = desired
	return status, nil
}

func (s *FirewallService) SetManagedEnabled(ctx context.Context, enabled bool, safetyPort int) (FirewallManagedStatus, error) {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	backend, err := detectManagedFirewallBackend(ctx)
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	if enabled {
		if err := s.syncManagedLocked(ctx, backend, safetyPort); err != nil {
			return FirewallManagedStatus{}, err
		}
		if backend.name == "ufw" || backend.name == "firewalld" {
			if err := setFirewallBackendEnabled(ctx, backend, true); err != nil {
				return FirewallManagedStatus{}, err
			}
			if err := s.syncManagedLocked(ctx, backend, safetyPort); err != nil {
				return FirewallManagedStatus{}, err
			}
		}
	} else {
		if err := disableManagedBackend(ctx, backend); err != nil {
			return FirewallManagedStatus{}, err
		}
	}
	return s.managedStatusLocked(ctx, safetyPort)
}

func (s *FirewallService) SetManagedAutoSyncPreference(ctx context.Context, enabled bool, safetyPort int) (FirewallManagedStatus, error) {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	settings := &SettingService{}
	if err := settings.setBool(firewallAutoSyncKey, enabled); err != nil {
		return FirewallManagedStatus{}, err
	}
	if enabled {
		backend, err := detectManagedFirewallBackend(ctx)
		if err != nil {
			return FirewallManagedStatus{}, err
		}
		on, _ := backend.enabled(ctx)
		if on {
			if err := s.syncManagedLocked(ctx, backend, safetyPort); err != nil {
				return FirewallManagedStatus{}, err
			}
		}
	}
	return s.managedStatusLocked(ctx, safetyPort)
}

func (s *FirewallService) SyncManaged(ctx context.Context, safetyPort int) (FirewallManagedStatus, error) {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	backend, err := detectManagedFirewallBackend(ctx)
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	if err := s.syncManagedLocked(ctx, backend, safetyPort); err != nil {
		return FirewallManagedStatus{}, err
	}
	return s.managedStatusLocked(ctx, safetyPort)
}

func (s *FirewallService) AddManagedManualRule(ctx context.Context, port int, protocol, label string, safetyPort int) (FirewallManagedStatus, error) {
	return s.changeManagedManualRule(ctx, port, protocol, label, safetyPort, true)
}

func (s *FirewallService) DeleteManagedManualRule(ctx context.Context, port int, protocol string, safetyPort int) (FirewallManagedStatus, error) {
	return s.changeManagedManualRule(ctx, port, protocol, "", safetyPort, false)
}

func (s *FirewallService) changeManagedManualRule(ctx context.Context, port int, protocol, label string, safetyPort int, add bool) (FirewallManagedStatus, error) {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	if port < 1 || port > 65535 {
		return FirewallManagedStatus{}, fmt.Errorf("invalid port %d", port)
	}
	protocols, err := normalizeFirewallProtocols(protocol)
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	manual, err := loadManualFirewallRules()
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	labels, err := loadFirewallManualLabels()
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	set := make(map[string]FirewallManualRule, len(manual)+2)
	for _, rule := range manual {
		set[firewallRuleKey(rule.Port, rule.Protocol)] = rule
	}
	label = normalizeFirewallLabel(label)
	for _, proto := range protocols {
		key := firewallRuleKey(port, proto)
		if add {
			set[key] = FirewallManualRule{Port: port, Protocol: proto}
			if label != "" {
				labels[key] = label
			} else {
				delete(labels, key)
			}
		} else {
			delete(set, key)
			delete(labels, key)
		}
	}
	manual = manual[:0]
	for _, rule := range set {
		manual = append(manual, rule)
	}
	sort.Slice(manual, func(i, j int) bool {
		return manual[i].Port < manual[j].Port || (manual[i].Port == manual[j].Port && manual[i].Protocol < manual[j].Protocol)
	})
	if err := saveFirewallJSON(firewallManualRulesKey, manual); err != nil {
		return FirewallManagedStatus{}, err
	}
	if err := saveFirewallManualLabels(labels); err != nil {
		return FirewallManagedStatus{}, err
	}
	backend, err := detectManagedFirewallBackend(ctx)
	if err != nil {
		return FirewallManagedStatus{}, err
	}
	on, _ := backend.enabled(ctx)
	if on {
		if err := s.syncManagedLocked(ctx, backend, safetyPort); err != nil {
			return FirewallManagedStatus{}, err
		}
	}
	return s.managedStatusLocked(ctx, safetyPort)
}

func (s *FirewallService) syncManagedLocked(ctx context.Context, backend firewallBackend, safetyPort int) error {
	auto, err := firewallAutoSync()
	if err != nil {
		return err
	}
	desired, err := s.managedDesiredRules(auto, safetyPort)
	if err != nil {
		return err
	}
	if backend.name == "nftables" {
		if err := applyManagedNftables(ctx, backend.binary, desired); err != nil {
			return err
		}
		return saveManagedOwnedRules(desired)
	}
	if backend.name == "iptables" {
		if err := applyManagedIPTables(ctx, backend.binary, desired); err != nil {
			return err
		}
		return saveManagedOwnedRules(desired)
	}

	existing, err := listFirewallRules(ctx, backend)
	if err != nil {
		return err
	}
	managed, err := loadManagedFirewallRules()
	if err != nil {
		return err
	}
	old := map[string]FirewallRule{}
	for _, rule := range managed {
		if key := firewallRuleSpec(rule); key != "" {
			old[key] = rule
		}
	}
	want := map[string]bool{}
	next := make([]FirewallRule, 0, len(desired)+len(managed))
	for _, rule := range desired {
		key := firewallRuleSpec(rule)
		if key == "" {
			continue
		}
		want[key] = true
		rule.Owned = old[key].Owned
		if !existing[key] {
			if err := addFirewallRule(ctx, backend, rule); err != nil {
				return err
			}
			rule.Owned = true
			existing[key] = true
		}
		rule.Exists = true
		next = append(next, rule)
	}
	for _, rule := range managed {
		key := firewallRuleSpec(rule)
		if key == "" || want[key] {
			continue
		}
		if !auto && rule.Source == "inbound" {
			rule.Exists = false
			next = append(next, rule)
			continue
		}
		if !rule.Owned || !existing[key] {
			continue
		}
		if err := deleteFirewallRule(ctx, backend, rule); err != nil {
			return err
		}
	}
	for i := range next {
		next[i].Exists = false
	}
	return saveFirewallJSON(firewallManagedRulesKey, next)
}

func saveManagedOwnedRules(rules []FirewallRule) error {
	out := make([]FirewallRule, 0, len(rules))
	for _, rule := range rules {
		rule.Owned = true
		rule.Exists = false
		out = append(out, rule)
	}
	return saveFirewallJSON(firewallManagedRulesKey, out)
}

func disableManagedBackend(ctx context.Context, backend firewallBackend) error {
	switch backend.name {
	case "nftables":
		_, _ = runFirewallCommand(ctx, backend.binary, "delete", "table", "inet", managedNftTable)
		return nil
	case "iptables":
		return removeManagedIPTables(ctx, backend.binary)
	default:
		return setFirewallBackendEnabled(ctx, backend, false)
	}
}

func nftPortExpression(rule FirewallRule) string {
	if rule.PortRange != "" {
		spec := strings.SplitN(firewallRuleSpec(rule), "/", 2)
		if len(spec) == 2 {
			return spec[0]
		}
	}
	return strconv.Itoa(rule.Port)
}

func applyManagedNftables(ctx context.Context, binary string, rules []FirewallRule) error {
	safe, err := nftablesSafeForManagedFirewall(ctx, binary)
	if err != nil {
		return err
	}
	if !safe {
		_, _ = runFirewallCommand(ctx, binary, "delete", "table", "inet", managedNftTable)
		return errors.New("another nftables input hook appeared; 3x-ui removed its managed table to avoid overriding administrator firewall policy")
	}
	tables, err := runFirewallCommand(ctx, binary, "list", "tables")
	if err != nil {
		return err
	}
	var script strings.Builder
	if gatewayTablePresent(tables, "inet", managedNftTable) {
		script.WriteString("delete table inet " + managedNftTable + "\n")
	}
	script.WriteString("table inet " + managedNftTable + " {\n")
	script.WriteString(" chain " + managedNftChain + " {\n")
	script.WriteString("  type filter hook input priority 100; policy drop;\n")
	script.WriteString("  ct state established,related accept\n")
	script.WriteString("  iifname \"lo\" accept\n")
	script.WriteString("  ip protocol icmp accept\n")
	script.WriteString("  ip6 nexthdr ipv6-icmp accept\n")
	for _, rule := range rules {
		spec := firewallRuleSpec(rule)
		if spec == "" {
			continue
		}
		parts := strings.SplitN(spec, "/", 2)
		script.WriteString("  " + parts[1] + " dport " + nftPortExpression(rule) + " accept\n")
		if spec == "443/udp" {
			script.WriteString(trustTunnelRedirectFirewallRules(rule.TrustTunnelRedirectPorts))
		}
	}
	script.WriteString(" }\n}\n")
	// Validate and replace in one nft transaction. Deleting first would leave
	// the host unprotected if parsing/applying the replacement fails.
	for _, args := range [][]string{{"-c", "-f", "-"}, {"-f", "-"}} {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		cmd.Stdin = strings.NewReader(script.String())
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("apply nftables firewall: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func iptablesPortExpression(rule FirewallRule) string {
	if rule.PortRange != "" {
		spec := strings.SplitN(firewallRuleSpec(rule), "/", 2)
		if len(spec) == 2 {
			return strings.ReplaceAll(spec[0], "-", ":")
		}
	}
	return strconv.Itoa(rule.Port)
}

func applyManagedIPTables(ctx context.Context, binary string, rules []FirewallRule) error {
	ip6, err := managedIP6TablesPath(binary)
	if err != nil {
		return err
	}
	if err := applyManagedIPTablesBinary(ctx, binary, "icmp", rules); err != nil {
		return err
	}
	if ip6 != "" {
		if err := applyManagedIPTablesBinary(ctx, ip6, "ipv6-icmp", rules); err != nil {
			return err
		}
	}
	return nil
}

func applyManagedIPTablesBinary(ctx context.Context, binary, icmpProto string, rules []FirewallRule) error {
	_, _ = runFirewallCommand(ctx, binary, "-N", managedIPTablesChain)
	if _, err := runFirewallCommand(ctx, binary, "-F", managedIPTablesChain); err != nil {
		return err
	}
	base := [][]string{
		{"-A", managedIPTablesChain, "-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "ACCEPT"},
		{"-A", managedIPTablesChain, "-i", "lo", "-j", "ACCEPT"},
		{"-A", managedIPTablesChain, "-p", icmpProto, "-j", "ACCEPT"},
	}
	for _, args := range base {
		if _, err := runFirewallCommand(ctx, binary, args...); err != nil {
			return err
		}
	}
	for _, rule := range rules {
		spec := firewallRuleSpec(rule)
		if spec == "" {
			continue
		}
		parts := strings.SplitN(spec, "/", 2)
		args := []string{"-A", managedIPTablesChain, "-p", parts[1], "--dport", iptablesPortExpression(rule), "-j", "ACCEPT"}
		if _, err := runFirewallCommand(ctx, binary, args...); err != nil {
			return err
		}
	}
	if _, err := runFirewallCommand(ctx, binary, "-A", managedIPTablesChain, "-j", "DROP"); err != nil {
		return err
	}
	for {
		cmd := exec.CommandContext(ctx, binary, "-C", "INPUT", "-j", managedIPTablesChain)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		if cmd.Run() != nil {
			break
		}
		_, _ = runFirewallCommand(ctx, binary, "-D", "INPUT", "-j", managedIPTablesChain)
	}
	_, err := runFirewallCommand(ctx, binary, "-A", "INPUT", "-j", managedIPTablesChain)
	return err
}

func removeManagedIPTables(ctx context.Context, binary string) error {
	for _, candidate := range []string{binary, ip6tablesBinary(binary)} {
		path, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		for {
			cmd := exec.CommandContext(ctx, path, "-C", "INPUT", "-j", managedIPTablesChain)
			cmd.Env = append(os.Environ(), "LC_ALL=C")
			if cmd.Run() != nil {
				break
			}
			_, _ = runFirewallCommand(ctx, path, "-D", "INPUT", "-j", managedIPTablesChain)
		}
		_, _ = runFirewallCommand(ctx, path, "-F", managedIPTablesChain)
		_, _ = runFirewallCommand(ctx, path, "-X", managedIPTablesChain)
	}
	return nil
}
