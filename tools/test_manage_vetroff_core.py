import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("manager", Path(__file__).with_name("manage-vetroff-core.py"))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class SwitchTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.manager = module.Manager(self.root, self.bin, "amd64")
        self.old = {"libcronet.so": b"old library", "libcronet.so.sha256": b"old checksum"}
        for name, data in self.old.items():
            (self.bin / name).write_bytes(data)
        (self.bin / self.manager.legacy).write_bytes(b"old executable")
        (self.bin / "hiddify-core.json").write_bytes(b"configuration")
        (self.root / "database.db").write_bytes(b"database")
        self.running = self.manager.legacy
        self.events = []
        self.fail_new = False

        def stop():
            self.events.append("stop")
            self.running = None

        def start(binary, selection):
            self.events.append(binary)
            if binary == self.manager.binary and self.fail_new:
                raise RuntimeError("candidate failed")
            self.running = binary

        self.manager.active = lambda: self.running is not None
        self.manager.running = lambda binary: self.running == binary
        self.manager.stop = stop
        self.manager.start = start
        self.manager.validate_candidate = lambda stage: self.events.append("validate")

        def stage(arch, output, archive):
            output.mkdir()
            for name in self.manager.assets[:-1]:
                (output / name).write_bytes(b"candidate " + name.encode())

        mock = patch.object(module.fetch, "stage", stage)
        mock.start()
        self.addCleanup(mock.stop)

    def assert_restored(self):
        for name, data in self.old.items():
            self.assertEqual((self.bin / name).read_bytes(), data)
        self.assertFalse((self.bin / "owner-core").exists())
        self.assertFalse((self.bin / self.manager.binary).exists())
        self.assertEqual((self.bin / "hiddify-core.json").read_bytes(), b"configuration")
        self.assertEqual((self.root / "database.db").read_bytes(), b"database")
        self.assertEqual(self.running, self.manager.legacy)

    def test_activate_and_rollback(self):
        self.manager.activate()
        self.assertEqual(self.events[:2], ["validate", "stop"])
        self.assertEqual((self.bin / "owner-core").read_text(), "vetroff\n")
        self.assertTrue(self.manager.snapshot.is_dir())
        self.manager.rollback()
        self.assert_restored()
        self.assertEqual(len(list(self.root.glob(".vetroff-restored-*"))), 1)

    def test_automatic_rollback(self):
        self.fail_new = True
        with self.assertRaisesRegex(RuntimeError, "candidate failed"):
            self.manager.activate()
        self.assert_restored()

    def test_preflight_failure_keeps_running_core(self):
        def fail(stage):
            raise RuntimeError("bad configuration")
        self.manager.validate_candidate = fail
        with self.assertRaisesRegex(RuntimeError, "bad configuration"):
            self.manager.activate()
        self.assert_restored()
        self.assertEqual(self.events, [])

    def test_damaged_snapshot_does_not_stop(self):
        self.manager.activate()
        (self.manager.snapshot / "libcronet.so").write_bytes(b"corrupt")
        before = list(self.events)
        with self.assertRaisesRegex(RuntimeError, "Damaged recovery"):
            self.manager.rollback()
        self.assertEqual(before, self.events)

    def test_backup_failure_keeps_legacy_and_no_incomplete_snapshot(self):
        target = self.bin / "vetroff-release.json"
        target.symlink_to(self.bin / "libcronet.so")
        with self.assertRaisesRegex(RuntimeError, "Unsafe installed member"):
            self.manager.activate()
        self.assertFalse(self.manager.snapshot.exists())
        self.assert_restored()
        self.assertTrue(target.is_symlink())

    def test_refuse_nonowner_runtime(self):
        self.running = "standalone"
        with self.assertRaisesRegex(RuntimeError, "active managed"):
            self.manager.activate()
        self.assertEqual(self.events, [])


if __name__ == "__main__":
    unittest.main()
