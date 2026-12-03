package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
)

func TestAntiDPISourceConditionalUpdate(t *testing.T) {
	old := antiDPICache{Entries: []string{"192.0.2.0/24", "2001:db8::/32"}, ETag: `"old"`}
	old.Hash = antidpi.SourceHash(old.Entries)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != old.ETag {
			t.Error("missing conditional request header")
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()
	got, err := downloadAntiDPISource(context.Background(), antidpi.Source{ID: "tspublock", URL: server.URL}, old)
	if err != nil || !reflect.DeepEqual(got, old) {
		t.Fatalf("304 failed to preserve cache: %v, %v", got, err)
	}
}

func TestAntiDPISourceRejectsBeforePublish(t *testing.T) {
	old := antiDPICache{Entries: []string{"192.0.2.0/24", "2001:db8::/32"}}
	old.Hash = antidpi.SourceHash(old.Entries)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "192.0.2.0/24")
	}))
	defer server.Close()
	got, err := downloadAntiDPISource(context.Background(), antidpi.Source{ID: "tspublock", URL: server.URL}, old)
	if err == nil || !reflect.DeepEqual(got, old) {
		t.Fatalf("rejected update did not preserve old cache: %v, %v", got, err)
	}
}

func TestAntiDPICacheRoundTrip(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	cache := antiDPICache{Entries: []string{"192.0.2.0/24"}}
	cache.Hash = antidpi.SourceHash(cache.Entries)
	if err := writeAntiDPICache("tspublock", cache); err != nil {
		t.Fatal(err)
	}
	got, err := readAntiDPICache("tspublock")
	if err != nil || !reflect.DeepEqual(got, cache) {
		t.Fatalf("read cache: %v, %v", got, err)
	}
	if err := os.WriteFile(antiDPICachePath("tspublock"), []byte(`{"entries":["192.0.2.0/24"],"hash":"incorrect"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAntiDPICache("tspublock"); err == nil {
		t.Fatal("accepted corrupt cache")
	}
}

func TestAntiDPISourceSettingsValidation(t *testing.T) {
	for _, cfg := range []AntiDPISourceSettings{
		{IntervalHours: 0},
		{IntervalHours: 169},
		{IntervalHours: 6, Auto: true},
	} {
		if validateAntiDPISettings(cfg) == nil {
			t.Fatalf("accepted invalid settings: %+v", cfg)
		}
	}
	if err := validateAntiDPISettings(AntiDPISourceSettings{IntervalHours: 6, Auto: true, TSPU: true}); err != nil {
		t.Fatal(err)
	}
}

func TestAntiDPISourcePreviousGeneration(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	old := antiDPICache{Entries: []string{"192.0.2.0/24"}}
	old.Hash = antidpi.SourceHash(old.Entries)
	next := antiDPICache{Entries: []string{"198.51.100.0/24"}}
	next.Hash = antidpi.SourceHash(next.Entries)
	if err := publishAntiDPICache("tspublock", antiDPICache{}, old); err != nil {
		t.Fatal(err)
	}
	if err := publishAntiDPICache("tspublock", old, next); err != nil {
		t.Fatal(err)
	}
	failed := next
	failed.Error = "temporary error"
	if err := publishAntiDPICache("tspublock", next, failed); err != nil {
		t.Fatal(err)
	}
	previous, err := readAntiDPICacheAt(antiDPICachePath("tspublock") + ".previous")
	if err != nil || previous.Hash != old.Hash {
		t.Fatalf("previous cache: %v, %v", previous, err)
	}
	if err := rollbackAntiDPICache("tspublock"); err != nil {
		t.Fatal(err)
	}
	restored, err := readAntiDPICache("tspublock")
	if err != nil || restored.Hash != old.Hash || restored.Error != "" {
		t.Fatalf("restored cache: %v, %v", restored, err)
	}
	if err := rollbackAntiDPICache("tspublock"); err == nil {
		t.Fatal("duplicate rollback accepted")
	}
}

func TestAntiDPICountrySelection(t *testing.T) {
	settings, err := normalizeAntiDPISettings(AntiDPISourceSettings{IntervalHours: 6, Auto: true, Countries: []string{"RU"}})
	if err != nil {
		t.Fatal(err)
	}
	sources := allAntiDPISources(settings)
	if len(sources) != 4 || settings.GeoAction != "deny" {
		t.Fatalf("unexpected country sources: %+v", sources)
	}
	for _, source := range sources {
		want := source.ID == "geo4-ru" || source.ID == "geo6-ru"
		if antiDPISourceEnabled(settings, source.ID) != want {
			t.Fatalf("unexpected source selection %s", source.ID)
		}
	}
}

func TestAntiDPISummaryInvalidatesOnReplace(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	path := antiDPICachePath("tspublock")
	old := antiDPICache{Entries: []string{"192.0.2.0/24"}}
	old.Hash = antidpi.SourceHash(old.Entries)
	if err := writeAntiDPICache("tspublock", old); err != nil {
		t.Fatal(err)
	}
	first, err := antiDPISummarizeCache(path)
	if err != nil || first.hash != old.Hash || first.ipv4 != 1 {
		t.Fatalf("unexpected first summary: %+v, %v", first, err)
	}
	next := antiDPICache{Entries: []string{"2001:db8::/32"}}
	next.Hash = antidpi.SourceHash(next.Entries)
	if err := writeAntiDPICache("tspublock", next); err != nil {
		t.Fatal(err)
	}
	second, err := antiDPISummarizeCache(path)
	if err != nil || second.hash != next.Hash || second.ipv4 != 0 || second.ipv6 != 1 {
		t.Fatalf("unexpected replaced summary: %+v, %v", second, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	missing, err := antiDPISummarizeCache(path)
	if err != nil || missing.hash != "" {
		t.Fatalf("missing cache returned stale metadata: %+v, %v", missing, err)
	}
}

func TestAntiDPIGeoNewSettings(t *testing.T) {
	for _, cfg := range []AntiDPISourceSettings{
		{IntervalHours: 6, GeoNew: true},
		{IntervalHours: 6, GeoNew: true, Countries: []string{"ru"}, GeoAction: "allow"},
	} {
		if err := validateAntiDPISettings(cfg); err == nil {
			t.Fatalf("accepted unsafe GeoIP configuration: %+v", cfg)
		}
	}
	if err := validateAntiDPISettings(AntiDPISourceSettings{IntervalHours: 6, GeoNew: true, Countries: []string{"ru"}, GeoAction: "deny"}); err != nil {
		t.Fatal(err)
	}
}

func TestAntiDPIRestoreCorruptCurrent(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	id := "geo4-ru"
	backup := antiDPICache{Entries: []string{"192.0.2.0/24"}}
	backup.Hash = antidpi.SourceHash(backup.Entries)
	if err := writeAntiDPICacheAt(antiDPICachePath(id)+".previous", backup); err != nil {
		t.Fatal(err)
	}
	for _, corrupt := range []string{
		"{truncated",
		`{"entries":["198.51.100.0/24"],"hash":"incorrect"}`,
	} {
		if err := os.WriteFile(antiDPICachePath(id), []byte(corrupt), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rollbackAntiDPICache(id); err != nil {
			t.Fatal(err)
		}
		current, err := readAntiDPICache(id)
		if err != nil || current.Hash != backup.Hash {
			t.Fatalf("restore failed: %+v, %v", current, err)
		}
		previous, err := readAntiDPICacheAt(antiDPICachePath(id) + ".previous")
		if err != nil || previous.Hash != backup.Hash {
			t.Fatalf("backup lost: %+v, %v", previous, err)
		}
	}
}
