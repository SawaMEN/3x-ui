package service

import (
	"slices"
	"testing"
)

func TestAntiDPISharedIngressInstallCommands(t *testing.T) {
	for _, manager := range []string{"apt-get", "dnf", "yum", "pacman", "zypper"} {
		commands, err := sharedIngressInstallCommands(manager)
		if err != nil || len(commands) == 0 {
			t.Fatalf("%s: %v", manager, err)
		}
		last := commands[len(commands)-1]
		if last[len(last)-1] != "haproxy" {
			t.Fatalf("unexpected package command: %v", last)
		}
		if manager == "pacman" && (slices.Contains(last, "-Sy") || slices.Contains(last, "-Syu")) {
			t.Fatalf("unexpected system upgrade: %v", last)
		}
	}
	for _, manager := range []string{"", "apk", "sh", "curl"} {
		if _, err := sharedIngressInstallCommands(manager); err == nil {
			t.Fatalf("unsupported installer accepted: %s", manager)
		}
	}
}
