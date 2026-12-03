package antidpi

import (
	"fmt"
	"slices"
	"strings"
)

const MaxCountries = 4

// Country codes are constrained before constructing URLs or cache names.
func NormalizeCountries(values []string) ([]string, error) {
	if len(values) > MaxCountries {
		return nil, fmt.Errorf("select at most %d countries", MaxCountries)
	}
	out := make([]string, 0, len(values))
	for _, code := range values {
		code = strings.ToLower(strings.TrimSpace(code))
		if len(code) != 2 || code[0] < 'a' || code[0] > 'z' || code[1] < 'a' || code[1] > 'z' {
			return nil, fmt.Errorf("invalid two-letter country code")
		}
		out = append(out, code)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func CountrySources(countries []string) []Source {
	var out []Source
	for _, code := range countries {
		if _, err := NormalizeCountries([]string{code}); err != nil || len(code) != 2 || code != strings.ToLower(code) {
			continue
		}
		out = append(out,
			Source{ID: "geo4-" + code, URL: "https://www.ipdeny.com/ipblocks/data/aggregated/" + code + "-aggregated.zone"},
			Source{ID: "geo6-" + code, URL: "https://www.ipdeny.com/ipv6/ipaddresses/aggregated/" + code + "-aggregated.zone"},
		)
	}
	return out
}

func CountrySourceFamily(id string) int {
	if len(id) != 7 || id[4] != '-' || id[5] < 'a' || id[5] > 'z' || id[6] < 'a' || id[6] > 'z' {
		return 0
	}
	switch id[:4] {
	case "geo4":
		return 4
	case "geo6":
		return 6
	}
	return 0
}
