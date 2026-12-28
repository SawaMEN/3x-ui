package antidpi

import (
	"reflect"
	"strings"
	"testing"
)

func TestCountrySources(t *testing.T) {
	codes, err := NormalizeCountries([]string{" RU ", "de", "ru"})
	if err != nil || !reflect.DeepEqual(codes, []string{"de", "ru"}) {
		t.Fatalf("%v %v", codes, err)
	}
	sources := CountrySources(codes)
	if len(sources) != 4 || sources[0].ID != "geo4-de" || sources[1].ID != "geo6-de" {
		t.Fatalf("%+v", sources)
	}
	for _, code := range []string{"../ru", "r1", "r/", ""} {
		if _, err := NormalizeCountries([]string{code}); err == nil {
			t.Fatalf("accepted %q", code)
		}
	}
	if len(CountrySources([]string{"../ru"})) != 0 {
		t.Fatal("unsafe URL")
	}
}

func TestCountrySourceFamilyValidation(t *testing.T) {
	for _, test := range []struct {
		id, input string
		valid     bool
	}{
		{"geo4-ru", "192.0.2.0/24", true},
		{"geo6-ru", "2001:db8::/32", true},
		{"geo6-ru", "192.0.2.0/24", false},
		{"geo4-ru", "2001:db8::/32", false},
		{"geo4-../", "192.0.2.0/24", false},
	} {
		_, err := ParseSource(test.id, strings.NewReader(test.input))
		if (err == nil) != test.valid {
			t.Fatalf("%s: %v", test.id, err)
		}
	}
}
