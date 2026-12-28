package service

import (
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestPrepareMtprotoRouting(t *testing.T) {
	s := &InboundService{}
	for _, tc := range []struct {
		settings string
		want     bool
	}{
		{`{}`, true},
		{`{"routeThroughXray":false,"outboundTag":"old"}`, true},
		{`{"clients":[{"adTag":"0123456789abcdef0123456789abcdef"}]}`, false},
		{`{"webProxy":{"enabled":true}}`, false},
	} {
		ib := &model.Inbound{Protocol: model.MTProto, Settings: tc.settings}
		if err := s.prepareMtprotoRouting(ib, ""); err != nil {
			t.Fatal(err)
		}
		if mtprotoRoutesThroughXray(ib) != tc.want || (parseRouteXrayPort(ib.Settings) > 0) != tc.want {
			t.Fatalf("unexpected bridge for %s: %s", tc.settings, ib.Settings)
		}
	}
}

func TestMtprotoScopedLegacyFallback(t *testing.T) {
	rules := []map[string]any{
		{"inbound": []string{"other"}, "action": "route", "outbound": "direct"},
		{"inbound": []any{"telegram"}, "ip_cidr": []string{"192.0.2.0/24"}, "action": "route", "outbound": "proxy"},
		{"action": "route", "outbound": "direct"},
	}
	if mtprotoScopedRulePosition(rules, "telegram", "inbound") != 2 ||
		mtprotoHasExplicitAssignment(rules, "telegram", "inbound") {
		t.Fatal("specific rule did not retain priority over legacy fallback")
	}
	rules[1] = map[string]any{"inbound": []string{"telegram"}, "action": "route", "outbound": "proxy"}
	if !mtprotoHasExplicitAssignment(rules, "telegram", "inbound") {
		t.Fatal("explicit assignment did not override legacy fallback")
	}
}
