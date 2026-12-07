package antidpi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestApplyDomesticXrayScoped(t *testing.T) {
	routing := []byte(`{"domainStrategy":"AsIs","rules":[{"type":"field","outboundTag":"direct","network":"tcp"}]}`)
	outbounds := []byte(`[{"protocol":"freedom","tag":"direct"}]`)
	route, outs, err := ApplyDomesticXray(routing, outbounds, []string{"vpn-b", "", "vpn-a", "vpn-b"})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		DomainStrategy string           `json:"domainStrategy"`
		Rules          []map[string]any `json:"rules"`
	}
	if err := json.Unmarshal(route, &result); err != nil {
		t.Fatal(err)
	}
	if result.DomainStrategy != "AsIs" || len(result.Rules) != 3 || result.Rules[2]["outboundTag"] != "direct" {
		t.Fatalf("existing routing changed: %s", route)
	}
	for _, rule := range result.Rules[:2] {
		if !reflect.DeepEqual(rule["inboundTag"], []any{"vpn-a", "vpn-b"}) || rule["outboundTag"] != DomesticOutboundTag {
			t.Fatalf("bad scope: %v", rule)
		}
	}
	if result.Rules[0]["ip"] != nil || result.Rules[1]["domain"] != nil {
		t.Fatal("domain and IP matchers must not be combined")
	}
	var destinations []map[string]string
	if err := json.Unmarshal(outs, &destinations); err != nil || len(destinations) != 2 || destinations[0]["tag"] != "direct" || destinations[1]["protocol"] != "blackhole" {
		t.Fatalf("bad outbounds: %s (%v)", outs, err)
	}
}

func TestApplyDomesticXrayNoScope(t *testing.T) {
	routing, outbounds := []byte(`{}`), []byte(`[]`)
	r, o, err := ApplyDomesticXray(routing, outbounds, nil)
	if err != nil || !bytes.Equal(r, routing) || !bytes.Equal(o, outbounds) {
		t.Fatal("empty scope must not block globally")
	}
}

func TestApplyDomesticXrayCollision(t *testing.T) {
	_, _, err := ApplyDomesticXray([]byte(`{}`), []byte(`[{"tag":"xui-antidpi-domestic-block"}]`), []string{"vpn"})
	if err == nil {
		t.Fatal("reserved tag collision was accepted")
	}
}

func TestApplyDomesticXrayInvalid(t *testing.T) {
	for _, routing := range []string{"{", `{"rules":{}}`} {
		if _, _, err := ApplyDomesticXray([]byte(routing), []byte(`[{"tag":"direct"}]`), []string{"vpn"}); err == nil {
			t.Fatal("invalid routing was accepted")
		}
	}
	if _, _, err := ApplyDomesticXray([]byte(`{}`), []byte(`[]`), []string{"vpn"}); err == nil {
		t.Fatal("missing default outbound was accepted")
	}
}
