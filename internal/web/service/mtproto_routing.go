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
	var rows []model.Inbound
	if err := db.Where("node_id IS NULL").Order("id ASC").Find(&rows).Error; err != nil {
		return 0, err
	}
	type update struct {
		id       int
		previous string
		settings string
	}
	var updates []update
	used := make(map[int]bool)
	for _, row := range rows {
		if row.Protocol == model.MTProto {
			if port := parseRouteXrayPort(row.Settings); port > 0 {
				used[port] = true
			}
		}
	}
	svc := &InboundService{}
	for i := range rows {
		row := &rows[i]
		if row.Protocol != model.MTProto || mtproto.WebProxyInbound(row) ||
			mtprotoRoutesThroughXray(row) && parseRouteXrayPort(row.Settings) > 0 {
			continue
		}
		old := row.Settings
		if err := svc.prepareMtprotoRouting(row, old); err != nil {
			return 0, err
		}
		if row.Settings == old {
			continue
		}
		port := parseRouteXrayPort(row.Settings)
		if port > 0 {
			if used[port] {
				return 0, fmt.Errorf("MTProto bridge port %d already allocated", port)
			}
			for j := range rows {
				if overlap, _ := spansOverlap(inboundListenerSpans(&rows[j]), []listenerSpan{{port, port, transportTCP}}); overlap != 0 {
					return 0, fmt.Errorf("MTProto bridge port %d overlaps a configured listener", port)
				}
			}
			used[port] = true
		}
		updates = append(updates, update{row.Id, old, row.Settings})
	}
	if len(updates) == 0 {
		return 0, nil
	}
	err := runSerializedTx(func(tx *gorm.DB) error {
		for _, change := range updates {
			result := tx.Model(&model.Inbound{}).Where("id = ? AND settings = ? AND node_id IS NULL", change.id, change.previous).Update("settings", change.settings)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("MTProto inbound %d changed during startup preparation", change.id)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(updates), nil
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
