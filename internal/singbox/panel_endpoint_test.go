package singbox

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestNativePanelEndpointPreservesCascade(t *testing.T) {
	for _, kind := range []string{"awg", "warp", "tailscale", "openconnect", "openvpn-client", "masque-client", "tunnel_client"} {
		raw := map[string]any{"protocol": "singbox:" + kind, "tag": "endpoint", "settings": map[string]any{"detour": "hop", "custom_option": "keep"}}
		endpoint, handled, err := TranslatePanelEndpoint(raw)
		if err != nil || !handled || endpoint["type"] != kind || endpoint["detour"] != "hop" || endpoint["custom_option"] != "keep" {
			t.Fatalf("%s: endpoint=%v handled=%v err=%v", kind, endpoint, handled, err)
		}
		endpoint["custom_option"] = "changed"
		if raw["settings"].(map[string]any)["custom_option"] != "keep" {
			t.Fatal("stored settings mutated")
		}
	}
	if _, handled, err := TranslatePanelEndpoint(map[string]any{"protocol": "singbox:anytls"}); err != nil || handled {
		t.Fatalf("ordinary outbound classified as endpoint: %v", err)
	}
}

func TestNativeAWGHeaderKeyEncoding(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xa5}, 32))
	hexKey := strings.Repeat("a5", 32)
	for _, tc := range []struct{ name, key, want string }{
		{"base64", encoded, hexKey},
		{"hex", hexKey, hexKey},
		{"disabled", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := map[string]any{"header_protection_key": tc.key, "s4": 12}
			raw := map[string]any{"protocol": "singbox:awg", "tag": "client", "settings": map[string]any{"awg": options}}
			endpoint, handled, err := TranslatePanelEndpoint(raw)
			if err != nil || !handled || rawObject(endpoint, "awg")["header_protection_key"] != tc.want {
				t.Fatalf("incorrect native AWG key encoding: %v", err)
			}
			// A stored native template can also reach the serializer directly.
			stored := map[string]any{"type": "awg", "tag": "client", "awg": options}
			for _, e := range []map[string]any{stored, endpoint} {
				data, err := (&Config{Endpoints: []map[string]any{e}}).Marshal()
				if err != nil {
					t.Fatal(err)
				}
				var got struct{ Endpoints []map[string]any }
				if err := json.Unmarshal(data, &got); err != nil || len(got.Endpoints) != 1 {
					t.Fatalf("unexpected endpoint JSON: %v", err)
				}
				settings := rawObject(got.Endpoints[0], "awg")
				if settings["header_protection_key"] != tc.want || rawInt(settings, "s4") != 12 || options["header_protection_key"] != tc.key {
					t.Fatal("AWG settings were lost or the stored key changed")
				}
			}
		})
	}
	invalid := map[string]any{"type": "awg", "tag": "client", "awg": map[string]any{"header_protection_key": "invalid-key"}}
	if _, err := (&Config{Endpoints: []map[string]any{invalid}}).Marshal(); err == nil || !strings.Contains(err.Error(), "header_protection_key") || strings.Contains(err.Error(), "invalid-key") {
		t.Fatal("malformed AWG key must be rejected without logging its value")
	}
}
