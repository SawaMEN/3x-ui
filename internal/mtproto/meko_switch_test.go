package mtproto

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMekoAtomicProfileSwitch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux nftables helper")
	}
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock unavailable")
	}
	dir := t.TempDir()
	data, err := os.ReadFile("../Telemt/telemt-meko-fix.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "/run/lock/x-ui-telemt-meko.lock", filepath.Join(dir, "lock"))
	script = strings.ReplaceAll(script, "/etc/x-ui/telemt-meko-fix.env", filepath.Join(dir, "env"))
	script = strings.ReplaceAll(script, "/usr/local/x-ui/bin/mtproto/telemt-*.toml", filepath.Join(dir, "telemt-*.toml"))
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("helper", script, 0o700)
	write("telemt-1.toml", "# x-ui-meko-fix=1\n[server]\nport = 443\n", 0o600)
	write("telemt-2.toml", "# x-ui-meko-fix=1\n# x-ui-meko-profile=zapret2-v3\n[server]\nport = 8443\n", 0o600)
	write("iptables", "#!/bin/sh\nexit 1\n", 0o700)
	write("nft", `#!/bin/bash
case "$*" in
 'list table inet xui_telemt_meko') exit 0 ;;
 '-n list set inet xui_telemt_zapret2 ports') echo 'elements = { 8443 }' ;;
 '-c -f '*) cat "$3" > "$MEKO_TEST_DIR/check"; [[ "${FAIL_CHECK:-0}" == 0 ]] ;;
 '-f '*) cat "$2" > "$MEKO_TEST_DIR/commit" ;;
 *) exit 1 ;;
esac
`, 0o700)
	run := func(fail string) error {
		cmd := exec.Command("bash", filepath.Join(dir, "helper"), "switch-nft")
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "MEKO_TEST_DIR="+dir, "TELEMT_MEKO_SWITCH_PORTS=8443", "FAIL_CHECK="+fail)
		cmd.Stdin = strings.NewReader("add table inet xui_telemt_zapret2\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("%s", out)
		}
		return err
	}
	if err := run("1"); err == nil {
		t.Fatal("failed preflight reported success")
	}
	if _, err := os.Stat(filepath.Join(dir, "commit")); !os.IsNotExist(err) {
		t.Fatal("failed preflight changed live firewall")
	}
	if err := run("0"); err != nil {
		t.Fatal(err)
	}
	batch, err := os.ReadFile(filepath.Join(dir, "commit"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(batch)
	if !strings.Contains(s, "ports { 443 }") || !strings.Contains(s, "add table inet xui_telemt_zapret2") || strings.Contains(s, "tcp dport 8443 ") {
		t.Fatalf("profile overlap: %s", s)
	}
}

func TestMekoMigratesLegacyBeforeAdvancedSwitch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux nftables helper")
	}
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock unavailable")
	}
	dir := t.TempDir()
	data, err := os.ReadFile("../Telemt/telemt-meko-fix.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "/run/lock/x-ui-telemt-meko.lock", filepath.Join(dir, "lock"))
	script = strings.ReplaceAll(script, "/etc/x-ui/telemt-meko-fix.env", filepath.Join(dir, "env"))
	script = strings.ReplaceAll(script, "/usr/local/x-ui/bin/mtproto/telemt-*.toml", filepath.Join(dir, "telemt-*.toml"))
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("helper", script, 0o700)
	write("telemt-1.toml", "# x-ui-meko-fix=1\n# x-ui-meko-profile=auto\n[server]\nport = 8443\n", 0o600)
	write("legacy", "", 0o600)
	write("iptables", `#!/bin/bash
case "$*" in
 *'-S TELEMT_MEKO') test -e "$MEKO_TEST_DIR/legacy" ;;
 *'-S TELEMT_MEKO_MARK') exit 1 ;;
 *'-C INPUT -j TELEMT_MEKO') test -e "$MEKO_TEST_DIR/jump" ;;
 *'-D INPUT -j TELEMT_MEKO') rm -f "$MEKO_TEST_DIR/jump" ;;
 *'-F TELEMT_MEKO') test -e "$MEKO_TEST_DIR/migrated" ;;
 *'-X TELEMT_MEKO') rm -f "$MEKO_TEST_DIR/legacy" ;;
 *) exit 1 ;;
esac
`, 0o700)
	write("jump", "", 0o600)
	write("nft", `#!/bin/bash
case "$*" in
 'list table inet xui_telemt_meko') test -e "$MEKO_TEST_DIR/migrated" ;;
 '-n list set inet xui_telemt_zapret2 ports') exit 1 ;;
 '-f -') cat > "$MEKO_TEST_DIR/migration"; [[ "${FAIL_MIGRATION:-0}" == 0 ]] || exit 1; touch "$MEKO_TEST_DIR/migrated" ;;
 '-c -f '*) test ! -e "$MEKO_TEST_DIR/legacy" ;;
 '-f '*) cat "$2" > "$MEKO_TEST_DIR/commit" ;;
 *) exit 1 ;;
esac
`, 0o700)
	run := func(fail string) error {
		cmd := exec.Command("bash", filepath.Join(dir, "helper"), "switch-nft")
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "MEKO_TEST_DIR="+dir, "TELEMT_MEKO_SWITCH_PORTS=8443", "FAIL_MIGRATION="+fail)
		cmd.Stdin = strings.NewReader("add table inet xui_telemt_zapret2\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("%s", out)
		}
		return err
	}
	if err := run("1"); err == nil {
		t.Fatal("failed migration reported success")
	}
	if _, err := os.Stat(filepath.Join(dir, "legacy")); err != nil {
		t.Fatal("failed migration removed legacy rules")
	}
	if _, err := os.Stat(filepath.Join(dir, "commit")); !os.IsNotExist(err) {
		t.Fatal("advanced rules applied after failed migration")
	}
	if err := run("0"); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile(filepath.Join(dir, "migration"))
	if err != nil || !strings.Contains(string(migration), "ports { 8443 }") {
		t.Fatalf("migration must retain V3 until switch: %s %v", migration, err)
	}
	commit, err := os.ReadFile(filepath.Join(dir, "commit"))
	if err != nil || strings.Contains(string(commit), "tcp dport 8443 ") || !strings.Contains(string(commit), "add table inet xui_telemt_zapret2") {
		t.Fatalf("unexpected commit: %s %v", commit, err)
	}
}
