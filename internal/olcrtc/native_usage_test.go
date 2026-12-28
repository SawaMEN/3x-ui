package olcrtc

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func TestNativeUsageCheckpointReplayAndRestart(t *testing.T) {
	doc := testNativeRoomDocument(t)
	sample := nativeUsageSample{ClientID: "alice", Location: 0, Generation: "run-1", Bytes: 100}
	updated, err := doc.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil || updated.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatalf("first sample not counted: %v", err)
	}
	// Simulate restoring the document after a restart.
	reloaded, err := parseRoomDocument(updated.source)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := reloaded.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil || replayed.config.Clients[0].Quota.UsedBytes != 223 {
		t.Fatalf("replayed sample changed usage: %v", err)
	}
	sample.Bytes = 150
	next, err := replayed.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil || next.config.Clients[0].Quota.UsedBytes != 273 {
		t.Fatalf("counter delta lost: %v", err)
	}
	sample.Generation = "run-2"
	sample.Bytes = 20
	final, err := next.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil || final.config.Clients[0].Quota.UsedBytes != 293 {
		t.Fatalf("new generation not counted: %v", err)
	}
	if !bytes.Contains(final.source, []byte(`"future"`)) || doc.config.Clients[0].Quota.UsedBytes != 123 {
		t.Fatal("accounting lost original or unknown fields")
	}
}

func TestNativeUsageRejectsInvalidBatchWithoutMutation(t *testing.T) {
	doc := testNativeRoomDocument(t)
	sample := nativeUsageSample{ClientID: "alice", Generation: "run-1", Bytes: 100}
	first, err := doc.accountNativeUsage([]nativeUsageSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	sample.Bytes = 99
	for _, invalid := range []nativeUsageSample{
		sample,
		{ClientID: "alice", Location: 99, Generation: "run-2", Bytes: 10},
		{ClientID: "missing", Generation: "run-2", Bytes: 10},
		{ClientID: "alice", Generation: "", Bytes: 10},
	} {
		if _, err := first.accountNativeUsage([]nativeUsageSample{
			{ClientID: "alice", Generation: "run-3", Bytes: 50}, invalid,
		}); err == nil {
			t.Fatal("invalid batch accepted")
		}
		if first.config.Clients[0].Quota.UsedBytes != 223 {
			t.Fatal("failed batch changed original usage")
		}
	}
}

func TestNativeMigrationPreflightBlocksUnsupportedLimits(t *testing.T) {
	doc := testNativeRoomDocument(t)
	report, err := inspectNativeMigration(doc, time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
	if err != nil || report.clients != 1 || report.locations != 1 || report.limited != 1 ||
		report.inactive != 1 || report.ready() {
		t.Fatalf("incorrect migration preflight: %+v, %v", report, err)
	}
	doc.config.Clients[0].Quota = Quota{}
	report, err = inspectNativeMigration(doc, time.Now())
	if err != nil || !report.ready() {
		t.Fatalf("unlimited simple client rejected: %+v, %v", report, err)
	}
	doc.config.Clients[0].Locations[0].Transport.Payload = map[string]string{"custom": "setting"}
	report, err = inspectNativeMigration(doc, time.Now())
	if err != nil || report.advanced != 1 || report.ready() {
		t.Fatalf("advanced location not blocked: %+v, %v", report, err)
	}
}

func TestNativeUsageRejectsInconsistentCheckpointTotals(t *testing.T) {
	initial := testNativeRoomDocument(t)
	for _, checkpoints := range [][]nativeUsageCheckpoint{
		{{ClientID: "alice", Generation: "run-1", Bytes: 124}},
		{
			{ClientID: "alice", Generation: "run-1", Bytes: 100},
			{ClientID: "alice", Generation: "run-2", Bytes: 24},
		},
		{
			{ClientID: "alice", Generation: "run-1", Bytes: ^uint64(0)},
			{ClientID: "alice", Generation: "run-2", Bytes: 1},
		},
	} {
		raw, err := json.Marshal(checkpoints)
		if err != nil {
			t.Fatal(err)
		}
		fields := make(map[string]json.RawMessage)
		for key, value := range initial.fields {
			fields[key] = value
		}
		fields[nativeUsageField] = raw
		encoded, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := parseRoomDocument(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := doc.accountNativeUsage(nil); err == nil {
			t.Fatal("inconsistent checkpoint totals accepted")
		}
		if _, err := summarizeNativeQuotas(doc, time.Now()); err == nil {
			t.Fatal("inconsistent ledger accepted for quota reporting")
		}
		if !bytes.Equal(doc.source, encoded) {
			t.Fatal("validation modified the original document")
		}
	}
	// Valid native contributions coexist with the original legacy usage.
	doc, err := initial.accountNativeUsage([]nativeUsageSample{
		{ClientID: "alice", Generation: "run-1", Bytes: 100},
		{ClientID: "alice", Generation: "run-2", Bytes: 200},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.accountNativeUsage(nil); err != nil {
		t.Fatal(err)
	}
	deleted, err := doc.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deleted.accountNativeUsage(nil); err != nil {
		t.Fatal("valid retained history for deleted client rejected")
	}
}

func TestNativeUsageBatchMatchesSequentialAccounting(t *testing.T) {
	doc := testNativeRoomDocument(t)
	bob := doc.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{UsedGB: 1}
	doc, err := doc.createNativeClient(bob)
	if err != nil {
		t.Fatal(err)
	}
	samples := []nativeUsageSample{
		{ClientID: "alice", Generation: "run-1", Bytes: 100},
		{ClientID: "bob", Generation: "run-2", Bytes: 20},
		{ClientID: "alice", Generation: "run-1", Bytes: 150},
		{ClientID: "alice", Generation: "run-3", Bytes: 0},
	}
	batch, err := doc.accountNativeUsage(samples)
	if err != nil {
		t.Fatal(err)
	}
	sequential := doc
	for _, sample := range samples {
		sequential, err = sequential.accountNativeUsage([]nativeUsageSample{sample})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(batch.source, sequential.source) ||
		batch.config.Clients[0].Quota.UsedBytes != 273 ||
		batch.config.Clients[1].Quota.UsedBytes != nativeBytesPerGiB+20 {
		t.Fatal("batch accounting differs from sequential accounting")
	}
	if doc.config.Clients[0].Quota.UsedBytes != 123 || doc.config.Clients[1].Quota.UsedBytes != 0 {
		t.Fatal("batch changed the original document")
	}
	if _, err := doc.accountNativeUsage(append(samples, nativeUsageSample{
		ClientID: "bob", Generation: "overflow", Bytes: ^uint64(0),
	})); err == nil {
		t.Fatal("overflowing batch accepted")
	}
	if doc.config.Clients[0].Quota.UsedBytes != 123 || doc.config.Clients[1].Quota.UsedBytes != 0 {
		t.Fatal("failed batch changed original usage")
	}
}
