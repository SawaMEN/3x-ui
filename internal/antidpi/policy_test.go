package antidpi

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizePolicy(t *testing.T) {
	p, err := NormalizePolicy(Policy{
		Allow: []string{"192.0.2.7/24", "192.0.2.0/24", "2001:db8::1"},
		Deny:  []string{"198.51.100.1"},
		Ports: []int{8443, 443, 443},
	})
	if err != nil || !reflect.DeepEqual(p.Allow, []string{"192.0.2.0/24", "2001:db8::1/128"}) ||
		!reflect.DeepEqual(p.Deny, []string{"198.51.100.1/32"}) || !reflect.DeepEqual(p.Ports, []int{443, 8443}) {
		t.Fatalf("unexpected normalized policy: %+v, %v", p, err)
	}
	for _, bad := range []Policy{{Allow: []string{"0.0.0.0/0"}}, {Deny: []string{"::/0"}}, {Deny: []string{"192.0.2.1; drop"}}, {Ports: []int{65536}}} {
		if _, err := NormalizePolicy(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if got := RestrictPorts([]int{443, 8443}, []int{22, 443}); !reflect.DeepEqual(got, []int{443}) {
		t.Fatalf("unexpected scoped ports: %v", got)
	}
}

func TestNFTPolicyExceptions(t *testing.T) {
	plan := NFTPlan{Mode: "filter", Ports: []int{443}, Networks: []string{"192.0.2.0/24", "2001:db8::/32"}, Allow: []string{"192.0.2.1", "2001:db8::1"}}
	script, hash, err := NFTScript(plan, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"set allow4", "set allow6", "ip saddr @networks4 ip saddr != @allow4", "ip6 saddr @networks6 ip6 saddr != @allow6"} {
		if !strings.Contains(script, part) {
			t.Fatalf("missing %q", part)
		}
	}
	plan.Allow = nil
	_, without, err := NFTScript(plan, false)
	if err != nil || without == hash {
		t.Fatal("exceptions must change generation hash")
	}
}
