package service

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

// Use data-plane rules only. Node.OutboundTag is how the manager reaches
// the node API and has no bearing on the subscriber's route.
type pingRule struct {
	inbounds, users []string
	target          string
	conditional     bool
}

type clientPingResolver struct {
	self  string
	rules []pingRule
	final string
	next  map[int]ClientPingRoute
}

func pingStrings(v any) []string {
	var result []string
	switch items := v.(type) {
	case string:
		if items != "" {
			result = append(result, items)
		}
	case []any:
		for _, item := range items {
			if s, ok := item.(string); ok && s != "" {
				result = append(result, s)
			}
		}
	}
	return result
}

func pingRules(raw string, native bool) ([]pingRule, string, error) {
	var config struct {
		Route struct {
			Rules []map[string]any `json:"rules"`
			Final string           `json:"final"`
		} `json:"route"`
		Routing struct {
			Rules []map[string]any `json:"rules"`
		} `json:"routing"`
		Outbounds []struct {
			Tag string `json:"tag"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return nil, "", err
	}
	rules, final := config.Route.Rules, config.Route.Final
	inbound, user, outbound := "inbound", "auth_user", "outbound"
	if !native {
		rules, final = config.Routing.Rules, ""
		inbound, user, outbound = "inboundTag", "user", "outboundTag"
	}
	if final == "" && len(config.Outbounds) > 0 {
		final = config.Outbounds[0].Tag
	}
	var result []pingRule
	for _, rule := range rules {
		if rule["enabled"] == false {
			continue
		}
		action, _ := rule["action"].(string)
		if action != "" && action != "route" && action != "reject" {
			continue
		}
		tag, _ := rule[outbound].(string)
		if action == "reject" || rule["balancerTag"] != nil {
			tag = "?"
		}
		if tag == "" {
			continue
		}
		item := pingRule{target: tag, inbounds: pingStrings(rule[inbound]), users: pingStrings(rule[user])}
		for k, v := range rule {
			switch k {
			case inbound, user, outbound, "action", "enabled", "comment", "ruleTag", "type", "balancerTag":
				continue
			case "network":
				if v == "tcp,udp" || v == "udp,tcp" {
					continue
				}
			}
			if v != nil && v != false && v != "" {
				if values, ok := v.([]any); !ok || len(values) > 0 {
					item.conditional = true
				}
			}
		}
		result = append(result, item)
	}
	return result, final, nil
}

func newPingResolver(self string) *clientPingResolver {
	s := &SettingService{}
	core, err := s.GetCoreType()
	if err != nil {
		return nil
	}
	native := IsNativeCore(core)
	var raw string
	if native {
		raw, err = s.GetNativeCoreConfigTemplate(core)
		if err != nil || (strings.TrimSpace(raw) != "" && !json.Valid([]byte(raw))) {
			return nil
		}
		// Match generateNativeConfig: an empty template or a patch without
		// routing inherits the panel's Xray rules, including managed exits.
		native = nativeTemplateReplacesRouting(raw)
	}
	if !native {
		raw, err = s.GetXrayConfigTemplate()
	}
	if err != nil {
		return nil
	}
	rules, final, err := pingRules(raw, native)
	if err != nil {
		return nil
	}
	res := &clientPingResolver{self: self, rules: rules, final: final, next: make(map[int]ClientPingRoute)}
	var ids []int
	for _, rule := range rules {
		if id, ok := nodeRouteInboundID(rule.target); ok {
			ids = append(ids, id)
		}
	}
	if id, ok := nodeRouteInboundID(final); ok {
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return res
	}
	var rows []model.Inbound
	db := database.GetDB()
	if db.Select("id", "tag", "node_id").Where("id IN ? AND enable = ? AND node_id IS NOT NULL", ids, true).Find(&rows).Error != nil {
		return res
	}
	var nodeIDs []int
	for _, row := range rows {
		if row.NodeID != nil {
			nodeIDs = append(nodeIDs, *row.NodeID)
		}
	}
	var nodes []model.Node
	if len(nodeIDs) == 0 || db.Select("id", "guid", "address", "enable").Where("id IN ?", nodeIDs).Find(&nodes).Error != nil {
		return res
	}
	byID := map[int]*model.Node{}
	for i := range nodes {
		byID[nodes[i].Id] = &nodes[i]
	}
	for _, row := range rows {
		if row.NodeID != nil {
			res.next[row.Id] = remotePingRoute(byID[*row.NodeID], row.Tag)
		}
	}
	return res
}

// ClientPingSources restricts the panel CSP to the probe paths of this
// operator's managed destinations. Login pages and the API keep their CSP.
func ClientPingSources(userID int) []string {
	pingCache.RLock()
	empty := len(pingCache.nodes) == 0
	pingCache.RUnlock()
	if empty {
		return nil
	}
	db := database.GetDB()
	var rows []model.Inbound
	if db.Select("tag", "node_id").Where("user_id = ? AND node_id IS NOT NULL", userID).Find(&rows).Error != nil {
		return nil
	}
	var nodes []model.Node
	if db.Select("id", "guid", "address", "enable").Where("enable = ?", true).Find(&nodes).Error != nil {
		return nil
	}
	byID := map[int]*model.Node{}
	for i := range nodes {
		byID[nodes[i].Id] = &nodes[i]
	}
	unique := map[string]bool{}
	for _, row := range rows {
		if row.NodeID == nil {
			continue
		}
		for _, hop := range remotePingRoute(byID[*row.NodeID], row.Tag).Hops {
			if hop != "" {
				unique[pingOrigin(hop)+clientPingPrefix] = true
			}
		}
	}
	sources := make([]string, 0, len(unique))
	for source := range unique {
		sources = append(sources, source)
	}
	slices.Sort(sources)
	size := 0
	for i, source := range sources {
		size += len(source) + 1
		if size > 4096 {
			return sources[:i]
		}
	}
	return sources
}

func (r *clientPingResolver) destination(tag, email string) (string, bool) {
	// Prefer an actual inbound/default route. Domain/IP-specific exceptions
	// cannot establish a single unconditional exit for a whole profile.
	conditional := ""
	for _, rule := range r.rules {
		if len(rule.inbounds) > 0 && !slices.Contains(rule.inbounds, tag) {
			continue
		}
		if len(rule.users) > 0 {
			if email == "" {
				return "?", true
			}
			if !slices.Contains(rule.users, email) {
				continue
			}
		}
		if rule.conditional {
			if _, managed := nodeRouteInboundID(rule.target); managed || isPingWarp(rule.target) {
				if conditional == "" {
					conditional = rule.target
				} else if conditional != rule.target {
					conditional = "?"
				}
			}
			continue
		}
		return rule.target, conditional != ""
	}
	if _, managed := nodeRouteInboundID(r.final); !managed && conditional != "" && !isPingWarp(r.final) {
		return conditional, true
	}
	return r.final, conditional != ""
}

func isPingWarp(tag string) bool {
	return strings.EqualFold(tag, "warp") || strings.HasPrefix(strings.ToLower(tag), "warp-")
}

func (r *clientPingResolver) resolve(tag, email string) ClientPingRoute {
	if r == nil {
		return missingPingRoute()
	}
	target, conditional := r.destination(tag, email)
	route := ClientPingRoute{Hops: []string{r.self}, Conditional: conditional, Warp: isPingWarp(target)}
	if target == "?" {
		route.Hops = append(route.Hops, "")
		return route
	}
	if id, ok := nodeRouteInboundID(target); ok {
		next := r.next[id]
		if len(next.Hops) == 0 || len(next.Hops) >= maxPingHops || (r.self != "" && slices.Contains(next.Hops, r.self)) {
			route.Hops = append(route.Hops, "")
			return route
		}
		route.Hops = append(route.Hops, next.Hops...)
		route.Warp = next.Warp
		route.Conditional = conditional || next.Conditional
	}
	return route
}

// ClientPingAdvertisement is requested by authenticated manager heartbeats.
// Downstream data is read from snapshots, never via recursive HTTP probes.
func ClientPingAdvertisement() *pingAdvertisement {
	r := newPingResolver(publicPingEndpoint(&SettingService{}))
	if r == nil {
		return nil
	}
	result := &pingAdvertisement{Default: r.resolve("", ""), ByInbound: make(map[string]ClientPingRoute)}
	for _, rule := range r.rules {
		for _, tag := range rule.inbounds {
			if _, ok := result.ByInbound[tag]; ok {
				continue
			}
			if len(result.ByInbound) >= 128 || len(tag) > 256 {
				return nil
			}
			result.ByInbound[tag] = r.resolve(tag, "")
		}
	}
	return result
}

// ClientPingProfiles is request scoped. The subscription origin itself is
// valid only for a locally hosted ingress, never as a remote-node fallback.
type ClientPingProfiles struct {
	local  *clientPingResolver
	loaded bool
}

func (p *ClientPingProfiles) ForInbound(ib *model.Inbound, node *model.Node, email string) *ClientPingRoute {
	if ib.NodeID != nil {
		result := remotePingRoute(node, ib.Tag)
		return &result
	}
	if !p.loaded {
		p.local = newPingResolver(clientPingPath)
		p.loaded = true
	}
	result := p.local.resolve(ib.Tag, email)
	return &result
}
