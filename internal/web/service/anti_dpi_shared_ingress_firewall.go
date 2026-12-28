package service

import (
	"fmt"
	"net"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func sharedIngressFirewallSelection() (map[int]bool, error) {
	draft, err := GetSharedIngressDraft()
	if err != nil {
		return nil, err
	}
	selected := make(map[int]bool)
	for _, group := range draft.Groups {
		for _, id := range group.InboundIDs {
			selected[id] = true
		}
	}
	return selected, nil
}

func sharedIngressPrivateFirewallInbound(inbound *model.Inbound, selected map[int]bool) bool {
	if inbound == nil || inbound.NodeID != nil || !selected[inbound.Id] {
		return false
	}
	ip := net.ParseIP(inbound.Listen)
	return ip != nil && ip.IsLoopback()
}

// Deduplicate the public TCP port, never derive a public rule from a draft
// alone. A route must still describe the current enabled local listener.
func sharedIngressFirewallRules(rows []model.Inbound, selected map[int]bool, published map[int]SharedIngressRoute) []FirewallRule {
	rules := []FirewallRule{}
	seen := map[int]bool{}
	for i := range rows {
		row := &rows[i]
		if !sharedIngressPrivateFirewallInbound(row, selected) {
			continue
		}
		route, ok := published[row.Id]
		if !ok || seen[route.PublicPort] || sharedIngressSubscriptionHost(row, route) == nil {
			continue
		}
		seen[route.PublicPort] = true
		rules = append(rules, FirewallRule{
			Port: route.PublicPort, Protocol: "tcp", Source: "shared-ingress",
			Label: fmt.Sprintf("HAProxy shared TCP %d", route.PublicPort),
		})
	}
	sortFirewallRules(rules)
	return rules
}

func activeSharedIngressFirewallRules(selected map[int]bool) ([]FirewallRule, error) {
	if len(selected) == 0 {
		return nil, nil
	}
	published := sharedIngressPublishedRoutes()
	if len(published) == 0 {
		return nil, nil
	}
	db := database.GetDB()
	if db == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	var rows []model.Inbound
	if err := db.Where("enable = ? AND node_id IS NULL", true).Find(&rows).Error; err != nil {
		return nil, err
	}
	return sharedIngressFirewallRules(rows, selected, published), nil
}
