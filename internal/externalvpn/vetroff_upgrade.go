package externalvpn

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

type vetroffRuntimeLink struct {
	Transport string `json:"transport"`
	Security  string `json:"security"`
	BondUDP   bool   `json:"bond_udp"`
}

// Only extract runtime requirements from an already validated client link.
func vetroffLinkRuntime(link string) (vetroffRuntimeLink, error) {
	var p vetroffRuntimeLink
	data, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(link, "vetroff://"))
	if err != nil || json.Unmarshal(data, &p) != nil {
		return p, fmt.Errorf("invalid VetroffProxy connection profile")
	}
	return p, nil
}

type vetroffUpdatePlan struct {
	clients []*managedOutbound
	servers []int
}

// The separate REALITY runtime is not part of this package. The caller
// holds the outbound and inbound locks until the swap has finished.
func planVetroffUpdate(parent context.Context, executable string, servers map[int]*running, clients map[string]*managedOutbound) (vetroffUpdatePlan, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	var plan vetroffUpdatePlan
	var needVAT, needLimit bool
	profiles := make(map[VetroffCongestion]struct{})
	for id, p := range servers {
		if p.protocol != model.VetroffProxy {
			continue
		}
		v := vetroffOptions(p.instance)
		if v.Security == "reality" {
			continue
		}
		plan.servers = append(plan.servers, id)
		needVAT = needVAT || (v.Transport == "vat" && v.EnableUDP)
		needLimit = needLimit || v.hasUDPRateLimit()
		profiles[v.VetroffCongestion] = struct{}{}
	}
	for _, p := range clients {
		protocol, _ := p.raw["protocol"].(string)
		if !strings.EqualFold(protocol, string(model.VetroffProxy)) {
			continue
		}
		data, err := json.Marshal(p.raw["settings"])
		var s OutboundSettings
		if err != nil || json.Unmarshal(data, &s) != nil {
			return vetroffUpdatePlan{}, fmt.Errorf("cannot check active VetroffProxy outbound")
		}
		profile, err := vetroffLinkRuntime(s.Link)
		if err != nil {
			return vetroffUpdatePlan{}, err
		}
		if profile.Security == "reality" {
			continue
		}
		plan.clients = append(plan.clients, p)
		needVAT = needVAT || (profile.Transport == "vat" && profile.BondUDP)
		profiles[s.VetroffCongestion] = struct{}{}
	}
	if needVAT || needLimit {
		features, err := readVetroffFeatures(ctx, executable)
		if err != nil {
			return vetroffUpdatePlan{}, err
		}
		if err := requireVetroffUDPFeatures(needVAT, needLimit, features); err != nil {
			return vetroffUpdatePlan{}, err
		}
	}
	for profile := range profiles {
		if err := profile.check(ctx, executable, false); err != nil {
			return vetroffUpdatePlan{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return vetroffUpdatePlan{}, err
	}
	return plan, nil
}
