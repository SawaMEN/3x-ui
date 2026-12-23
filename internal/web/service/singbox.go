package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/SawaMEN/3x-ui/v3/internal/amneziawgnet"
	"github.com/SawaMEN/3x-ui/v3/internal/clientlimit"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/externalvpn"
	"github.com/SawaMEN/3x-ui/v3/internal/hiddify"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
	"github.com/SawaMEN/3x-ui/v3/internal/oxidns"
	"github.com/SawaMEN/3x-ui/v3/internal/protocolserver"
	"github.com/SawaMEN/3x-ui/v3/internal/sidecaregress"
	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
	"github.com/SawaMEN/3x-ui/v3/internal/tuic"
	"github.com/SawaMEN/3x-ui/v3/internal/util/tail"
	"github.com/SawaMEN/3x-ui/v3/internal/zapret2"
)

var (
	singBoxInboundService InboundService
	singBoxSettingService SettingService
	singBoxApplyMu        sync.Mutex
	singBoxTemplateMu     sync.Mutex
)

// SetSingBoxDependencies wires the panel services used by the sing-box
// config generator. It mirrors the existing Xray service lifecycle wiring.
func SetSingBoxDependencies(inbound *InboundService, settings *SettingService) {
	if inbound != nil {
		singBoxInboundService = *inbound
	}
	if settings != nil {
		singBoxSettingService = *settings
	}
}

type SingBoxService struct {
	engine                string
	strictProtocolServers model.Protocol
	gateway               *GatewayNetworkService
}

func singBoxInboundRequiresUsers(protocol model.Protocol) bool {
	switch protocol {
	case model.VLESS, model.VMESS, model.Shadowsocks, model.Trojan, model.MASQUE, model.Snell, model.NaiveProxy, model.Hysteria, model.ShadowTLS, model.AnyTLS, model.TUIC:
		return true
	default:
		return false
	}
}

// These listeners run in their own local processes, outside sing-box.
// Never emit them as sing-box inbounds or reserve sing-box client lookups for them.
func isLocalSidecarInbound(protocol model.Protocol) bool {
	switch protocol {
	case model.MTProto, model.AmneziaWG, model.Mieru,
		model.Pingtunnel, model.TrustTunnel, model.FPTN, model.VetroffProxy, model.OpenFlux, model.Sudoku, model.VKTurnProxy:
		return true
	default:
		return false
	}
}

func mustJSON(value map[string]any) []byte {
	data, _ := json.Marshal(value)
	return data
}

// singBoxTUICInbound uses the same credentials and TLS certificate as the
// external TUIC server. The native listener exposes authenticated user names
// to the sing-box traffic API, so client quotas receive real byte deltas.
func singBoxTUICInbound(ib *model.Inbound, clients []any, lookups ...func(string) (string, error)) (map[string]any, error) {
	inst, ok := tuic.InstanceFromInbound(ib)
	if !ok {
		return nil, fmt.Errorf("invalid TUIC inbound %q settings", ib.Tag)
	}
	// An inbound without its own TLS pair can reuse the panel HTTPS identity,
	// just like MASQUE, NaiveProxy and AnyTLS. Do not replace partial or
	// explicitly configured credentials with an unrelated certificate.
	if len(lookups) > 0 && lookups[0] != nil &&
		strings.TrimSpace(inst.Certificate) == "" && strings.TrimSpace(inst.PrivateKey) == "" {
		resolved, err := ResolveNativeTLSSettings(nil, lookups[0])
		if err != nil {
			return nil, fmt.Errorf("TUIC inbound %q: %w", ib.Tag, err)
		}
		inst.Certificate = resolved["certificatePath"].(string)
		inst.PrivateKey = resolved["keyPath"].(string)
	}
	if strings.TrimSpace(inst.Certificate) == "" || strings.TrimSpace(inst.PrivateKey) == "" {
		return nil, fmt.Errorf("TUIC inbound %q requires a TLS certificate and private key", ib.Tag)
	}
	users := make([]map[string]any, 0, len(clients))
	for _, item := range clients {
		client, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := client["email"].(string)
		uuid, _ := client["uuid"].(string)
		password, _ := client["password"].(string)
		if name == "" || uuid == "" || password == "" {
			return nil, fmt.Errorf("TUIC inbound %q has an active client without email, UUID or password", ib.Tag)
		}
		users = append(users, map[string]any{"name": name, "uuid": uuid, "password": password})
	}
	listen := strings.TrimSpace(inst.Listen)
	if listen == "" {
		listen = "0.0.0.0"
	}
	if inst.Port < 1 || inst.Port > 65535 {
		return nil, fmt.Errorf("TUIC inbound %q has an invalid port", ib.Tag)
	}
	tls := map[string]any{"enabled": true, "alpn": inst.ALPN}
	if strings.Contains(inst.Certificate, "-----BEGIN CERTIFICATE-----") {
		tls["certificate"] = strings.Split(inst.Certificate, "\n")
		tls["key"] = strings.Split(inst.PrivateKey, "\n")
	} else {
		tls["certificate_path"], tls["key_path"] = inst.Certificate, inst.PrivateKey
	}
	return map[string]any{
		"type": "tuic", "tag": ib.Tag, "listen": listen, "listen_port": inst.Port,
		"users": users, "congestion_control": inst.CongestionControl,
		"auth_timeout":       fmt.Sprintf("%ds", inst.AuthenticationTimeout),
		"idle_timeout":       fmt.Sprintf("%ds", inst.MaxIdleTime),
		"zero_rtt_handshake": inst.ZeroRTTHandshake,
		"tls":                tls,
	}, nil
}

// GetConfig is the single generation entry point for previews, candidates and restarts.
func (s *SingBoxService) GetConfig() (*singbox.Config, error) {
	snapshot, err := loadNativeConfigSnapshot()
	if err != nil {
		return nil, err
	}
	cfg, err := s.generateNativeConfig(snapshot)
	if err != nil {
		return nil, err
	}
	settings, err := oxidns.Load()
	if err != nil {
		return nil, fmt.Errorf("OxiDNS settings: %w", err)
	}
	if settings.Enabled && settings.UseSingBox {
		cfg.DNS, err = oxidns.WithSingBoxDNS(cfg.DNS)
		if err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// editorRoutingInbounds lists native listeners and panel-managed relays and endpoints.
// WireGuard and VK TURN endpoints must be selectable just like MASQUE inbounds;
// subscription/manual endpoints stay in the editable outbound list.
func editorRoutingInbounds(cfg *singbox.Config, inbounds []*model.Inbound) ([]string, []map[string]any) {
	tags := make([]string, 0, len(cfg.Inbounds))
	seen := make(map[string]bool, len(cfg.Inbounds))
	appendTag := func(tag string) {
		if tag != "" && !seen[tag] {
			seen[tag] = true
			tags = append(tags, tag)
		}
	}
	for _, inbound := range cfg.Inbounds {
		tag, _ := inbound["tag"].(string)
		appendTag(tag)
	}
	managedEndpoints := make(map[string]bool)
	for _, inbound := range inbounds {
		if inbound == nil || !inbound.Enable || inbound.NodeID != nil {
			continue
		}
		switch inbound.Protocol {
		case model.AmneziaWG:
			appendTag(inbound.Tag)
		case model.MTProto:
			if mtprotoRoutesThroughXray(inbound) && parseRouteXrayPort(inbound.Settings) > 0 {
				appendTag(inbound.Tag)
			}
		case model.MASQUE, model.WireGuard, model.VKTurnProxy:
			managedEndpoints[inbound.Tag] = true
		}
	}
	editableEndpoints := make([]map[string]any, 0, len(cfg.Endpoints))
	for _, endpoint := range cfg.Endpoints {
		tag, _ := endpoint["tag"].(string)
		if managedEndpoints[tag] {
			appendTag(tag)
		} else {
			editableEndpoints = append(editableEndpoints, endpoint)
		}
	}
	return tags, editableEndpoints
}

type SingBoxEditorSnapshot struct {
	Warnings         []string       `json:"warnings,omitempty"`
	SubscriptionTags []string       `json:"subscriptionTags"`
	InboundTags      []string       `json:"inboundTags"`
	Config           map[string]any `json:"config"`
	Running          bool           `json:"running"`
	Version          string         `json:"version"`
	ConfigPath       string         `json:"configPath"`
	ConfigSource     string         `json:"configSource"`
	ConfigModified   string         `json:"configModified"`
	ManagedSections  []string       `json:"managedSections"`
}

func (s *SingBoxService) GetEditorConfig(ctx context.Context) (*SingBoxEditorSnapshot, error) {
	path := s.ProcessConfigPath()
	snapshot, err := loadNativeConfigSnapshot()
	if err != nil {
		return nil, err
	}
	editable, err := s.generateNativeConfig(snapshot, true)
	if err != nil {
		return nil, err
	}
	data, err := editable.Marshal()
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	source := "generated"
	raw["route"] = editable.Route
	if ox, oxErr := oxidns.Load(); oxErr != nil {
		return nil, oxErr
	} else {
		currentDNS, _ := raw["dns"].(map[string]any)
		// Replace a stale OxiDNS overlay read from the on-disk runtime
		// configuration with the original editable DNS from the template.
		// This also covers an interrupted uninstall on a stopped core.
		if (ox.Enabled && ox.UseSingBox) || oxidns.HasManagedServer(currentDNS) {
			raw["dns"] = editable.DNS
		}
	}
	var editorConfig singbox.Config
	if err := json.Unmarshal(data, &editorConfig); err != nil {
		return nil, err
	}
	editorConfig.Route = editable.Route
	if err := stripSingBoxAdBlock(&editorConfig); err != nil {
		return nil, err
	}
	if route, ok := raw["route"]; ok && route != nil {
		raw["route"] = editorConfig.Route
	}
	if _, ok := raw["outbounds"]; ok {
		raw["outbounds"] = editorConfig.Outbounds
	}
	managedRows, err := singBoxInboundService.GetAllInbounds()
	if err != nil {
		return nil, err
	}
	inboundTags, editableEndpoints := editorRoutingInbounds(&editorConfig, managedRows)
	if _, exists := raw["endpoints"]; exists {
		raw["endpoints"] = editableEndpoints
	}
	active, err := (&OutboundSubscriptionService{}).AllActiveOutbounds()
	if err != nil {
		return nil, err
	}
	subscriptionTags := map[string]bool{}
	var subscriptionTagList []string
	for _, item := range active {
		if row, ok := item.(map[string]any); ok {
			if tag, _ := row["tag"].(string); tag != "" && !subscriptionTags[tag] {
				subscriptionTags[tag] = true
				subscriptionTagList = append(subscriptionTagList, tag)
			}
		}
	}
	// Never save managed subscription nodes as stale manual copies.
	if _, ok := raw["outbounds"]; ok {
		raw["outbounds"] = mergeSubscriptionConnections(editorConfig.Outbounds, nil, subscriptionTags)
	}
	if _, ok := raw["endpoints"]; ok {
		raw["endpoints"] = mergeSubscriptionConnections(editableEndpoints, nil, subscriptionTags)
	}
	delete(raw, "inbounds")
	delete(raw, "services")
	modified := ""
	if info, statErr := os.Stat(path); statErr == nil {
		modified = info.ModTime().UTC().Format(time.RFC3339)
	}
	version := "Unknown"
	if v, versionErr := s.CachedVersion(ctx); versionErr == nil && strings.TrimSpace(v) != "" {
		version = v
	}
	return &SingBoxEditorSnapshot{
		Config:           raw,
		Warnings:         snapshot.connectionWarnings,
		SubscriptionTags: subscriptionTagList,
		InboundTags:      inboundTags,
		Running:          s.IsRunning(),
		Version:          version,
		ConfigPath:       path,
		ConfigSource:     source,
		ConfigModified:   modified,
		ManagedSections:  []string{"inbounds", "services"},
	}, nil
}

func normalizeSingBoxTemplate(raw string) (string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return "", fmt.Errorf("invalid sing-box JSON: %w", err)
	}
	if obj == nil {
		return "", fmt.Errorf("sing-box settings must be a JSON object")
	}

	// Runtime-only OxiDNS overlays must never be persisted in an editable
	// template: after uninstall they would keep pointing to a dead resolver.
	if data, ok := obj["dns"]; ok {
		var dns map[string]any
		if err := json.Unmarshal(data, &dns); err != nil {
			return "", fmt.Errorf("invalid native DNS settings: %w", err)
		}
		if oxidns.HasManagedServer(dns) || dns["final"] == oxidns.Tag {
			return "", fmt.Errorf("OxiDNS DNS is managed automatically; remove the reserved %q server and final tag from the editable template", oxidns.Tag)
		}
	}
	for key := range obj {
		if key == "inbounds" || key == "services" {
			delete(obj, key)
			continue
		}
		if !nativeTemplateFields[key] {
			return "", fmt.Errorf("unsupported sing-box top-level field %q; panel-managed inbounds/services are not editable here", key)
		}
	}
	var cfg singbox.Config
	if data, ok := obj["outbounds"]; ok {
		if err := json.Unmarshal(data, &cfg.Outbounds); err != nil {
			return "", fmt.Errorf("invalid native outbounds: %w", err)
		}
	}
	if data, ok := obj["endpoints"]; ok {
		if err := json.Unmarshal(data, &cfg.Endpoints); err != nil {
			return "", fmt.Errorf("invalid native endpoints: %w", err)
		}
	}
	if data, ok := obj["route"]; ok {
		if err := json.Unmarshal(data, &cfg.Route); err != nil {
			return "", fmt.Errorf("invalid native route: %w", err)
		}
	}
	if data, ok := obj["experimental"]; ok {
		if err := json.Unmarshal(data, &cfg.Experimental); err != nil {
			return "", fmt.Errorf("invalid native experimental settings: %w", err)
		}
	}
	migrated, err := migrateLegacyWARP(&cfg)
	if err != nil {
		return "", err
	}
	if migrated {
		for key, value := range map[string]any{"outbounds": cfg.Outbounds, "endpoints": cfg.Endpoints, "route": cfg.Route} {
			if key == "route" && cfg.Route == nil {
				continue
			}
			data, err := json.Marshal(value)
			if err != nil {
				return "", err
			}
			obj[key] = data
		}
	}
	if err := ensureWARPMASQUECache(&cfg); err != nil {
		return "", err
	}
	if cfg.Experimental != nil {
		data, err := json.Marshal(cfg.Experimental)
		if err != nil {
			return "", err
		}
		obj["experimental"] = data
	}
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// mergeManagedMASQUEEndpoints preserves manually configured endpoints while
// panel-owned tags always use the current database state (including absence).
func mergeManagedMASQUEEndpoints(template, generated []map[string]any, tags map[string]bool) []map[string]any {
	endpoints := make([]map[string]any, 0)
	for _, endpoint := range template {
		tag, _ := endpoint["tag"].(string)
		if !tags[tag] {
			endpoints = append(endpoints, endpoint)
		}
	}
	return append(endpoints, generated...)
}

func (s *SingBoxService) applyNativeTemplate(cfg *singbox.Config, managedMASQUETags map[string]bool) error {
	rawTemplate, err := singBoxSettingService.GetNativeCoreConfigTemplate(s.coreType())
	if err != nil {
		return err
	}
	return s.applyNativeTemplateValue(cfg, managedMASQUETags, rawTemplate)
}

func (s *SingBoxService) applyNativeTemplateValue(cfg *singbox.Config, managedMASQUETags map[string]bool, rawTemplate string, capturedLists ...[]model.RoutingList) error {
	rawTemplate = strings.TrimSpace(rawTemplate)
	if rawTemplate == "" {
		return ensureWARPMASQUECache(cfg)
	}
	var sources []model.RoutingList
	var err error
	if len(capturedLists) > 0 {
		sources = capturedLists[0]
	} else {
		sources, err = loadRoutingLists(rawTemplate)
		if err != nil {
			return err
		}
	}
	rawTemplate, err = materializeNativeRoutingLists(rawTemplate, sources)
	if err != nil {
		return err
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawTemplate), &patch); err != nil {
		return fmt.Errorf("stored sing-box settings are invalid: %w", err)
	}
	if patch == nil {
		return fmt.Errorf("stored %s settings must be an object", s.coreType())
	}
	for key := range patch {
		if !nativeTemplateFields[key] {
			return fmt.Errorf("unsupported %s top-level field %q", s.coreType(), key)
		}
	}
	// The native editor may replace endpoints, but panel-managed MASQUE
	// listeners must continue to follow inbound/client state from the database.
	managedMASQUE := make([]map[string]any, 0)
	for _, endpoint := range cfg.Endpoints {
		if tag, _ := endpoint["tag"].(string); managedMASQUETags[tag] {
			managedMASQUE = append(managedMASQUE, endpoint)
		}
	}
	currentData, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(currentData, &merged); err != nil {
		return err
	}
	for key, value := range patch {
		if key == "inbounds" || key == "services" {
			continue
		}
		if key == "route" {
			if route, ok := mergeGatewayOnlyRoute(merged[key], value); ok {
				merged[key] = route
				continue
			}
		}
		merged[key] = value
	}
	mergedData, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(mergedData, cfg); err != nil {
		return err
	}
	if err := mergeSingBoxGatewayInbound(cfg, patch["inbounds"]); err != nil {
		return err
	}
	// Include disabled listeners and listeners without active users in the tag
	// set, so an old template cannot restore their previous credentials.
	cfg.Endpoints = mergeManagedMASQUEEndpoints(cfg.Endpoints, managedMASQUE, managedMASQUETags)
	if err := ensureWARPMASQUECache(cfg); err != nil {
		return err
	}

	var referencesLocal func(any) bool
	referencesLocal = func(value any) bool {
		switch value := value.(type) {
		case map[string]any:
			for key, item := range value {
				if key == "domain_resolver" || key == "default_domain_resolver" {
					if name, ok := item.(string); ok && name == "local" {
						return true
					}
					if resolver, ok := item.(map[string]any); ok && resolver["server"] == "local" {
						return true
					}
					continue
				}
				if referencesLocal(item) {
					return true
				}
			}
		case []any:
			for _, item := range value {
				if referencesLocal(item) {
					return true
				}
			}
		case []map[string]any:
			for _, item := range value {
				if referencesLocal(item) {
					return true
				}
			}
		}
		return false
	}
	if referencesLocal(cfg.Inbounds) || referencesLocal(cfg.Route) || referencesLocal(cfg.Outbounds) || referencesLocal(cfg.Endpoints) {
		if cfg.DNS == nil {
			cfg.DNS = map[string]any{}
		}
		data, _ := json.Marshal(cfg.DNS["servers"])
		var servers []map[string]any
		if err := json.Unmarshal(data, &servers); err != nil && string(data) != "null" {
			return fmt.Errorf("invalid native DNS servers: %w", err)
		}
		hasLocal := false
		for _, server := range servers {
			if server["tag"] == "local" {
				hasLocal = true
			}
		}
		if !hasLocal {
			cfg.DNS["servers"] = append(servers, map[string]any{"type": "local", "tag": "local"})
		}
	}
	return nil
}

func (s *SingBoxService) SaveTemplate(ctx context.Context, raw string) error {
	return s.SaveTemplateWithRemoval(ctx, raw, "", "")
}

func (s *SingBoxService) SaveTemplateWithRemoval(ctx context.Context, raw, removeTag, replacement string) error {
	singBoxTemplateMu.Lock()
	defer singBoxTemplateMu.Unlock()
	normalized, err := normalizeSingBoxTemplate(raw)
	if err != nil {
		return err
	}
	normalized, err = NormalizeSubscriptionTemplate(normalized, true)
	if err != nil {
		return err
	}
	old, err := singBoxSettingService.GetNativeCoreConfigTemplate(s.coreType())
	if err != nil {
		return err
	}
	var undo infrastructureUndo
	removeTag = strings.TrimSpace(removeTag)
	replacement = strings.TrimSpace(replacement)
	if removeTag != "" {
		if managedSubscriptionAlias.MatchString(removeTag) {
			return fmt.Errorf("подключение управляется подпиской: используйте удаление подписки")
		}
		var patch map[string]any
		_ = json.Unmarshal([]byte(normalized), &patch)
		for _, key := range []string{"outbounds", "endpoints"} {
			if rows, ok := patch[key].([]any); ok {
				for _, v := range rows {
					if row, ok := v.(map[string]any); ok && row["tag"] == removeTag {
						return fmt.Errorf("удаляемое подключение осталось в новой конфигурации")
					}
				}
			}
		}
	}
	if err := database.GetDB().Transaction(func(tx *gorm.DB) error {
		if removeTag != "" {
			var err error
			undo, err = replaceInfrastructureReferences(tx, map[string]bool{removeTag: true}, replacement)
			if err != nil {
				return err
			}
		}
		return tx.Model(&model.Setting{}).Where("key = ?", s.templateKey()).Assign(model.Setting{Key: s.templateKey(), Value: normalized}).FirstOrCreate(&model.Setting{}).Error
	}); err != nil {
		return err
	}
	rollback := func() error {
		return database.GetDB().Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.Setting{}).Where("key = ?", s.templateKey()).Update("value", old).Error; err != nil {
				return err
			}
			return undo.restore(tx)
		})
	}
	// A running core's Restart prepares, validates and atomically publishes
	// the candidate itself. Writing first would do the expensive core check
	// and config generation twice for every click in the settings UI.
	if s.IsRunning() {
		if err := s.Restart(ctx); err != nil {
			return errors.Join(err, rollback())
		}
		return nil
	}
	if err := s.WriteConfig(); err != nil {
		return errors.Join(err, rollback())
	}
	return nil
}

func (s *SingBoxService) ResetTemplate(ctx context.Context) error {
	singBoxTemplateMu.Lock()
	defer singBoxTemplateMu.Unlock()
	old, err := singBoxSettingService.GetNativeCoreConfigTemplate(s.coreType())
	if err != nil {
		return err
	}
	if err := singBoxSettingService.SetNativeCoreConfigTemplate(s.coreType(), ""); err != nil {
		return err
	}
	rollback := func() error {
		return singBoxSettingService.SetNativeCoreConfigTemplate(s.coreType(), old)
	}
	// A running core's Restart prepares, validates and atomically publishes
	// the candidate itself. Writing first would do the expensive core check
	// and config generation twice for every click in the settings UI.
	if s.IsRunning() {
		if err := s.Restart(ctx); err != nil {
			return errors.Join(err, rollback())
		}
		return nil
	}
	if err := s.WriteConfig(); err != nil {
		return errors.Join(err, rollback())
	}
	return nil
}

func (s *SingBoxService) WriteConfig() error {
	if s.coreType() == CoreTypeXray {
		return s.writeStandaloneXrayConfig(context.Background())
	}
	singBoxApplyMu.Lock()
	defer singBoxApplyMu.Unlock()
	return s.writeConfigCandidate(context.Background())
}

func (s *SingBoxService) Restart(ctx context.Context) error {
	if s.coreType() == CoreTypeXray {
		return s.restartStandaloneXray(ctx)
	}
	singBoxApplyMu.Lock()
	defer singBoxApplyMu.Unlock()
	return s.restartLocked(ctx)
}

func (s *SingBoxService) restartLocked(ctx context.Context) (result error) {
	defer func() {
		if result == nil {
			if err := RefreshDomainFrontRoutes(); err != nil {
				logger.Warning("Could not refresh domain gateway routes:", err)
			}
		}
	}()
	unchanged, err := nativeConfigBatchGuard()
	if err != nil {
		return err
	}
	wasRunning := s.IsRunning()
	if !wasRunning {
		if err := s.guardStoppedGateway(ctx); err != nil {
			return err
		}
	}
	previous := s.process().AppliedConfig()
	if _, err := s.process().Version(ctx); err != nil {
		s.process().SetError(err)
		return err
	}
	candidate, err := s.prepareConfigCandidate(ctx)
	if err != nil {
		s.process().SetError(err)
		return err
	}
	defer candidate.close()
	if !unchanged() {
		return errNativeConfigBatchChanged
	}
	if wasRunning {
		if err := s.PollTraffic(ctx); err != nil {
			return err
		}
	}
	// Traffic enforcement can itself commit client changes. Regenerate on the
	// next tick instead of starting a candidate with newly disabled identities.
	if !unchanged() {
		return errNativeConfigBatchChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var finishSidecars func(bool) error
	applied := false
	finishZapret, err := zapret2.Apply(ctx, candidate.zapret2Plans)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, finishZapret(applied)) }()
	{
		finishSidecars, err = externalvpn.ApplyOutbounds(candidate.managedOutbounds)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, finishSidecars(applied)) }()
	}
	if !unchanged() {
		return errNativeConfigBatchChanged
	}
	finishLimits, err := clientlimit.Default.Apply(candidate.speedLimitPlan)
	if err != nil {
		return err
	}
	defer func() { finishLimits(applied) }()
	finishConfig, err := candidate.stage(ctx, previous)
	if err != nil {
		s.process().SetError(err)
		return err
	}
	defer func() { result = errors.Join(result, finishConfig(applied)) }()
	finishGateway, err := s.pauseGateway(ctx)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, finishGateway()) }()
	{
		hiddifyStats.Close()
	}

	tuic.GetManager().StopAll()
	previousServers, err := protocolserver.Suspend()
	if err != nil {
		return errors.Join(err, protocolserver.Start(context.Background(), previousServers))
	}
	if err := s.restartProcess(ctx); err != nil {
		return errors.Join(err, s.restoreProtocolServerRuntime(previous, previousServers, wasRunning))
	}
	if err := protocolserver.Start(ctx, candidate.protocolServers); err != nil {
		return errors.Join(err, s.restoreProtocolServerRuntime(previous, previousServers, wasRunning))
	}
	amneziawgnet.GetOutboundManager().SetNativeTags(candidate.nativeAWGTags)
	s.stoppedFlag().Store(false)
	commitManagedYouTube(s.coreType())
	applied = true
	return nil
}

func (s *SingBoxService) Start(ctx context.Context) error {
	singBoxApplyMu.Lock()
	defer singBoxApplyMu.Unlock()
	return s.startLocked(ctx)
}

func (s *SingBoxService) startLocked(ctx context.Context) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.coreType() == CoreTypeXray {
		if s.IsRunning() {
			return nil
		}
		return s.restartStandaloneXrayLocked(ctx)
	}
	defer func() {
		if result == nil {
			if err := RefreshDomainFrontRoutes(); err != nil {
				logger.Warning("Could not refresh domain gateway routes:", err)
			}
		}
	}()
	if s.IsRunning() {
		if clientlimit.Default.Address() == "" && strings.Contains(string(s.process().AppliedConfig()), clientlimit.InternalPrefix) {
			return s.restartLocked(ctx)
		}
		return s.resumeGateway(ctx)
	}
	if err := s.guardStoppedGateway(ctx); err != nil {
		return err
	}
	if _, err := s.process().Version(ctx); err != nil {
		s.process().SetError(err)
		return err
	}
	unchanged, err := nativeConfigBatchGuard()
	if err != nil {
		return err
	}
	candidate, err := s.prepareConfigCandidate(ctx)
	if err != nil {
		s.process().SetError(err)
		return err
	}
	defer candidate.close()
	if !unchanged() {
		return errNativeConfigBatchChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	applied := false
	finishZapret, err := zapret2.Apply(ctx, candidate.zapret2Plans)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, finishZapret(applied)) }()
	{
		finish, err := externalvpn.ApplyOutbounds(candidate.managedOutbounds)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, finish(applied)) }()
	}
	if !unchanged() {
		return errNativeConfigBatchChanged
	}
	finishLimits, err := clientlimit.Default.Apply(candidate.speedLimitPlan)
	if err != nil {
		return err
	}
	defer func() { finishLimits(applied) }()
	finishConfig, err := candidate.stage(ctx, nil)
	if err != nil {
		s.process().SetError(err)
		return err
	}
	defer func() { result = errors.Join(result, finishConfig(applied)) }()

	tuic.GetManager().StopAll()
	finishGateway, err := s.pauseGateway(ctx)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, finishGateway()) }()
	if err := protocolserver.StopAll(); err != nil {
		return err
	}
	if err := s.startProcess(ctx); err != nil {
		return err
	}
	if err := protocolserver.Start(ctx, candidate.protocolServers); err != nil {
		recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return errors.Join(err, s.stopProcess(recovery))
	}

	amneziawgnet.GetOutboundManager().SetNativeTags(candidate.nativeAWGTags)
	s.stoppedFlag().Store(false)
	commitManagedYouTube(s.coreType())
	applied = true
	return nil
}

func (s *SingBoxService) Stop(ctx context.Context) error {
	if s.coreType() == CoreTypeXray {
		singBoxApplyMu.Lock()
		defer singBoxApplyMu.Unlock()
		if s.IsRunning() {
			_ = s.pollStandaloneTraffic(context.Background())
		}
		err := s.process().Stop()
		if err == nil {
			s.stoppedFlag().Store(true)
		}
		return errors.Join(err, zapret2.StopAll(ctx))
	}
	singBoxApplyMu.Lock()
	defer singBoxApplyMu.Unlock()
	return s.stopLocked(ctx)
}

func (s *SingBoxService) stopLocked(ctx context.Context) (result error) {
	defer clientlimit.Default.Close()
	// Shutdown callers may have already cancelled the panel context.
	recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	finish, err := s.pauseGateway(recovery)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, finish()) }()

	if s.IsRunning() {
		if err := s.PollTraffic(recovery); err != nil {
			logger.Warning("flush hiddify traffic before stop:", err)
		}
		hiddifyStats.Close()
	}
	if err := s.stopProcess(ctx); err != nil {
		return err
	}
	s.stoppedFlag().Store(true)
	return errors.Join(protocolserver.StopAll(), zapret2.StopAll(recovery))
}

func (s *SingBoxService) IsRunning() bool {
	return s.process().IsRunning()
}

func (s *SingBoxService) LastError() error {
	return s.process().GetErr()
}

func (s *SingBoxService) Version(ctx context.Context) (string, error) {
	return s.process().Version(ctx)
}

func (s *SingBoxService) CachedVersion(ctx context.Context) (string, error) {
	if version := s.process().GetVersion(); s.coreType() == CoreTypeSingBox && version != "" && version != "Unknown" {
		return version, nil
	}
	return s.process().Version(ctx)
}

func (s *SingBoxService) Validate(ctx context.Context) error {
	return s.process().Validate(ctx)
}

func (s *SingBoxService) ConnectionCount(ctx context.Context) (int, error) {
	if s.coreType() == CoreTypeXray {
		return 0, nil
	}
	{
		sessions, err := s.hiddifySessions(ctx)
		return len(sessions), err
	}
}

// OnlinePresence returns the current sing-box users/IPs and active inbound
// tags from one native API snapshot. Keeping them in the same snapshot makes
// the node's online user and inbound indicators describe the same instant.
func (s *SingBoxService) OnlinePresence(ctx context.Context) (map[string]map[string]struct{}, []string, error) {
	if s.coreType() == CoreTypeXray {
		return map[string]map[string]struct{}{}, nil, nil
	}
	{
		return s.hiddifyPresence(ctx)
	}
}

func (s *SingBoxService) OnlineClientIPs(ctx context.Context) (map[string]map[string]struct{}, error) {
	online, _, err := s.OnlinePresence(ctx)
	return online, err
}

func (s *SingBoxService) DisconnectClientIPs(ctx context.Context, email string, ips []string) error {
	if s.coreType() == CoreTypeXray {
		return fmt.Errorf("session disconnection is unavailable for %s", s.coreType())
	}
	if email == "" || len(ips) == 0 {
		return nil
	}
	{
		_, err := s.disconnectHiddify(ctx, func(session singbox.ActiveSession) bool {
			host, _, _ := net.SplitHostPort(session.Source)
			for _, ip := range ips {
				if normalized := hiddify.NormalizeIP(ip); normalized != "" && host == normalized && session.User == email {
					return true
				}
			}
			return false
		})
		return err
	}
}

func (s *SingBoxService) PollTraffic(ctx context.Context) error {
	if s.coreType() != CoreTypeSingBox {
		return s.pollStandaloneTraffic(ctx)
	}
	{
		return s.pollHiddifyTraffic(ctx)
	}
	// The cron callback creates a lightweight SingBoxService value every 5s;
	// keep the native API transport package-wide so traffic polling does not
	// repeatedly allocate a gRPC ClientConn and its background transport state.
}

// GetLogs returns sing-box process log lines in the same shape used by the
// existing core log viewer. sing-box writes its structured runtime log to the
// panel-managed log file configured in Config.Log.output.
func (s *SingBoxService) GetLogs(count string, filter string) []LogEntry {
	limit, err := strconv.Atoi(count)
	if err != nil || limit <= 0 {
		limit = 100
	}
	if limit > 2000 {
		limit = 2000
	}
	lines, err := tail.ReadTailLines(s.logPath(), 0, tail.DefaultTailBytes)
	if err != nil {
		return []LogEntry{}
	}
	filter = strings.TrimSpace(filter)
	filterLower := strings.ToLower(filter)
	capSize := limit
	if capSize > len(lines) {
		capSize = len(lines)
	}
	entries := make([]LogEntry, 0, capSize)
	for _, rawLine := range lines {
		if len(entries) >= limit {
			break
		}
		line := strings.TrimSpace(rawLine)
		if line == "" || (filterLower != "" && !strings.Contains(strings.ToLower(line), filterLower)) {
			continue
		}
		entries = append(entries, LogEntry{
			DateTime:  time.Now(),
			Inbound:   "sing-box",
			Outbound:  "sing-box",
			ToAddress: line,
		})
	}
	return entries
}

func (s *SingBoxService) BinaryPath() string {
	if s.coreType() != CoreTypeSingBox {
		return standaloneBinaryPath(s.coreType())
	}
	return hiddify.GetBinaryPath()
}

func (s *SingBoxService) ProcessConfigPath() string {
	if s.coreType() != CoreTypeSingBox {
		return standaloneConfigPath(s.coreType())
	}
	return hiddify.GetConfigPath()
}

func init() {
	singbox.SetRuntimeConfigReader(func() []byte { return SelectedNativeCore().process().AppliedConfig() })
	sidecaregress.SetRuntimeReader(func() []byte {
		if !SelectedNativeCore().IsRunning() {
			return nil
		}
		return SelectedNativeCore().process().AppliedConfig()
	})
}

var nativeTemplateFields = map[string]bool{
	"$schema": true, "log": true, "dns": true, "ntp": true, "certificate": true,
	"certificate_providers": true, "http_clients": true, "network_namespaces": true,
	"outbounds": true, "route": true, "endpoints": true, "experimental": true,
	"inbounds": true, "services": true,
}
