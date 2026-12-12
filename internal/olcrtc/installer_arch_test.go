package olcrtc

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestManagedInstallerPackages(t *testing.T) {
	for name, want := range map[string]string{
		"apt":    "apt-get -o DPkg::Lock::Timeout=60 install -y --no-install-recommends",
		"pacman": "pacman -S --noconfirm --needed",
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("bash")
			cmd.Env = append(os.Environ(), "OLCRTC_PACKAGE_MANAGER="+name)
			cmd.Stdin = strings.NewReader(string(installerAdapter) + `
apt-get() { printf 'apt-get %s\n' "$*"; }
pacman() { printf 'pacman %s\n' "$*"; }
install_packages
`)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("managed installer: %v: %s", err, out)
			}
			for _, fragment := range []string{want, "ca-certificates curl git tar", "iproute2 iptables"} {
				if !strings.Contains(string(out), fragment) {
					t.Fatalf("missing %q in %s", fragment, out)
				}
			}
			if strings.Contains(string(out), "pacman -Sy") {
				t.Fatal("package script must not trigger a partial system upgrade")
			}
		})
	}
}

func TestArchRuntimeDetectsPacman(t *testing.T) {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		t.Skip("OS release information is unavailable")
	}
	if !bytes.Contains(data, []byte("ID=arch\n")) {
		t.Skip("Arch Linux specific test")
	}
	if got := installerPackageManager(); got != "pacman" {
		t.Fatalf("expected Arch package manager pacman, got %q", got)
	}
}
