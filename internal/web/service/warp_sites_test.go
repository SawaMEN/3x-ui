package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestWarpGeminiPresetUpgradeIsScoped(t *testing.T) {
	for _, tc := range []struct {
		name, comment           string
		partial, invert, expand bool
	}{
		{"managed", "panel-basic:warp-sites", false, false, true},
		{"manual", "gemini", false, false, false},
		{"custom sites only", "panel-basic:warp-sites", true, false, false},
		{"inverted", "panel-basic:warp-sites", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			domains := slices.Clone(warpGemini.Original)
			if tc.partial {
				domains = domains[:len(domains)-1]
			}
			domains = append(domains, "example.org", "gemini.gstatic.com")
			rule := map[string]any{"comment": tc.comment, "action": "route", "outbound": "home", "enabled": false, "invert": tc.invert, "domain_suffix": domains, "routingGeoDomains": []string{"geosite:youtube"}}
			cfg := map[string]any{"route": map[string]any{"rules": []any{rule}}, "endpoints": []any{map[string]any{"type": "warp", "tag": "home"}}}
			upgradeWarpGeminiPreset(cfg)
			upgradeWarpGeminiPreset(cfg)
			got := rule["domain_suffix"].([]string)
			if !slices.Equal(got[:len(domains)], domains) || slices.Contains(got, "geminiweb-pa.clients.google.com") != tc.expand ||
				rule["enabled"] != false || !slices.Equal(rule["routingGeoDomains"].([]string), []string{"geosite:youtube"}) {
				t.Fatalf("unexpected migration: %#v", rule)
			}
			if tc.expand && len(got) != len(warpGemini.Original)+len(warpGemini.Additional)+1 {
				t.Fatalf("duplicate or missing suffixes: %v", got)
			}
		})
	}
}

func TestWarpGeminiEditorAndRuntime(t *testing.T) {
	setupSettingTestDB(t)
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	const original = `{
        "endpoints":[{"type":"warp","tag":"home","mode":"masque","profile":{"recreate":false},"masque":{"enabled":true,"vhttp":"auto","use_ipv6":false}}],
        "route":{"final":"direct","rules":[
            {"action":"sniff","comment":"panel-basic:warp-sniff","enabled":true,"port":[80,443],"sniffer":["http","tls","quic"]},
            {"action":"route","comment":"panel-basic:warp-sites","enabled":true,"outbound":"home","domain_suffix":["gemini.google.com","aistudio.google.com","generativelanguage.googleapis.com","proactivebackend-pa.googleapis.com","alkalimakersuite-pa.clients6.google.com","makersuite.google.com","custom.example"]},
            {"action":"route","outbound":"direct"}
        ]}
    }`
	if err := singBoxSettingService.SetSingBoxConfigTemplate(original); err != nil {
		t.Fatal(err)
	}
	svc := &SingBoxService{}
	editor, err := svc.GetEditorConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	source, err := json.Marshal(editor.Config["route"])
	if err != nil || !strings.Contains(string(source), "panel-basic:warp-sites") || !strings.Contains(string(source), "geminiweb-pa.clients6.google.com") {
		t.Fatalf("invalid editor route %s %v", source, err)
	}
	cfg, err := svc.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	data := checkGeneratedHiddifyConfig(t, cfg)
	var wire struct {
		Route struct {
			Final string
			Rules []map[string]any
		}
		Endpoints []map[string]any
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Route.Final != "direct" || len(wire.Endpoints) != 1 || wire.Endpoints[0]["tag"] != "home" || strings.Contains(string(data), "panel-basic:") || !strings.Contains(string(data), `"store_warp_config": true`) {
		t.Fatalf("invalid WARP configuration: %s", data)
	}
	rules := wire.Route.Rules
	// The generated direct route also has resolve/private-address guards.
	direct := slices.IndexFunc(rules, func(r map[string]any) bool { return r["outbound"] == "direct" })
	if direct < 2 || rules[0]["action"] != "sniff" || rules[1]["outbound"] != "home" {
		t.Fatalf("route order: %s", data)
	}
	domains, err := nativeGeoTokens(rules[1]["domain_suffix"])
	if err != nil || !slices.Contains(domains, "geminiweb-pa.clients6.google.com") || !slices.Contains(domains, "custom.example") || slices.Contains(domains, "google.com") {
		t.Fatalf("invalid runtime domains %v %v", domains, err)
	}
	saved, err := singBoxSettingService.GetSingBoxConfigTemplate()
	if err != nil || saved != original {
		t.Fatalf("read unexpectedly changed the saved template: %v", err)
	}
}
