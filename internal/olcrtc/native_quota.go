package olcrtc

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const nativeBytesPerGiB uint64 = 1 << 30

type nativeQuotaState struct {
	usedBytes  uint64
	limitBytes uint64
	expired    bool
	exhausted  bool
	disabled   bool
}

func (s nativeQuotaState) active() bool {
	return !s.expired && !s.exhausted && !s.disabled
}

func nativeGiBToBytes(n int) (uint64, error) {
	if n < 0 || uint64(n) > ^uint64(0)/nativeBytesPerGiB {
		return 0, errors.New("OlcRTC quota is outside the supported range")
	}
	return uint64(n) * nativeBytesPerGiB, nil
}

// Interpret the legacy stored units without rounding away recorded bytes.
// Date-only expiry is inclusive through the specified UTC calendar day.
// This is a data-level evaluation, not yet live traffic enforcement.
func evaluateNativeQuota(q Quota, now time.Time) (nativeQuotaState, error) {
	var state nativeQuotaState
	if q.SpeedMbps < 0 {
		return state, errors.New("invalid OlcRTC speed quota")
	}
	legacyUsed, err := nativeGiBToBytes(q.UsedGB)
	if err != nil {
		return state, err
	}
	state.usedBytes = q.UsedBytes
	if state.usedBytes == 0 {
		state.usedBytes = legacyUsed
	}
	state.limitBytes, err = nativeGiBToBytes(q.TrafficGB)
	if err != nil {
		return state, err
	}
	state.exhausted = state.limitBytes > 0 && state.usedBytes >= state.limitBytes
	if date := strings.TrimSpace(q.ExpiresAt); date != "" {
		day, err := time.Parse("2006-01-02", date)
		if err != nil {
			return state, errors.New("invalid OlcRTC expiration date")
		}
		state.expired = !now.Before(day.AddDate(0, 0, 1))
	}
	return state, nil
}

// A future collector can pass a verified, non-overlapping byte delta here.
// Return a new document rather than writing to the legacy file. Replaying a
// delta is not safe; the collector must commit its checkpoint transactionally.
func (d *roomDocument) addNativeUsage(id string, delta uint64) (*roomDocument, error) {
	rows, indices, err := d.clientRows()
	if err != nil {
		return nil, err
	}
	i, ok := indices[id]
	if !ok {
		return nil, errors.New("OlcRTC client not found")
	}
	if err := addNativeUsageToRow(rows[i], delta); err != nil {
		return nil, err
	}
	return d.withRows(rows)
}

// Update a locally decoded row. Callers must not publish the document until
// the entire accounting transaction has passed validation.
func addNativeUsageToRow(row nativeClientRow, delta uint64) error {
	var q Quota
	if raw := row["quota"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &q); err != nil {
			return err
		}
	}
	state, err := evaluateNativeQuota(q, time.Time{})
	if err != nil {
		return err
	}
	if delta > ^uint64(0)-state.usedBytes {
		return errors.New("OlcRTC traffic counter overflow")
	}
	used := state.usedBytes + delta
	wholeGiB := used / nativeBytesPerGiB
	if wholeGiB > uint64(^uint(0)>>1) {
		return errors.New("OlcRTC legacy traffic counter overflow")
	}
	row["quota"], err = mergeKnownFields(row["quota"], map[string]any{
		"used_bytes": used,
		"used_gb":    int(wholeGiB),
	})
	return err
}
