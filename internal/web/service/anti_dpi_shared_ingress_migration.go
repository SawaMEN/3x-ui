package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

type SharedIngressMove struct {
	ID         int    `json:"id"`
	PublicPort int    `json:"publicPort"`
	OldListen  string `json:"oldListen"`
	OldPort    int    `json:"oldPort"`
	NewListen  string `json:"newListen"`
	NewPort    int    `json:"newPort"`
	Revision   string `json:"revision"`
}

// Only TCP listeners with supported verification are proposed here.
// Independent UDP and external sidecars require dedicated migration paths.
func sharedIngressMigrationCandidate(in model.Inbound, domain string, publicPort int) (model.Inbound, bool) {
	if in.NodeID != nil || !in.Enable || in.Port < 1 || in.Port > 65535 {
		return in, false
	}
	switch in.Protocol {
	case model.VLESS, model.VMESS, model.Trojan, model.Shadowsocks, model.AnyTLS, model.NaiveProxy, model.MASQUE, model.ShadowTLS, model.VetroffProxy, model.TrustTunnel:
	default:
		return in, false
	}
	if in.Protocol != model.VetroffProxy && in.Protocol != model.TrustTunnel && (inboundTransports(in.Protocol, in.StreamSettings, in.Settings) != transportTCP || independentUDPListener(&in) != nil) {
		return in, false
	}
	if !isAnyListen(in.Listen) {
		ip := net.ParseIP(in.Listen)
		if ip == nil || !ip.IsLoopback() {
			return in, false
		}
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(in.Settings), &settings); err != nil {
		return in, false
	}
	if fallback, ok := settings["fallbacks"]; ok && string(fallback) != "null" && string(fallback) != "[]" {
		return in, false
	}
	if model.ShadowTLSTransport(in.Settings) != nil {
		return in, false
	}
	if ip := net.ParseIP(in.Listen); ip != nil && ip.IsLoopback() && in.Port != publicPort {
		return in, false
	}
	if in.Protocol == model.VetroffProxy || in.Protocol == model.TrustTunnel {
		_, settings, err := sharedIngressSidecarMigration(in, publicPort)
		if err != nil {
			return in, false
		}
		in.Settings = settings
	}
	in.Listen = "127.0.0.1"
	in.Port = 18200
	if in.Port == publicPort {
		in.Port++
	}
	_, _, public, security, err := sharedIngressProxyEndpoint(&in, domain, publicPort)
	return in, err == nil && public != "" && sharedIngressMigrationSecuritySupported(in.Protocol, security)
}

func suggestSharedIngressMoves(ctx context.Context, rows []model.Inbound, req SharedIngressRequest) ([]SharedIngressMove, error) {
	groups := req.Groups
	if groups == nil {
		groups = []SharedIngressRequest{req}
	}
	reserved := make([]int, 0, len(groups))
	for _, group := range groups {
		port := 443
		if group.Port != nil {
			port = *group.Port
		}
		reserved = append(reserved, port)
	}
	seen := map[int]bool{}
	var moves []SharedIngressMove
	for _, group := range groups {
		publicPort := 443
		if group.Port != nil {
			publicPort = *group.Port
		}
		domain := strings.ToLower(strings.TrimSpace(group.PublicDomain))
		for _, id := range group.InboundIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			for _, row := range rows {
				if row.Id != id {
					continue
				}
				if _, ok := sharedIngressMigrationCandidate(row, domain, publicPort); !ok {
					break
				}
				port, err := telemtIngressFindPort(ctx, 18200, 19999, reserved...)
				if err != nil {
					return nil, fmt.Errorf("inbound %d: %w", id, err)
				}
				reserved = append(reserved, port)
				moves = append(moves, SharedIngressMove{
					ID: id, PublicPort: publicPort, OldListen: row.Listen, OldPort: row.Port,
					NewListen: "127.0.0.1", NewPort: port, Revision: telemtVPNMigrationRevision(row),
				})
				break
			}
		}
	}
	return moves, nil
}

func sharedIngressMigrationSecuritySupported(protocol model.Protocol, security string) bool {
	switch protocol {
	case model.VLESS:
		return security == "tls" || security == "reality"
	case model.VMESS, model.Trojan, model.Shadowsocks, model.AnyTLS, model.NaiveProxy, model.MASQUE, model.ShadowTLS, model.VetroffProxy, model.TrustTunnel:
		return security == "tls"
	default:
		return false
	}
}
