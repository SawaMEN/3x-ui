package olcrtc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"
)

// nativeClientQuotaStatus describes persisted quota data, not live service
// enforcement. RemainingBytes is nil for an unlimited traffic quota.
type nativeClientQuotaStatus struct {
	ClientID       string  `json:"clientId"`
	UsedBytes      uint64  `json:"usedBytes"`
	LimitBytes     uint64  `json:"limitBytes"`
	RemainingBytes *uint64 `json:"remainingBytes"`
	SpeedMbps      int     `json:"speedMbps"`
	ExpiresAt      string  `json:"expiresAt"`
	Expired        bool    `json:"expired"`
	Exhausted      bool    `json:"exhausted"`
	Eligible       bool    `json:"eligible"`
}

// Capacity is a diagnostic only. Retiring checkpoints without verified
// process retirement could cause old cumulative counters to be counted twice.
type nativeCheckpointCapacity struct {
	Used                    int `json:"used"`
	Limit                   int `json:"limit"`
	Remaining               int `json:"remaining"`
	ConfiguredClientRecords int `json:"configuredClientRecords"`
	DeletedClientRecords    int `json:"deletedClientRecords"`
	ArchivedRecords         int `json:"archivedRecords"`
	ArchiveLimit            int `json:"archiveLimit"`
}

type nativeQuotaSnapshot struct {
	CheckedAt time.Time                 `json:"checkedAt"`
	Source    nativeUsageSource         `json:"source"`
	Capacity  nativeCheckpointCapacity  `json:"checkpointCapacity"`
	Clients   []nativeClientQuotaStatus `json:"clients"`
}

// summarizeNativeQuotas evaluates every client using the same clock instant.
// No room secrets, endpoint addresses or measurement identities are exposed.
func summarizeNativeQuotas(doc *roomDocument, now time.Time) (nativeQuotaSnapshot, error) {
	var result nativeQuotaSnapshot
	if doc == nil {
		return result, errors.New("missing OlcRTC quota document")
	}
	current, err := parseRoomDocument(doc.source)
	if err != nil {
		return result, err
	}
	report, err := inspectNativeMigration(current, now)
	if err != nil || report.invalid != 0 {
		return result, errors.New("invalid OlcRTC quota document")
	}
	source, err := current.nativeAccountingSource()
	if err != nil {
		return result, err
	}
	if source != "" {
		if _, err := current.accountNativeUsageFrom(source, nil); err != nil {
			return result, err
		}
	}
	var checkpoints []nativeUsageCheckpoint
	if raw := current.fields[nativeUsageField]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &checkpoints); err != nil {
			return result, errors.New("invalid OlcRTC usage checkpoints")
		}
	}
	archive, err := current.archivedNativeCheckpoints()
	if err != nil {
		return result, err
	}
	result.Capacity = nativeCheckpointCapacity{
		Used: len(checkpoints), Limit: maxNativeUsageCheckpoints,
		Remaining:       maxNativeUsageCheckpoints - len(checkpoints),
		ArchivedRecords: len(archive), ArchiveLimit: maxNativeArchivedCheckpoints,
	}
	// Historical records remain necessary for replay protection, even
	// when their client no longer exists. These counts do not authorize
	// deleting a checkpoint or reusing a deleted client ID.
	configured := make(map[string]bool, len(current.config.Clients))
	for _, client := range current.config.Clients {
		configured[client.ID] = true
	}
	for _, checkpoint := range checkpoints {
		if configured[checkpoint.ClientID] {
			result.Capacity.ConfiguredClientRecords++
		} else {
			result.Capacity.DeletedClientRecords++
		}
	}
	result.CheckedAt = now.UTC()
	result.Source = source
	result.Clients = make([]nativeClientQuotaStatus, 0, len(current.config.Clients))
	for _, client := range current.config.Clients {
		q := client.Quota
		state, err := evaluateNativeQuota(q, now)
		if err != nil {
			return nativeQuotaSnapshot{}, err
		}
		row := nativeClientQuotaStatus{
			ClientID: client.ID, UsedBytes: state.usedBytes, LimitBytes: state.limitBytes,
			SpeedMbps: q.SpeedMbps, ExpiresAt: q.ExpiresAt,
			Expired: state.expired, Exhausted: state.exhausted, Eligible: state.active() && !client.Disabled,
		}
		if state.limitBytes != 0 {
			var remaining uint64
			if state.usedBytes < state.limitBytes {
				remaining = state.limitBytes - state.usedBytes
			}
			row.RemainingBytes = &remaining
		}
		result.Clients = append(result.Clients, row)
	}
	return result, nil
}

// quotaSnapshot reads one consistent stored generation without changing
// counters or starting/stopping processes. Production limits remain under
// the legacy Manager until native enforcement is implemented.
func (s *nativeAccountingStore) quotaSnapshot(ctx context.Context, now time.Time) (nativeQuotaSnapshot, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nativeQuotaSnapshot{}, err
	}
	defer unlock()
	doc, err := s.read()
	if err != nil {
		return nativeQuotaSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return nativeQuotaSnapshot{}, err
	}
	return summarizeNativeQuotas(doc, now)
}

// nativeClientRuntimeQuotaStatus combines stored eligibility with owned
// process state. Ready describes supervisor startup, not peer connectivity.
type nativeClientRuntimeQuotaStatus struct {
	nativeClientQuotaStatus
	ConfiguredRooms int `json:"configuredRooms"`
	RunningRooms    int `json:"runningRooms"`
	ReadyRooms      int `json:"readyRooms"`
	// MismatchedRooms counts running rooms whose saved settings cannot be
	// rendered or differ from the configuration owned by the supervisor.
	MismatchedRooms int `json:"mismatchedRooms"`
}

type nativeRuntimeQuotaSnapshot struct {
	CheckedAt            time.Time                        `json:"checkedAt"`
	Source               nativeUsageSource                `json:"source"`
	Capacity             nativeCheckpointCapacity         `json:"checkpointCapacity"`
	EnforcementAvailable bool                             `json:"enforcementAvailable"`
	PublicationUncertain bool                             `json:"publicationUncertain"`
	Closed               bool                             `json:"closed"`
	UnexpectedRooms      int                              `json:"unexpectedRooms"`
	InactiveRunning      int                              `json:"inactiveRunning"`
	Clients              []nativeClientRuntimeQuotaStatus `json:"clients"`
}

// runtimeQuotaSnapshot correlates one stored configuration with the owned
// process registry. The supervisor-to-store lock order matches observation.
// It does not collect new counters, authorize a cutover, or enforce quotas.
func (s *nativeConfigurationService) runtimeQuotaSnapshot(ctx context.Context, now time.Time) (nativeRuntimeQuotaSnapshot, error) {
	var result nativeRuntimeQuotaSnapshot
	if s == nil || s.store == nil || s.supervisor == nil {
		return result, errors.New("native OlcRTC quota status is unavailable")
	}
	supervisor := s.supervisor
	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()
	unlock, err := s.store.lock(ctx)
	if err != nil {
		return result, err
	}
	defer unlock()
	doc, err := s.store.read()
	if err != nil {
		return result, err
	}
	quotas, err := summarizeNativeQuotas(doc, now)
	if err != nil {
		return result, err
	}
	result.CheckedAt = quotas.CheckedAt
	result.Source = quotas.Source
	result.Capacity = quotas.Capacity
	result.PublicationUncertain = supervisor.publicationUncertain
	result.Closed = supervisor.closed
	// This is deliberately false until all native enforcement is verified.
	result.EnforcementAvailable = false
	result.Clients = make([]nativeClientRuntimeQuotaStatus, 0, len(quotas.Clients))
	indices := make(map[string]int, len(quotas.Clients))
	for i, quota := range quotas.Clients {
		indices[quota.ClientID] = i
		result.Clients = append(result.Clients, nativeClientRuntimeQuotaStatus{
			nativeClientQuotaStatus: quota,
			ConfiguredRooms:         len(doc.config.Clients[i].Locations),
		})
	}
	for key, room := range supervisor.rooms {
		if err := ctx.Err(); err != nil {
			return nativeRuntimeQuotaSnapshot{}, err
		}
		i, exists := indices[key.clientID]
		if !exists || key.location < 0 || key.location >= result.Clients[i].ConfiguredRooms {
			result.UnexpectedRooms++
			continue
		}
		if room != nil && room.process != nil && room.process.Running() {
			result.Clients[i].RunningRooms++
			if room.ready {
				result.Clients[i].ReadyRooms++
			}
			loc := doc.config.Clients[i].Locations[key.location]
			expected, err := renderNativeRoom(loc, s.root)
			if err != nil || !bytes.Equal(room.plan.config, expected) {
				result.Clients[i].MismatchedRooms++
			}
		}
	}
	for _, client := range result.Clients {
		if !client.Eligible && client.RunningRooms > 0 {
			result.InactiveRunning++
		}
	}
	if err := ctx.Err(); err != nil {
		return nativeRuntimeQuotaSnapshot{}, err
	}
	return result, nil
}
