package service

import (
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

type SharedIngressRequest struct {
	PublicDomain string `json:"publicDomain"`
	Port         *int   `json:"port,omitempty"`
	InboundIDs   []int  `json:"inboundIds"`
	IPv6         bool   `json:"ipv6"`
}

type SharedIngressCandidate struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	SNI      string `json:"sni,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type SharedIngressRoute struct {
	ID            int    `json:"id"`
	Protocol      string `json:"protocol"`
	SNI           string `json:"sni"`
	Backend       string `json:"backend"`
	PublicAddress string `json:"publicAddress"`
	PublicPort    int    `json:"publicPort"`
	Security      string `json:"security"`
}

type SharedIngressPreview struct {
	Port             int                       `json:"port"`
	Candidates       []SharedIngressCandidate  `json:"candidates"`
	Routes           []SharedIngressRoute      `json:"routes"`
	Blockers         []string                  `json:"blockers"`
	HAProxyInstalled bool                      `json:"haproxyInstalled"`
	Config           string                    `json:"config,omitempty"`
}

// Only the read-only planning API is exposed. A future apply operation must
// recheck reservations under its lifecycle lock and validate the binary config.
func PreviewSharedIngress(req SharedIngressRequest) (SharedIngressPreview, error) {
	out := SharedIngressPreview{Port: 443, Candidates: []SharedIngressCandidate{}, Routes: []SharedIngressRoute{}, Blockers: []string{}}
	db := database.GetDB()
	if db == nil {
		return out, fmt.Errorf("database unavailable")
	}
	var rows []model.Inbound
	if err := db.Where("node_id IS NULL").Order("id ASC").Find(&rows).Error; err != nil {
		return out, err
	}
	out, err := planSharedIngress(rows, req)
	if err != nil {
		return out, err
	}
	_, err = exec.LookPath("haproxy")
	out.HAProxyInstalled = err == nil
	if !out.HAProxyInstalled {
		out.Blockers = append(out.Blockers, "HAProxy is not installed")
	}
	state, err := readTelemtWebState()
	if err != nil {
		return out, err
	}
	if state.Enabled && out.Port == 443 {
		out.Blockers = append(out.Blockers, "Telemt WEB already owns a shared ingress configuration")
	}
	candidate := &model.Inbound{Protocol: model.HTTP, Listen: "", Port: out.Port, Settings: "{}"}
	conflict, err := checkPortConflictTx(db, candidate, 0)
	if err != nil {
		return out, err
	}
	if conflict != nil {
		out.Blockers = append(out.Blockers, conflict.String())
	}
	if !telemtWebPortAvailable(out.Port) {
		owner := telemtWebPortOwner(out.Port)
		if owner == "" {
			owner = "unknown"
		}
		out.Blockers = append(out.Blockers, fmt.Sprintf("TCP %d is occupied: %s", out.Port, owner))
	}
	return out, nil
}

func planSharedIngress(rows []model.Inbound, req SharedIngressRequest) (SharedIngressPreview, error) {
	out := SharedIngressPreview{Port: 443, Candidates: []SharedIngressCandidate{}, Routes: []SharedIngressRoute{}, Blockers: []string{}}
	if req.Port != nil {
		if *req.Port < 1 || *req.Port > 65535 {
			return out, fmt.Errorf("shared TCP port must be between 1 and 65535")
		}
		out.Port = *req.Port
	}
	domain := strings.ToLower(strings.TrimSpace(req.PublicDomain))
	if domain != "" && (len(domain) > 253 || !telemtWebDomainPattern.MatchString(domain)) {
		return out, fmt.Errorf("enter a valid public DNS hostname without scheme or port")
	}
	ids, err := telemtIngressInboundIDs(&TelemtWebIngress{Enabled: true, InboundIDs: req.InboundIDs})
	if err != nil {
		return out, err
	}
	selected := make(map[int]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	seen := map[int]bool{}
	var routes []telemtIngressProxyRoute
	for i := range rows {
		in := &rows[i]
		if in.NodeID != nil || in.Id <= 0 {
			continue
		}
		name := in.Remark
		if name == "" {
			name = in.Tag
		}
		item := SharedIngressCandidate{ID: in.Id, Name: name, Protocol: string(in.Protocol), Port: in.Port}
		seen[in.Id] = true
		host, backend, public, security, endpointErr := sharedIngressProxyEndpoint(in, domain, out.Port)
		switch {
		case endpointErr != nil:
			item.Reason = endpointErr.Error()
		case net.ParseIP(in.Listen) == nil || !net.ParseIP(in.Listen).IsLoopback():
			item.Reason = "backend must explicitly listen on a loopback IP; migration is not applied by preview"
		case public == "" && selected[in.Id]:
			item.Reason = "public DNS hostname required for REALITY or ShadowTLS"
		default:
			item.SNI = host
		}
		out.Candidates = append(out.Candidates, item)
		if !selected[in.Id] {
			continue
		}
		if item.Reason != "" {
			out.Blockers = append(out.Blockers, fmt.Sprintf("inbound %d: %s", in.Id, item.Reason))
			continue
		}
		routes = append(routes, telemtIngressProxyRoute{id: in.Id, host: host, address: backend, publicAddress: public, security: security, protocol: in.Protocol})
	}
	for _, id := range ids {
		if !seen[id] {
			out.Blockers = append(out.Blockers, fmt.Sprintf("inbound %d does not exist locally", id))
		}
	}
	slices.SortFunc(routes, func(a, b telemtIngressProxyRoute) int { return strings.Compare(a.host, b.host) })
	hosts, backends := map[string]bool{}, map[string]bool{}
	for _, route := range routes {
		if hosts[route.host] {
			out.Blockers = append(out.Blockers, "duplicate SNI: "+route.host)
		}
		if backends[route.address] {
			out.Blockers = append(out.Blockers, "duplicate backend: "+route.address)
		}
		hosts[route.host], backends[route.address] = true, true
		out.Routes = append(out.Routes, SharedIngressRoute{ID: route.id, Protocol: string(route.protocol), SNI: route.host, Backend: route.address, PublicAddress: route.publicAddress, PublicPort: out.Port, Security: route.security})
	}
	if len(routes) > 0 && len(out.Blockers) == 0 {
		out.Config = string(renderSharedIngressHAProxy(routes, out.Port, req.IPv6))
	}
	return out, nil
}

// TCP passthrough: the VPN backend handles TLS, and unmatched/non-TLS traffic
// is rejected. No Telegram service, HTTP frontend or certificate is needed.
func renderSharedIngressHAProxy(routes []telemtIngressProxyRoute, port int, ipv6 bool) []byte {
	var cfg strings.Builder
	cfg.WriteString("global\n    maxconn 4096\n\ndefaults\n    mode tcp\n    timeout connect 5s\n    timeout client 1h\n    timeout server 1h\n\nfrontend shared_vpn\n")
	if ipv6 {
		fmt.Fprintf(&cfg, "    bind [::]:%d v4v6\n", port)
	} else {
		fmt.Fprintf(&cfg, "    bind 0.0.0.0:%d\n", port)
	}
	cfg.WriteString("    tcp-request inspect-delay 5s\n")
	for _, route := range routes {
		fmt.Fprintf(&cfg, "    acl known_sni req.ssl_sni -i %s\n", route.host)
	}
	cfg.WriteString("    tcp-request content reject if { req.ssl_hello_type 1 } !known_sni\n    tcp-request content accept if { req.ssl_hello_type 1 } known_sni\n    tcp-request content reject if WAIT_END\n")
	for _, route := range routes {
		fmt.Fprintf(&cfg, "    use_backend vpn_%d if { req.ssl_sni -i %s }\n", route.id, route.host)
	}
	for _, route := range routes {
		fmt.Fprintf(&cfg, "\nbackend vpn_%d\n    server local %s\n", route.id, route.address)
	}
	return []byte(cfg.String())
}
