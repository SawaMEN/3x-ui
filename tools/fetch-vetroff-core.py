#!/usr/bin/env python3
"""Stage a reviewed VetrOFF-Core release; never change a running installation."""
import argparse
import hashlib
import json
from pathlib import Path
import platform
import re
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
from urllib.request import Request, urlopen

LOCK = Path(__file__).resolve().parents[1] / "deploy/vetroff/release-lock.json"
MACHINES = {"amd64": 62, "arm64": 183}
TAGS = {
    "with_xui_panel", "with_v2ray_api", "with_awg", "with_quic",
    "with_wireguard", "with_clash_api", "with_utls", "with_masque",
    "with_gvisor", "with_naive_outbound", "tfogo_checklinkname0",
    "with_kcp", "http2legacy",
}
LIMIT = 300 * 1024 * 1024


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def read_lock():
    data = json.loads(LOCK.read_text())
    if (data["repository"] != "SawaMEN/VetrOFF-Core"
            or not re.fullmatch(r"\d+\.\d+\.\d+", data["version"])
            or not re.fullmatch(r"[a-f0-9]{40}", data["release_commit"])
            or set(data["archives"]) != set(MACHINES)
            or any(not re.fullmatch(r"[a-f0-9]{64}", s)
                   for s in data["archives"].values())):
        raise ValueError("Invalid reviewed VetrOFF release lock")
    return data


def download(url, destination):
    with urlopen(Request(url, headers={"User-Agent": "3x-ui-vetroff-stage"}),
                 timeout=120) as source, destination.open("wb") as target:
        remaining = LIMIT
        while chunk := source.read(1024 * 1024):
            remaining -= len(chunk)
            if remaining < 0:
                raise ValueError("Core archive exceeds size limit")
            target.write(chunk)


def verify_elf(path, arch, shared=False):
    with path.open("rb") as stream:
        header = stream.read(20)
    if (len(header) != 20 or header[:6] != b"\x7fELF\x02\x01"
            or struct.unpack_from("<H", header, 18)[0] != MACHINES[arch]
            or struct.unpack_from("<H", header, 16)[0] not in
            ({3} if shared else {2, 3})):
        raise ValueError("Incorrect ELF architecture or type: " + path.name)


def verify_version(output, version):
    lines = output.splitlines()
    if not lines or lines[0].strip() != "VetrOFF-Core " + version:
        raise ValueError("Unexpected VetrOFF executable identity")
    match = re.search(r"^Tags:[ \t]*(.*)$", output, re.MULTILINE)
    tags = set(re.split(r"[,\s]+", match.group(1).strip())) if match else set()
    if not TAGS <= tags or "with_purego" not in tags:
        raise ValueError("Missing required panel build tags")


def unpack(archive, directory, arch, expected):
    if digest(archive) != expected:
        raise ValueError("VetrOFF archive SHA-256 mismatch")
    binary = f"vetroff-core-linux-{arch}"
    expected_names = {binary, "libcronet.so", "SHA256SUMS"}
    with tarfile.open(archive, "r:gz") as package:
        members = package.getmembers()
        if (len(members) != len(expected_names)
                or {m.name for m in members} != expected_names
                or any(not m.isfile() or not 0 < m.size <= LIMIT
                       for m in members)):
            raise ValueError("Unexpected or unsafe VetrOFF archive members")
        for member in members:
            with package.extractfile(member) as source, (directory / member.name).open("wb") as target:
                shutil.copyfileobj(source, target)
    checks = {}
    for line in (directory / "SHA256SUMS").read_text().splitlines():
        fields = line.split()
        if len(fields) != 2 or not re.fullmatch(r"[a-f0-9]{64}", fields[0]):
            raise ValueError("Invalid package checksum")
        name = fields[1].lstrip("*")
        if name not in {binary, "libcronet.so"} or name in checks:
            raise ValueError("Unexpected or duplicate package checksum")
        checks[name] = fields[0]
    if set(checks) != {binary, "libcronet.so"}:
        raise ValueError("Missing package checksums")
    for name, sha in checks.items():
        if digest(directory / name) != sha:
            raise ValueError("Package checksum mismatch: " + name)
        (directory / (name + ".sha256")).write_text(f"{sha}  {name}\n")
    verify_elf(directory / binary, arch)
    verify_elf(directory / "libcronet.so", arch, shared=True)
    (directory / binary).chmod(0o755)
    return binary


def stage(arch, output, archive=None):
    lock = read_lock()
    if output.exists() or output.is_symlink():
        raise ValueError("Staging output must not exist; live replacement is prohibited")
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".vetroff-stage-", dir=output.parent) as temp:
        work = Path(temp)
        source = archive
        if source is None:
            name = f"vetroff-core-linux-{arch}.tar.gz"
            source = work / name
            download(f"https://github.com/{lock['repository']}/releases/download/v{lock['version']}/{name}", source)
        payload = work / "payload"
        payload.mkdir()
        binary = unpack(source, payload, arch, lock["archives"][arch])
        native = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
        if sys.platform == "linux" and native == arch:
            import os
            env = dict(os.environ, LD_LIBRARY_PATH=str(payload.resolve()))
            info = subprocess.check_output([str((payload / binary).resolve()), "version"],
                                           cwd=payload, env=env, text=True, timeout=30)
            verify_version(info, lock["version"])
            config = payload / "check.json"
            config.write_text('{"outbounds":[{"type":"direct","tag":"direct"}],"route":{"final":"direct"}}')
            subprocess.run([str((payload / binary).resolve()), "check", "-c", str(config.resolve())],
                           cwd=payload, env=env, check=True, timeout=30)
            config.unlink()
        (payload / "vetroff-release.json").write_text(json.dumps({
            "version": lock["version"], "repository": lock["repository"],
            "release_commit": lock["release_commit"], "arch": arch,
            "archive_sha256": lock["archives"][arch],
            "files": {name: digest(payload / name) for name in (binary, "libcronet.so")},
        }, indent=2) + "\n")
        payload.rename(output)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=tuple(MACHINES), required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--archive", type=Path, help="Local archive; the same pinned digest is required")
    args = parser.parse_args()
    stage(args.arch, args.output, args.archive)


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        sys.exit(f"VetrOFF staging failed: {error}")
