package olcrtc

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
)

// nativeRoomPlan is a private intermediate representation of a room's
// desired state. The configuration is never returned by a panel HTTP API.
type nativeRoomPlan struct {
	clientID string
	location int
	config   []byte
	quota    Quota
	// Allocated only by interface admission; zero is unlimited.
	wireSpeedMbps int
}

// renderNativeRoom builds the pinned engine's documented configuration
// directly. It does not need the Manager's HTTP API or its source code.
func renderNativeRoom(loc Location, dataDir string) ([]byte, error) {
	if !SimpleLocation(loc) {
		return nil, errors.New("advanced OlcRTC location requires migration support")
	}
	if !filepath.IsAbs(dataDir) {
		return nil, errors.New("OlcRTC data directory must be absolute")
	}
	transport := loc.Transport.Type
	if transport == "" {
		return nil, errors.New("missing OlcRTC transport")
	}
	if err := setTransport(loc.Carrier, &transport); err != nil {
		return nil, err
	}
	room, err := normalizeRoom(loc.Carrier, loc.Endpoint.RoomID)
	if err != nil {
		return nil, err
	}
	if key, err := hex.DecodeString(loc.Endpoint.Key); err != nil || len(key) != 32 {
		return nil, errors.New("invalid OlcRTC room key")
	}
	if err := validateDNS(loc.DNS); err != nil {
		return nil, err
	}
	if err := validateRoomOptions(loc.Carrier, transport, loc.Options); err != nil {
		return nil, err
	}
	// JSON is a subset of YAML. Encoding structured values avoids accidental
	// syntax injection and preserves room references and keys without shell
	// interpolation. The upstream engine uses strict YAML decoding.
	// Omit data: the pinned binary has embedded dictionaries, and this
	// field is a dictionary override rather than a runtime directory.
	cfg := map[string]any{
		"mode":   "srv",
		"auth":   map[string]any{"provider": loc.Carrier},
		"room":   map[string]any{"id": room},
		"crypto": map[string]any{"key": loc.Endpoint.Key},
		"net":    map[string]any{"transport": transport, "dns": loc.DNS},
		"debug":  false,
	}
	if loc.Options.UDP {
		cfg["udp"] = map[string]any{"enabled": true}
	}
	if loc.Options.SessionMinutes > 0 {
		cfg["lifecycle"] = map[string]any{"max_session_duration": strconv.Itoa(loc.Options.SessionMinutes) + "m"}
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// Duplicate room references within a client are ambiguous, including
// aliases that normalize to the same reference. Do not expand one logical
// room into multiple native processes or attribute its usage twice.
func duplicateNativeLocation(locations []Location) bool {
	type identity struct {
		room      string
		transport string
	}
	seen := make(map[identity]bool, len(locations))
	for _, loc := range locations {
		room, err := normalizeRoom(loc.Carrier, loc.Endpoint.RoomID)
		if err != nil {
			// Invalid references are handled by the configuration validator.
			room = loc.Endpoint.RoomID
		}
		key := identity{room: room, transport: loc.Transport.Type}
		if seen[key] {
			return true
		}
		seen[key] = true
	}
	return false
}

// planNativeRooms validates all saved clients before a future cutover. It
// retains quota metadata in each plan; execution must not be enabled until
// the panel's native quota enforcement and supervision are implemented.
func planNativeRooms(doc *roomDocument, root string) ([]nativeRoomPlan, error) {
	if doc == nil {
		return nil, errors.New("missing OlcRTC room document")
	}
	if !filepath.IsAbs(root) {
		return nil, errors.New("OlcRTC runtime root must be absolute")
	}
	var plans []nativeRoomPlan
	seen := make(map[string]bool)
	for _, client := range doc.config.Clients {
		if !idPattern.MatchString(client.ID) || seen[client.ID] {
			return nil, errors.New("invalid or duplicate OlcRTC client ID")
		}
		seen[client.ID] = true
		if duplicateNativeLocation(client.Locations) {
			return nil, errors.New("duplicate OlcRTC room reference within a client")
		}
		for i, loc := range client.Locations {
			dataDir := filepath.Join(root, client.ID, strconv.Itoa(i))
			config, err := renderNativeRoom(loc, dataDir)
			if err != nil {
				// Do not return secret-bearing input or raw configuration.
				return nil, fmt.Errorf("OlcRTC client %q location %d: %w", client.ID, i+1, err)
			}
			plans = append(plans, nativeRoomPlan{clientID: client.ID, location: i, config: config, quota: client.Quota})
		}
	}
	return plans, nil
}
