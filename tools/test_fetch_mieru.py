import importlib.util
import io
from pathlib import Path
import struct
import tarfile
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("fetch_mieru", Path(__file__).with_name("fetch-mieru.py"))
fetch = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fetch)


class OfficialMitaTests(unittest.TestCase):
    def make_archive(self, path, machine=62, name="mita", extra=False):
        data = bytearray(20)
        data[:6] = b"\x7fELF\x02\x01"
        struct.pack_into("<H", data, 18, machine)
        with tarfile.open(path, "w:gz") as bundle:
            info = tarfile.TarInfo(name)
            info.size = len(data)
            bundle.addfile(info, io.BytesIO(data))
            if extra:
                bundle.addfile(tarfile.TarInfo("unexpected"))
        return bytes(data)

    def test_exact_architecture_and_member(self):
        with tempfile.TemporaryDirectory() as tmp:
            archive = Path(tmp) / "mita.tar.gz"
            expected = self.make_archive(archive)
            self.assertEqual(fetch.extract_binary(archive, "amd64"), expected)
            with self.assertRaises(ValueError):
                fetch.extract_binary(archive, "arm64")

    def test_rejects_unexpected_archive(self):
        with tempfile.TemporaryDirectory() as tmp:
            archive = Path(tmp) / "mita.tar.gz"
            self.make_archive(archive, name="../mita")
            with self.assertRaises(ValueError):
                fetch.extract_binary(archive, "amd64")
            self.make_archive(archive, extra=True)
            with self.assertRaises(ValueError):
                fetch.extract_binary(archive, "amd64")

    def test_official_release_urls(self):
        lock = fetch.read_lock()
        for arch in ("amd64", "arm64"):
            self.assertEqual(len(lock["archives"][arch]), 64)
            self.assertTrue(fetch.archive_url(lock, arch).startswith(
                "https://github.com/enfein/mieru/releases/download/"))
