package olcrtc

import "testing"

func TestMergeClientEditPreservesSavedFields(t *testing.T) {
	existing := testNativeRoomDocument(t).config.Clients[0]
	requestQuota := Quota{SpeedMbps: 10, UsedBytes: 999, UsedGB: 999}
	input, err := mergeClientEdit([]Client{existing}, existing.ID, ClientInput{Quota: &requestQuota})
	if err != nil {
		t.Fatal(err)
	}
	loc := existing.Locations[0]
	if input.ClientID != existing.ID || input.Refresh != existing.Refresh ||
		input.Carrier != loc.Carrier || input.Transport != loc.Transport.Type ||
		input.RoomID != loc.Endpoint.RoomID || input.Key != loc.Endpoint.Key ||
		input.DNS != loc.DNS || input.Name != loc.Name ||
		input.Options == nil || *input.Options != loc.Options {
		t.Fatal("client edit lost stored settings")
	}
	if input.Quota == nil || input.Quota.SpeedMbps != 10 ||
		input.Quota.UsedBytes != existing.Quota.UsedBytes || input.Quota.UsedGB != existing.Quota.UsedGB {
		t.Fatal("client edit did not retain accounting")
	}
	if requestQuota.UsedBytes != 999 || requestQuota.UsedGB != 999 {
		t.Fatal("client edit modified caller-owned quota")
	}
}

func TestMergeClientEditRejectsUnsupportedChanges(t *testing.T) {
	existing := testNativeRoomDocument(t).config.Clients[0]
	if _, err := mergeClientEdit([]Client{existing}, "missing", ClientInput{}); err == nil {
		t.Fatal("missing client accepted")
	}
	if _, err := mergeClientEdit([]Client{existing}, existing.ID, ClientInput{ClientID: "different"}); err == nil {
		t.Fatal("identity change accepted")
	}
	existing.Locations = append(existing.Locations, existing.Locations[0])
	if _, err := mergeClientEdit([]Client{existing}, existing.ID, ClientInput{}); err == nil {
		t.Fatal("multi-location client accepted")
	}
}
