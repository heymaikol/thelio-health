import importlib.util
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("release", Path(__file__).with_name("release.py"))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class ReleaseTests(unittest.TestCase):
    def test_versions(self):
        self.assertEqual(release.release_version("v0.1.0"), "0.1.0")
        for value in ("", "0.1.0", "v01.1.0", "v1.0", "v1.0.0-dev", "v1.0.0\n", "v1.0.0;echo bad"):
            with self.assertRaises(ValueError):
                release.release_version(value)

    def test_tag_and_clean_checkout(self):
        with patch.object(release, "run", side_effect=["", "abc"]):
            release.check_tag("v0.1.0", "abc")
        for responses in ([" M README.md"], ["", "different"]):
            with patch.object(release, "run", side_effect=responses), self.assertRaises(ValueError):
                release.check_tag("v0.1.0", "abc")

    def test_archive_contents_and_reproducibility(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            stage = root / "stage"
            stage.mkdir()
            for name in release.FILES:
                (stage / name).write_text(name)
            (stage / "secret-not-shipped").write_text("private")
            first, second = root / "first.tar.gz", root / "second.tar.gz"
            release.archive(stage, first, 123456)
            for path in stage.iterdir():
                os.utime(path, (987654, 987654))
            release.archive(stage, second, 123456)
            self.assertEqual(first.read_bytes(), second.read_bytes())
            with tarfile.open(first) as archive:
                self.assertEqual(set(archive.getnames()), release.FILES)
                self.assertEqual(archive.getmember("thelio-health").mode, 0o755)

    def test_build_rejects_bad_version_before_compiling(self):
        for version in ("", "v0.1.0", "0.1.0;touch /tmp/unwanted"):
            result = subprocess.run([str(release.ROOT / "scripts/build")],
                                    env=dict(os.environ, VERSION=version), capture_output=True)
            self.assertEqual(result.returncode, 2)
            self.assertIn(b"VERSION must", result.stderr)

    def test_install_preserves_existing_files_and_uninstall_checks_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "bin").mkdir()
            binary = root / "bin/thelio-health"
            binary.write_text("test executable")
            command = ["make", "-f", str(release.ROOT / "Makefile"),
                       f"DESTDIR={root / 'staging'}", "PREFIX=/usr"]
            def make(target):
                return subprocess.run(command + [target], cwd=root, capture_output=True)
            self.assertEqual(make("install").returncode, 0)
            installed = root / "staging/usr/bin/thelio-health"
            self.assertNotEqual(make("install").returncode, 0)
            self.assertEqual(installed.read_text(), "test executable")
            installed.write_text("unrelated replacement")
            self.assertNotEqual(make("uninstall").returncode, 0)
            self.assertEqual(installed.read_text(), "unrelated replacement")
            installed.write_bytes(binary.read_bytes())
            self.assertEqual(make("uninstall").returncode, 0)
            self.assertFalse(any(p.is_file() for p in (root / "staging").rglob("*")))
