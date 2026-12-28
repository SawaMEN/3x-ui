package service

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

type SharedIngressRequest struct {
	PublicDomain string                 `json:"publicDomain"`
	Port         *int                   `json:"port,omitempty"`
	InboundIDs   []int                  `json:"inboundIds"`
	IPv6         bool                   `json:"ipv6"`
	Groups       []SharedIngressRequest `json:"groups,omitempty"`
}

type SharedIngressCandidate struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Protocol   string `json:"protocol"`
	Port       int    `json:"port"`
	SNI        string `json:"sni,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Migratable bool   `json:"migratable,omitempty"`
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
	Port             int                      `json:"port"`
	Candidates       []SharedIngressCandidate `json:"candidates"`
	Routes           []SharedIngressRoute     `json:"routes"`
	Blockers         []string                 `json:"blockers"`
	HAProxyInstalled bool                     `json:"haproxyInstalled"`
	Config           string                   `json:"config,omitempty"`
	Groups           []SharedIngressPreview   `json:"groups,omitempty"`
	Migrations       []SharedIngressMove      `json:"migrations,omitempty"`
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
	out, err := planSharedIngressRequest(rows, req)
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
	ports := []int{out.Port}
	if len(out.Groups) > 0 {
		ports = nil
		for _, group := range out.Groups {
			ports = append(ports, group.Port)
		}
	}
	slices.Sort(ports)
	for _, port := range slices.Compact(ports) {
		if state.Enabled && port == 443 {
			out.Blockers = append(out.Blockers, "Telemt WEB already owns TCP 443")
		}
		candidate := &model.Inbound{Protocol: model.HTTP, Listen: "", Port: port, Settings: "{}"}
		conflict, err := checkPortConflictWithSharedIngress(db, candidate, 0, true)
		if err != nil {
			return out, err
		}
		if conflict != nil {
			out.Blockers = append(out.Blockers, conflict.String())
		}
		if !telemtWebPortAvailable(port) {
			owner := telemtWebPortOwner(port)
			if owner == "" {
				owner = "unknown"
			}
			out.Blockers = append(out.Blockers, fmt.Sprintf("TCP %d is occupied: %s", port, owner))
		}
	}
	out.Migrations, err = suggestSharedIngressMoves(context.Background(), rows, req)
	if err != nil {
		return out, err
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
		if item.Reason != "" {
			_, item.Migratable = sharedIngressMigrationCandidate(*in, domain, out.Port)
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
const sharedIngressHAProxyHeader = "global\n    maxconn 4096\n\ndefaults\n    mode tcp\n    timeout connect 5s\n    timeout client 1h\n    timeout server 1h\n"

func renderSharedIngressHAProxy(routes []telemtIngressProxyRoute, port int, ipv6 bool) []byte {
	return []byte(sharedIngressHAProxyHeader + renderSharedIngressSection(routes, port, ipv6))
}

func renderSharedIngressSection(routes []telemtIngressProxyRoute, port int, ipv6 bool) string {
	var cfg strings.Builder
	fmt.Fprintf(&cfg, "\nfrontend shared_vpn_%d\n", port)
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
		fmt.Fprintf(&cfg, "    use_backend vpn_%d_%d if { req.ssl_sni -i %s }\n", port, route.id, route.host)
	}
	for _, route := range routes {
		fmt.Fprintf(&cfg, "\nbackend vpn_%d_%d\n    server local %s\n", port, route.id, route.address)
	}
	return cfg.String()
}

const sharedIngressMaxGroups = 16

// The legacy single-group request is retained. The multi-group plan is
// generated from the same DB snapshot and is never partially deployable.
func planSharedIngressRequest(rows []model.Inbound, req SharedIngressRequest) (SharedIngressPreview, error) {
	if req.Groups == nil {
		return planSharedIngress(rows, req)
	}
	out := SharedIngressPreview{Candidates: []SharedIngressCandidate{}, Routes: []SharedIngressRoute{}, Blockers: []string{}, Groups: []SharedIngressPreview{}}
	if len(req.Groups) == 0 || len(req.Groups) > sharedIngressMaxGroups {
		return out, fmt.Errorf("shared ingress requires 1–%d groups", sharedIngressMaxGroups)
	}
	if req.Port != nil || len(req.InboundIDs) != 0 || req.PublicDomain != "" || req.IPv6 {
		return out, fmt.Errorf("do not mix single-group and multi-group settings")
	}
	ports, ids := map[int]bool{}, map[int]int{}
	var config strings.Builder
	config.WriteString(sharedIngressHAProxyHeader)
	for _, group := range req.Groups {
		if group.Groups != nil || group.Port == nil {
			return out, fmt.Errorf("each group requires an explicit port and cannot contain nested groups")
		}
		plan, err := planSharedIngress(rows, group)
		if err != nil {
			return out, err
		}
		if ports[plan.Port] {
			out.Blockers = append(out.Blockers, fmt.Sprintf("duplicate public TCP port %d", plan.Port))
		}
		ports[plan.Port] = true
		if len(plan.Routes) == 0 {
			plan.Blockers = append(plan.Blockers, "select at least one compatible inbound")
		}
		for _, blocker := range plan.Blockers {
			out.Blockers = append(out.Blockers, fmt.Sprintf("TCP %d: %s", plan.Port, blocker))
		}
		routes := make([]telemtIngressProxyRoute, 0, len(plan.Routes))
		for _, route := range plan.Routes {
			if prev, exists := ids[route.ID]; exists {
				out.Blockers = append(out.Blockers, fmt.Sprintf("inbound %d belongs to both TCP %d and TCP %d", route.ID, prev, plan.Port))
			}
			ids[route.ID] = plan.Port
			routes = append(routes, telemtIngressProxyRoute{id: route.ID, host: route.SNI, address: route.Backend})
		}
		out.Routes = append(out.Routes, plan.Routes...)
		config.WriteString(renderSharedIngressSection(routes, plan.Port, group.IPv6))
		plan.Config = ""
		out.Groups = append(out.Groups, plan)
	}
	for _, route := range out.Routes {
		_, portText, err := net.SplitHostPort(route.Backend)
		if err != nil {
			return out, err
		}
		port, err := strconv.Atoi(portText)
		if err != nil {
			return out, err
		}
		if ports[port] {
			out.Blockers = append(out.Blockers, fmt.Sprintf("inbound %d backend port %d overlaps a public port", route.ID, port))
		}
	}
	if len(out.Blockers) == 0 {
		out.Config = config.String()
	}
	return out, nil
}
