package service

import (
	"fmt"
	"strconv"

	"github.com/SawaMEN/3x-ui/v3/internal/adblock"
	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/util/json_util"
	"github.com/SawaMEN/3x-ui/v3/internal/xray"
)

const antiDPIDomesticKey = "antiDPIDomesticBlockV1"

func init() {
	defaultValueMap[antiDPIDomesticKey] = "false"
}

// AntiDPIDomesticBlock returns the saved policy, not a live-core status.
func AntiDPIDomesticBlock() (bool, error) {
	raw, err := firewallSetting(antiDPIDomesticKey, "false")
	if err != nil {
		return false, err
	}
	return strconv.ParseBool(raw)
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
func SaveAntiDPIDomesticBlock(enabled bool) error {
	if enabled {
		if err := validateDomesticGeoData(); err != nil {
			return err
		}
	}
	return (&SettingService{}).setString(antiDPIDomesticKey, strconv.FormatBool(enabled))
}

func applyXrayDomesticBlock(cfg *xray.Config, inbounds []*model.Inbound) error {
	enabled, err := AntiDPIDomesticBlock()
	if err != nil || !enabled {
		return err
	}
	// Limit the policy to local, enabled panel inbounds that actually exist in
	// the generated config. Infrastructure and independent sidecars are excluded.
	allowed := domesticInboundTags(inbounds)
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
