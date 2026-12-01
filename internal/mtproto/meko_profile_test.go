package mtproto

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMekoProfileMetadataAndLegacyDefault(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("telemt-1.toml", "# x-ui-meko-fix=1\n[server]\nport = 443\n")
	write("telemt-2.toml", "# x-ui-meko-fix=1\n# x-ui-meko-profile=zapret2-v3\n[server]\nport = 8443\n")
	write("telemt-3.toml", "[server]\nport = 9443\n")
	got, err := readMekoProfiles(dir)
	if err != nil || len(got) != 2 || got[443] != "meko-v3" || got[8443] != "zapret2-v3" {
		t.Fatalf("profile metadata: %v %v", got, err)
	}
	a := Instance{Id: 1, Port: 8443, MekoFix: true}
	b := a
	b.MekoProfile = "zapret2-v2"
	if a.structuralFingerprint() != b.structuralFingerprint() || a.mekoFingerprint() == b.mekoFingerprint() {
		t.Fatal("profile change must update firewall without restarting Telemt")
	}
	write("telemt-4.toml", "# x-ui-meko-fix=1\n# x-ui-meko-profile=zapret2-v2\n[server]\nport = 8443\n")
	if _, err := readMekoProfiles(dir); err == nil {
		t.Fatal("conflicting profiles accepted")
	}
}
