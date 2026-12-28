package hiddify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
)

func GetBinaryPath() string { return config.OwnerCoreBinaryPath() }
func GetConfigPath() string { return filepath.Join(filepath.Dir(GetBinaryPath()), "hiddify-core.json") }

var requiredBuildTags = []string{"with_xui_panel", "with_v2ray_api", "with_awg", "with_quic", "with_wireguard", "with_clash_api", "with_utls", "with_masque", "with_gvisor", "with_naive_outbound", "tfogo_checklinkname0", "with_kcp", "http2legacy"}

// Releases include target.json alongside the binary. Read their actual build
// identity instead of requiring the panel's historical source-lock revision.
func packagedCoreIdentity() (string, string) {
	version, revision := TargetVersion, TargetRevision
	data, err := os.ReadFile(filepath.Join(filepath.Dir(GetBinaryPath()), "target.json"))
	if os.IsNotExist(err) {
		return version, revision // Legacy packages and isolated process tests.
	}
	if err != nil {
		return "invalid-core-manifest", "invalid-core-manifest"
	}
	var manifest struct {
		Target struct {
			Version string `json:"version"`
			Commit  string `json:"commit"`
		} `json:"target"`
	}
	if json.Unmarshal(data, &manifest) != nil ||
		!regexp.MustCompile(`^sawamen-[A-Za-z0-9._-]+$`).MatchString(manifest.Target.Version) ||
		!regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(manifest.Target.Commit) {
		return "invalid-core-manifest", "invalid-core-manifest"
	}
	return manifest.Target.Version, manifest.Target.Commit
}

const VetrOFFTargetVersion = "0.1.2"

// Each panel release carries the exact selected VetrOFF release manifest.
// Compatibility is enforced by native CI before publication; runtime still
// verifies the actual binary version and required build capabilities.
func packagedVetrOFFVersion() string {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(GetBinaryPath()), "vetroff-release.json"))
	if err != nil {
		return "invalid-vetroff-manifest"
	}
	var manifest struct {
		Version       string `json:"version"`
		Repository    string `json:"repository"`
		ReleaseCommit string `json:"release_commit"`
		Arch          string `json:"arch"`
		ArchiveSHA256 string `json:"archive_sha256"`
	}
	if json.Unmarshal(data, &manifest) != nil ||
		manifest.Repository != "SawaMEN/VetrOFF-Core" ||
		manifest.Arch != runtime.GOARCH ||
		!regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(manifest.Version) ||
		!regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(manifest.ReleaseCommit) ||
		!regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(manifest.ArchiveSHA256) {
		return "invalid-vetroff-manifest"
	}
	return manifest.Version
}

func newVetrOFFProcess(path, binary, version string, isolated bool) *singbox.Process {
	return singbox.NewProcessWithOptions(path, singbox.ProcessOptions{
		Binary: binary, RunCommand: "srun", VersionPrefix: "VetrOFF-Core ",
		RequiredVersion: version, RequiredTags: requiredBuildTags,
		RequiredAnyTags: []string{"with_purego", "with_musl"},
		Name:            "VetrOFF-Core", MASQUE: true,
	}, isolated)
}

func NewProcess(path string, isolated bool) *singbox.Process {
	if config.UseVetrOFFOwnerCore() {
		return newVetrOFFProcess(path, GetBinaryPath(), packagedVetrOFFVersion(), isolated)
	}
	version, revision := packagedCoreIdentity()
	return singbox.NewProcessWithOptions(path, singbox.ProcessOptions{
		Binary: GetBinaryPath(), RunCommand: "srun", VersionPrefix: "hiddify-core version ",
		RequiredVersion: version, RequiredTags: requiredBuildTags,
		RequiredAnyTags:  []string{"with_purego", "with_musl"},
		RequiredRevision: revision, Name: "sing-box",
		MASQUE: true,
	}, isolated)
}
