package service

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

// Credentials needed for authenticated probes live only in memory.
type sharedIngressMigrationProbe struct {
	sni     string
	leaf    []byte
	reality map[string]any
	shadow  *telemtShadowTLSProbe
}

func newSharedIngressMigrationProbe(ctx context.Context, row *model.Inbound, route SharedIngressRoute, coreType string) (sharedIngressMigrationProbe, error) {
	out := sharedIngressMigrationProbe{sni: route.SNI}
	move := telemtVPNMigrationPlan{
		ID: row.Id, Protocol: string(row.Protocol), Security: route.Security, SNI: route.SNI,
	}
	host := telemtRealityOriginalProbeHost(row.Listen)
	switch {
	case route.Security == "reality":
		profile, err := buildTelemtRealityMigrationProbe(row, move)
		if err != nil {
			return out, err
		}
		out.reality = profile
	case row.Protocol == model.ShadowTLS:
		profile, err := buildTelemtShadowTLSMigrationProbe(row, move)
		if err != nil {
			return out, err
		}
		out.shadow = &profile
	default:
		leaf, err := sharedIngressLocalLeaf(ctx, net.JoinHostPort(host, strconv.Itoa(row.Port)), route.SNI, nil)
		if err != nil {
			return out, err
		}
		out.leaf = leaf
	}
	return out, out.verify(ctx, host, row.Port, coreType)
}

func (p sharedIngressMigrationProbe) verify(ctx context.Context, host string, port int, coreType string) error {
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() || port < 1 || port > 65535 {
		return fmt.Errorf("shared ingress probe requires a loopback endpoint")
	}
	switch {
	case p.reality != nil:
		return verifyTelemtRealityMigration(ctx, p.reality, host, port, coreType)
	case p.shadow != nil:
		return verifyTelemtShadowTLSMigration(ctx, *p.shadow, host, port, coreType)
	case len(p.leaf) != 0:
		_, err := sharedIngressLocalLeaf(ctx, net.JoinHostPort(host, strconv.Itoa(port)), p.sni, p.leaf)
		return err
	default:
		return fmt.Errorf("shared ingress probe has no verified identity")
	}
}
