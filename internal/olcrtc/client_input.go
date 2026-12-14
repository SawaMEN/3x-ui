package olcrtc

import (
	"errors"
	"strings"
)

// mergeClientEdit prepares an edit without accessing the Manager API or the
// filesystem. Both backends must retain the saved identity, usage and fields
// that the simple editor does not submit.
func mergeClientEdit(clients []Client, id string, input ClientInput) (ClientInput, error) {
	if !idPattern.MatchString(id) {
		return input, errors.New("invalid client ID")
	}
	found := false
	for _, existing := range clients {
		if existing.ID != id {
			continue
		}
		found = true
		if len(existing.Locations) != 1 {
			return input, errors.New("editing multiple-location clients is not supported in the simple editor")
		}
		location := existing.Locations[0]
		if !SimpleLocation(location) {
			return input, errors.New("advanced proxy, transport or link settings cannot be edited in the simple editor")
		}
		// Preserve usage accounting when adjusting speed, traffic and expiry
		// limits, and retain settings which this simple editor doesn't expose.
		input.Refresh = existing.Refresh
		quota := existing.Quota
		if input.Quota != nil {
			quota = *input.Quota
			quota.UsedBytes = existing.Quota.UsedBytes
			quota.UsedGB = existing.Quota.UsedGB
		}
		input.Quota = &quota
		if input.ClientID == "" {
			input.ClientID = id
		}
		if input.ClientID != id {
			return input, errors.New("changing client IDs is not supported")
		}
		if strings.TrimSpace(input.Carrier) == "" {
			input.Carrier = location.Carrier
		}
		if input.Carrier == location.Carrier {
			if strings.TrimSpace(input.RoomID) == "" {
				input.RoomID = location.Endpoint.RoomID
			}
			if strings.TrimSpace(input.Transport) == "" {
				input.Transport = location.Transport.Type
			}
		}
		if input.Key == "" {
			input.Key = location.Endpoint.Key
		}
		if strings.TrimSpace(input.DNS) == "" {
			input.DNS = location.DNS
		}
		if strings.TrimSpace(input.Name) == "" {
			input.Name = location.Name
		}
		if input.Options == nil {
			input.Options = &location.Options
		}
		break
	}
	if !found {
		return input, errors.New("client not found")
	}
	return input, nil
}

func ensureClientID(input *ClientInput) error {
	input.ClientID = strings.TrimSpace(input.ClientID)
	if input.ClientID == "" {
		suffix, err := randomHex(8)
		if err != nil {
			return err
		}
		input.ClientID = "user-" + suffix
	}
	return nil
}

// normalizeClientInput applies shared validation and defaults without making
// assumptions about which backend owns the room.
func normalizeClientInput(input *ClientInput, defaults Defaults) error {
	if err := normalize(input, defaults); err != nil {
		return err
	}
	if input.Options == nil {
		options := defaults.Options
		options.UDP = options.UDP && supportsUDP(input.Carrier, input.Transport)
		input.Options = &options
	}
	return nil
}
