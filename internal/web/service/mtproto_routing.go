package service

import (
	"encoding/json"
	"fmt"

	"gorm.io/gorm"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/mtproto"
)

// Ordinary Telemt listeners use the selected core automatically. Preserve
// direct sponsored-channel profiles because Telemt's middle proxy cannot
// operate through the existing SOCKS bridge. WEB has a separate runtime.
func (s *InboundService) prepareMtprotoRouting(inbound *model.Inbound, oldSettings string) error {
	if inbound.Protocol != model.MTProto || inbound.NodeID != nil || mtproto.WebProxyInbound(inbound) {
		return s.normalizeMtprotoXrayPort(inbound, oldSettings)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inbound.Settings), &fields); err != nil || fields == nil {
		return s.normalizeMtprotoXrayPort(inbound, oldSettings)
	}
	var routed bool
	if raw, ok := fields["routeThroughXray"]; ok {
		if err := json.Unmarshal(raw, &routed); err != nil {
			return err
		}
	}
	if !routed {
		var clients []model.Client
		if raw, ok := fields["clients"]; ok {
			if err := json.Unmarshal(raw, &clients); err != nil {
				return err
			}
		}
		for _, client := range clients {
			if client.AdTag != "" && model.ValidMtprotoAdTag(client.AdTag) {
				return s.normalizeMtprotoXrayPort(inbound, oldSettings)
			}
		}
		// Inactive legacy fields were never routes; do not activate them.
		delete(fields, "outboundTag")
		delete(fields, "fallbackOutboundTags")
		delete(fields, "routeXrayPort")
		fields["routeThroughXray"] = json.RawMessage("true")
		data, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		inbound.Settings = string(data)
		oldSettings = ""
	}
	return s.normalizeMtprotoXrayPort(inbound, oldSettings)
}

// Called before the core and Telemt start, so both consume the same saved
// listener ports. No remote or WEB inbound is modified here.
func PrepareMtprotoRoutingOnStartup() (int, error) {
	db := database.GetDB()
	if db == nil {
		return 0, fmt.Errorf("database unavailable")
	}
	count := 0
	err := runSerializedTx(func(tx *gorm.DB) error {
		var rows []model.Inbound
		if err := tx.Where("protocol = ? AND node_id IS NULL", model.MTProto).Order("id ASC").Find(&rows).Error; err != nil {
			return err
		}
		used := make(map[int]bool)
		for _, row := range rows {
			if port := parseRouteXrayPort(row.Settings); port > 0 {
				used[port] = true
			}
		}
		svc := &InboundService{}
		for i := range rows {
			row := &rows[i]
			if mtproto.WebProxyInbound(row) || mtprotoRoutesThroughXray(row) && parseRouteXrayPort(row.Settings) > 0 {
				continue
			}
			old := row.Settings
			if err := svc.prepareMtprotoRouting(row, old); err != nil {
				return err
			}
			if row.Settings == old {
				continue
			}
			port := parseRouteXrayPort(row.Settings)
			if port > 0 && used[port] {
				return fmt.Errorf("MTProto bridge port %d already allocated", port)
			}
			if port > 0 {
				used[port] = true
			}
			if err := tx.Model(&model.Inbound{}).Where("id = ?", row.Id).Update("settings", row.Settings).Error; err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

// Legacy outbound selections remain a fallback, not an override of a
// user-authored scoped rule. Generic rules keep their original order.
func mtprotoScopedRule(rule map[string]any, tag, field string) bool {
	if rule["enabled"] == false {
		return false
	}
	switch tags := rule[field].(type) {
	case string:
		return tags == tag
	case []string:
		for _, value := range tags {
			if value == tag {
				return true
			}
		}
	case []any:
		for _, value := range tags {
			if value == tag {
				return true
			}
		}
	}
	return false
}

func mtprotoScopedRulePosition(rules []map[string]any, tag, field string) int {
	position := 0
	for i, rule := range rules {
		if mtprotoScopedRule(rule, tag, field) {
			position = i + 1
		}
	}
	return position
}

// An explicit inbound-only terminal assignment fully supersedes the
// hidden legacy target, even if its old outbound has since been deleted.
func mtprotoHasExplicitAssignment(rules []map[string]any, tag, field string) bool {
	for _, rule := range rules {
		if !mtprotoScopedRule(rule, tag, field) {
			continue
		}
		if field == "inbound" {
			action, _ := rule["action"].(string)
			if action != "" && action != "route" && action != "reject" {
				continue
			}
			if action != "reject" && rule["outbound"] == nil {
				continue
			}
		} else if rule["outboundTag"] == nil && rule["balancerTag"] == nil {
			continue
		}
		broad := true
		for key, value := range rule {
			switch key {
			case field, "enabled", "action", "comment", "ruleTag", "outbound", "outboundTag", "balancerTag":
				continue
			case "type":
				if value == "field" || value == "default" || value == "" {
					continue
				}
			}
			if value != nil {
				broad = false
				break
			}
		}
		if broad {
			return true
		}
	}
	return false
}
