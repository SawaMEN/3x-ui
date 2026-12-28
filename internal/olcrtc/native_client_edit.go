package olcrtc

import (
	"encoding/json"
	"errors"
	"maps"
)

// The following operations create new immutable configuration documents. The
// active legacy Manager file is never edited by them. A future native runtime
// can validate and activate the candidate as one maintenance transaction.
type nativeClientRow map[string]json.RawMessage

func (d *roomDocument) clientRows() ([]nativeClientRow, map[string]int, error) {
	if d == nil {
		return nil, nil, errors.New("missing OlcRTC room document")
	}
	var rows []nativeClientRow
	if raw := d.fields["clients"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, nil, err
		}
	}
	indices := make(map[string]int, len(rows))
	for i, row := range rows {
		var id string
		if err := json.Unmarshal(row["client-id"], &id); err != nil || !idPattern.MatchString(id) {
			return nil, nil, errors.New("invalid OlcRTC client ID")
		}
		if _, exists := indices[id]; exists {
			return nil, nil, errors.New("duplicate OlcRTC client ID")
		}
		indices[id] = i
	}
	return rows, indices, nil
}

func (d *roomDocument) withRows(rows []nativeClientRow) (*roomDocument, error) {
	if rows == nil {
		rows = []nativeClientRow{}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	fields := maps.Clone(d.fields)
	fields["clients"] = raw
	result, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return nil, err
	}
	return parseRoomDocument(result)
}

// mergeKnownFields preserves unrecognized JSON keys for forward compatibility.
func mergeKnownFields(old json.RawMessage, value any) (json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(old) != 0 && string(old) != "null" {
		if err := json.Unmarshal(old, &fields); err != nil {
			return nil, err
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var updates map[string]json.RawMessage
	if err := json.Unmarshal(data, &updates); err != nil {
		return nil, err
	}
	maps.Copy(fields, updates)
	return json.Marshal(fields)
}

func (d *roomDocument) createNativeClient(client Client) (*roomDocument, error) {
	if !idPattern.MatchString(client.ID) || len(client.Locations) == 0 {
		return nil, errors.New("invalid OlcRTC client or empty room list")
	}
	rows, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	if _, exists := indices[client.ID]; exists {
		return nil, errors.New("OlcRTC client already exists")
	}
	archive, err := d.archivedNativeCheckpoints()
	if err != nil {
		return nil, err
	}
	for _, checkpoint := range archive {
		if checkpoint.ClientID == client.ID {
			return nil, errors.New("OlcRTC client ID has archived usage history")
		}
	}
	data, err := json.Marshal(client)
	if err != nil {
		return nil, err
	}
	var row nativeClientRow
	if err := json.Unmarshal(data, &row); err != nil {
		return nil, err
	}
	return d.withRows(append(rows, row))
}

// updateNativeClient accepts an already validated simple-editor candidate.
// It never changes client identity, refresh data or recorded traffic usage.
func (d *roomDocument) updateNativeClient(id string, loc Location, quota *Quota) (*roomDocument, error) {
	rows, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	i, ok := indices[id]
	if !ok {
		return nil, errors.New("OlcRTC client not found")
	}
	var current Client
	data, err := json.Marshal(rows[i])
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &current); err != nil {
		return nil, err
	}
	if len(current.Locations) != 1 || !SimpleLocation(current.Locations[0]) || !SimpleLocation(loc) {
		return nil, errors.New("advanced OlcRTC client requires a compatible editor")
	}
	var locations []json.RawMessage
	if err := json.Unmarshal(rows[i]["locations"], &locations); err != nil || len(locations) != 1 {
		return nil, errors.New("invalid OlcRTC location")
	}
	// Preserve legacy fields not visible in the simple editor.
	var oldLocation map[string]json.RawMessage
	if err := json.Unmarshal(locations[0], &oldLocation); err != nil {
		return nil, err
	}
	endpoint, err := mergeKnownFields(oldLocation["endpoint"], loc.Endpoint)
	if err != nil {
		return nil, err
	}
	transport, err := mergeKnownFields(oldLocation["transport"], loc.Transport)
	if err != nil {
		return nil, err
	}
	options, err := mergeKnownFields(oldLocation["options"], map[string]any{
		"udp": loc.Options.UDP, "sessionMinutes": loc.Options.SessionMinutes,
	})
	if err != nil {
		return nil, err
	}
	merged, err := mergeKnownFields(locations[0], map[string]any{
		"name": loc.Name, "carrier": loc.Carrier, "dns": loc.DNS,
		"endpoint": endpoint, "transport": transport, "options": options,
	})
	if err != nil {
		return nil, err
	}
	rows[i]["locations"], err = json.Marshal([]json.RawMessage{merged})
	if err != nil {
		return nil, err
	}
	if quota != nil {
		// Explicit zeros disable limits; usage is taken from stored state,
		// never from a replacement supplied by the editor.
		rows[i]["quota"], err = mergeKnownFields(rows[i]["quota"], map[string]any{
			"speed_mbps": quota.SpeedMbps, "traffic_gb": quota.TrafficGB,
			"expires_at": quota.ExpiresAt, "used_bytes": current.Quota.UsedBytes,
			"used_gb": current.Quota.UsedGB,
		})
		if err != nil {
			return nil, err
		}
	}
	return d.withRows(rows)
}

func (d *roomDocument) deleteNativeClient(id string) (*roomDocument, error) {
	rows, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	i, ok := indices[id]
	if !ok {
		return nil, errors.New("OlcRTC client not found")
	}
	return d.withRows(append(rows[:i], rows[i+1:]...))
}

func (d *roomDocument) rotateNativeClientKey(id string) (*roomDocument, error) {
	rows, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	i, ok := indices[id]
	if !ok {
		return nil, errors.New("OlcRTC client not found")
	}
	var locations []map[string]json.RawMessage
	if err := json.Unmarshal(rows[i]["locations"], &locations); err != nil || len(locations) == 0 {
		return nil, errors.New("invalid OlcRTC location list")
	}
	key, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	for _, location := range locations {
		if location == nil || len(location["endpoint"]) == 0 {
			return nil, errors.New("invalid OlcRTC endpoint")
		}
		location["endpoint"], err = mergeKnownFields(location["endpoint"], map[string]string{"key": key})
		if err != nil {
			return nil, err
		}
	}
	rows[i]["locations"], err = json.Marshal(locations)
	if err != nil {
		return nil, err
	}
	return d.withRows(rows)
}

func (d *roomDocument) setNativeClientEnabled(id string, enabled bool) (*roomDocument, error) {
	rows, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	i, ok := indices[id]
	if !ok {
		return nil, errors.New("OlcRTC client not found")
	}
	rows[i]["panel_disabled"] = json.RawMessage("true")
	if enabled {
		delete(rows[i], "panel_disabled")
	}
	return d.withRows(rows)
}
