package olcrtc

import (
	"encoding/json"
	"errors"
	"maps"
	"time"
)

const (
	nativeUsageField          = "_3xui_usage_checkpoints"
	nativeUsageSourceField    = "_3xui_usage_source"
	maxNativeUsageCheckpoints = 4096
)

type nativeUsageSource string

const (
	nativeUsageEngine    nativeUsageSource = "engine-payload"
	nativeUsageInterface nativeUsageSource = "interface-wire"
)

// Each counter belongs to one explicitly identified measurement generation.
// The caller must supply verified cumulative bytes from zero for that
// generation, rather than a host-wide or unrelated interface counter.
type nativeUsageSample struct {
	ClientID   string
	Location   int
	Generation string
	Bytes      uint64
}

type nativeUsageCheckpoint struct {
	ClientID   string `json:"clientId"`
	Location   int    `json:"location"`
	Generation string `json:"generation"`
	Bytes      uint64 `json:"bytes"`
}

// Account the usage and checkpoint in the same immutable document. Saving
// only one of these values would double-charge or lose traffic after a crash.
// This function performs no I/O and does not access the legacy Manager.
func (d *roomDocument) accountNativeUsage(samples []nativeUsageSample) (*roomDocument, error) {
	return d.accountNativeUsageFrom(nativeUsageEngine, samples)
}

// Payload counters and interface counters measure different quantities. Do
// not add both to one ledger or silently reinterpret historical checkpoints.
func (d *roomDocument) accountNativeUsageFrom(source nativeUsageSource, samples []nativeUsageSample) (*roomDocument, error) {
	if d == nil {
		return nil, errors.New("missing OlcRTC room document")
	}
	if len(samples) > maxNativeUsageCheckpoints {
		return nil, errors.New("too many OlcRTC usage samples")
	}
	rows, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	var checkpoints []nativeUsageCheckpoint
	if raw := d.fields[nativeUsageField]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &checkpoints); err != nil {
			return nil, errors.New("invalid OlcRTC usage checkpoints")
		}
	}
	if len(checkpoints) > maxNativeUsageCheckpoints {
		return nil, errors.New("OlcRTC usage checkpoint capacity exceeded")
	}
	if source != nativeUsageEngine && source != nativeUsageInterface {
		return nil, errors.New("unknown OlcRTC accounting source")
	}
	previousSource, err := d.nativeAccountingSource()
	if err != nil {
		return nil, err
	}
	if previousSource != "" && previousSource != source {
		return nil, errors.New("OlcRTC accounting source cannot change without a verified migration")
	}
	type checkpointKey struct {
		id         string
		location   int
		generation string
	}
	index := make(map[checkpointKey]int, len(checkpoints))
	totals := make(map[string]uint64)
	for i, cp := range checkpoints {
		key := checkpointKey{cp.ClientID, cp.Location, cp.Generation}
		if !idPattern.MatchString(cp.ClientID) || !idPattern.MatchString(cp.Generation) || cp.Location < 0 {
			return nil, errors.New("invalid OlcRTC usage checkpoint identity")
		}
		if _, exists := index[key]; exists {
			return nil, errors.New("duplicate OlcRTC usage checkpoint")
		}
		index[key] = i
		if cp.Bytes > ^uint64(0)-totals[cp.ClientID] {
			return nil, errors.New("OlcRTC usage checkpoint total overflow")
		}
		totals[cp.ClientID] += cp.Bytes
	}
	// Checkpoints are cumulative contributions already included in the
	// saved usage. Legacy usage may make the total larger, but never
	// smaller. Deleted identities retain their history without a quota row.
	for id, total := range totals {
		i, exists := indices[id]
		if !exists {
			continue
		}
		state, err := evaluateNativeQuota(d.config.Clients[i].Quota, time.Time{})
		if err != nil {
			return nil, err
		}
		if total > state.usedBytes {
			return nil, errors.New("OlcRTC usage checkpoints exceed recorded client usage")
		}
	}
	changed := false
	for _, sample := range samples {
		clientIndex, exists := indices[sample.ClientID]
		if !exists || sample.Location < 0 || sample.Location >= len(d.config.Clients[clientIndex].Locations) ||
			!idPattern.MatchString(sample.Generation) {
			return nil, errors.New("unknown OlcRTC usage sample identity")
		}
		key := checkpointKey{sample.ClientID, sample.Location, sample.Generation}
		i, exists := index[key]
		var previous uint64
		if exists {
			previous = checkpoints[i].Bytes
			if sample.Bytes < previous {
				return nil, errors.New("OlcRTC usage counter regressed within a generation")
			}
		} else {
			if len(checkpoints) >= maxNativeUsageCheckpoints {
				return nil, errors.New("OlcRTC usage checkpoint capacity exceeded")
			}
			i = len(checkpoints)
			index[key] = i
			checkpoints = append(checkpoints, nativeUsageCheckpoint{
				ClientID: sample.ClientID, Location: sample.Location, Generation: sample.Generation,
			})
		}
		if delta := sample.Bytes - previous; delta != 0 {
			if err := addNativeUsageToRow(rows[clientIndex], delta); err != nil {
				return nil, err
			}
			changed = true
		}
		checkpoints[i].Bytes = sample.Bytes
	}
	raw, err := json.Marshal(checkpoints)
	if err != nil {
		return nil, err
	}
	fields := maps.Clone(d.fields)
	if changed {
		clients, err := json.Marshal(rows)
		if err != nil {
			return nil, err
		}
		fields["clients"] = clients
	}
	fields[nativeUsageField] = raw
	sourceJSON, err := json.Marshal(source)
	if err != nil {
		return nil, err
	}
	fields[nativeUsageSourceField] = sourceJSON
	encoded, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return nil, err
	}
	return parseRoomDocument(encoded)
}

// nativeAccountingSource identifies the ledger's unit without modifying it.
// Documents with older native checkpoints implicitly contain payload bytes.
func (d *roomDocument) nativeAccountingSource() (nativeUsageSource, error) {
	if d == nil {
		return "", errors.New("missing OlcRTC accounting document")
	}
	if _, exists := d.fields[nativeUsageArchiveField]; exists {
		if _, err := d.archivedNativeCheckpoints(); err != nil {
			return "", err
		}
		if _, exists := d.fields[nativeUsageSourceField]; !exists {
			return "", errors.New("OlcRTC usage archive has no accounting source")
		}
	}
	if raw, exists := d.fields[nativeUsageSourceField]; exists {
		var source nativeUsageSource
		if err := json.Unmarshal(raw, &source); err != nil ||
			(source != nativeUsageEngine && source != nativeUsageInterface) {
			return "", errors.New("invalid OlcRTC accounting source")
		}
		return source, nil
	}
	if raw := d.fields[nativeUsageField]; len(raw) != 0 {
		var checkpoints []nativeUsageCheckpoint
		if err := json.Unmarshal(raw, &checkpoints); err != nil {
			return "", errors.New("invalid OlcRTC usage checkpoints")
		}
		if len(checkpoints) != 0 {
			return nativeUsageEngine, nil
		}
	}
	return "", nil
}
