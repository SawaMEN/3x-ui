package olcrtc

import (
	"strings"
	"testing"
	"time"
)

func TestRoomDocumentRejectsAmbiguousKeys(t *testing.T) {
	for _, raw := range []string{
		`{"clients":[],"clients":[]}`,
		`{"clients":[],"Clients":[]}`,
		`{"clients":[{"client-id":"alice","quota":{"used_bytes":1,"used_bytes":2}}]}`,
		`{"clients":[],"unknown":{"Value":1,"value":2}}`,
		`{"clients":[]} {}`,
		`{"clients":[],"nested":` + strings.Repeat("[", 70) + "0" + strings.Repeat("]", 70) + "}",
	} {
		if _, err := parseRoomDocument([]byte(raw)); err == nil {
			t.Fatal("ambiguous migration document accepted")
		}
	}
}

func TestMigrationPreflightRequiresExplicitClientList(t *testing.T) {
	for _, raw := range []string{
		`{}`,
		`{"clients":null}`,
		`{"clients":[],"locations":[{}]}`,
		`{"clients":[],"locations":{}}`,
	} {
		doc, err := parseRoomDocument([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := inspectNativeMigration(doc, time.Now()); err == nil {
			t.Fatal("ambiguous legacy layout accepted by preflight")
		}
	}
	doc, err := parseRoomDocument([]byte(`{"clients":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	report, err := inspectNativeMigration(doc, time.Now())
	if err != nil || !report.ready() || report.clients != 0 {
		t.Fatalf("explicit empty client list was rejected: %+v, %v", report, err)
	}
}
