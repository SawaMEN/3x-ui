package service

import (
	"reflect"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestAntiDPIDomesticPolicyLegacy(t *testing.T) {
	for _, raw := range []string{"true", "false", ""} {
		policy, err := decodeDomesticBlockPolicy(raw)
		if err != nil || policy.Enabled != (raw == "true") || len(policy.ExcludedInboundIDs) != 0 {
			t.Fatalf("legacy policy %q: %+v (%v)", raw, policy, err)
		}
	}
	policy, err := decodeDomesticBlockPolicy(`{"enabled":true,"excludedInboundIds":[9,2,9]}`)
	if err != nil || !policy.Enabled || !reflect.DeepEqual(policy.ExcludedInboundIDs, []int{2, 9}) {
		t.Fatalf("normalization: %+v (%v)", policy, err)
	}
	for _, raw := range []string{"null", "[]", "no", "{}", `{"enabled":true,"excludedInboundIds":[0]}`, `{"enabled":false,"excludedInboundIds":[-1]}`} {
		if _, err := decodeDomesticBlockPolicy(raw); err == nil {
			t.Fatalf("invalid policy accepted: %s", raw)
		}
	}
}

func TestAntiDPIDomesticPolicyInboundExclusions(t *testing.T) {
	inbounds := []*model.Inbound{
		{Id: 1, Enable: true, Tag: "renamed", Protocol: model.VLESS},
		{Id: 2, Enable: true, Tag: "other", Protocol: model.VLESS},
		{Id: 3, Enable: true, Tag: PanelEgressInboundTag, Protocol: model.VLESS},
	}
	policy := DomesticBlockPolicy{Enabled: true, ExcludedInboundIDs: []int{1}}
	if got := domesticPolicyInbounds(inbounds, policy); !reflect.DeepEqual(got, map[string]bool{"other": true}) {
		t.Fatalf("exclusions changed scope incorrectly: %v", got)
	}
	policy.ExcludedInboundIDs = []int{1, 2}
	if got := domesticPolicyInbounds(inbounds, policy); len(got) != 0 {
		t.Fatalf("all excluded scope is not empty: %v", got)
	}
}
