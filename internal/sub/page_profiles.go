package sub

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/masque"
	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service"
)

// A client file is never a share URI. Keep it out of raw subscriptions,
// the information API and the copy-all-links action.
type pageClientFile struct {
	Name       string                   `json:"name"`
	Format     string                   `json:"format"`
	Config     string                   `json:"config"`
	NodeMs     int                      `json:"nodeMs,omitempty"`
	ClientPing *service.ClientPingRoute `json:"clientPing,omitempty"`
}

type pageProfiles struct {
	renderer      *SubJsonService
	singBox, xray bool
	ping          *service.SubscriptionPing
	files         []pageClientFile
	seen          map[string]bool
	latency       map[string]int
	routes        map[string]*service.ClientPingRoute
	pings         service.ClientPingProfiles
}

func (s *SubService) nodeLatency(inbound *model.Inbound) int {
	if inbound.NodeID == nil {
		return 0
	}
	return freshNodeLatency(s.nodesByID[*inbound.NodeID])
}

func freshNodeLatency(n *model.Node) int {
	if n == nil || !n.Enable || n.Status != "online" || n.LatencyMs <= 0 {
		return 0
	}
	age := time.Now().Unix() - n.LastHeartbeat
	if age < 0 || age > 300 {
		return 0
	}
	return n.LatencyMs
}

func (p *pageProfiles) nodePing(s *SubService, ib *model.Inbound, email string) (int, *service.ClientPingRoute) {
	if p.ping != nil && !p.ping.Allows(ib.Protocol) {
		return 0, nil
	}
	var node *model.Node
	if ib.NodeID != nil {
		node = s.nodesByID[*ib.NodeID]
	}
	var ms int
	if p.ping == nil || p.ping.Panel() {
		ms = s.nodeLatency(ib)
	}
	if p.ping != nil && !p.ping.Browser() {
		return ms, nil
	}
	return ms, p.pings.ForInbound(ib, node, email)
}

// Match latency to the rendered link, not the user. One client can have
// multiple nodes, multiple hosts per node and a shuffled host order.
func (p *pageProfiles) remember(s *SubService, inbound *model.Inbound, links, email string) {
	if p == nil {
		return
	}
	ms, route := p.nodePing(s, inbound, email)
	if ms == 0 && route == nil {
		return
	}
	if p.latency == nil {
		p.latency = map[string]int{}
		p.routes = map[string]*service.ClientPingRoute{}
	}
	for _, link := range splitLinkLines(links) {
		key := generatedLinkIdentity(link)
		if _, ok := p.routes[key]; !ok {
			p.routes[key] = route
			if ms > 0 {
				p.latency[key] = ms
			}
		}
	}
}

func (p *pageProfiles) add(name, format, config string, ms int, route *service.ClientPingRoute) {
	if config == "" || p.seen[config] {
		return
	}
	if p.seen == nil {
		p.seen = map[string]bool{}
	}
	p.seen[config] = true
	p.files = append(p.files, pageClientFile{Name: name, Format: format, Config: config, NodeMs: ms, ClientPing: route})
}

// Render only the selected client's endpoints. Generating the whole
// subscription as a single document fails for mixed protocol families.
func (p *pageProfiles) collect(s *SubService, inbound *model.Inbound, client model.Client) {
	if p == nil || p.renderer == nil || !client.Enable {
		return
	}
	xdrive := usesXDriveTransport(inbound)
	if xdrive {
		if !p.xray || model.ShadowTLSTransport(inbound.Settings) != nil {
			return
		}
	} else if !p.singBox || (inbound.Protocol != model.MASQUE && inbound.Protocol != model.ShadowTLS && model.ShadowTLSTransport(inbound.Settings) == nil) {
		return
	}
	variants, closed := s.clientHostVariants(inbound, client, "json")
	if closed {
		return
	}
	ms, route := p.nodePing(s, inbound, client.Email)
	for _, variant := range variants {
		ib := variant.inbound(s, inbound)
		// A host override must not pollute the raw renderer's cached stream.
		req := *s
		req.streamSettingsByInbound = nil
		req.nativeProfile = !xdrive
		if xdrive {
			for _, raw := range p.renderer.getConfig(&req, ib, client, s.address) {
				var meta struct {
					Remarks string `json:"remarks"`
				}
				if json.Unmarshal(raw, &meta) == nil {
					p.add(meta.Remarks, "Xray", string(raw), ms, route)
				}
			}
			continue
		}
		var proxies []map[string]any
		if ib.Protocol == model.MASQUE {
			settings, err := masque.Parse(ib.Settings)
			if err != nil {
				continue
			}
			proxies = p.renderer.masqueProfiles(&req, ib, client, resolveMASQUESubscriptionTLS(ib, settings))
		} else {
			proxies = p.renderer.nativeTLSProfiles(&req, ib, client, s.address, singbox.TranslateXrayOutbound)
		}
		for _, proxy := range proxies {
			tag, _ := proxy["tag"].(string)
			if strings.TrimSpace(tag) == "" {
				tag = string(ib.Protocol)
				proxy["tag"] = tag
			}
			doc, err := buildSeparatedSingBoxSubscription(p.renderer.bakedTemplate(), []map[string]any{proxy}, false)
			if err == nil {
				p.add(tag, "sing-box", doc, ms, route)
			}
		}
	}
}
