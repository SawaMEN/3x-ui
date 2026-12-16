package olcrtc

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
