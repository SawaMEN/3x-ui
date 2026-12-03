#!/usr/bin/env python3
"""Explicit systemd owner-core switch with a retained rollback snapshot."""
import argparse
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile

spec = importlib.util.spec_from_file_location(
    "fetch_vetroff", Path(__file__).with_name("fetch-vetroff-core.py"))
fetch = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fetch)


def sha(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def regular(path):
    return path.is_file() and not path.is_symlink()


def atomic_copy(source, destination):
    fd, name = tempfile.mkstemp(prefix=".vetroff-copy-", dir=destination.parent)
    os.close(fd)
    temporary = Path(name)
    try:
        shutil.copy2(source, temporary)
        with temporary.open("rb") as stream:
            os.fsync(stream.fileno())
        os.replace(temporary, destination)
    finally:
        temporary.unlink(missing_ok=True)


class Manager:
    def __init__(self, root, bin_dir, arch):
        self.root, self.bin = root, bin_dir
        self.binary = f"vetroff-core-linux-{arch}"
        self.legacy = f"hiddify-core-linux-{arch}"
        self.arch = arch
        self.snapshot = root / ".vetroff-rollback"
        self.assets = (self.binary, self.binary + ".sha256", "libcronet.so",
                       "libcronet.so.sha256", "vetroff-release.json", "owner-core")

    def systemctl(self, *args, check=True):
        return subprocess.run(["systemctl", *args], check=check, timeout=90)

    def running(self, binary):
        expected = str(self.bin / binary)
        for process in Path("/proc").glob("[0-9]*/exe"):
            try:
                if os.readlink(process).removesuffix(" (deleted)") == expected:
                    return True
            except OSError:
                continue
        return False

    def active(self):
        return self.systemctl("is-active", "--quiet", "x-ui", check=False).returncode == 0

    def panel(self, bin_dir, *args, selection=""):
        env = dict(os.environ, XUI_MAIN_FOLDER=str(self.root),
                   XUI_BIN_FOLDER=str(bin_dir), XUI_OWNER_CORE=selection)
        env["LD_LIBRARY_PATH"] = str(bin_dir)
        subprocess.run([str(self.root / "x-ui"), "core-migrate", *args],
                       env=env, cwd=self.root, check=True, timeout=330)

    def validate_candidate(self, stage):
        self.panel(stage, "--check-binary", selection="vetroff")
        config = self.bin / "hiddify-core.json"
        if not regular(config) or not config.stat().st_size:
            raise RuntimeError("Existing managed configuration is missing")
        env = dict(os.environ, LD_LIBRARY_PATH=str(stage))
        subprocess.run([str(stage / self.binary), "check", "-c", str(config)],
                       cwd=self.bin, env=env, check=True, timeout=60)

    def backup(self):
        if self.snapshot.exists() or self.snapshot.is_symlink():
            raise RuntimeError("Recovery snapshot already exists; rollback first")
        # Publish only a complete snapshot, before touching any live asset.
        with tempfile.TemporaryDirectory(prefix=".vetroff-backup-", dir=self.root) as directory:
            pending = Path(directory) / "snapshot"
            pending.mkdir(mode=0o700)
            files = {}
            for name in self.assets:
                path = self.bin / name
                if path.exists() or path.is_symlink():
                    if not regular(path):
                        raise RuntimeError("Unsafe installed member: " + name)
                    atomic_copy(path, pending / name)
                    files[name] = sha(pending / name)
                else:
                    files[name] = None
            manifest = pending / "manifest.json"
            manifest.write_text(json.dumps({
                "bin": str(self.bin), "arch": self.arch, "files": files,
            }) + "\n")
            manifest.chmod(0o600)
            with manifest.open("rb") as stream:
                os.fsync(stream.fileno())
            pending.rename(self.snapshot)

    def recovery(self):
        manifest = self.snapshot / "manifest.json"
        if self.snapshot.is_symlink() or not regular(manifest):
            raise RuntimeError("Complete recovery snapshot required")
        data = json.loads(manifest.read_text())
        if (data["bin"] != str(self.bin) or data["arch"] != self.arch
                or set(data["files"]) != set(self.assets)):
            raise RuntimeError("Recovery snapshot belongs to another installation")
        for name, digest in data["files"].items():
            if digest is not None and (not regular(self.snapshot / name)
                                       or sha(self.snapshot / name) != digest):
                raise RuntimeError("Damaged recovery snapshot: " + name)
        return data["files"]

    def stop(self):
        self.systemctl("stop", "x-ui")
        if self.active() or self.running(self.legacy) or self.running(self.binary):
            raise RuntimeError("Panel or managed core still running; refusing to replace files")

    def start(self, binary, selection):
        self.systemctl("start", "x-ui")
        self.panel(self.bin, "--verify-running", selection=selection)
        if not self.active() or not self.running(binary):
            raise RuntimeError("Expected owner core did not start")

    def restore(self):
        files = self.recovery()
        for name, digest in files.items():
            dest = self.bin / name
            if digest is None:
                dest.unlink(missing_ok=True)
            else:
                atomic_copy(self.snapshot / name, dest)
        self.start(self.legacy, "hiddify")
        # Retain recovery bytes even after successful rollback.
        archive = Path(tempfile.mkdtemp(prefix=".vetroff-restored-", dir=self.root))
        archive.rmdir()
        self.snapshot.rename(archive)
        print(f"Legacy core restored. Recovery copy: {archive}")

    def activate(self, archive=None):
        if self.snapshot.exists() or self.snapshot.is_symlink():
            raise RuntimeError("Existing recovery snapshot; rollback first")
        if (self.bin / "owner-core").exists() or (self.bin / "owner-core").is_symlink():
            raise RuntimeError("Owner selection marker already exists")
        if not regular(self.bin / self.legacy) or not self.active() or not self.running(self.legacy):
            raise RuntimeError("An active managed Hiddify installation is required")
        with tempfile.TemporaryDirectory(prefix=".vetroff-switch-", dir=self.root) as directory:
            stage = Path(directory) / "payload"
            fetch.stage(self.arch, stage, archive)
            self.validate_candidate(stage)
            stopped = False
            backup_ready = False
            try:
                self.stop()
                stopped = True
                self.backup()
                backup_ready = True
                for name in self.assets[:-1]:
                    atomic_copy(stage / name, self.bin / name)
                (stage / "owner-core").write_text("vetroff\n")
                atomic_copy(stage / "owner-core", self.bin / "owner-core")
                self.start(self.binary, "vetroff")
            except BaseException:
                if backup_ready:
                    self.stop()
                    self.restore()
                elif stopped or not self.active():
                    self.start(self.legacy, "hiddify")
                raise
            print(f"VetrOFF activated; rollback snapshot: {self.snapshot}")

    def rollback(self):
        self.recovery()  # Validate before stopping service.
        self.stop()
        self.restore()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("activate", "rollback"))
    parser.add_argument("--root", type=Path, default=Path(os.environ.get("XUI_MAIN_FOLDER", "/usr/local/x-ui")))
    parser.add_argument("--archive", type=Path)
    args = parser.parse_args()
    if os.geteuid() != 0 or sys.platform != "linux":
        raise RuntimeError("Linux root privileges are required")
    if args.archive and args.action != "activate":
        parser.error("--archive is only valid for activation")
    root = args.root
    if not root.is_absolute() or root == Path("/") or root.is_symlink() or not root.is_dir():
        raise RuntimeError("Invalid installation root")
    root = root.resolve()
    bin_dir = Path(os.environ.get("XUI_BIN_FOLDER", str(root / "bin")))
    if not bin_dir.is_absolute():
        bin_dir = root / bin_dir
    if bin_dir.is_symlink() or not bin_dir.is_dir() or not regular(root / "x-ui"):
        raise RuntimeError("Invalid panel or binary directory")
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
    if arch is None:
        raise RuntimeError("Unsupported architecture")
    # Same lock as installer and legacy core updater.
    with (root.parent / ".x-ui-upgrade.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        manager = Manager(root, bin_dir.resolve(), arch)
        if args.action == "activate":
            manager.activate(args.archive)
        else:
            manager.rollback()


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        sys.exit(f"VetrOFF switch failed: {error}")
