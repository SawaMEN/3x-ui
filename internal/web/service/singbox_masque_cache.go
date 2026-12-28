package service

import (
	"fmt"
	"maps"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
)

// migrateLegacyWARP mirrors the core: explicit registration profiles without
// an enrolled device become native WARP endpoints.
func migrateLegacyWARP(cfg *singbox.Config) (bool, error) {
	migrate := make([]bool, len(cfg.Outbounds))
	changed := false
	for i, outbound := range cfg.Outbounds {
		if outbound["type"] != "masque" || outbound["device"] != nil || outbound["profile"] == nil {
			continue
		}
		if _, ok := outbound["profile"].(map[string]any); !ok {
			return false, fmt.Errorf("invalid legacy WARP profile for %q", outbound["tag"])
		}
		migrate[i], changed = true, true
	}
	if !changed {
		return false, nil
	}
	seen := map[string]bool{}
	outbounds := make([]map[string]any, 0, len(cfg.Outbounds))
	endpoints := append([]map[string]any(nil), cfg.Endpoints...)
	for _, endpoint := range endpoints {
		if tag, _ := endpoint["tag"].(string); tag != "" {
			if seen[tag] {
				return false, fmt.Errorf("duplicate endpoint tag %q", tag)
			}
			seen[tag] = true
		}
	}
	route := maps.Clone(cfg.Route)
	for i, source := range cfg.Outbounds {
		outbound := maps.Clone(source)
		if outbound == nil {
			return false, fmt.Errorf("invalid outbound at index %d", i)
		}
		tag, _ := outbound["tag"].(string)
		if tag == "" {
			tag = strconv.Itoa(i)
			outbound["tag"] = tag
		}
		if seen[tag] {
			return false, fmt.Errorf("duplicate WARP migration tag %q", tag)
		}
		seen[tag] = true
		if !migrate[i] {
			outbounds = append(outbounds, outbound)
			continue
		}
		version, _ := outbound["vhttp"].(string)
		if version == "" {
			version = "auto"
			if outbound["use_http2"] == true {
				version = "h2"
			}
		}
		masque := map[string]any{"enabled": true, "vhttp": version}
		for _, key := range []string{"tls", "use_ipv6", "udp_keepalive_period", "udp_initial_packet_size", "reconnect_delay", "server_name"} {
			if value, ok := outbound[key]; ok {
				masque[key] = value
				delete(outbound, key)
			}
		}
		delete(outbound, "use_http2")
		delete(outbound, "vhttp")
		delete(outbound, "device")
		outbound["type"], outbound["mode"], outbound["masque"] = "warp", "masque", masque
		endpoints = append(endpoints, outbound)
		if i == 0 && (route["final"] == nil || route["final"] == "") {
			if route == nil {
				route = map[string]any{}
			}
			route["final"] = tag
		}
	}
	cfg.Outbounds, cfg.Endpoints, cfg.Route = outbounds, endpoints, route
	return true, nil
}

// WARP registration must survive core restarts even when saved through JSON/API.
func ensureWARPMASQUECache(cfg *singbox.Config) error {
	if _, err := migrateLegacyWARP(cfg); err != nil {
		return err
	}
	hasWARP, hasLegacy := false, false
	for _, endpoint := range cfg.Endpoints {
		if endpoint["type"] == "warp" {
			hasWARP = true
		}
	}
	for _, outbound := range cfg.Outbounds {
		if outbound["type"] == "masque" {
			hasLegacy = true
		}
	}
	if !hasWARP && !hasLegacy {
		return nil
	}
	experimental := maps.Clone(cfg.Experimental)
	if experimental == nil {
		experimental = map[string]any{}
	}
	var cache map[string]any
	if raw := experimental["cache_file"]; raw != nil {
		var ok bool
		cache, ok = raw.(map[string]any)
		if !ok {
			return fmt.Errorf("WARP MASQUE cache_file must be a JSON object")
		}
		cache = maps.Clone(cache)
	}
	if cache == nil {
		cache = map[string]any{}
	}
	cache["enabled"] = true
	if hasWARP {
		if _, exists := cache["store_warp_config"]; !exists {
			if legacy, ok := cache["store_masque_config"].(bool); ok {
				cache["store_warp_config"] = legacy
			} else {
				cache["store_warp_config"] = true
			}
		}
		if !hasLegacy {
			delete(cache, "store_masque_config")
		}
	}
	if hasLegacy {
		if _, exists := cache["store_masque_config"]; !exists {
			cache["store_masque_config"] = true
		}
	}
	// The core runs in its binary directory; sing-box defaults to cache.db there.
	// Persist WARP device registration beside the managed core configuration
	// without overriding a user-provided path.
	if path, ok := cache["path"]; !ok {
		cache["path"] = filepath.Join(filepath.Dir(singbox.GetConfigPath()), "cache.db")
	} else if value, ok := path.(string); ok && strings.TrimSpace(value) == "" {
		cache["path"] = filepath.Join(filepath.Dir(singbox.GetConfigPath()), "cache.db")
	}
	experimental["cache_file"] = cache
	cfg.Experimental = experimental
	return nil
}
