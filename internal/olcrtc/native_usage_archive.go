package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
)

const (
	nativeUsageArchiveField      = "_3xui_usage_archived_checkpoints"
	maxNativeArchivedCheckpoints = 4096
)

// Only deleted client identities may be archived. Keep every original
// checkpoint, and forbid reuse of its client ID in the configuration.
func (d *roomDocument) archivedNativeCheckpoints() ([]nativeUsageCheckpoint, error) {
	if d == nil {
		return nil, errors.New("missing OlcRTC accounting document")
	}
	raw, exists := d.fields[nativeUsageArchiveField]
	if !exists {
		return nil, nil
	}
	var archive []nativeUsageCheckpoint
	if err := json.Unmarshal(raw, &archive); err != nil || archive == nil || len(archive) > maxNativeArchivedCheckpoints {
		return nil, errors.New("invalid OlcRTC usage archive")
	}
	_, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	type identity struct {
		id         string
		location   int
		generation string
	}
	seen := make(map[identity]bool, len(archive))
	archivedIDs := make(map[string]bool)
	for _, cp := range archive {
		key := identity{cp.ClientID, cp.Location, cp.Generation}
		_, configured := indices[cp.ClientID]
		if configured || seen[key] || cp.Location < 0 ||
			!idPattern.MatchString(cp.ClientID) || !idPattern.MatchString(cp.Generation) {
			return nil, errors.New("invalid archived OlcRTC checkpoint identity")
		}
		seen[key] = true
		archivedIDs[cp.ClientID] = true
	}
	var active []nativeUsageCheckpoint
	if raw := d.fields[nativeUsageField]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &active); err != nil {
			return nil, errors.New("invalid OlcRTC usage checkpoints")
		}
	}
	for _, cp := range active {
		if archivedIDs[cp.ClientID] {
			return nil, errors.New("OlcRTC usage history overlaps archive")
		}
	}
	return archive, nil
}

// archiveDeletedClientCheckpoints moves complete deleted-client histories
// into the archive in one locked publication, without changing counters.
// The caller must establish that deleted clients have no remaining owned
// processes. This storage-only operation is not wired to production.
func (s *nativeAccountingStore) archiveDeletedClientCheckpoints(ctx context.Context) (*roomDocument, error) {
	return s.mutate(ctx, prepareNativeUsageArchive)
}

// Prepare an immutable archive candidate independently of publication.
// This permits recovery checks without replaying the transaction.
func prepareNativeUsageArchive(current *roomDocument) (*roomDocument, error) {
	source, err := current.nativeAccountingSource()
	if err != nil {
		return nil, err
	}
	if source == "" {
		return current, nil
	}
	if _, err := current.accountNativeUsageFrom(source, nil); err != nil {
		return nil, err
	}
	archive, err := current.archivedNativeCheckpoints()
	if err != nil {
		return nil, err
	}
	_, indices, err := current.clientRows()
	if err != nil {
		return nil, err
	}
	var checkpoints []nativeUsageCheckpoint
	if raw := current.fields[nativeUsageField]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &checkpoints); err != nil {
			return nil, err
		}
	}
	active := make([]nativeUsageCheckpoint, 0, len(checkpoints))
	before := len(archive)
	for _, cp := range checkpoints {
		if _, configured := indices[cp.ClientID]; configured {
			active = append(active, cp)
		} else {
			archive = append(archive, cp)
		}
	}
	if len(archive) == before {
		return current, nil
	}
	if len(archive) > maxNativeArchivedCheckpoints {
		return nil, errors.New("OlcRTC usage archive capacity exceeded")
	}
	fields := maps.Clone(current.fields)
	fields[nativeUsageField], err = json.Marshal(active)
	if err != nil {
		return nil, err
	}
	fields[nativeUsageArchiveField], err = json.Marshal(archive)
	if err != nil {
		return nil, err
	}
	// Older ledgers may have inferred the source from live checkpoints.
	fields[nativeUsageSourceField], err = json.Marshal(source)
	if err != nil {
		return nil, err
	}
	encoded, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return nil, err
	}
	next, err := parseRoomDocument(encoded)
	if err != nil {
		return nil, err
	}
	if _, err := next.accountNativeUsageFrom(source, nil); err != nil {
		return nil, err
	}
	return next, nil
}
