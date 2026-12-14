package olcrtc

import (
	"context"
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

type nativeQuotaSnapshot struct {
	CheckedAt time.Time                 `json:"checkedAt"`
	Source    nativeUsageSource         `json:"source"`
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
			Expired: state.expired, Exhausted: state.exhausted, Eligible: state.active(),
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
