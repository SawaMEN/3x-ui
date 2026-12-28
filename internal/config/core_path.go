package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// UseVetrOFFOwnerCore honors an explicit runtime override and otherwise the
// persistent marker written by the transactional migration tool.
func UseVetrOFFOwnerCore() bool {
	if value := os.Getenv("XUI_OWNER_CORE"); value != "" {
		return value == "vetroff"
	}
	data, err := os.ReadFile(filepath.Join(ownerCoreFolder(), "owner-core"))
	return err == nil && strings.TrimSpace(string(data)) == "vetroff"
}

func ownerCoreFolder() string {
	path := GetBinFolderPath()
	if filepath.IsAbs(path) {
		return path
	}
	executable, err := os.Executable()
	if err != nil {
		executable = "."
	}
	return filepath.Join(filepath.Dir(executable), path)
}

// OwnerCoreBinaryPath is shared with sidecars without importing core adapters.
func OwnerCoreBinaryPath() string {
	prefix := "hiddify-core"
	if UseVetrOFFOwnerCore() {
		prefix = "vetroff-core"
	}
	name := fmt.Sprintf("%s-%s-%s", prefix, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(ownerCoreFolder(), name)
}

// StandaloneCoreBinaryPath keeps separately installed engines beside panel assets.
func StandaloneCoreBinaryPath(engine string) string {
	var name string
	switch engine {
	case "xray":
		name = fmt.Sprintf("xray-%s-%s", runtime.GOOS, runtime.GOARCH)
	case "sing-box-upstream":
		name = fmt.Sprintf("sing-box-upstream-%s-%s", runtime.GOOS, runtime.GOARCH)
	default:
		return ""
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(OwnerCoreBinaryPath()), name)
}
