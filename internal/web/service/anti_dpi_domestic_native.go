package service

import (
	"fmt"
	"slices"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
	"github.com/SawaMEN/3x-ui/v3/internal/xray/geodata"
)

const (
	domesticNativeDomainSet = "xui-antidpi-domestic-domains"
	domesticNativeIPSet     = "xui-antidpi-domestic-ips"
)

// applyNativeDomesticBlock consumes the same settings snapshot as listeners and
// routing. Never persist generated rules in the native editor's source template.
func applyNativeDomesticBlock(cfg *singbox.Config, snapshot *nativeConfigSnapshot, inbounds []*model.Inbound) error {
	var policy DomesticBlockPolicy
	var err error
	if snapshot != nil {
		policy, err = decodeDomesticBlockPolicy(snapshot.setting(antiDPIDomesticKey))
	} else {
		policy, err = readDomesticBlockPolicy()
	}
	if err != nil || !policy.Enabled {
		return err
	}
	return applyNativeDomesticRules(cfg, domesticPolicyInbounds(inbounds, policy), assetStore())
}

// Inline native rule sets reuse the installed .dat categories via the existing
// compatibility translator, with no external network requests or obsolete
// sing-box geoip/geosite configuration fields.
func applyNativeDomesticRules(cfg *singbox.Config, allowed map[string]bool, store *geodata.Store) error {
	tags := []string{}
	for _, in := range cfg.Inbounds {
		tag, _ := in["tag"].(string)
		if tag != "" && allowed[tag] && !excludedInfrastructure(tag) {
			// A UDP forwarding relay carries encrypted transport packets,
			// not their decoded destinations. Leave its existing route intact.
			if in["type"] == "direct" && in["override_address"] != nil {
				continue
			}
			tags = append(tags, tag)
		}
	}
	// WireGuard and MASQUE terminate on endpoints rather than inbounds.
	// Only include real server endpoints tied to enabled panel listeners,
	// never subscription/outbound endpoints or arbitrary native templates.
	for _, endpoint := range cfg.Endpoints {
		tag, _ := endpoint["tag"].(string)
		if tag == "" || !allowed[tag] || excludedInfrastructure(tag) {
			continue
		}
		switch endpoint["type"] {
		case "wireguard", "masque-server":
			if singBoxInboundPort(endpoint) > 0 {
				tags = append(tags, tag)
			}
		}
	}
	slices.Sort(tags)
	tags = slices.Compact(tags)
	if len(tags) == 0 {
		return nil
	}

	existing, err := nativeRuleArray(cfg.Route["rules"])
	if err != nil {
		return fmt.Errorf("domestic block route rules: %w", err)
	}
	sets, err := nativeRuleArray(cfg.Route["rule_set"])
	if err != nil {
		return fmt.Errorf("domestic block rule sets: %w", err)
	}
	for _, set := range sets {
		tag, _ := set["tag"].(string)
		if tag == domesticNativeDomainSet || tag == domesticNativeIPSet {
			return fmt.Errorf("reserved domestic block rule set %q already exists", tag)
		}
	}

	domains := map[string]any{
		"routingGeoDomains": []string{"domain:ru", "domain:su", "domain:xn--p1ai", "geosite:category-ru"},
	}
	ips := map[string]any{"routingGeoIPs": []string{"geoip:ru"}}
	if err := materializeNativeGeoRule(domains, store); err != nil {
		return fmt.Errorf("domestic block domain set: %w", err)
	}
	if err := materializeNativeGeoRule(ips, store); err != nil {
		return fmt.Errorf("domestic block IP set: %w", err)
	}
	// Keep domain and IP conditions separate: each must independently reject
	// a destination. Explicit logical AND prevents a scope from becoming a
	// stand-alone match-all rule.
	managed := []map[string]any{
		{"inbound": tags, "action": "sniff"},
	}
	for _, name := range []string{domesticNativeDomainSet, domesticNativeIPSet} {
		managed = append(managed, map[string]any{
			"type": "logical", "mode": "and", "action": "reject",
			"rules": []map[string]any{{"inbound": tags}, {"rule_set": []string{name}}},
		})
	}
	newSets := append(slices.Clone(sets),
		map[string]any{"type": "inline", "tag": domesticNativeDomainSet, "rules": []map[string]any{domains}},
		map[string]any{"type": "inline", "tag": domesticNativeIPSet, "rules": []map[string]any{ips}},
	)
	if cfg.Route == nil {
		cfg.Route = map[string]any{}
	}
	cfg.Route["rule_set"] = newSets
	cfg.Route["rules"] = append(managed, existing...)
	return nil
}
