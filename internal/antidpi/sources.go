package antidpi

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
)

const (
	MaxSourceBytes   = 32 << 20
	MaxSourceEntries = 500000
)

type Source struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

func Sources() []Source {
	return []Source{
		{ID: "tspublock", URL: "https://raw.githubusercontent.com/tread-lightly/CyberOK_Skipa_ips/main/lists/skipa_cidr.txt"},
		{ID: "govips", URL: "https://raw.githubusercontent.com/C24Be/AS_Network_List/main/blacklists_iptables/blacklist-v4.ipset"},
	}
}

// ParseSource accepts data, not commands. The GOVIPS format contains an ipset
// header and add statements; never execute those statements.
func ParseSource(id string, reader io.Reader) ([]string, error) {
	family := CountrySourceFamily(id)
	if id != "tspublock" && id != "govips" && family == 0 {
		return nil, fmt.Errorf("unknown source")
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	unique := make(map[string]struct{})
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if id == "govips" {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[0] == "create" && fields[1] == "blacklist-v4" {
				continue
			}
			if len(fields) != 3 || fields[0] != "add" || fields[1] != "blacklist-v4" {
				return nil, fmt.Errorf("unexpected GOVIPS record")
			}
			line = fields[2]
		}
		prefix, err := netip.ParsePrefix(line)
		if err != nil {
			ip, ipErr := netip.ParseAddr(line)
			if ipErr != nil || ip.Zone() != "" {
				return nil, fmt.Errorf("invalid IP/CIDR record")
			}
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		}
		if prefix.Bits() == 0 || prefix.Addr().Is4In6() || ((id == "govips" || family == 4) && !prefix.Addr().Is4()) || (family == 6 && !prefix.Addr().Is6()) {
			return nil, fmt.Errorf("unsafe or unexpected address family")
		}
		unique[prefix.Masked().String()] = struct{}{}
		if len(unique) > MaxSourceEntries {
			return nil, fmt.Errorf("source exceeds entry limit")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(unique) == 0 {
		return nil, fmt.Errorf("empty source")
	}
	entries := make([]string, 0, len(unique))
	for entry := range unique {
		entries = append(entries, entry)
	}
	slices.Sort(entries)
	return entries, nil
}

func SourceHash(entries []string) string {
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n")))
	return hex.EncodeToString(sum[:])
}

// Validate before publishing either address family. Reject disappearance
// of a family that was previously populated, not just total-count changes.
func ValidateSourceChange(previous, next []string) error {
	if len(next) == 0 {
		return fmt.Errorf("empty source")
	}
	count := func(entries []string) [2]int {
		var n [2]int
		for _, entry := range entries {
			if strings.Contains(entry, ":") {
				n[1]++
			} else {
				n[0]++
			}
		}
		return n
	}
	old, current := count(previous), count(next)
	for i, n := range old {
		if n > 0 && (current[i]*2 < n || current[i] > n*5) {
			return fmt.Errorf("unexpected IPv%d source size change", 4+2*i)
		}
	}
	if len(previous) > 0 && (len(next)*2 < len(previous) || len(next) > len(previous)*5) {
		return fmt.Errorf("unexpected total source size change")
	}
	return nil
}
