package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

func TestOwnerCorePersistentSelection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XUI_BIN_FOLDER", dir)
	t.Setenv("XUI_OWNER_CORE", "")
	if UseVetrOFFOwnerCore() {
		t.Fatal("missing marker must preserve the legacy core")
	}
	if err := os.WriteFile(filepath.Join(dir, "owner-core"), []byte("vetroff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !UseVetrOFFOwnerCore() || !strings.HasPrefix(filepath.Base(OwnerCoreBinaryPath()), "vetroff-core-") {
		t.Fatal("persistent selection was ignored")
	}
	t.Setenv("XUI_OWNER_CORE", "hiddify")
	if UseVetrOFFOwnerCore() {
		t.Fatal("explicit rollback override was ignored")
	}
}
