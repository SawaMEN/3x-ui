package olcrtc

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testNativeRoomDocument(t *testing.T) *roomDocument {
	t.Helper()
	raw := `{"version":4,"port":8080,"future":{"keep":true},"clients":[{"client-id":"alice","refresh":"24","quota":{"traffic_gb":4,"used_bytes":123,"expires_at":"2027-01-01"},"extra":"preserve","locations":[{"name":"Main","endpoint":{"room_id":"https://meet.example.org/room","key":"` + strings.Repeat("ab", 32) + `"},"carrier":"jitsi","transport":{"type":"vp8channel"},"dns":"1.1.1.1:53","options":{"udp":true,"sessionMinutes":5}}]}]}`
	doc, err := parseRoomDocument([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestNativeRoomMigrationSnapshotPreservesAllFields(t *testing.T) {
	doc := testNativeRoomDocument(t)
	path := filepath.Join(t.TempDir(), "migration.json")
	if err := doc.snapshotTo(path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, doc.source) {
		t.Fatalf("migration snapshot differs: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatal("migration file permissions are not private")
	}
	if err := doc.snapshotTo(path); err == nil {
		t.Fatal("migration overwrote an existing snapshot")
	}
	if err := doc.verifySnapshot(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"clients":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := doc.verifySnapshot(path); err == nil {
		t.Fatal("modified migration snapshot accepted")
	}
}

func TestNativeRoomPlansPreserveRoomOptionsAndQuota(t *testing.T) {
	doc := testNativeRoomDocument(t)
	plans, err := planNativeRooms(doc, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || plans[0].clientID != "alice" || plans[0].quota.UsedBytes != 123 || plans[0].quota.TrafficGB != 4 {
		t.Fatal("native plan lost identity or quota accounting")
	}
	var cfg struct {
		Mode      string
		Data      string
		Room      struct{ ID string }
		Crypto    struct{ Key string }
		UDP       struct{ Enabled bool }
		Lifecycle struct {
			MaxSessionDuration string `json:"max_session_duration"`
		}
	}
	if err := json.Unmarshal(plans[0].config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Data != "" {
		t.Fatal("native plan unexpectedly overrides embedded dictionaries")
	}
	if cfg.Mode != "srv" || cfg.Room.ID != "https://meet.example.org/room" || cfg.Crypto.Key != strings.Repeat("ab", 32) || !cfg.UDP.Enabled || cfg.Lifecycle.MaxSessionDuration != "5m" {
		t.Fatal("native plan lost engine configuration")
	}
}

func TestNativeRoomPlanningRejectsUnsupportedAndDuplicateClients(t *testing.T) {
	doc := testNativeRoomDocument(t)
	doc.config.Clients[0].Locations[0].Transport.Payload = map[string]string{"custom": "setting"}
	if _, err := planNativeRooms(doc, t.TempDir()); err == nil {
		t.Fatal("advanced room silently accepted")
	}
	doc = testNativeRoomDocument(t)
	doc.config.Clients = append(doc.config.Clients, doc.config.Clients[0])
	if _, err := planNativeRooms(doc, t.TempDir()); err == nil {
		t.Fatal("duplicate client silently accepted")
	}
}

func TestRoomDocumentRejectsInvalidInput(t *testing.T) {
	for _, raw := range []string{"null", "[]", "{", strings.Repeat(" ", maxRoomDocumentBytes+1)} {
		if _, err := parseRoomDocument([]byte(raw)); err == nil {
			t.Fatal("invalid migration configuration accepted")
		}
	}
}

func TestNativeMigrationRejectsDuplicateRoomAliases(t *testing.T) {
	doc := testNativeRoomDocument(t)
	client := &doc.config.Clients[0]
	client.Quota = Quota{}
	alias := client.Locations[0]
	alias.Endpoint.RoomID += "/?tracking=test"
	client.Locations = append(client.Locations, alias)
	report, err := inspectNativeMigration(doc, time.Now())
	if err != nil || report.invalid != 1 || report.locations != 2 || report.ready() {
		t.Fatalf("duplicate normalized reference accepted: %+v, %v", report, err)
	}
	if _, err := planNativeRooms(doc, t.TempDir()); err == nil {
		t.Fatal("duplicate room accepted by process planner")
	}
	client.Locations[1].Endpoint.RoomID = "https://meet.example.org/another-room"
	report, err = inspectNativeMigration(doc, time.Now())
	if err != nil || !report.ready() {
		t.Fatalf("distinct room references rejected: %+v, %v", report, err)
	}
	plans, err := planNativeRooms(doc, t.TempDir())
	if err != nil || len(plans) != 2 {
		t.Fatal("distinct room references were not retained")
	}
}

func TestLegacyMigrationAssessmentRejectsNativeAccountingMetadata(t *testing.T) {
	now := time.Now()
	plain, err := parseRoomDocument([]byte(`{"clients":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if report, err := inspectLegacyMigration(plain, now); err != nil || !report.ready() {
		t.Fatalf("valid empty legacy document rejected: %+v, %v", report, err)
	}
	for _, field := range []string{nativeUsageField, nativeUsageSourceField} {
		t.Run(field, func(t *testing.T) {
			doc, err := parseRoomDocument([]byte(`{"clients":[],"` + field + `":null}`))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := inspectLegacyMigration(doc, now); err == nil {
				t.Fatal("native accounting metadata accepted as legacy configuration")
			}
		})
	}
}

func TestNativeMigrationQuotaBreakdownCountsOverlappingLimits(t *testing.T) {
	doc := testNativeRoomDocument(t)
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	doc.config.Clients[0].Quota.SpeedMbps = 10
	bob := doc.config.Clients[0]
	bob.ID = "bob"
	bob.Quota = Quota{SpeedMbps: 5}
	doc.config.Clients = append(doc.config.Clients, bob)
	report, err := inspectNativeMigration(doc, now)
	if err != nil {
		t.Fatal(err)
	}
	if report.clients != 2 || report.limited != 2 || report.speed != 2 ||
		report.traffic != 1 || report.expiry != 1 || report.ready() {
		t.Fatalf("incorrect quota breakdown: %+v", report)
	}
}

func TestMigrationCheckReturnsSanitizedReasonCodes(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		reason string
	}{
		{raw: `{}`, reason: "legacyLayout"},
		{raw: `{"clients":null}`, reason: "legacyLayout"},
		{raw: `{"clients":[],"locations":[{}]}`, reason: "legacyLayout"},
		{raw: `{"clients":[],"_3xui_usage_archived_checkpoints":null}`, reason: "nativeMetadata"},
		{raw: `{"clients":[{"client-id":"duplicate"},{"client-id":"duplicate"}]}`, reason: "invalidConfiguration"},
		{raw: `{"clients":[]}`},
	} {
		doc, err := parseRoomDocument([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		check := migrationCheckForDocument(doc, time.Now())
		if check.Reason != tc.reason || check.Available != (tc.reason == "") ||
			check.ConfigCompatible != (tc.reason == "") {
			t.Fatalf("unexpected migration check: %+v", check)
		}
	}
}
