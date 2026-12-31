import hashlib
import importlib.util
import io
from pathlib import Path
import struct
import tarfile
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("vetroff", Path(__file__).with_name("fetch-vetroff-core.py"))
core = importlib.util.module_from_spec(spec)
spec.loader.exec_module(core)


def elf(machine=62, kind=3):
    header = bytearray(b"\x7fELF\x02\x01" + b"\0" * 14)
    struct.pack_into("<HH", header, 16, kind, machine)
    return bytes(header)


class VetrOFFArchiveTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.archive = self.root / "core.tar.gz"
        self.payload = self.root / "payload"
        self.payload.mkdir()
        self.binary = "vetroff-core-linux-amd64"

    def make_archive(self, machine=62, extra=None, bad_checksum=False):
        files = {self.binary: elf(machine), "libcronet.so": elf(machine)}
        files["SHA256SUMS"] = "".join(
            f"{'0' * 64 if bad_checksum else hashlib.sha256(data).hexdigest()}  {name}\n"
            for name, data in files.items()).encode()
        with tarfile.open(self.archive, "w:gz") as package:
            for name, data in files.items():
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                package.addfile(entry, io.BytesIO(data))
            if extra:
                entry = tarfile.TarInfo(extra)
                entry.type = tarfile.SYMTYPE
                entry.linkname = "/etc/passwd"
                package.addfile(entry)
        return core.digest(self.archive)

    def test_valid(self):
        self.assertEqual(core.unpack(self.archive, self.payload, "amd64", self.make_archive()), self.binary)
        self.assertTrue((self.payload / (self.binary + ".sha256")).is_file())

    def test_wrong_digest(self):
        self.make_archive()
        with self.assertRaisesRegex(ValueError, "archive SHA-256"):
            core.unpack(self.archive, self.payload, "amd64", "0" * 64)

    def test_unsafe_extra(self):
        with self.assertRaisesRegex(ValueError, "unsafe"):
            core.unpack(self.archive, self.payload, "amd64", self.make_archive(extra="../escape"))

    def test_wrong_architecture(self):
        with self.assertRaisesRegex(ValueError, "ELF"):
            core.unpack(self.archive, self.payload, "amd64", self.make_archive(machine=183))

    def test_wrong_inner_checksum(self):
        with self.assertRaisesRegex(ValueError, "Package checksum mismatch"):
            core.unpack(self.archive, self.payload, "amd64", self.make_archive(bad_checksum=True))

    def test_version_contract(self):
        tags = ",".join(sorted(core.TAGS | {"with_purego"}))
        core.verify_version("VetrOFF-Core 0.1.4\nTags: " + tags, "0.1.4")
        with self.assertRaises(ValueError):
            core.verify_version("VetrOFF-Core 0.1.4\nTags: with_purego", "0.1.4")

    def test_require_linked_masque_speed_broker(self):
        for status, output, valid in ((0, "xui-speed-broker-v1\n", True),
                                      (1, "xui-speed-broker-v1", False),
                                      (0, "unknown flag", False)):
            with self.subTest(status=status, output=output), patch.object(core.subprocess, "run") as run:
                run.return_value.returncode = status
                run.return_value.stdout = output
                if valid:
                    core.verify_broker(self.payload / self.binary, {})
                else:
                    with self.assertRaisesRegex(ValueError, "MASQUE speed broker"):
                        core.verify_broker(self.payload / self.binary, {})
                self.assertEqual(run.call_args.args[0][-1], "--xui-speed-broker-version")

    def release(self, version="0.2.0", missing=None, draft=False, prerelease=False):
        tag = "v" + version
        assets = []
        for arch in ("amd64", "arm64"):
            if arch == missing:
                continue
            name = f"vetroff-core-linux-{arch}.tar.gz"
            assets.append({"name": name, "state": "uploaded", "size": 1,
                           "digest": "sha256:" + "a" * 64,
                           "browser_download_url": f"https://github.com/SawaMEN/VetrOFF-Core/releases/download/{tag}/{name}"})
        return {"tag_name": tag, "target_commitish": "b" * 40, "published_at": "2026-12-03T00:00:00Z",
                "draft": draft, "prerelease": prerelease, "assets": assets}

    def test_resolve_latest_complete(self):
        releases = [self.release("0.3.0", missing="arm64"),
                    self.release("0.2.1", prerelease=True),
                    self.release("0.2.2", draft=True),
                    self.release("0.1.4"), self.release("0.2.0")]
        self.assertEqual(core.resolve_latest(releases)["version"], "0.2.0")

    def test_reject_unverified_or_incomplete(self):
        bad = self.release()
        bad["assets"][0]["digest"] = None
        with self.assertRaises(ValueError):
            core.resolve_latest([bad, self.release(missing="amd64")])

    def test_refuse_older_than_baseline(self):
        for version in ("0.1.1", "0.1.2", "0.1.3"):
            with self.subTest(version=version), self.assertRaisesRegex(ValueError, "minimum"):
                core.resolve_latest([self.release(version)])

    def test_refuse_live_destination(self):
        with self.assertRaisesRegex(ValueError, "must not exist"):
            core.stage("amd64", self.payload)


if __name__ == "__main__":
    unittest.main()
