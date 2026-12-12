"""Regression tests for unmodified official Telemt artifacts and update failures."""
import hashlib
import importlib.util
import io
import os
from pathlib import Path
import re
import shlex
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("fetch_official_telemt", ROOT / "tools/telemt/fetch.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

def unprivileged_updater(source):
    """Exercise real file mutations in temp dirs without requiring root in CI.

    Production ownership and root checks remain unchanged. Fault-injection
    wrappers still exercise install/rename/chmod failures and rollback.
    """
    return (source.replace('[[ "$EUID" -eq 0 ]]', "true")
            .replace("-o root -g root", "")
            .replace("chown root:root", "true"))


class OfficialTelemtTests(unittest.TestCase):
    def release(self):
        names = list(module.ASSETS.values())
        return {"tag_name": "3.5.14", "published_at": "2026-10-05", "draft": False,
                "prerelease": False, "assets": [
                    {"name": n, "browser_download_url": module.PREFIX + "3.5.14/" + n}
                    for filename in names for n in (filename, filename + ".sha256")]}

    def test_resolve_only_stable_complete_official_releases(self):
        import json
        item = self.release()
        with patch.object(module, "fetch", side_effect=lambda *args: json.dumps(item).encode()):
            self.assertEqual(module.resolve()["tag_name"], "3.5.14")
            item["assets"].pop()
            with self.assertRaisesRegex(ValueError, "lacks"):
                module.resolve()
            item["assets"] = self.release()["assets"]
            item["tag_name"] = "3.5.14+3xui.1"
            with self.assertRaisesRegex(ValueError, "version"):
                module.resolve()

    def test_checksum_and_strict_tar_layout(self):
        with tempfile.TemporaryDirectory() as location:
            folder = Path(location)
            archive = folder / module.ASSETS["amd64"]
            with tarfile.open(archive, "w:gz") as tar:
                binary = b"\x7fELF\x02\x01" + b"\0" * 12 + b">\0"
                file = tarfile.TarInfo("telemt")
                file.size = len(binary)
                tar.addfile(file, io.BytesIO(binary))
            digest = hashlib.sha256(archive.read_bytes()).hexdigest()
            sidecar = folder / (archive.name + ".sha256")
            sidecar.write_text(digest + "  " + archive.name + "\n")
            module.verify(archive, sidecar, "sha256:" + digest)
            sidecar.write_text("0" * 64 + "  " + archive.name + "\n")
            with self.assertRaisesRegex(ValueError, "mismatch"):
                module.verify(archive, sidecar)
            sidecar.write_text(digest + "  other.tar.gz\n")
            with self.assertRaisesRegex(ValueError, "sidecar"):
                module.verify(archive, sidecar)

    def test_install_checks_architecture_and_rejects_unsafe_archives(self):
        item = self.release()
        for member_name in ("telemt", "../telemt"):
            with self.subTest(member=member_name), tempfile.TemporaryDirectory() as tmp:
                buf = io.BytesIO()
                binary = bytearray(20)
                binary[:6] = b"\x7fELF\x02\x01"
                binary[18:20] = (62).to_bytes(2, "little")
                with tarfile.open(fileobj=buf, mode="w:gz") as tar:
                    info = tarfile.TarInfo(member_name)
                    info.size = len(binary)
                    tar.addfile(info, io.BytesIO(binary))
                payload = buf.getvalue()
                archive_name = module.ASSETS["amd64"]
                hash_value = hashlib.sha256(payload).hexdigest()
                def fake_fetch(url, path):
                    data = payload if url.endswith(archive_name) else (hash_value + "  " + archive_name + "\n").encode()
                    Path(path).write_bytes(data)
                with patch.object(module, "fetch", side_effect=fake_fetch), patch.object(module.platform, "machine", return_value="unknown"):
                    if member_name != "telemt":
                        with self.assertRaisesRegex(ValueError, "unsafe"):
                            module.install(item, "amd64", Path(tmp))
                    else:
                        module.install(item, "amd64", Path(tmp))
                        self.assertEqual((Path(tmp) / "telemt").read_bytes(), bytes(binary))

UPDATER_CURL_STUB = """#!/bin/bash
set -eu
output=''
format=''
while (( $# )); do
    case "$1" in
        -o) output="$2"; shift 2 ;;
        -w) format="$2"; shift 2 ;;
        *) url="$1"; shift ;;
    esac
done
if [[ "$url" == "https://github.com/telemt/telemt/releases/latest" && "$format" == '%{url_effective}' ]]; then
    printf '%s' "https://github.com/telemt/telemt/releases/tag/3.5.14"
else
    cp "$SERVED/${url##*/}" "$output"
fi
"""


class TelemtUpdaterTests(unittest.TestCase):
    def test_scheduled_update_cannot_reinstall_removed_telemt(self):
        with tempfile.TemporaryDirectory() as path:
            root = Path(path)
            source = (ROOT / "internal/Telemt/telemt-update.sh").read_text().rsplit('main "$@"', 1)[0]
            for key, value in (("BIN", root / "telemt"), ("VERSION_FILE", root / "version")):
                source = re.sub("^" + key + "=.*$", key + "=" + shlex.quote(str(value)), source, flags=re.M)
            source = unprivileged_updater(source)
            source += '\nget_latest_tag() { return 1; }\nmain --update-only\n'
            script = root / "update.sh"
            script.write_text(source)
            result = subprocess.run(["bash", str(script)], capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertIn("skipping automatic update", result.stdout)
            self.assertTrue((root / "telemt-update.lock").exists())
            self.assertFalse((root / "telemt").exists())

    def test_bad_checksum_or_binary_version_preserves_running_proxy(self):
        for failure in ("checksum", "version", "checksum_other_file", "symlink"):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as path:
                root = Path(path)
                served = root / "served"
                served.mkdir()
                asset = served / "telemt-x86_64-linux-musl.tar.gz"
                with tarfile.open(asset, "w:gz") as tar:
                    payload = b"#!/bin/sh\necho telemt 3.5.14\n" if failure == "checksum_other_file" else b"#!/bin/sh\necho telemt 3.5.13\n"
                    info = tarfile.TarInfo("telemt")
                    if failure == "symlink":
                        info.type = tarfile.SYMTYPE
                        info.linkname = str(root / "telemt")
                        tar.addfile(info)
                    else:
                        info.size = len(payload)
                        tar.addfile(info, io.BytesIO(payload))
                digest = hashlib.sha256(asset.read_bytes()).hexdigest()
                checksum_name = asset.name
                if failure == "checksum_other_file":
                    # A valid checksum for an unrelated file must not approve
                    # the downloaded archive, even if its version is correct.
                    download = root / "download"
                    download.mkdir()
                    unrelated = download / "unrelated"
                    unrelated.write_bytes(b"not the release archive")
                    digest = hashlib.sha256(unrelated.read_bytes()).hexdigest()
                    checksum_name = unrelated.name
                (served / (asset.name + ".sha256")).write_text((("0" * 64) if failure == "checksum" else digest) + "  " + checksum_name + "\n")
                old_binary = root / "telemt"
                old = "#!/bin/sh\necho telemt 3.5.14+3xui.1\n"
                old_binary.write_text(old)
                old_binary.chmod(0o755)
                version = root / "version"
                version.write_text("3.5.14+3xui.1\n")
                source = (ROOT / "internal/Telemt/telemt-update.sh").read_text()
                for key, value in (("BIN", old_binary), ("VERSION_FILE", version), ("TMP_DIR", root / "download")):
                    source = re.sub("^" + key + "=.*$", key + "=" + shlex.quote(str(value)), source, flags=re.M)
                source = unprivileged_updater(source)
                script = root / "update.sh"
                script.write_text(source)
                bin = root / "stubs"
                bin.mkdir()
                (bin / "curl").write_text(UPDATER_CURL_STUB)
                (bin / "curl").chmod(0o755)
                (bin / "uname").write_text("#!/bin/sh\necho x86_64\n")
                (bin / "uname").chmod(0o755)
                (bin / "systemctl").write_text('#!/bin/sh\necho "$*" >> "$SERVICE_LOG"\n')
                (bin / "systemctl").chmod(0o755)
                result = subprocess.run(["bash", str(script)], capture_output=True, text=True,
                    env=dict(os.environ, PATH=str(bin) + ":" + os.environ["PATH"],
                             SERVED=str(served), SERVICE_LOG=str(root / "service-log")))
                self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                expected_error = {
                    "checksum": "FAILED",
                    "version": "binary version mismatch",
                    "checksum_other_file": "Invalid Telemt SHA256 sidecar",
                    "symlink": "Telemt archive entry must be a regular file",
                }
                self.assertIn(expected_error[failure], result.stdout + result.stderr)
                self.assertEqual(old_binary.read_text(), old)
                self.assertFalse((root / "service-log").exists(), result.stdout + result.stderr)


    def test_install_upgrade_and_no_downgrade(self):
        """The panel updater installs when absent, upgrades old builds, and leaves newer builds alone."""
        cases = [
            ("fresh", None, True),
            ("upgrade", "3.5.13", True),
            ("legacy-custom", "3.5.14+3xui.1", True),
            ("up-to-date", "3.5.14", False),
            ("newer", "3.6.0", False),
        ]
        for name, installed, changes in cases:
            with self.subTest(case=name), tempfile.TemporaryDirectory() as path:
                root = Path(path)
                served = root / "served"
                served.mkdir()
                asset = served / "telemt-x86_64-linux-musl.tar.gz"
                binary = b"#!/bin/sh\necho Telemt 3.5.14\n"
                with tarfile.open(asset, "w:gz") as tar:
                    info = tarfile.TarInfo("telemt")
                    info.size = len(binary)
                    tar.addfile(info, io.BytesIO(binary))
                (served / (asset.name + ".sha256")).write_text(
                    hashlib.sha256(asset.read_bytes()).hexdigest() + "  " + asset.name + "\n"
                )
                old_binary = root / "telemt"
                original = ("#!/bin/sh\necho Telemt " + installed + "\n").encode() if installed else None
                if original:
                    old_binary.write_bytes(original)
                    old_binary.chmod(0o755)
                version = root / "version"
                if installed:
                    version.write_text(installed + "\n")
                script = (ROOT / "internal/Telemt/telemt-update.sh").read_text()
                for key, value in (
                    ("BIN", old_binary), ("VERSION_FILE", version), ("TMP_DIR", root / "download")
                ):
                    script = re.sub("^" + key + "=.*$", key + "=" + shlex.quote(str(value)), script, flags=re.M)
                script = unprivileged_updater(script)
                path_script = root / "update.sh"
                path_script.write_text(script)
                stubs = root / "stubs"
                stubs.mkdir()
                commands = {
                    "curl": UPDATER_CURL_STUB,
                    "uname": "#!/bin/sh\necho x86_64\n",
                    "systemctl": '#!/bin/sh\necho "$*" >> "$SERVICE_LOG"\nexit 1\n',
                    "pgrep": "#!/bin/sh\nexit 1\n",
                }
                for command, body in commands.items():
                    target = stubs / command
                    target.write_text(body)
                    target.chmod(0o755)
                env = dict(os.environ, PATH=str(stubs) + ":" + os.environ["PATH"],
                           SERVED=str(served), SERVICE_LOG=str(root / "service-log"))
                result = subprocess.run(["bash", str(path_script)], capture_output=True, text=True, env=env)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                if changes:
                    self.assertEqual(old_binary.read_bytes(), binary, name)
                    self.assertEqual(version.read_text().strip(), "3.5.14", name)
                else:
                    self.assertEqual(old_binary.read_bytes(), original, name)
                    self.assertEqual(version.read_text().strip(), installed, name)
                self.assertFalse((root / "download").exists(), "temporary artifacts should be cleaned")

class ManagedTelemtUpdateTests(unittest.TestCase):
    def test_managed_failure_restores_binary_and_rechecks_previous_version(self):
        for fail in (False, True):
            with self.subTest(failed_start=fail), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                binary = root / "telemt"
                old = "#!/bin/sh\necho Telemt 3.5.13\n"
                binary.write_text(old)
                binary.chmod(0o755)
                version = root / "version"
                version.write_text("3.5.13\n")
                source = (ROOT / "internal/Telemt/telemt-update.sh").read_text()
                source = source.rsplit('main "$@"', 1)[0]
                for key, value in (("BIN", binary), ("VERSION_FILE", version)):
                    source = re.sub("^" + key + "=.*$", key + "=" + shlex.quote(str(value)), source, flags=re.M)
                source = unprivileged_updater(source)
                # Replace external downloads and process control, retaining the
                # actual install, transaction, persistent backup and rollback.
                source += r'''
get_latest_tag() { echo 3.5.14; }
arch_name() { echo x86_64; }
systemctl() { return 1; }
download_latest() {
  TMP_DIR="$(mktemp -d)"
  printf '#!/bin/sh\necho Telemt 3.5.14\n' > "$TMP_DIR/telemt"
  chmod 755 "$TMP_DIR/telemt"
}
snapshot_inbound_sidecars() { managed_configs=(managed-inbound); }
recycle_inbound_sidecars() { echo recycle >> "$TEST_LOG"; }
wait_for_inbound_sidecars() {
  echo "verify $1" >> "$TEST_LOG"
  [[ "$FAIL_NEW" != 1 || "$1" != 3.5.14 ]]
}
main
'''
                script = root / "update.sh"
                script.write_text(source)
                result = subprocess.run(["bash", str(script)], text=True, capture_output=True,
                                        env=dict(os.environ, TEST_LOG=str(root / "events"), FAIL_NEW=str(int(fail))))
                events = (root / "events").read_text()
                self.assertIn("verify 3.5.14", events)
                if fail:
                    self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertEqual(binary.read_text(), old)
                    self.assertEqual(version.read_text(), "3.5.13\n")
                    self.assertIn("verify 3.5.13", events)
                    self.assertEqual(events.count("recycle"), 2)
                else:
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertEqual(version.read_text(), "3.5.14\n")
                    self.assertEqual(Path(str(binary) + ".previous").read_text(), old)
                    self.assertEqual(Path(str(version) + ".previous").read_text(), "3.5.13\n")

    def test_write_failures_and_termination_restore_previous_installation(self):
        for fault in ("install", "rename", "version-mode", "terminate", "restore-error"):
            with self.subTest(fault=fault), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                binary, version = root / "telemt", root / "version"
                old = "#!/bin/sh\necho Telemt 3.5.13\n"
                binary.write_text(old)
                binary.chmod(0o755)
                version.write_text("3.5.13\n")
                source = (ROOT / "internal/Telemt/telemt-update.sh").read_text().rsplit('main "$@"', 1)[0]
                for key, value in (("BIN", binary), ("VERSION_FILE", version)):
                    source = re.sub("^" + key + "=.*$", key + "=" + shlex.quote(str(value)), source, flags=re.M)
                source = unprivileged_updater(source)
                source += r'''
get_latest_tag() { echo 3.5.14; }
arch_name() { echo x86_64; }
systemctl() { return 1; }
download_latest() {
  TMP_DIR="$(mktemp -d)"
  printf '#!/bin/sh\necho Telemt 3.5.14\n' > "$TMP_DIR/telemt"
  command chmod 755 "$TMP_DIR/telemt"
}
snapshot_inbound_sidecars() { managed_configs=(managed-inbound); }
recycle_inbound_sidecars() { return 0; }
install() {
  if [[ "$FAULT" == install && "${@: -1}" == "${BIN}.new" ]]; then return 1; fi
  command install "$@"
}
mv() {
  if [[ "$FAULT" == rename && "${@: -1}" == "$BIN" && ! -e "$FAULT_MARK" ]]; then
    touch "$FAULT_MARK"; return 1
  fi
  command mv "$@"
}
chmod() {
  if [[ "$FAULT" == version-mode && "${@: -1}" == "$VERSION_FILE"* ]]; then return 1; fi
  command chmod "$@"
}
cp() {
  if [[ "$FAULT" == restore-error && "${@: -1}" == "${BIN}.new" ]]; then return 1; fi
  command cp "$@"
}
wait_for_inbound_sidecars() {
  if [[ "$FAULT" == terminate && "$1" == 3.5.14 ]]; then kill -TERM "$$"; fi
  [[ "$FAULT" != restore-error || "$1" != 3.5.14 ]]
}
main
'''
                script = root / "update.sh"
                script.write_text(source)
                result = subprocess.run(["bash", str(script)], text=True, capture_output=True,
                                        env=dict(os.environ, FAULT=fault, FAULT_MARK=str(root / "fault-fired"), TMPDIR=str(root)))
                self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                if fault == "restore-error":
                    backups = list(root.rglob("previous-telemt"))
                    self.assertEqual(len(backups), 1, result.stdout + result.stderr)
                    self.assertEqual(backups[0].read_text(), old)
                    self.assertIn("backup retained", result.stdout)
                    continue
                self.assertEqual(binary.read_text(), old, result.stdout + result.stderr)
                self.assertEqual(version.read_text(), "3.5.13\n", result.stdout + result.stderr)

    def test_health_probe_is_local_authenticated_and_matches_running_version(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            config = root / "telemt.toml"
            source = (ROOT / "internal/Telemt/telemt-update.sh").read_text().rsplit('main "$@"', 1)[0]
            source += r'''
curl() {
  [[ "$*" == *"http://$TEST_LISTEN/v1/system/info"* ]] || return 1
  [[ "$*" != *abc123* ]] || return 1
  input="$(cat)"
  [[ "$input" == 'header = "Authorization: Bearer abc123"' ]] || return 1
  echo '{"data":{"version":"3.5.14"}}'
}
inbound_has_version "$TEST_CONFIG" "$TEST_VERSION"
'''
            script = root / "probe.sh"
            script.write_text(source)
            for listen, expected, success in (
                ("127.0.0.1:9091", "3.5.14", True),
                ("[::1]:9091", "3.5.14", True),
                ("127.0.0.1:9091", "3.5.13", False),
                ("192.0.2.1:9091", "3.5.14", False),
            ):
                config.write_text(f'[server.api]\nlisten = "{listen}"\nauth_header = "Bearer abc123"\n')
                result = subprocess.run(["bash", str(script)], text=True, capture_output=True,
                                        env=dict(os.environ, TEST_CONFIG=str(config), TEST_VERSION=expected, TEST_LISTEN=listen))
                self.assertEqual(result.returncode == 0, success, result.stdout + result.stderr)

if __name__ == "__main__":
    unittest.main()
