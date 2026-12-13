package olcrtc

import (
	"bytes"
	"testing"
	"time"
)

func TestNativeQuotaLegacyUnitsAndInclusiveExpiry(t *testing.T) {
	q := Quota{TrafficGB: 2, UsedGB: 1, ExpiresAt: "2027-01-01"}
	end := time.Date(2027, 1, 1, 23, 59, 59, 999999999, time.UTC)
	state, err := evaluateNativeQuota(q, end)
	if err != nil || !state.active() || state.usedBytes != nativeBytesPerGiB {
		t.Fatalf("unexpected legacy quota state: %+v, %v", state, err)
	}
	state, err = evaluateNativeQuota(q, end.Add(time.Nanosecond))
	if err != nil || !state.expired || state.active() {
		t.Fatal("expiration boundary was ignored")
	}
	q.UsedBytes = 2 * nativeBytesPerGiB
	state, err = evaluateNativeQuota(q, end)
	if err != nil || !state.exhausted || state.active() {
		t.Fatal("exact traffic boundary was ignored")
	}
	q.UsedBytes = nativeBytesPerGiB + 42
	state, err = evaluateNativeQuota(q, end)
	if err != nil || state.usedBytes != nativeBytesPerGiB+42 || state.exhausted {
		t.Fatal("precise byte counter was replaced by legacy GiB")
	}
}

func TestNativeQuotaRejectsInvalidMetadata(t *testing.T) {
	for _, q := range []Quota{
		{TrafficGB: -1}, {SpeedMbps: -1}, {UsedGB: -1}, {ExpiresAt: "invalid"},
	} {
		if _, err := evaluateNativeQuota(q, time.Now()); err == nil {
			t.Fatal("invalid quota accepted")
		}
	}
}

func TestNativeUsagePreservesLimitsAndOtherFields(t *testing.T) {
	doc, err := parseRoomDocument([]byte(`{"clients":[{"client-id":"alice","quota":{"traffic_gb":3,"used_gb":1,"future":true}},{"client-id":"bob","quota":{"used_bytes":7}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	updated, err := doc.addNativeUsage("alice", nativeBytesPerGiB+23)
	if err != nil {
		t.Fatal(err)
	}
	q := updated.config.Clients[0].Quota
	if q.UsedBytes != 2*nativeBytesPerGiB+23 || q.UsedGB != 2 || q.TrafficGB != 3 {
		t.Fatal("usage update lost quota or precision")
	}
	if updated.config.Clients[1].Quota.UsedBytes != 7 || doc.config.Clients[0].Quota.UsedBytes != 0 ||
		!bytes.Contains(updated.source, []byte(`"future"`)) {
		t.Fatal("usage update changed unrelated or original data")
	}
	if _, err := updated.addNativeUsage("alice", ^uint64(0)); err == nil {
		t.Fatal("overflow accepted")
	}
	if _, err := updated.addNativeUsage("missing", 1); err == nil {
		t.Fatal("unknown client accepted")
	}
}
