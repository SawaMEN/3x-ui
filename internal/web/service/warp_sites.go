package service

import (
	_ "embed"
	"encoding/json"
	"slices"
)

// The editor imports the same list. Keep the six original entries as a
// fingerprint for templates saved before the Gemini API hosts were added.
// https://github.com/v2fly/domain-list-community/blob/master/data/google-deepmind
//
//go:embed warp_gemini.json
var warpGeminiData []byte

var warpGemini = func() (preset struct{ Original, Additional []string }) {
	if err := json.Unmarshal(warpGeminiData, &preset); err != nil {
		panic(err)
	}
	return
}()

// Expand only the panel preset in the decoded snapshot, before GeoSite
// materialization. A restart picks up new hosts without rewriting the DB,
// re-enrolling a device, changing the final route or enabling a paused rule.
func upgradeWarpGeminiPreset(template map[string]any) {
	endpoints, _ := template["endpoints"].([]any)
	if len(endpoints) == 0 {
		return
	}
rules:
	for _, rule := range nativeCatalogRules(template) {
		if rule["comment"] != "panel-basic:warp-sites" || rule["action"] != "route" || rule["invert"] == true {
			continue
		}
		// Replacing a deleted endpoint can leave the marker on an unrelated route.
		tag, _ := rule["outbound"].(string)
		if tag == "" || !slices.ContainsFunc(endpoints, func(item any) bool {
			endpoint, _ := item.(map[string]any)
			return endpoint["type"] == "warp" && endpoint["tag"] == tag
		}) {
			continue
		}
		domains, err := nativeGeoTokens(rule["domain_suffix"])
		if err != nil || len(domains) < len(warpGemini.Original) {
			continue
		}
		for _, host := range warpGemini.Original {
			if !slices.Contains(domains, host) {
				continue rules
			}
		}
		for _, host := range warpGemini.Additional {
			if !slices.Contains(domains, host) {
				domains = append(domains, host)
			}
		}
		rule["domain_suffix"] = domains
	}
}
