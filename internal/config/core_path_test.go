package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOwnerCorePathResolvesRelativeFolderBesidePanel(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", "relative-bin")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := OwnerCoreBinaryPath()
	if !filepath.IsAbs(path) || filepath.Dir(path) != filepath.Join(filepath.Dir(exe), "relative-bin") {
		t.Fatalf("path=%q", path)
	}
}

func TestOwnerCoreExplicitMigrationSelection(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	suffix := "-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		suffix += ".exe"
	}
	for _, tc := range []struct{ value, prefix string }{
		{"", "hiddify-core"},
		{"vetroff", "vetroff-core"},
	} {
		t.Setenv("XUI_OWNER_CORE", tc.value)
		if got := filepath.Base(OwnerCoreBinaryPath()); got != tc.prefix+suffix {
			t.Fatalf("owner binary = %q, want %q", got, tc.prefix+suffix)
		}
	}
}
