package service

import (
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
)

func TestAntiDPISharedIngressDraftReservation(t *testing.T) {
	setupConflictDB(t)
	db := database.GetDB()
	if err := saveSettingIn(db, sharedIngressDraftKey, `{"groups":[{"port":2053,"inboundIds":[1]}]}`); err != nil {
		t.Fatal(err)
	}
	draft, err := GetSharedIngressDraft()
	if err != nil || len(draft.Groups) != 1 || *draft.Groups[0].Port != 2053 {
		t.Fatalf("draft: %+v (%v)", draft, err)
	}
	for _, tc := range []struct {
		spans []listenerSpan
		want  bool
	}{
		{[]listenerSpan{{2053, 2053, transportTCP}}, true},
		{[]listenerSpan{{2052, 2054, transportTCP}}, true},
		{[]listenerSpan{{2053, 2053, transportUDP}}, false},
		{[]listenerSpan{{443, 443, transportTCP}}, false},
	} {
		got, err := sharedIngressReservedPort(db, tc.spans)
		if err != nil || (got != nil) != tc.want {
			t.Fatalf("reservation: %+v (%v)", got, err)
		}
	}
	if _, err := SaveSharedIngressDraft(SharedIngressDraft{Groups: []SharedIngressRequest{}}); err != nil {
		t.Fatal(err)
	}
	got, err := sharedIngressReservedPort(db, []listenerSpan{{2053, 2053, transportTCP}})
	if err != nil || got != nil {
		t.Fatalf("reservation was not released: %+v (%v)", got, err)
	}
}
