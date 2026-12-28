package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
)

func TestWARPMASQUEJSONSavePersistsRegistrationCache(t *testing.T) {
	svc, _, _ := stage5ProcessFixture(t)
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	candidate, err := svc.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	candidate.Outbounds = append(candidate.Outbounds, map[string]any{"type": "masque", "tag": "warp-masque"})
	candidate.Experimental = map[string]any{"cache_file": map[string]any{"enabled": false, "path": "/tmp/masque-test.db", "cache_id": "panel", "store_fakeip": true}, "clash_api": map[string]any{"external_controller": "127.0.0.1:19091"}}
	data, err := json.Marshal(candidate)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(data)
	if err := svc.SaveTemplate(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	saved, err := singBoxSettingService.GetSingBoxConfigTemplate()
	if err != nil {
		t.Fatal(err)
	}
	var cfg singbox.Config
	if err := json.Unmarshal([]byte(saved), &cfg); err != nil {
		t.Fatal(err)
	}
	cache, ok := cfg.Experimental["cache_file"].(map[string]any)
	if !ok || cache["enabled"] != true || cache["store_masque_config"] != true || cache["path"] != "/tmp/masque-test.db" || cache["cache_id"] != "panel" || cache["store_fakeip"] != true {
		t.Fatalf("cache settings lost: %#v", cfg.Experimental)
	}
	if cfg.Experimental["clash_api"].(map[string]any)["external_controller"] != "127.0.0.1:19091" || svc.IsRunning() {
		t.Fatal("save changed unrelated settings or started the core")
	}
}

func TestStoredWARPMASQUETemplateEnablesCache(t *testing.T) {
	cfg := singbox.NewConfig()
	if err := (&SingBoxService{}).applyNativeTemplateValue(cfg, nil, `{"outbounds":[{"type":"masque","tag":"legacy-warp"}]}`); err != nil {
		t.Fatal(err)
	}
	cache, ok := cfg.Experimental["cache_file"].(map[string]any)
	if !ok || cache["enabled"] != true || cache["store_masque_config"] != true {
		t.Fatalf("legacy WARP cache not enabled: %#v", cfg.Experimental)
	}
}

func TestMASQUEClientDoesNotEnableWARPCache(t *testing.T) {
	raw := `{"endpoints":[{"type":"masque-client","tag":"private-vpn"}],"experimental":{"cache_file":{"enabled":false}}}`
	normalized, err := normalizeSingBoxTemplate(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(normalized, "store_masque_config") {
		t.Fatal("CONNECT-IP client incorrectly enabled WARP registration cache")
	}
	for _, raw := range []string{
		`{"outbounds":[{"type":"masque"}],"experimental":{"cache_file":"invalid"}}`,
		`{"outbounds":[{"type":"masque"}],"experimental":[]}`,
	} {
		if _, err := normalizeSingBoxTemplate(raw); err == nil {
			t.Fatalf("accepted invalid cache: %s", raw)
		}
	}
}

func TestGeneratedWARPMASQUEEnablesCacheWithoutNativeTemplate(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Outbounds = append(cfg.Outbounds, map[string]any{"type": "masque", "tag": "shared-warp"})
	if err := (&SingBoxService{}).applyNativeTemplateValue(cfg, nil, ""); err != nil {
		t.Fatal(err)
	}
	cache, ok := cfg.Experimental["cache_file"].(map[string]any)
	if !ok || cache["store_masque_config"] != true {
		t.Fatalf("shared config has no registration cache: %#v", cfg.Experimental)
	}
}

func TestWARPMASQUEUsesStableCachePathWhenUnspecified(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Outbounds = append(cfg.Outbounds, map[string]any{"type": "masque", "tag": "warp-masque"})
	if err := ensureWARPMASQUECache(cfg); err != nil {
		t.Fatal(err)
	}
	cache := cfg.Experimental["cache_file"].(map[string]any)
	want := filepath.Join(filepath.Dir(singbox.GetConfigPath()), "cache.db")
	if got := cache["path"]; got != want {
		t.Fatalf("cache path = %v, want %q", got, want)
	}
	if err := ensureWARPMASQUECache(cfg); err != nil {
		t.Fatal(err)
	}
	if nextCache := cfg.Experimental["cache_file"].(map[string]any); nextCache["path"] != want {
		t.Fatal("cache path changed on repeated apply")
	}
}

func TestLegacyWARPTemplateMigration(t *testing.T) {
	raw := `{"outbounds":[{"type":"masque","tag":"old","profile":{"id":"device","private_key":"key","auth_token":"token","detour":"registration"},"use_http2":true,"unique_identifier":"stable","tls":{"record_fragment":true}},{"type":"direct"}],"endpoints":[{"type":"masque-client","tag":"private"}],"experimental":{"cache_file":{"store_masque_config":false,"cache_id":"old"}}}`
	normalized, err := normalizeSingBoxTemplate(raw)
	if err != nil {
		t.Fatal(err)
	}
	var cfg singbox.Config
	if err := json.Unmarshal([]byte(normalized), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Outbounds) != 1 || cfg.Outbounds[0]["tag"] != "1" || len(cfg.Endpoints) != 2 || cfg.Route["final"] != "old" {
		t.Fatalf("migration changed references: %#v", cfg)
	}
	warp := cfg.Endpoints[1]
	if warp["type"] != "warp" || warp["mode"] != "masque" || warp["unique_identifier"] != "stable" || warp["profile"].(map[string]any)["auth_token"] != "token" || warp["masque"].(map[string]any)["vhttp"] != "h2" {
		t.Fatalf("migration lost WARP settings: %#v", warp)
	}
	cache := cfg.Experimental["cache_file"].(map[string]any)
	if cache["store_warp_config"] != false || cache["cache_id"] != "old" || cache["store_masque_config"] != nil {
		t.Fatalf("migration lost cache policy: %#v", cache)
	}
	again, err := normalizeSingBoxTemplate(normalized)
	if err != nil || again != normalized {
		t.Fatalf("migration must be idempotent: %v", err)
	}
}

func TestWARPDeviceMASQUEIsNotMigrated(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Outbounds = append(cfg.Outbounds, map[string]any{"type": "masque", "tag": "device", "device": map[string]any{"private_key": "existing"}, "profile": map[string]any{}})
	changed, err := migrateLegacyWARP(cfg)
	if err != nil || changed || len(cfg.Endpoints) != 0 {
		t.Fatalf("device-based MASQUE changed: %v %v", changed, err)
	}
}

func TestNativeWARPCache(t *testing.T) {
	cfg := singbox.NewConfig()
	cfg.Endpoints = append(cfg.Endpoints, map[string]any{"type": "warp", "tag": "warp", "mode": "masque"})
	if err := ensureWARPMASQUECache(cfg); err != nil {
		t.Fatal(err)
	}
	cache := cfg.Experimental["cache_file"].(map[string]any)
	if cache["enabled"] != true || cache["store_warp_config"] != true || cache["store_masque_config"] != nil {
		t.Fatalf("incorrect native cache settings: %#v", cache)
	}
}
