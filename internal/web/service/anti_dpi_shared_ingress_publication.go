package service

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

const sharedIngressPublicationPath = sharedIngressDir + "/published.json"

type sharedIngressPublication struct {
	Config string               `json:"config"`
	Routes []SharedIngressRoute `json:"routes"`
}

// Write only after successful activation, including the migration-specific
// certificate probes. A service restart alone does not publish an unverified plan.
func publishSharedIngress(plan SharedIngressPreview) error {
	if plan.Config == "" || len(plan.Routes) == 0 {
		return fmt.Errorf("cannot publish an empty shared ingress plan")
	}
	raw, err := json.Marshal(sharedIngressPublication{Config: plan.Config, Routes: plan.Routes})
	if err != nil {
		return err
	}
	if err := sharedIngressWriteNew(sharedIngressPublicationPath, raw, 0o600); err != nil {
		return err
	}
	InvalidateSubData()
	TriggerFirewallSync()
	return nil
}

func unpublishSharedIngress() error {
	err := os.Remove(sharedIngressPublicationPath)
	if os.IsNotExist(err) {
		err = nil
	}
	InvalidateSubData()
	TriggerFirewallSync()
	return err
}

// Read once per subscription request. Never treat a saved draft, a stale
// config, a changed unit, or a stopped service as a published route.
func sharedIngressPublishedRoutes() map[int]SharedIngressRoute {
	publication, err := readSharedIngressPublication()
	if err != nil {
		return nil
	}
	unit, err := os.ReadFile(sharedIngressUnitPath)
	if err != nil {
		return nil
	}
	expected, err := os.ReadFile(sharedIngressJournal)
	if err != nil || string(unit) != string(expected) {
		return nil
	}
	config, err := os.ReadFile(sharedIngressConfigPath)
	if err != nil || string(config) != publication.Config {
		return nil
	}
	if systemctl("is-active", "--quiet", sharedIngressUnit) != nil {
		return nil
	}
	routes := make(map[int]SharedIngressRoute, len(publication.Routes))
	for _, route := range publication.Routes {
		routes[route.ID] = route
	}
	return routes
}

func sharedIngressSubscriptionHost(inbound *model.Inbound, route SharedIngressRoute) *model.Host {
	if inbound == nil || !inbound.Enable || inbound.NodeID != nil || route.ID != inbound.Id ||
		route.Protocol != string(inbound.Protocol) || route.PublicPort < 1 || route.PublicPort > 65535 {
		return nil
	}
	ip := net.ParseIP(inbound.Listen)
	if ip == nil || !ip.IsLoopback() {
		return nil
	}
	host, backend, public, security, err := sharedIngressProxyEndpoint(inbound, strings.ToLower(route.PublicAddress), route.PublicPort)
	if err != nil || host != route.SNI || backend != route.Backend || public != route.PublicAddress ||
		public == "" || security != route.Security {
		return nil
	}
	entry := &model.Host{
		InboundId: inbound.Id, Remark: host, Address: public, Port: route.PublicPort,
		Security: security, Sni: host,
	}
	if inbound.Protocol == model.NaiveProxy {
		entry.HostHeader = host
	}
	return entry
}

// SharedIngressHosts supplies the same managed endpoint to subscriptions and scoped link exports.
func SharedIngressHosts(inbounds []*model.Inbound) (map[int][]*model.Host, error) {
	out := map[int][]*model.Host{}
	sharedRoutes := sharedIngressPublishedRoutes()
	var sharedDraft SharedIngressDraft
	if len(inbounds) > 0 {
		var draftErr error
		sharedDraft, draftErr = GetSharedIngressDraft()
		if draftErr != nil {
			return out, draftErr
		}
	}
	selected := map[int]bool{}
	for _, group := range sharedDraft.Groups {
		for _, id := range group.InboundIDs {
			selected[id] = true
		}
	}
	for _, inbound := range inbounds {
		if inbound == nil {
			continue
		}
		if host := sharedIngressSubscriptionHost(inbound, sharedRoutes[inbound.Id]); host != nil {
			out[inbound.Id] = append(out[inbound.Id], host)
		} else if ip := net.ParseIP(inbound.Listen); selected[inbound.Id] && ip != nil && ip.IsLoopback() {
			// An inactive shared route must not fall back to advertising its
			// internal port. Explicit Hosts remain available to their clients.
			out[inbound.Id] = append(out[inbound.Id], &model.Host{InboundId: inbound.Id, ExcludeFromSubTypes: []string{"raw", "json", "clash", "singbox", "sing-box"}})
		}
	}
	return out, nil
}

func readSharedIngressPublication() (sharedIngressPublication, error) {
	var publication sharedIngressPublication
	raw, err := os.ReadFile(sharedIngressPublicationPath)
	if err != nil {
		return publication, err
	}
	if err := json.Unmarshal(raw, &publication); err != nil {
		return publication, err
	}
	if publication.Config == "" || len(publication.Routes) == 0 {
		return publication, fmt.Errorf("empty shared ingress publication")
	}
	return publication, nil
}
