package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedRadioSitePublication(t *testing.T) {
	raw := `{"name":"Radio","stream":"https://radio.example.org/live.mp3","format":"mp3","theme":"dark"}`
	site, err := managedCoverSiteOptions("radio", "live", raw)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir, err := prepareTelemtWebSite("radio.example.org", filepath.Join(root, "default"), filepath.Join(root, "snapshots"), site)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil || !strings.Contains(string(data), "<audio") || !strings.Contains(string(data), "https://radio.example.org/live.mp3") {
		t.Fatalf("radio page not published: %s %v", data, err)
	}
	if _, err := managedCoverSiteOptions("radio", "unknown", raw); err == nil {
		t.Fatal("unknown radio template accepted")
	}
}
