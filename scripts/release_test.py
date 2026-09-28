import hashlib
import importlib.util
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import textwrap
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("release", Path(__file__).with_name("release.py"))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class ReleaseTests(unittest.TestCase):
    def test_module_gate_requires_checkout_and_rejects_dirty_modules(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            command = ["make", "-f", str(release.ROOT / "Makefile"), "check-modules"]
            def gate():
                return subprocess.run(command, cwd=root, capture_output=True)
            def git(*args):
                subprocess.run(["git", *args], cwd=root, check=True, capture_output=True)
            self.assertNotEqual(gate().returncode, 0)
            git("init")
            git("config", "user.name", "Test")
            git("config", "user.email", "test@example.invalid")
            module = root / "go.mod"
            module.write_text("module example.invalid/test\n\ngo 1.23\n")
            (root / "go.sum").touch()
            (root / "main.go").write_text("package main\nfunc main() {}\n")
            git("add", ".")
            git("commit", "-m", "Canonical module")
            result = gate()
            self.assertEqual(result.returncode, 0, msg=result)
            # A canonical but uncommitted edit must fail even when staged.
            module.write_text(module.read_text().replace("1.23", "1.24"))
            self.assertNotEqual(gate().returncode, 0)
            git("add", "go.mod")
            self.assertNotEqual(gate().returncode, 0)
            git("reset", "--hard", "HEAD")
            # A clean checkout of committed untidy input must also fail.
            module.write_text(module.read_text() + "\n\n")
            git("add", "go.mod")
            git("commit", "-m", "Untidy module")
            self.assertNotEqual(gate().returncode, 0)
            self.assertEqual(module.read_text(), "module example.invalid/test\n\ngo 1.23\n")

    def test_flat_workflow_artifact_contract(self):
        workflow = (release.ROOT / ".github/workflows/release.yml").read_text()
        self.assertIn("path: dist/${{ github.ref_name }}/\n", workflow)
        self.assertNotIn("path: dist/v*/", workflow)
        self.assertIn("name: release\n          path: artifacts\n", workflow)
        step = workflow.split("      - name: Verify flat release artifact\n", 1)[1].split("      - name:", 1)[0]
        self.assertIn("working-directory: artifacts\n", step)
        script = textwrap.dedent(step.split("        run: |\n", 1)[1])
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            names = ["thelio-health_0.1.2_linux_amd64.tar.gz", "thelio-health-0.1.2-1.x86_64.rpm"]
            for name in names:
                (root / name).write_bytes(b"artifact")
            (root / "SHA256SUMS").write_text("".join(
                f"{hashlib.sha256(b'artifact').hexdigest()}  {name}\n" for name in names))
            def preflight(ok):
                result = subprocess.run(["bash", "-e", "-o", "pipefail", "-c", script], cwd=root,
                                        env=dict(os.environ, RELEASE_TAG="v0.1.2"), capture_output=True)
                self.assertEqual(result.returncode == 0, ok, msg=result)
            preflight(True)
            (root / names[0]).write_bytes(b"corrupt")
            preflight(False)
            (root / names[0]).write_bytes(b"artifact")
            extra = root / ".unexpected"
            extra.touch()
            preflight(False)
            extra.unlink()
            (root / names[0]).rename(root / "wrong-version.tar.gz")
            preflight(False)
            (root / "wrong-version.tar.gz").rename(root / names[0])
            nested = root / "v0.1.2"
            nested.mkdir()
            for name in names + ["SHA256SUMS"]:
                (root / name).rename(nested / name)
            preflight(False)
            (root / "v0.1.1").mkdir()
            preflight(False)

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
            self.assertEqual(result.returncode, 2, msg=result)
            self.assertIn(b"VERSION must", result.stderr, msg=result)

    def test_install_preserves_existing_files_and_uninstall_checks_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "bin").mkdir()
            binary = root / "bin/thelio-health"
            binary.write_text("test executable")
            command = ["make", "-f", str(release.ROOT / "Makefile"),
                       f"DESTDIR={root / 'staging'}", "PREFIX=/usr"]
            def make(target, expected=0):
                result = subprocess.run(command + [target], cwd=root, capture_output=True,
                                        env=dict(os.environ, LC_ALL="C"))
                self.assertEqual(result.returncode, expected, msg=result)
                return result
            make("install")
            installed = root / "staging/usr/bin/thelio-health"
            make("install", expected=2)
            self.assertEqual(installed.read_text(), "test executable")
            installed.write_text("unrelated replacement")
            result = make("uninstall", expected=2)
            self.assertIn(b"differ", result.stdout, msg=result)
            self.assertEqual(installed.read_text(), "unrelated replacement")
            installed.write_bytes(binary.read_bytes())
            make("uninstall")
            self.assertFalse(any(p.is_file() for p in (root / "staging").rglob("*")))
