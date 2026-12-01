package domainfront

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRadioSite(t *testing.T) {
	site := RadioSite{Name: "<script>alert(1)</script>", Stream: "https://radio.example.org/live.mp3?a=1&b=2", Format: "mp3", Theme: "dark"}
	raw, _ := json.Marshal(site)
	page, err := RenderRadioSite(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<audio controls", "audio/mpeg", "&lt;script&gt;", "#101827", "#182437", "a=1&amp;b=2"} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %q in generated page", want)
		}
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, "admin.html") {
		t.Fatal("unsafe or unwanted content")
	}
	cfg := DefaultConfig()
	cfg.Domains = []DomainFrontDomain{{Name: "radio.example.org", Mode: "sni_only", TLS: "auto", Enabled: true, SiteCatalog: "radio", SiteTemplate: "live", SiteHTML: string(raw)}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, stream := range []string{"", "http://example.org/a", "javascript:alert(1)", "https://user:pass@example.org/a", "https://example.org/a#fragment"} {
		bad := site
		bad.Stream = stream
		raw, _ := json.Marshal(bad)
		if _, err := RenderRadioSite(string(raw)); err == nil {
			t.Fatalf("accepted invalid stream %q", stream)
		}
	}
	site.Theme, site.Background, site.Foreground, site.Accent = "custom", "red;}", "#ffffff", "#ffffff"
	raw, _ = json.Marshal(site)
	if _, err := RenderRadioSite(string(raw)); err == nil {
		t.Fatal("accepted invalid CSS color")
	}
}
