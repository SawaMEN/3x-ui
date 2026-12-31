#!/usr/bin/env python3
"""Stage a reviewed VetrOFF-Core release; never change a running installation."""
import argparse
import hashlib
import json
import os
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


def read_lock(path=LOCK):
    data = json.loads(path.read_text())
    if (data["repository"] != "SawaMEN/VetrOFF-Core"
            or not re.fullmatch(r"\d+\.\d+\.\d+", data["version"])
            or not re.fullmatch(r"[a-f0-9]{40}", data["release_commit"])
            or set(data["archives"]) != set(MACHINES)
            or any(not re.fullmatch(r"[a-f0-9]{64}", s)
                   for s in data["archives"].values())):
        raise ValueError("Invalid reviewed VetrOFF release lock")
    return data


def release_snapshot(release):
    """Use only published stable releases with both uploaded digest-bearing assets."""
    tag = release.get("tag_name", "")
    commit = release.get("target_commitish", "")
    if (release.get("draft") or release.get("prerelease") or not release.get("published_at")
            or not re.fullmatch(r"v\d+\.\d+\.\d+", tag)
            or not re.fullmatch(r"[a-f0-9]{40}", commit)):
        return None
    assets = {asset["name"]: asset for asset in release.get("assets", [])}
    archives = {}
    for arch in MACHINES:
        name = f"vetroff-core-linux-{arch}.tar.gz"
        asset = assets.get(name, {})
        digest = asset.get("digest") or ""
        if (asset.get("state") != "uploaded" or not 0 < (asset.get("size") or 0) <= LIMIT
                or not re.fullmatch(r"sha256:[a-f0-9]{64}", digest)
                or asset.get("browser_download_url") !=
                f"https://github.com/SawaMEN/VetrOFF-Core/releases/download/{tag}/{name}"):
            return None
        archives[arch] = digest.removeprefix("sha256:")
    return {"version": tag[1:], "repository": "SawaMEN/VetrOFF-Core",
            "release_commit": commit, "archives": archives}


def resolve_latest(releases):
    ready = [(release, release_snapshot(release)) for release in releases]
    ready = [(release, snapshot) for release, snapshot in ready if snapshot]
    if not ready:
        raise ValueError("No complete stable VetrOFF release for both architectures")
    # Never select an older version than the tested migration baseline.
    version_key = lambda snapshot: tuple(map(int, snapshot["version"].split(".")))
    ready = [(release, snapshot) for release, snapshot in ready
             if version_key(snapshot) >= version_key(read_lock())]
    if not ready:
        raise ValueError("No complete release meeting the minimum supported version")
    return max(ready, key=lambda pair: (version_key(pair[1]), pair[0]["published_at"]))[1]


def fetch_latest():
    headers = {"User-Agent": "3x-ui-vetroff-release-resolver",
               "Accept": "application/vnd.github+json"}
    token = os.environ.get("GH_TOKEN") or os.environ.get("GITHUB_TOKEN")
    if token:
        headers["Authorization"] = "Bearer " + token
    url = "https://api.github.com/repos/SawaMEN/VetrOFF-Core/releases?per_page=100"
    with urlopen(Request(url, headers=headers), timeout=60) as response:
        releases = json.load(response)
    if not isinstance(releases, list):
        raise ValueError("Invalid VetrOFF releases response")
    return resolve_latest(releases)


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


def verify_broker(binary, env):
    # A CLI can report with_xui_panel even if the MASQUE server no longer
    # links the broker. Check the executable before publishing the bundle.
    result = subprocess.run([str(binary.resolve()), "--xui-speed-broker-version"],
                            cwd=binary.parent, env=env, text=True, timeout=10,
                            capture_output=True)
    if result.returncode or result.stdout.strip() != "xui-speed-broker-v1":
        raise ValueError("VetrOFF-Core is missing the 3x-ui MASQUE speed broker")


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


def stage(arch, output, archive=None, release_lock=None):
    lock = read_lock(release_lock or LOCK)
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
            verify_broker(payload / binary, env)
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
    parser.add_argument("--latest-lock", action="store_true", help="Resolve the latest complete stable release once")
    parser.add_argument("--release-lock", type=Path, help="Snapshot resolved by the release build")
    parser.add_argument("--arch", choices=tuple(MACHINES))
    parser.add_argument("--output", type=Path)
    parser.add_argument("--archive", type=Path, help="Local archive; the same pinned digest is required")
    args = parser.parse_args()
    if args.latest_lock:
        if args.arch or args.output or args.archive or args.release_lock:
            parser.error("--latest-lock is a standalone operation")
        print(json.dumps(fetch_latest(), separators=(",", ":")))
    else:
        if not args.arch or args.output is None:
            parser.error("--arch and --output are required")
        stage(args.arch, args.output, args.archive, args.release_lock)


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        sys.exit(f"VetrOFF staging failed: {error}")
