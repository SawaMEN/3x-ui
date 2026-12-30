package service

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/web/entity"
)

const (
	SubPingBoth   = "both"
	SubPingServer = "server"
	SubPingNodes  = "nodes"
	SubPingOff    = "off"
)

// The mode is also used by existing page templates as subPingMode.
type SubscriptionPing struct {
	Mode     string `json:"-"`
	Source   string `json:"source"`
	Method   string `json:"method"`
	Style    string `json:"style"`
	Interval int    `json:"interval"`
	Configs  bool   `json:"configs"`
	Amnezia  bool   `json:"amnezia"`
	Telegram bool   `json:"telegram"`
}

func (p SubscriptionPing) Nodes() bool {
	return p.Mode == SubPingBoth || p.Mode == SubPingNodes
}

func (p SubscriptionPing) Browser() bool { return p.Nodes() && p.Source != "panel" }
func (p SubscriptionPing) Panel() bool   { return p.Nodes() && p.Source != "browser" }

func (p SubscriptionPing) Allows(protocol model.Protocol) bool {
	if !p.Nodes() {
		return false
	}
	switch protocol {
	case model.AmneziaWG:
		return p.Amnezia
	case model.MTProto:
		return p.Telegram
	default:
		return p.Configs
	}
}

func (p SubscriptionPing) validate() error {
	switch {
	case !slices.Contains([]string{SubPingBoth, SubPingServer, SubPingNodes, SubPingOff}, p.Mode):
		return fmt.Errorf("unsupported subscription ping mode")
	case !slices.Contains([]string{"browser", "panel", "both"}, p.Source):
		return fmt.Errorf("unsupported subscription ping source")
	case !slices.Contains([]string{"single", "median", "average", "minimum"}, p.Method):
		return fmt.Errorf("unsupported subscription ping method")
	case !slices.Contains([]string{"signal", "pulse", "gauge", "minimal"}, p.Style):
		return fmt.Errorf("unsupported subscription ping style")
	case !slices.Contains([]int{0, 15, 30, 60, 120, 300}, p.Interval):
		return fmt.Errorf("unsupported subscription ping interval")
	}
	return nil
}

func validateSubscriptionPing(v *entity.AllSetting) error {
	// Forms from before the advanced settings have none of the new fields.
	if v.SubPingSource == "" && v.SubPingMethod == "" && v.SubPingStyle == "" {
		v.SubPingConfigsEnable, v.SubPingAmneziaEnable, v.SubPingTelegramEnable = true, true, true
		v.SubPingInterval = 60
	}
	v.SubPingMode = effectiveSettingValue("subPingMode", v.SubPingMode)
	v.SubPingSource = effectiveSettingValue("subPingSource", v.SubPingSource)
	v.SubPingMethod = effectiveSettingValue("subPingMethod", v.SubPingMethod)
	v.SubPingStyle = effectiveSettingValue("subPingStyle", v.SubPingStyle)
	return (SubscriptionPing{
		Mode: v.SubPingMode, Source: v.SubPingSource, Method: v.SubPingMethod,
		Style: v.SubPingStyle, Interval: v.SubPingInterval,
	}).validate()
}

// Read one consistent snapshot for HTML, live updates and Telegram profiles.
// A failed read must never publish probe addresses.
func (s *SettingService) GetSubscriptionPing() SubscriptionPing {
	keys := []string{
		"subPingMode", "subPingSource", "subPingMethod", "subPingStyle", "subPingInterval",
		"subPingConfigsEnable", "subPingAmneziaEnable", "subPingTelegramEnable",
	}
	var rows []model.Setting
	off := SubscriptionPing{Mode: SubPingOff}
	if err := database.GetDB().Where("key IN ?", keys).Find(&rows).Error; err != nil {
		return off
	}
	values := make(map[string]string, len(keys))
	for _, k := range keys {
		values[k] = defaultValueMap[k]
	}
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	interval, err := strconv.Atoi(values["subPingInterval"])
	if err != nil {
		return off
	}
	p := SubscriptionPing{
		Mode: values["subPingMode"], Source: values["subPingSource"], Method: values["subPingMethod"],
		Style: values["subPingStyle"], Interval: interval, Configs: values["subPingConfigsEnable"] == "true",
		Amnezia: values["subPingAmneziaEnable"] == "true", Telegram: values["subPingTelegramEnable"] == "true",
	}
	if p.validate() != nil {
		return off
	}
	return p
}

func (s *SettingService) GetSubPingMode() string {
	return s.GetSubscriptionPing().Mode
}
