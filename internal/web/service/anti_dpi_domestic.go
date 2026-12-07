package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/SawaMEN/3x-ui/v3/internal/adblock"
	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/util/json_util"
	"github.com/SawaMEN/3x-ui/v3/internal/xray"
)

const antiDPIDomesticKey = "antiDPIDomesticBlockV1"

func init() {
	defaultValueMap[antiDPIDomesticKey] = "false"
}

type DomesticBlockPolicy struct {
	Enabled            bool  `json:"enabled"`
	ExcludedInboundIDs []int `json:"excludedInboundIds"`
}

type DomesticInboundOption struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

var domesticBlockMu sync.Mutex

func normalizeDomesticBlockPolicy(policy DomesticBlockPolicy) (DomesticBlockPolicy, error) {
	if len(policy.ExcludedInboundIDs) > 1024 {
		return policy, fmt.Errorf("too many domestic block inbound exclusions")
	}
	policy.ExcludedInboundIDs = append([]int{}, policy.ExcludedInboundIDs...)
	for _, id := range policy.ExcludedInboundIDs {
		if id <= 0 {
			return policy, fmt.Errorf("invalid domestic block inbound ID %d", id)
		}
	}
	slices.Sort(policy.ExcludedInboundIDs)
	policy.ExcludedInboundIDs = slices.Compact(policy.ExcludedInboundIDs)
	return policy, nil
}

func decodeDomesticBlockPolicy(raw string) (DomesticBlockPolicy, error) {
	raw = strings.TrimSpace(raw)
	var policy DomesticBlockPolicy
	// Upgrade the previously stored boolean without losing its value.
	switch raw {
	case "false", "":
	case "true":
		policy.Enabled = true
	default:
		if !strings.HasPrefix(raw, "{") {
			return policy, fmt.Errorf("invalid domestic block policy")
		}
		var wire struct {
			Enabled            *bool `json:"enabled"`
			ExcludedInboundIDs []int `json:"excludedInboundIds"`
		}
		if err := json.Unmarshal([]byte(raw), &wire); err != nil {
			return policy, err
		}
		if wire.Enabled == nil {
			return policy, fmt.Errorf("missing domestic block enabled flag")
		}
		policy.Enabled, policy.ExcludedInboundIDs = *wire.Enabled, wire.ExcludedInboundIDs
	}
	return normalizeDomesticBlockPolicy(policy)
}

func readDomesticBlockPolicy() (DomesticBlockPolicy, error) {
	raw, err := firewallSetting(antiDPIDomesticKey, "false")
	if err != nil {
		return DomesticBlockPolicy{}, err
	}
	return decodeDomesticBlockPolicy(raw)
}

// AntiDPIDomesticBlock returns the saved policy, not a live-core status.
func AntiDPIDomesticBlock() (bool, error) {
	policy, err := readDomesticBlockPolicy()
	return policy.Enabled, err
}

func domesticBlockOptions() ([]DomesticInboundOption, error) {
	var rows []*model.Inbound
	if err := database.GetDB().Where("node_id IS NULL").Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	options := []DomesticInboundOption{}
	for _, in := range rows {
		if in == nil || in.Id <= 0 || in.Tag == "" || excludedInfrastructure(in.Tag) {
			continue
		}
		label := in.Tag
		if in.Remark != "" {
			label = in.Remark + " (" + in.Tag + ")"
		}
		options = append(options, DomesticInboundOption{ID: in.Id, Label: label})
	}
	return options, nil
}

func domesticPolicyInbounds(inbounds []*model.Inbound, policy DomesticBlockPolicy) map[string]bool {
	excluded := make(map[int]bool, len(policy.ExcludedInboundIDs))
	for _, id := range policy.ExcludedInboundIDs {
		excluded[id] = true
	}
	remaining := make([]*model.Inbound, 0, len(inbounds))
	for _, in := range inbounds {
		if in != nil && !excluded[in.Id] {
			remaining = append(remaining, in)
		}
	}
	return domesticInboundTags(remaining)
}

func validateDomesticGeoData() error {
	geo := &GeodataService{}
	for _, check := range []struct {
		ip    bool
		token string
	}{{false, "geosite:category-ru"}, {true, "geoip:ru"}} {
		if issues := geo.Validate(check.ip, []string{check.token}); len(issues) != 0 {
			return fmt.Errorf("domestic block: %s: %s", check.token, issues[0].Reason)
		}
	}
	return nil
}

// SaveAntiDPIDomesticBlock validates the local assets before enabling.
// Applying the saved policy requires restarting the selected native core.
func SaveAntiDPIDomesticBlock(enabled bool, exclusions ...[]int) error {
	domesticBlockMu.Lock()
	defer domesticBlockMu.Unlock()
	policy, err := readDomesticBlockPolicy()
	if err != nil {
		return err
	}
	policy.Enabled = enabled
	if len(exclusions) > 0 && exclusions[0] != nil {
		policy.ExcludedInboundIDs = exclusions[0]
	}
	policy, err = normalizeDomesticBlockPolicy(policy)
	if err != nil {
		return err
	}
	if len(exclusions) > 0 && exclusions[0] != nil && len(policy.ExcludedInboundIDs) > 0 {
		options, err := domesticBlockOptions()
		if err != nil {
			return err
		}
		valid := make(map[int]bool, len(options))
		for _, option := range options {
			valid[option.ID] = true
		}
		for _, id := range policy.ExcludedInboundIDs {
			if !valid[id] {
				return fmt.Errorf("unknown local inbound ID %d", id)
			}
		}
	}
	if enabled {
		if err := validateDomesticGeoData(); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	return (&SettingService{}).setString(antiDPIDomesticKey, string(raw))
}

func applyXrayDomesticBlock(cfg *xray.Config, inbounds []*model.Inbound) error {
	policy, err := readDomesticBlockPolicy()
	if err != nil || !policy.Enabled {
		return err
	}
	// Limit the policy to local, enabled panel inbounds that actually exist in
	// the generated config. Infrastructure and independent sidecars are excluded.
	allowed := domesticPolicyInbounds(inbounds, policy)
	tags := []string{}
	for _, in := range cfg.InboundConfigs {
		if allowed[in.Tag] {
			tags = append(tags, in.Tag)
		}
	}
	if len(tags) == 0 {
		return nil
	}
	if err := validateDomesticGeoData(); err != nil {
		return err
	}
	routing, outbounds, err := antidpi.ApplyDomesticXray(cfg.RouterConfig, cfg.OutboundConfigs, tags)
	if err != nil {
		return err
	}
	for i := range cfg.InboundConfigs {
		in := &cfg.InboundConfigs[i]
		if !allowed[in.Tag] {
			continue
		}
		sniff, err := adblock.XraySniffing(in.Sniffing)
		if err != nil {
			return fmt.Errorf("domestic block inbound %q: %w", in.Tag, err)
		}
		in.Sniffing = json_util.RawMessage(sniff)
	}
	cfg.RouterConfig = json_util.RawMessage(routing)
	cfg.OutboundConfigs = json_util.RawMessage(outbounds)
	return nil
}

// domesticInboundTags scopes filtering to client listeners owned by this panel.
func domesticInboundTags(inbounds []*model.Inbound) map[string]bool {
	allowed := make(map[string]bool)
	for _, in := range inbounds {
		if in == nil || !in.Enable || in.NodeID != nil || in.Tag == "" || excludedInfrastructure(in.Tag) {
			continue
		}
		// Telegram and independent external servers do not expose ordinary
		// client destinations through this core. A matching relay/tag must not
		// be mistaken for a decoded web connection.
		switch in.Protocol {
		case model.MTProto, model.FPTN, model.VetroffProxy, model.OpenFlux, model.Sudoku:
			continue
		case model.VKTurnProxy:
			settings, err := (&InboundService{}).getVKTurnProxySettings(in.Settings)
			if err != nil || settings.Forward.Type == VKTurnProxyForwardExternal {
				continue
			}
			switch settings.Forward.Type {
			case VKTurnProxyForwardWireGuardInbound, VKTurnProxyForwardHysteria2Inbound, VKTurnProxyForwardTUICInbound:
			default:
				continue
			}
		}
		allowed[in.Tag] = true
	}
	return allowed
}
