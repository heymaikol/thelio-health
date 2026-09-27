#!/usr/bin/env python3
"""Build inspectable upstream artifacts. No publishing, installation or tag creation."""
import argparse
import gzip
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parent.parent
FILES = {"thelio-health", "LICENSE", "THIRD_PARTY_LICENSES", "README.md", "BUILD-INFO.txt"}


def run(*args, **kwargs):
    return subprocess.check_output(args, text=True, **kwargs).strip()


def release_version(tag):
    if not re.fullmatch(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", tag):
        raise ValueError("expected release tag vX.Y.Z, without leading zeros")
    return tag[1:]


def check_tag(tag, head):
    if run("git", "status", "--porcelain", "--untracked-files=normal"):
        raise ValueError("release requires a clean checkout")
    if run("git", "rev-parse", "--verify", f"refs/tags/{tag}^{{commit}}") != head:
        raise ValueError("tag does not point at HEAD")


def archive(stage, target, epoch):
    with target.open("wb") as raw, gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as tar:
            for name in sorted(FILES):
                info = tar.gettarinfo(str(stage / name), arcname=name)
                info.uid = info.gid = 0
                info.uname = info.gname = ""
                info.mtime = epoch
                info.mode = 0o755 if name == "thelio-health" else 0o644
                with (stage / name).open("rb") as src:
                    tar.addfile(info, src)
    with tarfile.open(target) as tar:
        if set(tar.getnames()) != FILES or not all(m.isfile() and m.uid == m.gid == 0 for m in tar.getmembers()):
            raise ValueError("unexpected archive contents")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag", help="vX.Y.Z; must point at the clean checkout")
    parser.add_argument("--preview", action="store_true", help="local candidate only; skip clean/tag checks")
    args = parser.parse_args()
    version = release_version(args.tag)
    os.chdir(ROOT)
    if os.uname().sysname != "Linux" or os.uname().machine != "x86_64":
        raise ValueError("release packaging is validated only on Linux x86_64")
    head = run("git", "rev-parse", "HEAD")
    if not args.preview:
        check_tag(args.tag, head)
    epoch = int(run("git", "show", "-s", "--format=%ct", "HEAD"))
    # Use the tested toolchain exactly; go.mod remains the minimum language version.
    toolchain = (ROOT / ".go-version").read_text().strip()
    if run("go", "env", "GOVERSION") != "go" + toolchain:
        raise ValueError(f"release requires Go {toolchain}")
    if not shutil.which("rpmbuild"):
        raise ValueError("rpmbuild is required (Fedora rpm-build); no packages were installed")
    output = ROOT / "dist" / (args.tag + ("-preview" if args.preview else ""))
    if output.exists():
        raise ValueError(f"output already exists: {output}; move it aside before rebuilding")
    env = dict(os.environ, GOOS="linux", GOARCH="amd64", GOAMD64="v1", CGO_ENABLED="0",
               GOWORK="off", GOFLAGS="", GOEXPERIMENT="", GOTOOLCHAIN="local",
               SOURCE_DATE_EPOCH=str(epoch))
    subprocess.run(["go", "mod", "verify"], env=env, check=True)
    with tempfile.TemporaryDirectory(prefix="thelio-release-") as temp:
        temp = Path(temp)
        stage = temp / "stage"
        stage.mkdir()
        subprocess.run(["./scripts/build"], env=dict(env, VERSION=version, OUTPUT=str(stage / "thelio-health")), check=True)
        identity = run(str(stage / "thelio-health"), "--version")
        dirty = "-dirty" if run("git", "status", "--porcelain", "--untracked-files=normal") else ""
        if identity != f"{version} (commit {head}{dirty})":
            raise ValueError("built version does not match checkout")
        for name in ("LICENSE", "README.md"):
            shutil.copyfile(ROOT / name, stage / name)
        # Only linked module notices, not the entire download cache or test dependencies.
        modules = sorted(set(run("go", "list", "-mod=readonly", "-deps", "-f",
                                 '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}',
                                 "./cmd/thelio-health", env=env).splitlines()) - {""})
        notices = []
        for module in modules:
            path, modversion, directory = module.split(" ", 2)
            license_files = sorted(p for p in Path(directory).iterdir()
                                   if p.is_file() and (p.name.upper().startswith("LICENSE") or p.name.upper().startswith("NOTICE")))
            if not license_files:
                raise ValueError(f"missing license for {path}")
            for notice in license_files:
                notices.append(f"=== {path} {modversion}: {notice.name} ===\n{notice.read_text()}")
        notices.append("=== Go standard library ===\n" + (Path(run("go", "env", "GOROOT", env=env)) / "LICENSE").read_text())
        (stage / "THIRD_PARTY_LICENSES").write_text("\n\n".join(notices))
        (stage / "BUILD-INFO.txt").write_text(
            f"{identity}\nGo {toolchain}\nlinux/amd64 GOAMD64=v1 CGO_ENABLED=0\n"
            f"SOURCE_DATE_EPOCH={epoch}\n-mod=readonly -trimpath -buildvcs=false\n"
            "Linked modules:\n" + "\n".join(" ".join(m.split(" ")[:2]) for m in modules) + "\n")
        package = temp / "artifacts"
        package.mkdir()
        tarball = package / f"thelio-health_{version}_linux_amd64.tar.gz"
        archive(stage, tarball, epoch)
        spec = (ROOT / "packaging/thelio-health.spec").read_text()
        provides = "\n".join(f"Provides: bundled(golang({m.split()[0]})) = {m.split()[1][1:]}" for m in modules)
        spec = spec.replace("%description", provides + "\n\n%description", 1)
        specfile = temp / "thelio-health.spec"
        specfile.write_text(spec)
        subprocess.run(["rpmbuild", "-bb", "--define", f"_topdir {temp / 'rpm'}",
                        "--define", f"_tmppath {temp}", "--define", f"_sourcedir {package}", "--define", f"release_version {version}",
                        "--define", "_buildhost reproducible", str(specfile)], env=env, check=True)
        rpms = list((temp / "rpm/RPMS/x86_64").glob("*.rpm"))
        if len(rpms) != 1:
            raise ValueError("expected exactly one RPM")
        rpm = package / rpms[0].name
        shutil.copyfile(rpms[0], rpm)
        if run("rpm", "-qp", "--scripts", str(rpm)):
            raise ValueError("unexpected RPM scriptlets")
        installed = run("rpm", "-qpl", str(rpm)).splitlines()
        expected = {"/usr/bin/thelio-health", "/usr/share/doc/thelio-health",
                    "/usr/share/doc/thelio-health/README.md", "/usr/share/doc/thelio-health/BUILD-INFO.txt",
                    "/usr/share/licenses/thelio-health", "/usr/share/licenses/thelio-health/LICENSE",
                    "/usr/share/licenses/thelio-health/THIRD_PARTY_LICENSES"}
        if set(installed) != expected:
            raise ValueError("unexpected RPM contents")
        digests = run("rpm", "-qp", "--qf", "[%{FILENAMES} %{FILEDIGESTS}\n]", str(rpm)).splitlines()
        binary_digest = hashlib.sha256((stage / "thelio-health").read_bytes()).hexdigest()
        if f"/usr/bin/thelio-health {binary_digest}" not in digests:
            raise ValueError("RPM changed the canonical executable")
        (package / "SHA256SUMS").write_text("".join(
            f"{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}\n" for p in sorted(package.iterdir())))
        output.parent.mkdir(exist_ok=True)
        shutil.copytree(package, output)
    print(f"Artifacts: {output}")
    if args.preview:
        print("Unpublished preview: tag/clean-checkout requirements were NOT enforced.")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, subprocess.CalledProcessError) as error:
        raise SystemExit(str(error)) from error
