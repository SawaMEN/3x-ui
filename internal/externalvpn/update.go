package externalvpn

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"

	"github.com/SawaMEN/3x-ui/v3/internal/githubrelease"
)

const maxExternalVPNArchiveSize int64 = 256 << 20

// Stable official tags only; a local patched suffix is not an upstream release.
var externalStableTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

var (
	externalVPNHTTPClient     = &http.Client{Timeout: 30 * time.Second}
	externalVPNDownloadClient = &http.Client{Timeout: 10 * time.Minute}
	externalVPNUpdateMu       sync.Mutex
	externalVersionPattern    = regexp.MustCompile(`(?i)\bv?(\d+(?:\.\d+)+(?:[-+][0-9a-z.-]+)?)\b`)
)

type (
	releaseAsset  = githubrelease.Asset
	githubRelease = githubrelease.Release
)

type releaseSpec struct {
	protocol    model.Protocol
	api         string
	binaryName  string
	versionArgs []string
}

type BinaryStatus struct {
	Source            string `json:"source,omitempty"`
	FallbackReason    string `json:"fallbackReason,omitempty"`
	Supported         bool   `json:"supported"`
	UnsupportedReason string `json:"unsupportedReason,omitempty"`
	Installed         bool   `json:"installed"`
	RealityInstalled  bool   `json:"realityInstalled,omitempty"`
	Version           string `json:"version"`
	LatestVersion     string `json:"latestVersion"`
	UpdateAvailable   bool   `json:"updateAvailable"`
	Error             string `json:"error,omitempty"`
}

type UpdateStatus struct {
	OpenFlux    BinaryStatus `json:"openflux"`
	Vetroff     BinaryStatus `json:"vetroff"`
	Hysteria2   BinaryStatus `json:"hysteria2"`
	Pingtunnel  BinaryStatus `json:"pingtunnel"`
	TrustTunnel BinaryStatus `json:"trusttunnel"`
}

func releaseSpecFor(protocol model.Protocol) (releaseSpec, error) {
	switch protocol {
	case model.VetroffProxy:
		return releaseSpec{protocol: protocol, api: "https://api.github.com/repos/SawaMEN/VetroffProxy/releases/latest", binaryName: "vetroff", versionArgs: []string{"version"}}, nil
	case model.Hysteria:
		return releaseSpec{
			protocol:    protocol,
			api:         "https://api.github.com/repos/HyNetworks/hysteria/releases/latest",
			binaryName:  "hysteria",
			versionArgs: []string{"version"},
		}, nil
	case model.Pingtunnel:
		return releaseSpec{
			protocol:    protocol,
			api:         "https://api.github.com/repos/esrrhs/pingtunnel/releases/latest",
			binaryName:  "pingtunnel",
			versionArgs: []string{"-version"},
		}, nil
	case model.TrustTunnel:
		return releaseSpec{
			protocol:    protocol,
			api:         "https://api.github.com/repos/TrustTunnel/TrustTunnel/releases/latest",
			binaryName:  "trusttunnel_endpoint",
			versionArgs: []string{"--version"},
		}, nil
	default:
		return releaseSpec{}, fmt.Errorf("unsupported external VPN protocol %q", protocol)
	}
}

func GetUpdateStatus(ctx context.Context, localOnly ...bool) UpdateStatus {
	var status UpdateStatus
	var wg sync.WaitGroup
	wg.Add(5)
	go func() { defer wg.Done(); status.OpenFlux = OpenFluxBinaryStatus(ctx, localOnly...) }()
	go func() { defer wg.Done(); status.Vetroff = binaryStatus(ctx, model.VetroffProxy, localOnly...) }()
	go func() {
		defer wg.Done()
		status.Pingtunnel = binaryStatus(ctx, model.Pingtunnel, localOnly...)
	}()
	go func() {
		defer wg.Done()
		status.TrustTunnel = binaryStatus(ctx, model.TrustTunnel, localOnly...)
	}()
	go func() {
		defer wg.Done()
		status.Hysteria2 = binaryStatus(ctx, model.Hysteria, localOnly...)
	}()
	wg.Wait()
	return status
}

// ComponentUpdateStatus checks one component instead of querying every upstream.
func ComponentUpdateStatus(ctx context.Context, protocol model.Protocol, localOnly bool) BinaryStatus {
	if protocol == model.OpenFlux {
		return OpenFluxBinaryStatus(ctx, localOnly)
	}
	return binaryStatus(ctx, protocol, localOnly)
}

func binaryStatus(ctx context.Context, protocol model.Protocol, localOnly ...bool) BinaryStatus {
	spec, err := releaseSpecFor(protocol)
	if err != nil {
		return BinaryStatus{Error: err.Error()}
	}
	path := binary(protocol)
	if protocol == model.Hysteria {
		path = filepath.Join(config.GetBinFolderPath(), spec.binaryName)
	}
	info, statErr := os.Stat(path)
	status := BinaryStatus{Supported: runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"), Installed: statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0}
	if !status.Supported {
		status.Installed = false
		status.UnsupportedReason = fmt.Sprintf("%s installation from the panel supports Linux amd64/arm64; current platform: %s/%s", protocol, runtime.GOOS, runtime.GOARCH)
		return status
	}
	if protocol == model.VetroffProxy {
		// Local status is metadata-only. Check NSS features again at startup.
		info, err := os.Stat(vetroffRealityBinary())
		status.RealityInstalled = err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
	}
	if len(localOnly) > 0 && localOnly[0] {
		if protocol == model.VetroffProxy && status.Installed {
			// A local status request must not execute a binary or contact GitHub.
			status.Version = vetroffBundleVersion(filepath.Dir(path))
			status.UpdateAvailable = externalBaseVersionNewer(vetroffCongestionVersion, status.Version)
		}
		return status
	}
	if status.Installed {
		if version, versionErr := binaryVersion(ctx, path, spec.versionArgs); versionErr == nil {
			status.Version = version
			if protocol == model.Pingtunnel && !pingtunnelVersionSupported(version) {
				status.Error = fmt.Sprintf("installed Pingtunnel %s is incompatible with the panel; update to 3.0 or newer", version)
			}
		}
	}
	release, err := fetchLatestRelease(ctx, spec)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	if _, err := pickReleaseAsset(spec, release, runtime.GOARCH); err != nil {
		status.Supported = false
		status.UnsupportedReason = err.Error()
		return status
	}
	status.LatestVersion = normalizeReleaseVersion(release.TagName)
	if (protocol == model.TrustTunnel || protocol == model.VetroffProxy) && externalBaseVersionNewer(status.Version, status.LatestVersion) {
		status.LatestVersion = status.Version
		return status
	}
	if status.Installed && status.LatestVersion != "" {
		status.UpdateAvailable = status.Version == "" || normalizeReleaseVersion(status.Version) != status.LatestVersion
	}
	return status
}

func binaryVersion(ctx context.Context, path string, args []string) (string, error) {
	commandCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(commandCtx, path, args...).CombinedOutput()
	version := parseExternalVersion(string(output))
	if version != "" {
		return version, nil
	}
	if err != nil {
		return "", err
	}
	return "", fmt.Errorf("version was not reported by %s", filepath.Base(path))
}

func parseExternalVersion(value string) string {
	match := externalVersionPattern.FindStringSubmatch(value)
	if len(match) < 2 {
		return ""
	}
	return normalizeReleaseVersion(match[1])
}

func normalizeReleaseVersion(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "app/")
	value = strings.TrimPrefix(value, "trusttunnel-")
	value = strings.TrimPrefix(value, "v")
	value = strings.TrimPrefix(value, "V")
	return value
}

// Only Pingtunnel v3+ supports password-based AEAD and full TCP/UDP
// forwarding through the panel's routed SOCKS5 sidecar.
func pingtunnelVersionSupported(version string) bool {
	major, err := strconv.Atoi(strings.SplitN(normalizeReleaseVersion(version), ".", 2)[0])
	return err == nil && major >= 3
}

func fetchLatestRelease(ctx context.Context, spec releaseSpec) (githubRelease, error) {
	release, err := githubrelease.Fetch(ctx, externalVPNHTTPClient, spec.api)
	if err != nil {
		return githubRelease{}, fmt.Errorf("fetch %s release: %w", spec.protocol, err)
	}
	if normalizeReleaseVersion(release.TagName) == "" {
		return githubRelease{}, fmt.Errorf("%s release API returned an empty tag", spec.protocol)
	}
	if spec.protocol == model.TrustTunnel {
		if err := validateOfficialTrustTunnelRelease(spec, release); err != nil {
			return githubRelease{}, err
		}
	}
	return release, nil
}

func Update(ctx context.Context, protocol model.Protocol) error {
	if protocol == model.VetroffProxy {
		return installVetroff(ctx)
	}
	if protocol == model.OpenFlux {
		return InstallOpenFlux(ctx)
	}
	if protocol == model.FPTN {
		return InstallFPTNClient(ctx)
	}
	if runtime.GOOS != "linux" {
		return fmt.Errorf("%s updater is supported only on Linux", protocol)
	}
	spec, err := releaseSpecFor(protocol)
	if err != nil {
		return err
	}

	// Updating replaces files shared by all inbounds of a protocol. Serialize
	// installs so two clicks (or two browser sessions) cannot race on staging,
	// process restarts, or the final binary replacement.
	externalVPNUpdateMu.Lock()
	defer externalVPNUpdateMu.Unlock()

	release, err := fetchLatestRelease(ctx, spec)
	if err != nil {
		return err
	}
	asset, err := pickReleaseAsset(spec, release, runtime.GOARCH)
	if err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "3x-ui-externalvpn-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	archivePath := filepath.Join(tmpDir, filepath.Base(asset.Name))
	if err := downloadReleaseAsset(ctx, asset.URL, archivePath); err != nil {
		return err
	}
	if err := verifyReleaseDigest(archivePath, asset.Digest); err != nil {
		return err
	}
	extracted := archivePath
	if protocol != model.Hysteria {
		extracted, err = extractReleaseBinary(archivePath, tmpDir, spec.binaryName)
		if err != nil {
			return err
		}
	}

	binDir := config.GetBinFolderPath()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	staged, err := os.CreateTemp(binDir, "."+spec.binaryName+"-*")
	if err != nil {
		return err
	}
	stagedPath := staged.Name()
	defer os.Remove(stagedPath)

	source, err := os.Open(extracted)
	if err != nil {
		_ = staged.Close()
		return err
	}
	_, copyErr := io.Copy(staged, source)
	closeSourceErr := source.Close()
	syncErr := staged.Sync()
	closeStagedErr := staged.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeSourceErr != nil {
		return closeSourceErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeStagedErr != nil {
		return closeStagedErr
	}
	if err := os.Chmod(stagedPath, 0o755); err != nil {
		return err
	}

	// Never replace a working binary with an archive member that cannot execute
	// on this host or does not identify itself as the release we selected.
	stagedVersion, err := binaryVersion(ctx, stagedPath, spec.versionArgs)
	if err != nil {
		return fmt.Errorf("validate %s binary: %w", protocol, err)
	}
	expectedVersion := normalizeReleaseVersion(release.TagName)
	if expectedVersion != "" && normalizeReleaseVersion(stagedVersion) != expectedVersion {
		return fmt.Errorf("validate %s binary: expected version %s, got %s", protocol, expectedVersion, stagedVersion)
	}
	if protocol == model.TrustTunnel {
		current, _ := binaryVersion(ctx, binary(protocol), spec.versionArgs)
		if externalBaseVersionNewer(current, stagedVersion) {
			return errors.New("refusing to downgrade TrustTunnel")
		}
		splitRequired, err := hasSavedTrustTunnelSplit()
		if err != nil {
			return err
		}
		// Every candidate must start the combined endpoint before it can
		// replace an installed executable. Keep the legacy split capability
		// gate until its saved listeners have a verified redirect path.
		if err := probeTrustTunnelCombined(ctx, stagedPath); err != nil {
			return fmt.Errorf("official TrustTunnel candidate rejected; existing binary preserved: %w", err)
		}
		if splitRequired {
			if TrustTunnelRedirectEnabled() {
				if err := validateSavedTrustTunnelRedirects(ctx); err != nil {
					return fmt.Errorf("TrustTunnel update rejected; existing binary preserved: %w", err)
				}
			} else if err := probeTrustTunnelQUICOnly(ctx, stagedPath); err != nil {
				return fmt.Errorf("saved split listeners require migration before switching to official TrustTunnel: %w", err)
			}
		}
	}
	if protocol == model.Pingtunnel && !pingtunnelVersionSupported(stagedVersion) {
		return fmt.Errorf("validate Pingtunnel binary: version %s is incompatible; require 3.0 or newer", stagedVersion)
	}

	target := filepath.Join(binDir, spec.binaryName)
	if protocol == model.TrustTunnel {
		return GetManager().replaceTrustTunnelBinary(ctx, stagedPath, target)
	}
	if err := os.Rename(stagedPath, target); err != nil {
		return fmt.Errorf("install %s: %w", protocol, err)
	}
	// Restart managed sidecars only after replacing their executable.
	// Standalone Hysteria does not affect native sing-box connections.
	if protocol != model.Hysteria {
		GetManager().StopProtocol(protocol)
	}
	return nil
}

func pickReleaseAsset(spec releaseSpec, release githubRelease, goarch string) (releaseAsset, error) {
	var expected string
	version := normalizeReleaseVersion(release.TagName)
	switch spec.protocol {
	case model.VetroffProxy:
		if goarch != "amd64" && goarch != "arm64" {
			return releaseAsset{}, fmt.Errorf("VetroffProxy requires Linux amd64/arm64")
		}
		expected = fmt.Sprintf("vetroff_%s_linux_%s.tar.gz", version, goarch)
	case model.Hysteria:
		switch goarch {
		case "amd64", "arm64":
			expected = "hysteria-linux-" + goarch
		default:
			return releaseAsset{}, fmt.Errorf("Hysteria2 is not published for linux/%s", goarch)
		}
	case model.Pingtunnel:
		switch goarch {
		case "amd64", "arm64":
			expected = fmt.Sprintf("pingtunnel_linux_%s.zip", goarch)
		default:
			return releaseAsset{}, fmt.Errorf("Pingtunnel is not published for linux/%s", goarch)
		}
	case model.TrustTunnel:
		arch := ""
		switch goarch {
		case "amd64":
			arch = "x86_64"
		case "arm64":
			arch = "aarch64"
		default:
			return releaseAsset{}, fmt.Errorf("TrustTunnel is not published for linux/%s", goarch)
		}
		expected = fmt.Sprintf("trusttunnel-v%s-linux-%s.tar.gz", version, arch)
	default:
		return releaseAsset{}, fmt.Errorf("unsupported external VPN protocol %q", spec.protocol)
	}
	for _, asset := range release.Assets {
		if asset.Name == expected && strings.TrimSpace(asset.URL) != "" {
			return asset, nil
		}
	}
	return releaseAsset{}, fmt.Errorf("release %s has no asset %s", release.TagName, expected)
}

func downloadReleaseAsset(ctx context.Context, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "3x-ui")
	resp, err := externalVPNDownloadClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("external VPN download returned %s", resp.Status)
	}
	if resp.ContentLength > maxExternalVPNArchiveSize {
		return fmt.Errorf("external VPN release archive exceeds %d MiB", maxExternalVPNArchiveSize>>20)
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(resp.Body, maxExternalVPNArchiveSize+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written > maxExternalVPNArchiveSize {
		return fmt.Errorf("external VPN release archive exceeds %d MiB", maxExternalVPNArchiveSize>>20)
	}
	return nil
}

func verifyReleaseDigest(path, digest string) error {
	digest = strings.TrimSpace(digest)
	if digest == "" {
		return nil
	}
	algorithm, expected, ok := strings.Cut(digest, ":")
	if !ok || !strings.EqualFold(strings.TrimSpace(algorithm), "sha256") {
		return fmt.Errorf("unsupported release digest %q", digest)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, strings.TrimSpace(expected)) {
		return fmt.Errorf("release digest mismatch")
	}
	return nil
}

func extractReleaseBinary(archivePath, dir, binaryName string) (string, error) {
	lower := strings.ToLower(archivePath)
	if strings.HasSuffix(lower, ".zip") {
		reader, err := zip.OpenReader(archivePath)
		if err != nil {
			return "", err
		}
		defer reader.Close()
		for _, file := range reader.File {
			if filepath.Base(file.Name) != binaryName || file.FileInfo().IsDir() {
				continue
			}
			source, err := file.Open()
			if err != nil {
				return "", err
			}
			path := filepath.Join(dir, binaryName+".extracted")
			err = copyExtractedBinary(path, source)
			source.Close()
			if err != nil {
				return "", err
			}
			return path, nil
		}
		return "", fmt.Errorf("%s binary not found in release archive", binaryName)
	}
	if !strings.HasSuffix(lower, ".tar.gz") && !strings.HasSuffix(lower, ".tgz") {
		return "", fmt.Errorf("unsupported release archive %s", filepath.Base(archivePath))
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return "", err
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if filepath.Base(header.Name) != binaryName || header.Typeflag != tar.TypeReg {
			continue
		}
		path := filepath.Join(dir, binaryName+".extracted")
		if err := copyExtractedBinary(path, tarReader); err != nil {
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("%s binary not found in release archive", binaryName)
}

func copyExtractedBinary(path string, source io.Reader) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(source, maxExternalVPNArchiveSize+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written > maxExternalVPNArchiveSize {
		return fmt.Errorf("external VPN binary exceeds %d MiB", maxExternalVPNArchiveSize>>20)
	}
	return nil
}

// Verify both architecture assets before exposing an official update.
func validateOfficialTrustTunnelRelease(spec releaseSpec, release githubRelease) error {
	if !externalStableTag.MatchString(release.TagName) {
		return errors.New("TrustTunnel release is not an official stable version tag")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		asset, err := pickReleaseAsset(spec, release, arch)
		if err != nil {
			return err
		}
		digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
		_, digestErr := hex.DecodeString(digest)
		expectedURL := "https://github.com/TrustTunnel/TrustTunnel/releases/download/" + release.TagName + "/" + asset.Name
		count := 0
		for _, other := range release.Assets {
			if other.Name == asset.Name {
				count++
			}
		}
		if !ok || len(digest) != 64 || digestErr != nil || asset.URL != expectedURL || count != 1 {
			return fmt.Errorf("official TrustTunnel %s archive has invalid provenance or SHA-256 metadata", arch)
		}
	}
	return nil
}

func validateSavedTrustTunnelRedirects(ctx context.Context) error {
	db := database.GetDB()
	if db == nil {
		return errors.New("cannot verify saved TrustTunnel listeners without database")
	}
	var rows []model.Inbound
	if err := db.WithContext(ctx).Where("protocol = ? AND node_id IS NULL", model.TrustTunnel).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var settings Settings
		if err := json.Unmarshal([]byte(row.Settings), &settings); err != nil {
			return err
		}
		if settings.TrustTunnelQUICBind == "" {
			continue
		}
		inst := Instance{ID: row.Id, Protocol: row.Protocol, Listen: row.Listen, Port: row.Port, Settings: settings, TrustTunnelQUICBind: settings.TrustTunnelQUICBind}
		if _, err := planTrustTunnelRedirect(inst); err != nil {
			return fmt.Errorf("saved TrustTunnel inbound %d: %w", row.Id, err)
		}
		// Check the future official runtime rather than the old executable's
		// split capability. Never swap on an unverified firewall backend.
		if err := checkTrustTunnelRedirectBind(inst.TrustTunnelQUICBind); err != nil {
			return err
		}
		if err := checkTrustTunnelRedirectFirewall(ctx); err != nil {
			return err
		}
	}
	return nil
}

func externalBaseVersionNewer(a, b string) bool {
	parse := func(version string) ([3]int, bool) {
		var n [3]int
		parts := strings.Split(strings.SplitN(normalizeReleaseVersion(version), "-", 2)[0], ".")
		if len(parts) != 3 {
			return n, false
		}
		for i, part := range parts {
			v, err := strconv.Atoi(part)
			if err != nil || v < 0 {
				return n, false
			}
			n[i] = v
		}
		return n, true
	}
	left, ok := parse(a)
	right, valid := parse(b)
	if !ok || !valid {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return left[i] > right[i]
		}
	}
	return false
}

func hasSavedTrustTunnelSplit() (bool, error) {
	db := database.GetDB()
	if db == nil {
		return false, errors.New("cannot verify saved TrustTunnel listeners without database")
	}
	var rows []model.Inbound
	if err := db.Where("protocol = ? AND node_id IS NULL", model.TrustTunnel).Find(&rows).Error; err != nil {
		return false, err
	}
	for _, row := range rows {
		var settings Settings
		if err := json.Unmarshal([]byte(row.Settings), &settings); err != nil {
			return false, fmt.Errorf("cannot validate saved TrustTunnel inbound %d", row.Id)
		}
		if settings.TrustTunnelQUICBind != "" {
			return true, nil
		}
	}
	return false, nil
}
