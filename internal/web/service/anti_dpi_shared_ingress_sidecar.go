package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/externalvpn"
)

// Recompute all sidecar changes from the stored row. Client requests never
// supply a UDP bind or settings patch. The journal stores only bind metadata.
func sharedIngressSidecarMigration(row model.Inbound, publicPort int) (*telemtVPNMigrationPlan, string, error) {
	move := &telemtVPNMigrationPlan{
		ID: row.Id, Protocol: string(row.Protocol), OldListen: row.Listen, OldPort: row.Port,
	}
	switch row.Protocol {
	case model.VetroffProxy:
		if err := planTelemtVetroffH3(row, move); err != nil {
			return nil, "", err
		}
		if move.VetroffH3Bind != "" {
			host, port, err := net.SplitHostPort(move.VetroffH3Bind)
			if err != nil || port != strconv.Itoa(publicPort) || net.ParseIP(host).IsLoopback() {
				return nil, "", fmt.Errorf("VetrOFF HTTP/3 must retain the selected public UDP port")
			}
		}
		settings, err := patchTelemtVetroffH3(row.Settings, *move, false)
		return move, settings, err
	case model.TrustTunnel:
		if inboundTransports(row.Protocol, row.StreamSettings, row.Settings) == transportTCP && trustTunnelSeparateUDPListener(&row) == nil {
			return move, row.Settings, nil
		}
		// Keep the original public UDP endpoint: clients must retain the
		// same port for both transports, irrespective of the port number.
		if publicPort < 1 || publicPort > 65535 || row.Port != publicPort || trustTunnelSeparateUDPListener(&row) != nil {
			return nil, "", fmt.Errorf("combined TrustTunnel migration requires the original public port")
		}
		host := strings.Trim(row.Listen, "[]")
		if host == "" {
			host = "0.0.0.0"
		}
		ip := net.ParseIP(host)
		if ip == nil || ip.IsLoopback() {
			return nil, "", fmt.Errorf("TrustTunnel requires a public QUIC bind")
		}
		move.TrustTunnelQUICBind = net.JoinHostPort(host, strconv.Itoa(publicPort))
		settings, err := patchTelemtTrustTunnelBind(row.Settings, *move, false)
		return move, settings, err
	default:
		return nil, row.Settings, nil
	}
}

func sharedIngressSidecarMoves(journal *sharedIngressMigrationJournal) []telemtVPNMigrationPlan {
	var moves []telemtVPNMigrationPlan
	for _, row := range journal.Moves {
		if row.Sidecar != nil {
			moves = append(moves, *row.Sidecar)
		}
	}
	return moves
}

func verifySharedIngressSidecar(ctx context.Context, move *telemtVPNMigrationPlan, migrated bool) error {
	if move == nil {
		return nil
	}
	if move.Protocol == string(model.TrustTunnel) {
		if !migrated && move.TrustTunnelQUICBind != "" {
			if err := externalvpn.CheckTrustTunnelSharedIngress(ctx, move.TrustTunnelQUICBind); err != nil {
				return err
			}
		}
		return verifyTelemtTrustTunnelTransport(ctx, *move, migrated)
	}
	return verifyTelemtVetroffUDP(ctx, *move)
}

func restoreSharedIngressSidecarSettings(settings string, move *telemtVPNMigrationPlan) (string, error) {
	if move == nil {
		return settings, nil
	}
	if move.VetroffPinH3 {
		var current struct {
			Vetroff struct {
				H3Listen string `json:"h3Listen"`
			} `json:"vetroff"`
		}
		if err := json.Unmarshal([]byte(settings), &current); err != nil || current.Vetroff.H3Listen != move.VetroffH3Bind {
			return "", fmt.Errorf("VetrOFF HTTP/3 bind changed; refusing unsafe rollback")
		}
	}
	settings, err := patchTelemtVetroffH3(settings, *move, true)
	if err != nil {
		return "", err
	}
	return patchTelemtTrustTunnelBind(settings, *move, true)
}
