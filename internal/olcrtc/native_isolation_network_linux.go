//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

var nativeIsolationGeneration = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Names are generated exclusively by the driver. Recovery reconstructs
// names from a private record rather than accepting arbitrary kernel names.
func nativeIsolationNames(generation string) (host, peer, table string) {
	return "o3h" + generation[:12], "o3p" + generation[:12], "olc3_" + generation
}

type nativeIsolationRecord struct {
	Generation string `json:"generation"`
	Subnet     string `json:"subnet"`
	Egress     string `json:"egress"`
}

func (r nativeIsolationRecord) valid() bool {
	if !nativeIsolationGeneration.MatchString(r.Generation) || !nativeInterfaceName.MatchString(r.Egress) || r.Egress == "lo" {
		return false
	}
	p, err := netip.ParsePrefix(r.Subnet)
	return err == nil && p.Addr().Is4() && p.Bits() == 30 && p == p.Masked() && p.Addr().IsPrivate()
}

func (r nativeIsolationRecord) addresses() (gateway, room netip.Addr) {
	p, _ := netip.ParsePrefix(r.Subnet)
	return p.Addr().Next(), p.Addr().Next().Next()
}

// Allocate a non-overlapping /30 across RFC1918 ranges. Inspect non-default
// routes in ALL IPv4 routing tables, not only routes in the main table.
// A default route is not an allocation of the entire address space.
func nativeIsolationSubnet(generation string, occupied []netip.Prefix) (netip.Prefix, error) {
	if !nativeIsolationGeneration.MatchString(generation) {
		return netip.Prefix{}, errors.New("invalid OlcRTC isolation generation")
	}
	seed := sha256.Sum256([]byte(generation))
	pools := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16")}
	for i, pool := range pools {
		base := pool.Addr().As4()
		start := binary.BigEndian.Uint32(base[:])
		count := uint32(1) << uint(30-pool.Bits())
		offset := binary.BigEndian.Uint32(seed[i*4:i*4+4]) % count
		for step := uint32(0); step < min(count, 256); step++ {
			var ip [4]byte
			binary.BigEndian.PutUint32(ip[:], start+4*((offset+step)%count))
			candidate := netip.PrefixFrom(netip.AddrFrom4(ip), 30)
			conflict := false
			for _, p := range occupied {
				if p.IsValid() && p.Bits() != 0 && p.Overlaps(candidate) {
					conflict = true
					break
				}
			}
			if !conflict {
				return candidate, nil
			}
		}
	}
	return netip.Prefix{}, errors.New("no non-overlapping OlcRTC private subnet found")
}

func nativeIsolationRoutePlan(host *netlink.Handle, generation string) (nativeIsolationRecord, error) {
	var result nativeIsolationRecord
	routes, err := host.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE)
	if err != nil {
		return result, errors.New("cannot inspect host IPv4 routing tables")
	}
	var occupied []netip.Prefix
	var best *netlink.Route
	ambiguous := false
	for _, r := range routes {
		if r.Dst != nil {
			p, err := netip.ParsePrefix(r.Dst.String())
			if err != nil || !p.Addr().Is4() {
				return result, errors.New("invalid host IPv4 route")
			}
			if p.Bits() != 0 {
				occupied = append(occupied, p.Masked())
				continue
			}
		}
		if r.Table != unix.RT_TABLE_MAIN || (r.Type != unix.RTN_UNICAST && r.Type != 0) {
			continue
		}
		if best == nil || r.Priority < best.Priority {
			copy := r
			best = &copy
			ambiguous = false
		} else if r.Priority == best.Priority {
			ambiguous = true
		}
	}
	if best == nil || ambiguous || len(best.MultiPath) != 0 || best.LinkIndex <= 0 {
		return result, errors.New("native OlcRTC requires an unambiguous IPv4 default route")
	}
	link, err := host.LinkByIndex(best.LinkIndex)
	if err != nil || link.Attrs().Flags&net.FlagUp == 0 {
		return result, errors.New("native OlcRTC default route interface unavailable")
	}
	p, err := nativeIsolationSubnet(generation, occupied)
	if err != nil {
		return result, err
	}
	result = nativeIsolationRecord{Generation: generation, Subnet: p.String(), Egress: link.Attrs().Name}
	if !result.valid() {
		return nativeIsolationRecord{}, errors.New("invalid OlcRTC isolation route plan")
	}
	return result, nil
}

// One atomic nftables transaction installs a dedicated table. Its drop
// rules isolate room interfaces from the host and from each other; accept
// rules do not override a later host firewall drop. NAT is scoped to the
// allocated /32 and selected default egress. IPv6 is blocked by the inet
// forward/input hooks (only IPv4 rules can accept), as well as being disabled
// inside the namespace before either veth is enabled.
func nativeIsolationFirewallScript(r nativeIsolationRecord) (string, error) {
	if !r.valid() {
		return "", errors.New("invalid OlcRTC isolation firewall record")
	}
	host, _, table := nativeIsolationNames(r.Generation)
	_, room := r.addresses()
	if host == r.Egress {
		return "", errors.New("OlcRTC egress overlaps room interface")
	}
	return fmt.Sprintf(`create table inet %s
add chain inet %[1]s host_input { type filter hook input priority -10; policy accept; }
add rule inet %[1]s host_input iifname "%[4]s" drop comment "%[2]s%[3]s"
add chain inet %[1]s transit { type filter hook forward priority -10; policy accept; }
add rule inet %[1]s transit iifname "%[4]s" oifname "%[5]s" ip saddr %[6]s ct state { new, established, related } accept comment "%[2]s%[3]s"
add rule inet %[1]s transit iifname "%[4]s" drop comment "%[2]s%[3]s"
add rule inet %[1]s transit oifname "%[4]s" iifname "%[5]s" ip daddr %[6]s ct state { established, related } accept comment "%[2]s%[3]s"
add rule inet %[1]s transit oifname "%[4]s" drop comment "%[2]s%[3]s"
add chain inet %[1]s egress_nat { type nat hook postrouting priority srcnat; policy accept; }
add rule inet %[1]s egress_nat oifname "%[5]s" ip saddr %[6]s masquerade comment "%[2]s%[3]s"
`, table, nativeInterfaceAliasPrefix, r.Generation, host, r.Egress, room.String()), nil
}

type nativeNFTCommand func(context.Context, string, ...string) ([]byte, error)

func nativeNFT(ctx context.Context, input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", args...)
	cmd.Stdin = strings.NewReader(input)
	return cmd.Output()
}

type nativeIsolationFirewall struct {
	record      nativeIsolationRecord
	command     nativeNFTCommand
	fingerprint [32]byte
	installed   bool
}

// Parse generation comments on every rule as ownership tokens. A successful
// listing of the full table is required. Never delete an arbitrary name.
func nativeFirewallIdentity(body []byte, table, generation string) ([32]byte, error) {
	var zero [32]byte
	if len(body) > 128<<10 {
		return zero, errors.New("OlcRTC firewall listing too large")
	}
	var result struct {
		Objects []json.RawMessage `json:"nftables"`
	}
	if json.Unmarshal(body, &result) != nil || len(result.Objects) == 0 {
		return zero, errors.New("invalid OlcRTC firewall listing")
	}
	var normalized []json.RawMessage
	found, ruleCount := 0, 0
	chains := make(map[string]bool)
	for _, obj := range result.Objects {
		var item map[string]json.RawMessage
		if json.Unmarshal(obj, &item) != nil || len(item) != 1 {
			return zero, errors.New("invalid OlcRTC firewall object")
		}
		if item["metainfo"] != nil {
			continue
		}
		if raw := item["table"]; raw != nil {
			var t struct {
				Family string `json:"family"`
				Name   string `json:"name"`
			}
			if json.Unmarshal(raw, &t) != nil || t.Family != "inet" || t.Name != table {
				return zero, errors.New("OlcRTC firewall table is not owned by this generation")
			}
			found++
		} else if raw := item["chain"]; raw != nil {
			var chain struct {
				Family string `json:"family"`
				Table  string `json:"table"`
				Name   string `json:"name"`
			}
			if json.Unmarshal(raw, &chain) != nil || chain.Family != "inet" || chain.Table != table || chains[chain.Name] ||
				(chain.Name != "host_input" && chain.Name != "transit" && chain.Name != "egress_nat") {
				return zero, errors.New("unexpected OlcRTC firewall chain")
			}
			chains[chain.Name] = true
		} else if raw := item["rule"]; raw != nil {
			var rule struct {
				Family  string `json:"family"`
				Table   string `json:"table"`
				Chain   string `json:"chain"`
				Comment string `json:"comment"`
			}
			if json.Unmarshal(raw, &rule) != nil || rule.Family != "inet" || rule.Table != table || !chains[rule.Chain] || rule.Comment != nativeInterfaceAliasPrefix+generation {
				return zero, errors.New("OlcRTC firewall rule is not owned by this generation")
			}
			ruleCount++
		} else {
			return zero, errors.New("unexpected OlcRTC firewall object")
		}
		// Compact JSON; no counters are installed by this driver, so the
		// canonical listing is stable while rules remain unchanged.
		var compact bytes.Buffer
		if json.Compact(&compact, obj) != nil {
			return zero, errors.New("invalid OlcRTC firewall object")
		}
		normalized = append(normalized, append([]byte(nil), compact.Bytes()...))
	}
	if found != 1 || len(chains) != 3 || ruleCount != 6 {
		return zero, errors.New("OlcRTC firewall table identity missing or ambiguous")
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return zero, err
	}
	return sha256.Sum256(data), nil
}

func (f *nativeIsolationFirewall) inspect(ctx context.Context) ([32]byte, error) {
	var zero [32]byte
	if !f.record.valid() || f.command == nil {
		return zero, errors.New("invalid OlcRTC firewall")
	}
	_, _, table := nativeIsolationNames(f.record.Generation)
	body, err := f.command(ctx, "", "-j", "list", "table", "inet", table)
	if err != nil {
		return zero, errors.New("OlcRTC firewall table unavailable")
	}
	return nativeFirewallIdentity(body, table, f.record.Generation)
}

func (f *nativeIsolationFirewall) install(ctx context.Context) error {
	script, err := nativeIsolationFirewallScript(f.record)
	if err != nil {
		return err
	}
	if _, err = f.command(ctx, script, "-f", "-"); err != nil {
		return errors.New("native OlcRTC firewall transaction failed")
	}
	f.fingerprint, err = f.inspect(ctx)
	f.installed = err == nil
	return err
}

func (f *nativeIsolationFirewall) verified() bool {
	current, err := f.inspect(context.Background())
	return f.installed && err == nil && current == f.fingerprint
}

func (f *nativeIsolationFirewall) exists(ctx context.Context) (bool, error) {
	if !f.record.valid() || f.command == nil {
		return false, errors.New("invalid OlcRTC firewall")
	}
	_, _, table := nativeIsolationNames(f.record.Generation)
	body, err := f.command(ctx, "", "-j", "list", "tables")
	if err != nil || len(body) > 1<<20 {
		return false, errors.New("cannot enumerate OlcRTC firewall tables")
	}
	var result struct {
		Objects []struct {
			Table *struct {
				Family string `json:"family"`
				Name   string `json:"name"`
			} `json:"table"`
		} `json:"nftables"`
	}
	if json.Unmarshal(body, &result) != nil || result.Objects == nil {
		return false, errors.New("invalid OlcRTC firewall tables listing")
	}
	for _, obj := range result.Objects {
		if obj.Table != nil && obj.Table.Family == "inet" && obj.Table.Name == table {
			return true, nil
		}
	}
	return false, nil
}

func (f *nativeIsolationFirewall) remove(ctx context.Context) error {
	exists, err := f.exists(ctx)
	if err != nil || !exists {
		return err
	}
	if _, err = f.inspect(ctx); err != nil {
		return err
	}
	_, _, table := nativeIsolationNames(f.record.Generation)
	if _, err = f.command(ctx, "", "delete", "table", "inet", table); err != nil {
		return errors.New("native OlcRTC firewall cleanup failed")
	}
	exists, err = f.exists(ctx)
	if err != nil || exists {
		return errors.New("native OlcRTC firewall cleanup could not be verified")
	}
	f.installed = false
	return nil
}
