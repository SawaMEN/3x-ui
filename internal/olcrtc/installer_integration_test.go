package olcrtc

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdapterBuildFailureDoesNotDeployAndCleansWorkspace(t *testing.T) {
	root := t.TempDir()
	// Host commands are replaced with shell functions: this exercises the real
	// adapter's ordering and EXIT trap without installing anything on the host.
	script := "set -euo pipefail\n" + string(installerAdapter) + `
need_root() { :; }
install_packages() { :; }
managed_toolchain() { :; }
git() { :; }
cp() { :; }
managed_sources() { mkdir -p "$3/cmd/olcrtc-manager/web/dist"; touch "$3/cmd/olcrtc-manager/web/dist/index.html"; }
mktemp() { command mktemp -d "$TEST_ROOT/work.XXXXXX"; }
go() {
  [ "$1" = mod ] && return 0
  case "$PWD" in */panel) return 64;; esac
  build_mock_engine "$@"
}
build_mock_engine() {
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "-o" ]; then
      printf '#!/bin/sh\nprintf "olcrtc %%s\\n" "$OLCRTC_VERSION"\n' > "$2"
      chmod +x "$2"
      return
    fi
    shift
  done
}
install() { echo unexpected-deployment; return 99; }
OLCRTC_REPO=server
OLCRTC_REF=00189effcb03
export OLCRTC_VERSION=v0.17.0
PANEL_REPO=manager
PANEL_REF=main
CONFIG_DIR="$TEST_ROOT/config"
MANAGER_PATCH_PATH=unused
MANAGER_SAFETY_PATH=unused
main
`
	cmd := exec.Command("bash")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = append(os.Environ(), "TEST_ROOT="+root)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("build failure was ignored")
	}
	if strings.Contains(string(out), "unexpected-deployment") {
		t.Fatalf("deployed after failed build: %s", out)
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Fatalf("workspace leaked: %v, %v", files, err)
	}
	logPath := filepath.Join(root, "log")
	if err := os.WriteFile(logPath, out, 0o600); err != nil {
		t.Fatal(err)
	}
	got := installerFailure(exec.Command("bash", "-c", "exit 64").Run(), logPath).Error()
	if !strings.Contains(got, "build-manager") || !strings.Contains(got, "64") {
		t.Fatalf("bad diagnostic: %s", got)
	}
}

func TestInstallerStageRedactsArbitraryOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	for _, line := range []string{"Password: secret", "3XUI_OLCRTC_STAGE=secret"} {
		_ = os.WriteFile(path, []byte("3XUI_OLCRTC_STAGE=sources\n"+line+"\n"), 0o600)
		got := installerFailure(fmt.Errorf("failed"), path).Error()
		if strings.Contains(got, "secret") || !strings.Contains(got, "sources") {
			t.Fatalf("unsafe error: %s", got)
		}
	}
}

func TestBuiltRevisionPairValidation(t *testing.T) {
	for value, want := range map[string]bool{
		strings.Repeat("a", 40) + "|" + strings.Repeat("b", 40): true,
		"unknown|unknown": false, "": false, strings.Repeat("a", 40): false,
	} {
		if got := validRevisions(value); got != want {
			t.Fatalf("%q: %v", value, got)
		}
	}
}

func TestManagerClientDoesNotForwardAuthenticationOnRedirect(t *testing.T) {
	called := false
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, http.StatusFound) }))
	defer source.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, source.URL, nil)
	req.SetBasicAuth("admin", "secret")
	res, err := managerHTTPClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if called || res.StatusCode != http.StatusFound {
		t.Fatal("manager redirect was followed")
	}
}

// Only enabled on disposable systemd CI VMs. Exercises the same install()
// called by the panel, including environment, adapter and authenticated health.
func TestManagedInstallationSmoke(t *testing.T) {
	if os.Getenv("OLCRTC_RUN_INSTALL_SMOKE") != "1" {
		t.Skip("requires disposable root systemd VM")
	}
	if yes, reason := Supported(); !yes {
		t.Fatal(reason)
	}
	// The test runner itself needs Go caches, but the installer must establish
	// its own paths just as it must when x-ui is started by systemd.
	for _, key := range []string{"GOPATH", "GOCACHE", "GOMODCACHE"} {
		t.Setenv(key, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	if err := install(ctx); err != nil {
		t.Fatal(err)
	}
	if !installed() || readRevisions() != supportedRevision() {
		t.Fatal("installation or built revisions missing")
	}
	if err := waitForManager(ctx); err != nil {
		t.Fatal(err)
	}
	assertEngineArtifactRecord(t, engineRevisionPath, filepath.Join(binDir, "olcrtc"))
}

func TestMaintenanceRejectsClientOperations(t *testing.T) {
	operationMu.Lock()
	defer operationMu.Unlock()
	if _, err := Clients(); err == nil {
		t.Fatal("read allowed during deployment")
	}
	if _, err := CreateClient(context.Background(), ClientInput{}); err == nil {
		t.Fatal("mutation allowed during deployment")
	}
}

func TestDeploymentRollbackAndRecovery(t *testing.T) {
	for _, failure := range []string{"health", "first-install-health", "deploy", "crash", "success"} {
		t.Run(failure, func(t *testing.T) {
			root := t.TempDir()
			config := filepath.Join(root, "config")
			bin := filepath.Join(root, "bin")
			unit := filepath.Join(root, "unit")
			for _, p := range []string{config, bin, unit} {
				if err := os.Mkdir(p, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			files := []string{bin + "/olcrtc", bin + "/olcrtc-manager", config + "/config.json", config + "/panel.env", config + "/.3x-ui-revisions", unit + "/manager.service", config + "/.3x-ui-engine-revision"}
			if failure != "first-install-health" {
				for i, p := range files {
					if err := os.WriteFile(p, []byte(fmt.Sprintf("old-%d", i)), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			definitions := string(installerAdapter)
			mocks := `
need_root() { :; }
install_packages() { :; }
managed_toolchain() { :; }
managed_sources() { mkdir -p "$3/cmd/olcrtc-manager/web/dist"; touch "$3/cmd/olcrtc-manager/web/dist/index.html"; }
git() { :; }
go() {
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "-o" ]; then
      printf '#!/bin/sh\nprintf "olcrtc %%s\\n" "$OLCRTC_VERSION"\n' > "$2"
      chmod +x "$2"
      return
    fi
    shift
  done
}
systemctl() {
  printf '%s\n' "$*" >> "$TEST_ROOT/systemctl.log"
  if [ "$FAILURE" = first-install-health ]; then
    case "$1" in
      is-active|is-enabled) return 1 ;;
      disable) test -f "$MANAGED_SERVICE_PATH" || return 1 ;;
    esac
  fi
}
write_config_if_missing() { printf 'new-config' > "$CONFIG_PATH"; }
write_panel_env_if_missing() { printf 'new-env' > "$PANEL_ENV_PATH"; }
install_service() { printf 'new-unit' > "$MANAGED_SERVICE_PATH"; }
install() { if [ "$FAILURE" = deploy ] && [ "${@: -1}" = "$MANAGED_BIN_DIR/olcrtc-manager.new" ]; then return 64; fi; command install "$@"; }
manager_ready() { case "$FAILURE" in health|first-install-health) return 1;; crash) kill -KILL $$;; *) return 0;; esac; }
`
			env := append(os.Environ(), "TEST_ROOT="+root, "FAILURE="+failure, "CONFIG_DIR="+config, "CONFIG_PATH="+config+"/config.json", "PANEL_ENV_PATH="+config+"/panel.env", "MANAGED_BIN_DIR="+bin, "MANAGED_SERVICE_PATH="+files[5], "OLCRTC_VERSION="+serverVersion, "MANAGER_PATCH_PATH="+root+"/patch", "MANAGER_SAFETY_PATH="+root+"/safety", "PANEL_REF="+managerRevision, "OLCRTC_REF="+serverRevision, "PANEL_REPO=manager", "OLCRTC_REPO=server", "MANAGER_PATCH_VERSION="+managerPatchVersion)
			_ = os.WriteFile(root+"/safety", []byte("package main"), 0o600)
			cmd := exec.Command("bash")
			cmd.Env = env
			cmd.Stdin = strings.NewReader("set -euo pipefail\n" + definitions + mocks + "\nmain\n")
			out, err := cmd.CombinedOutput()
			if failure == "success" {
				if err != nil {
					t.Fatalf("install: %v: %s", err, out)
				}
				assertEngineArtifactRecord(t, files[6], files[0])
			} else if err == nil {
				t.Fatal("failure ignored")
			}
			if failure == "crash" {
				// Simulate restarting the panel after SIGKILL/power loss: recovery uses the
				// durable snapshot, not local variables in the terminated process.
				cmd = exec.Command("bash")
				cmd.Env = env
				cmd.Stdin = strings.NewReader("set -euo pipefail\n" + definitions + mocks + "\ntransaction=\"$CONFIG_DIR/.3x-ui-transaction\"\nrecover_install\n")
				if out, err = cmd.CombinedOutput(); err != nil {
					t.Fatalf("recovery: %v: %s", err, out)
				}
			}
			if failure == "first-install-health" {
				for _, path := range files {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatalf("failed first install left %s: %v", path, err)
					}
				}
				log, err := os.ReadFile(filepath.Join(root, "systemctl.log"))
				if err != nil || !strings.Contains(string(log), "disable olcrtc-manager") {
					t.Fatalf("failed first install left the unit enabled: %s (%v)", log, err)
				}
			} else if failure != "success" {
				for i, p := range files {
					b, err := os.ReadFile(p)
					if err != nil || string(b) != fmt.Sprintf("old-%d", i) {
						t.Fatalf("%s was not restored: %q, %v", p, b, err)
					}
				}
			}
			if _, err := os.Stat(config + "/.3x-ui-transaction"); !os.IsNotExist(err) {
				t.Fatal("transaction not cleaned")
			}
		})
	}
}

func TestManagedBuildWithoutHomeOrGoCaches(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("Go compiler required")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/olcrtc-build\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() { println(\"home-independent\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	definitions := string(installerAdapter)
	script := "set -euo pipefail\n" + definitions + `
managed_build_environment "$(go env GOHOSTARCH)" "$TEST_ROOT/cache"
cd "$TEST_ROOT"
go build -p "$GO_BUILD_P" -o "$TEST_ROOT/hello" .
"$TEST_ROOT/hello"
`
	// Obtain host architecture before removing the caller's Go environment.
	arch, err := exec.Command("go", "env", "GOHOSTARCH").Output()
	if err != nil {
		t.Fatal(err)
	}
	script = strings.Replace(script, "$(go env GOHOSTARCH)", strings.TrimSpace(string(arch)), 1)
	cmd := exec.Command("bash")
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if key != "HOME" && !strings.HasPrefix(key, "GO") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "TEST_ROOT="+root, "GOFLAGS=-invalid-flag", "GOOS=plan9", "GOARCH=mips", "GOMEMLIMIT=invalid")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "home-independent") {
		t.Fatalf("home-independent build: %v: %s", err, out)
	}
}

func TestInstallerBuildDiagnosticsDoNotExposeRawOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	for marker, hint := range map[string]string{
		"go: module cache not found: neither GOMODCACHE nor GOPATH is set": "Go cache paths",
		"compile: signal: killed": "memory",
		"no space left on device": "disk space",
	} {
		if err := os.WriteFile(path, []byte("3XUI_OLCRTC_STAGE=build-server\n"+marker+"\nPassword: secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := installerFailure(fmt.Errorf("exit status 1"), path).Error()
		if !strings.Contains(got, hint) || strings.Contains(got, "secret") {
			t.Fatalf("unexpected diagnostic: %s", got)
		}
	}
}

func TestDependencyDownloadRetriesWithoutRetryingBuild(t *testing.T) {
	for _, fail := range []bool{false, true} {
		root := t.TempDir()
		definitions := string(installerAdapter)
		script := "set -euo pipefail\n" + definitions + `
sleep() { :; }
go() {
  [ "$*" = 'mod download' ] || exit 99
  local attempt=0
  [ ! -f "$TEST_ROOT/attempts" ] || attempt="$(cat "$TEST_ROOT/attempts")"
  attempt=$((attempt + 1))
  printf '%s' "$attempt" > "$TEST_ROOT/attempts"
  [ "$attempt" -ge 3 ] && [ "$FAIL" = false ]
}
managed_dependencies "$TEST_ROOT"
`
		cmd := exec.Command("bash")
		cmd.Env = append(os.Environ(), "TEST_ROOT="+root, fmt.Sprintf("FAIL=%v", fail))
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		if (err != nil) != fail {
			t.Fatalf("dependency retry result: %v: %s", err, out)
		}
		attempts, err := os.ReadFile(filepath.Join(root, "attempts"))
		if err != nil || string(attempts) != "3" {
			t.Fatalf("expected three bounded attempts: %s: %v", attempts, err)
		}
	}
}

// Exercise the installed Manager's actual configuration and authenticated
// status API on a disposable CI VM. Rehearse data migration and recovery
// in isolated temporary directories; never switch services or start rooms.
func TestManagedMigrationDataSmoke(t *testing.T) {
	if os.Getenv("OLCRTC_RUN_INSTALL_SMOKE") != "1" {
		t.Skip("requires disposable root systemd VM with installed Manager")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	before, err := loadRoomDocument(configPath)
	if err != nil {
		t.Fatal(err)
	}
	status := GetStatus(ctx)
	if !status.Installed || !status.Managed || !status.Running || status.Busy {
		t.Fatal("installed Manager is not ready for the migration rehearsal")
	}
	check := status.MigrationCheck
	if check == nil || !check.Available || !check.ConfigCompatible || check.Clients != 0 || check.Locations != 0 {
		t.Fatal("expected a compatible empty configuration on the disposable VM")
	}
	live, err := Live(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if live.Clients == nil || len(live.Clients) != 0 || live.RunningCount != 0 || live.PeerCount != 0 {
		t.Fatal("unexpected initial live status on the disposable VM")
	}
	root := t.TempDir()
	store, report, err := prepareNativeMigrationCopy(ctx, configPath, filepath.Join(root, "staged"), before)
	if err != nil {
		t.Fatal(err)
	}
	if !report.ready() || report.clients != check.Clients || report.locations != check.Locations {
		t.Fatal("staged migration and live preflight disagree")
	}
	recoveryDir := filepath.Join(root, "backup")
	if err := os.Mkdir(recoveryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(recoveryDir, "recovery.json")
	unchanged, err := store.prepareNativeRollbackSnapshot(ctx, before, backup)
	if err != nil || !unchanged {
		t.Fatalf("migration recovery snapshot failed: %v", err)
	}
	recovered, err := recoverNativeAccounting(ctx, backup, filepath.Join(root, "restored"))
	if err != nil {
		t.Fatal(err)
	}
	if err := before.verifySnapshot(recovered.path); err != nil {
		t.Fatal(err)
	}
	if err := before.verifySnapshot(store.path); err != nil {
		t.Fatal(err)
	}
	after, err := loadRoomDocument(configPath)
	if err != nil || string(after.source) != string(before.source) {
		t.Fatal("migration rehearsal modified the installed Manager configuration")
	}
	status = GetStatus(ctx)
	if !status.Running || !status.Managed {
		t.Fatal("migration rehearsal interrupted the installed service")
	}
}

// Exercise the real Manager's serialization of a limited, expired client.
// The fixture is loopback-only and must remain inactive throughout. This
// is a data migration rehearsal, not a cutover or a live traffic test.
func TestManagedMigrationLimitedClientSmoke(t *testing.T) {
	if os.Getenv("OLCRTC_RUN_INSTALL_SMOKE") != "1" {
		t.Skip("requires disposable root systemd VM with installed Manager")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	status := GetStatus(ctx)
	check := status.MigrationCheck
	if !status.Running || !status.Managed || status.Busy || check == nil || !check.Available ||
		check.Clients != 0 || check.Locations != 0 {
		t.Fatal("limited-client rehearsal requires a clean disposable installation")
	}
	const id = "migration-smoke-expired"
	quota := Quota{SpeedMbps: 3, TrafficGB: 2, ExpiresAt: "2000-01-01"}
	input := ClientInput{
		ClientID: id, Carrier: "jitsi", Transport: "datachannel",
		RoomID: "https://127.0.0.1:1/migration-smoke", DNS: "127.0.0.1:53",
		Quota: &quota, Options: &RoomOptions{},
	}
	created, err := CreateClient(ctx, input)
	if err != nil {
		t.Fatal("cannot create inactive migration fixture")
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if err := DeleteClient(cleanupCtx, id); err != nil {
			t.Error("cannot remove inactive migration fixture")
		}
	})
	before, err := loadRoomDocument(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.config.Clients) != 1 {
		t.Fatal("unexpected saved client count")
	}
	client := before.config.Clients[0]
	if client.ID != id || client.Quota != quota || len(client.Locations) != 1 ||
		client.Locations[0].Endpoint.Key != created.Key {
		t.Fatal("Manager did not retain the fixture identity or quota")
	}
	status = GetStatus(ctx)
	check = status.MigrationCheck
	if check == nil || !check.Available ||
		check.Clients != 1 || check.Locations != 1 || check.Limited != 1 ||
		check.Inactive != 1 || check.Invalid != 0 {
		t.Fatalf("preflight failed to identify an inactive limited client: %+v", check)
	}
	if check.ConfigCompatible != nativeMigrationCanActivate(before) {
		t.Fatal("preflight compatibility disagrees with native activation validation")
	}
	live, err := Live(ctx)
	if err != nil || live.RunningCount != 0 || live.PeerCount != 0 {
		t.Fatal("expired migration fixture must not have a running room")
	}
	root := t.TempDir()
	store, report, err := prepareNativeMigrationCopy(ctx, configPath, filepath.Join(root, "staged"), before)
	if err != nil {
		t.Fatal(err)
	}
	if report.ready() || report.limited != 1 || report.inactive != 1 {
		t.Fatal("staging must not authorize activation of the limited client")
	}
	recoveryDir := filepath.Join(root, "backup")
	if err := os.Mkdir(recoveryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(recoveryDir, "recovery.json")
	unchanged, err := store.prepareNativeRollbackSnapshot(ctx, before, backup)
	if err != nil || !unchanged {
		t.Fatal("failed to snapshot limited client")
	}
	restored, err := recoverNativeAccounting(ctx, backup, filepath.Join(root, "restored"))
	if err != nil {
		t.Fatal(err)
	}
	if err := before.verifySnapshot(restored.path); err != nil {
		t.Fatal(err)
	}
	after, err := loadRoomDocument(configPath)
	if err != nil || string(after.source) != string(before.source) {
		t.Fatal("migration rehearsal changed the original limited client")
	}
	live, err = Live(ctx)
	if err != nil || live.RunningCount != 0 || live.PeerCount != 0 {
		t.Fatal("migration rehearsal activated an expired room")
	}
}

func TestEngineBuildDoesNotRequireManagerSources(t *testing.T) {
	for _, version := range []string{serverVersion, "unexpected-version"} {
		t.Run(version, func(t *testing.T) {
			root := t.TempDir()
			script := string(installerAdapter) + `
mkdir -p "$TEST_ROOT/server"
managed_dependencies() {
  [ "$1" = "$TEST_ROOT/server" ]
}
go() {
  [ "$PWD" = "$TEST_ROOT/server" ] || return 99
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "-o" ]; then
      printf '#!/bin/sh\nprintf "olcrtc %%s\\n" "$TEST_VERSION"\n' > "$2"
      chmod +x "$2"
      return
    fi
    shift
  done
  return 99
}
systemctl() { return 99; }
build_engine "$TEST_ROOT/server" "$TEST_ROOT/olcrtc"
`
			cmd := exec.Command("bash")
			cmd.Env = append(os.Environ(), "TEST_ROOT="+root, "TEST_VERSION="+version,
				"OLCRTC_VERSION="+serverVersion, "OLCRTC_REF="+serverRevision)
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			if (err == nil) != (version == serverVersion) {
				t.Fatalf("unexpected engine build result: %v: %s", err, out)
			}
			if !strings.Contains(string(out), "3XUI_OLCRTC_STAGE=build-server") {
				t.Fatal("engine build stage was not reported")
			}
			if _, err := os.Stat(filepath.Join(root, "olcrtc")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "panel")); !os.IsNotExist(err) {
				t.Fatal("engine build created Manager sources")
			}
		})
	}
}

func assertEngineArtifactRecord(t *testing.T, recordPath, binaryPath string) {
	t.Helper()
	record, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%s|%x\n", serverRevision, sha256.Sum256(binary))
	if string(record) != want {
		t.Fatal("engine revision record does not match deployed artifact")
	}
	info, err := os.Stat(recordPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("engine revision record is not private")
	}
}

func TestEngineOnlyDeploymentPreservesManagerAndRollsBack(t *testing.T) {
	for _, scenario := range []string{"success", "health", "incompatible"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			for _, name := range []string{"bin", "config", "unit", "work"} {
				if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			oldRevision := strings.Repeat("a", 40)
			previous := managerRevision + "|" + oldRevision + "|" + managerPatchVersion
			if scenario == "incompatible" {
				previous = oldRevision + "|" + oldRevision + "|" + managerPatchVersion
			}
			files := map[string]string{
				"bin/olcrtc": "old-engine", "bin/olcrtc-manager": "old-manager",
				"config/config.json": "old-clients", "config/panel.env": "old-env",
				"unit/manager.service":          "old-unit",
				"config/.3x-ui-revisions":       previous + "\n",
				"config/.3x-ui-engine-revision": "old-record",
			}
			for name, data := range files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			script := string(installerAdapter) + `
work="$TEST_ROOT/work"
transaction="$CONFIG_DIR/.3x-ui-transaction"
trap 'finish_install $?' EXIT
systemctl() { printf '%s\n' "$*" >> "$TEST_ROOT/systemctl.log"; }
manager_ready() { [ "$SCENARIO" != health ]; }
printf '#!/bin/sh\nprintf "olcrtc %%s\\n" "$OLCRTC_VERSION"\n' > "$work/olcrtc"
chmod 0755 "$work/olcrtc"
deploy_engine_only "$work/olcrtc"
`
			cmd := exec.Command("bash")
			cmd.Env = append(os.Environ(),
				"TEST_ROOT="+root, "SCENARIO="+scenario,
				"CONFIG_DIR="+root+"/config", "CONFIG_PATH="+root+"/config/config.json",
				"PANEL_ENV_PATH="+root+"/config/panel.env", "MANAGED_BIN_DIR="+root+"/bin",
				"MANAGED_SERVICE_PATH="+root+"/unit/manager.service",
				"OLCRTC_VERSION="+serverVersion, "OLCRTC_REF="+serverRevision,
				"PANEL_REF="+managerRevision, "MANAGER_PATCH_VERSION="+managerPatchVersion)
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			if (err == nil) != (scenario == "success") {
				t.Fatalf("unexpected deployment result: %v: %s", err, out)
			}
			for name, data := range files {
				if scenario == "success" && (name == "bin/olcrtc" || strings.HasPrefix(name, "config/.3x-ui-")) {
					continue
				}
				got, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || string(got) != data {
					t.Fatalf("unexpected change to %s: %v", name, err)
				}
			}
			if scenario == "success" {
				assertEngineArtifactRecord(t, root+"/config/.3x-ui-engine-revision", root+"/bin/olcrtc")
				record, err := os.ReadFile(root + "/config/.3x-ui-revisions")
				if err != nil || strings.TrimSpace(string(record)) != supportedRevision() {
					t.Fatal("engine-only deployment did not update revision")
				}
			}
			if scenario == "incompatible" {
				if _, err := os.Stat(root + "/systemctl.log"); !os.IsNotExist(err) {
					t.Fatal("incompatible installation touched the service")
				}
			}
			if _, err := os.Stat(root + "/config/.3x-ui-transaction"); !os.IsNotExist(err) {
				t.Fatal("transaction not cleaned")
			}
		})
	}
}

func TestAutomaticEngineUpdateSelection(t *testing.T) {
	for _, scenario := range []string{"current-manager", "old-manager", "missing-record", "bad-record", "stopped", "current-engine"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			for _, name := range []string{"bin", "config", "unit"} {
				if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			script := string(installerAdapter) + `
old_engine=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
old_manager="$PANEL_REF"
[ "$SCENARIO" != old-manager ] || old_manager="$old_engine"
[ "$SCENARIO" != current-engine ] || old_engine="$OLCRTC_REF"
printf '%s|%s|%s\n' "$old_manager" "$old_engine" "$MANAGER_PATCH_VERSION" > "$CONFIG_DIR/.3x-ui-revisions"
printf 'old-engine' > "$MANAGED_BIN_DIR/olcrtc"
printf 'old-manager' > "$MANAGED_BIN_DIR/olcrtc-manager"
chmod 0755 "$MANAGED_BIN_DIR/olcrtc" "$MANAGED_BIN_DIR/olcrtc-manager"
touch "$CONFIG_PATH" "$PANEL_ENV_PATH"
printf 'ExecStart=%s/olcrtc-manager -config %s\n' "$MANAGED_BIN_DIR" "$CONFIG_PATH" > "$MANAGED_SERVICE_PATH"
digest="$(sha256sum "$MANAGED_BIN_DIR/olcrtc")"
if [ "$SCENARIO" != missing-record ]; then
  printf '%s|%s\n' "$old_engine" "${digest%% *}" > "$CONFIG_DIR/.3x-ui-engine-revision"
fi
if [ "$SCENARIO" = bad-record ]; then
  printf 'invalid' > "$CONFIG_DIR/.3x-ui-engine-revision"
fi
systemctl() { [ "$SCENARIO" != stopped ]; }
if can_update_engine_only; then
  printf 'engine-only\n'
else
  printf 'full\n'
fi
`
			cmd := exec.Command("bash")
			cmd.Env = append(os.Environ(),
				"SCENARIO="+scenario, "CONFIG_DIR="+root+"/config",
				"CONFIG_PATH="+root+"/config/config.json", "PANEL_ENV_PATH="+root+"/config/panel.env",
				"MANAGED_BIN_DIR="+root+"/bin", "MANAGED_SERVICE_PATH="+root+"/unit/manager.service",
				"OLCRTC_REF="+serverRevision, "PANEL_REF="+managerRevision,
				"MANAGER_PATCH_VERSION="+managerPatchVersion)
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			want := "full"
			if scenario == "current-manager" {
				want = "engine-only"
			}
			if err != nil || strings.TrimSpace(string(out)) != want {
				t.Fatalf("unexpected update selection: %v: %s", err, out)
			}
		})
	}
}
