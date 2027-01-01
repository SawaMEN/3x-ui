package locale

import (
	"os"
	"testing"

	"github.com/nicksnyder/go-i18n/v2/i18n"
)

// Profile descriptions must remain ordinary nested messages, not go-i18n's
// reserved "description" metadata. Load the real bundle as the panel does.
func TestVetroffCongestionTranslations(t *testing.T) {
	bundle := newTranslationBundle()
	if err := parseTranslationFiles(os.DirFS(".."), bundle); err != nil {
		t.Fatalf("load panel translations: %v", err)
	}
	for _, lang := range []string{"en-US", "ru-RU"} {
		localizer := i18n.NewLocalizer(bundle, lang)
		for _, kind := range []string{"tcpProfiles", "quicProfiles"} {
			for _, field := range []string{"name", "summary", "tip"} {
				key := "pages.inbounds.form.vetroffOptions.congestion." + kind + ".auto." + field
				if value, err := localizer.Localize(&i18n.LocalizeConfig{MessageID: key}); err != nil || value == "" {
					t.Errorf("%s %s: missing translation: %v", lang, key, err)
				}
			}
		}
	}
}
