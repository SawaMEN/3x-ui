#!/usr/bin/env python3
"""Package the verified upstream Mita executable without building source."""
import argparse
import hashlib
import json
from pathlib import Path
import struct
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parent.parent
LOCK = ROOT / "deploy/mieru/release-lock.json"
MAX_BINARY = 64 * 1024 * 1024


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def read_lock():
    return json.loads(LOCK.read_text())


def archive_url(lock, arch):
    version = lock["tag"].removeprefix("v")
    name = f"mita_{version}_linux_{arch}.tar.gz"
    return f"https://github.com/{lock['repository']}/releases/download/{lock['tag']}/{name}"


def extract_binary(archive, arch):
    with tarfile.open(archive, "r:gz") as bundle:
        member = bundle.next()
        if (member is None or member.name != "mita" or not member.isfile()
                or not 20 <= member.size <= MAX_BINARY):
            raise ValueError("Unexpected Mita archive member")
        with bundle.extractfile(member) as stream:
            data = stream.read(MAX_BINARY + 1)
        if len(data) != member.size or bundle.next() is not None:
            raise ValueError("Unexpected Mita archive contents")
    machine = {"amd64": 62, "arm64": 183}[arch]
    if data[:6] != b"\x7fELF\x02\x01" or struct.unpack_from("<H", data, 18)[0] != machine:
        raise ValueError("Incorrect Mita ELF architecture")
    return data


def download(url, output):
    subprocess.run(["curl", "-q", "--fail", "--silent", "--show-error", "--location",
                    "--proto", "=https", "--proto-redir", "=https", "--retry", "3",
                    "--connect-timeout", "15", "--max-time", "180", "--max-filesize",
                    str(MAX_BINARY), "-o", str(output), url], check=True, timeout=600)


def package(arch, output):
    lock = read_lock()
    url = archive_url(lock, arch)
    output.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="xui-mieru-") as tmp:
        archive = Path(tmp) / "mita.tar.gz"
        download(url, archive)
        if digest(archive) != lock["archives"][arch]:
            raise ValueError("Official Mita archive SHA-256 mismatch")
        data = extract_binary(archive, arch)
        license_file = Path(tmp) / "LICENSE"
        download(f"https://raw.githubusercontent.com/{lock['repository']}/{lock['tag']}/LICENSE", license_file)
        if not license_file.stat().st_size:
            raise ValueError("Missing upstream Mieru license")
        binary = output / "mita"
        binary.write_bytes(data)
        binary.chmod(0o755)
        (output / "mieru.LICENSE").write_bytes(license_file.read_bytes())
        metadata = {
            "repository": lock["repository"], "tag": lock["tag"], "arch": arch,
            "archive_url": url, "archive_sha256": lock["archives"][arch],
            "binary_sha256": digest(binary), "source": "official-release",
        }
        (output / "mieru-release.json").write_text(json.dumps(metadata, indent=2) + "\n")
    verify(arch, output)


def verify(arch, output):
    lock = read_lock()
    metadata = json.loads((output / "mieru-release.json").read_text())
    expected = {
        "repository": lock["repository"], "tag": lock["tag"], "arch": arch,
        "archive_url": archive_url(lock, arch), "archive_sha256": lock["archives"][arch],
        "binary_sha256": digest(output / "mita"), "source": "official-release",
    }
    if metadata != expected:
        raise ValueError("Mita release provenance mismatch")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=("amd64", "arm64"), required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    (verify if args.verify else package)(args.arch, args.output)
