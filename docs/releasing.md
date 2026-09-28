# Releasing thelio-health

The first planned version is **v0.1.0**: useful, hardware-validated initial
software, with a deliberately small support claim (Fedora 44, Linux x86_64).
Version numbers are chosen by the maintainer; nothing bumps them automatically.
Only `vMAJOR.MINOR.PATCH` tags without leading zeros are accepted for releases.
No release tag or remote is created by the scripts.

## Build and inspect locally

Requirements: the Go version in `.go-version`, Git, Python 3, GNU Make, and
Fedora `rpm-build` (including its normal dependencies). RPM inspection uses
`rpm`; archive inspection uses `tar`. Do not run build commands with sudo.
Normal development accepts Go 1.23 or newer; releases require the exact tested
Go version. Update `.go-version` deliberately and rerun validation when updating
that toolchain. Modules download on first build, never while running the app.

```sh
make check
make build
./bin/thelio-health --version
python3 scripts/release.py --preview v0.1.0
cd dist/v0.1.0-preview
sha256sum --check SHA256SUMS
tar -tzf thelio-health_0.1.0_linux_amd64.tar.gz
rpm -qpi thelio-health-0.1.0-1.x86_64.rpm
rpm -qpl thelio-health-0.1.0-1.x86_64.rpm
rpm -qp --requires --scripts thelio-health-0.1.0-1.x86_64.rpm
```

Preview mode permits an uncommitted checkout and absent tag; it is for local
validation only. It injects the candidate version, with a `-dirty` commit suffix
when appropriate. Never publish a preview. Output directories must not already
exist; move the previous candidate aside before rebuilding. Only successful
builds are copied into `dist/`.

The three release assets are:

- `thelio-health_0.1.0_linux_amd64.tar.gz`
- `thelio-health-0.1.0-1.x86_64.rpm`
- `SHA256SUMS`

The flat archive contains exactly `thelio-health`, `LICENSE`,
`THIRD_PARTY_LICENSES`, `README.md`, and `BUILD-INFO.txt`. The RPM installs the
same executable in `/usr/bin`, notices under `/usr/share/licenses/thelio-health`,
and README/build information under `/usr/share/doc/thelio-health`. It has no
scriptlets, services, configuration files, privilege grants, hard dependencies
on diagnostic tools, or weak dependencies that install tools by default.

This is an **upstream binary RPM**, not a Fedora repository submission or an
SRPM. A future Fedora-maintained source package should use the current Fedora
Go vendor/build tooling. The spec intentionally preserves the canonical Go
binary. Bundled Go module versions are exposed as RPM `Provides`, and all linked
module licenses are included. No fabricated project URL is supplied before the
repository has a public home. `rpmlint` may report the intentional static/non-PIE
Go binary, retained debug data, missing URL, and absent man page; the README and
`--help` provide usage. These are not claims of Fedora distribution acceptance.

## Tag and CI (only after explicit release approval)

Start with a clean reviewed commit and passing local validation. First configure
the intended GitHub repository separately; none is assumed by this project.
When approved, the maintainer creates an annotated `v0.1.0` tag on that exact
commit and pushes that tag to the intended remote. Do not move a published tag.
For a local tagged build use `python3 scripts/release.py v0.1.0`.

The release workflow runs only on version-shaped tag pushes. The script then
validates the stricter version syntax, clean checkout, and exact tag-to-HEAD
match. CI checks out the event's commit, runs the full quality gates, builds in
a Fedora 44 container with the pinned Go toolchain, inspects the package, and
checks SHA-256 sums. It builds the artifacts twice and requires identical checksums. Ordinary pushes/PRs run tests and never publish.

The upload uses the exact `dist/$RELEASE_TAG/` directory, without a wildcard:
its three files become the artifact root. Downloading into `artifacts/` must
produce `artifacts/SHA256SUMS` and the matching version's tarball and RPM directly.
The publish preflight rejects extra files, nesting, missing/misnamed files and
checksum failures before contacting the release API. `make check` exercises
these commands and asserts the workflow's upload/download paths.

A separate job with GitHub's built-in token creates a **draft** GitHub release
only after those checks succeed. Review the draft's assets and notes, then
publish it manually in GitHub. No third-party publishing secret is needed.
Actions are pinned to full commit IDs, checkout credentials are not retained,
and only the publishing job has write permission. Untrusted tag text is passed
through environment variables and quoted arguments, never interpolated as shell
code. Concurrent attempts for the same tag are serialized.

If validation fails, no draft is created. Inspect the failed logs and artifacts;
rerun a transient failure on the same immutable tag. If source changes are
needed, make a fix commit and choose a new version if the tag has been shared.
If publication fails midway, inspect/delete the incomplete draft before rerunning
(the workflow refuses to overwrite an existing release). Never silently replace
assets already published. Do not weaken checks just to complete a release.

## Reproducibility and trust boundaries

`make build` uses the checked-in graph (`-mod=readonly`), `-trimpath`,
`-buildvcs=false`, `CGO_ENABLED=0`, and fixed `linux/amd64` baseline CPU settings.
It disables ambient workspace/compiler flags. Version and full commit ID are
injected; there is no build-time clock value. Plain `go build` remains valid but
uses the source's `0.1.0-dev` default with no injected commit. A default canonical
build also stays `0.1.0-dev` even on a release tag; the release script explicitly
supplies the chosen release version.

Byte identity requires the same source, version/commit identity, exact Go
compiler, module contents, and flags. Different Go releases are not expected to
produce the same bytes. `BUILD-INFO.txt` records those inputs without local paths.
Tar entries use sorted names, fixed ownership/modes, the source commit timestamp,
and timestamp-free gzip headers. RPM build host/time/file timestamps are
normalized; RPM bytes can still depend on the RPM version, Fedora macros and
compression implementation. The Fedora CI image/package repositories are not
immutable snapshots, so cross-environment RPM byte identity is not promised.

Local validation on the Thelio (Go 1.27.0, RPM 6.0.2) produced identical binaries
from different checkout paths with a fresh build cache, and identical tarball/RPM
checksums across repeated builds. RPM installation/removal was exercised with a
user-owned temporary database and relocated payload; all payload files were removed.
Rootless verification had only expected ownership differences. The maintainer also
validated system-wide RPM installation, the packaged standard check, and removal
on the Fedora 44 Thelio using the `af32294` candidate. Checksums and binary identity
matched; the check reported the expected WARNING (one failed service, five
unavailable checks), and RPM confirmed removal.

The first hosted run (36356851570, tag `v0.1.0`, commit `7b00b83`) failed before
packaging; no release was created. `go mod tidy` did not change either module
file. The Fedora container's runner-owned workspace was not trusted by later
Git commands: checkout's safe-directory entry existed only in its temporary
configuration. Git's two-path diff fell back to comparing `go.mod` with `go.sum`
outside a recognized repository. Their logged blob IDs matched the committed
files. A Fedora 44/Go 1.27.0 cold-cache reproduction confirmed identical files
before/after tidy and the ownership error; trusting just the workspace fixed it.
Earlier local checks used same-owner checkouts, so cold caches did not expose
this container ownership difference.

Both workflows now trust only `$GITHUB_WORKSPACE` for subsequent Git commands;
credentials remain unpersisted. Ordinary pushes/PRs also test in Fedora 44, so
this environment is exercised before tagging. `make check-modules` first
requires a recognized Git checkout, verifies/tidies modules, then compares both
files against `HEAD` (including staged changes). `make check` runs that gate
before tests. Tests cover missing checkout, staged/unstaged module edits, and
clean checkouts containing committed untidy input. Repeat release validation
from a fresh clone with the pinned toolchain; a cold Go cache alone is not a
substitute for reproducing the CI checkout and user/ownership setup.

The next hosted branch run passed the module and Go checks but failed the
install lifecycle test: its smaller container tool set omitted `diffutils`,
which provides `cmp` for safe uninstall. Local validation and the release
container already had it installed. Branch CI now explicitly installs it too.
Reproduce branch tests with the branch workflow's package list before adding
release packaging tools; a richer container can hide missing prerequisites.
Lifecycle assertions include captured command output and verify that rejection
of a replacement file actually reports differing contents.

The unrelated Node 20 annotation did not cause the failure; the hosted runner
already ran those actions under Node 24. Official checkout v7.0.1 and setup-go
v7.0.0 declare Node 24, but their major-version updates are deferred to a
separate pinned-action change with hosted validation. No action pins were
changed as part of the ownership fix. Keep the public `v0.1.0` tag immutable;
after the fix passes hosted branch CI, use a new version such as `v0.1.1`.

Use [the v0.1.0 release notes](releases/v0.1.0.md) when reviewing that draft:
`gh release edit v0.1.0 --notes-file docs/releases/v0.1.0.md`.

Checksums detect corruption, not malicious replacement of both an asset and its
checksum. Module checksums/verification and action pins help constrain inputs;
they do not constitute a fully hardened supply chain. No signing keys or artifact
attestations are configured yet. GitHub attestations are useful once the hosting
repository/visibility and release policy are established; adding OIDC permissions
and another action before that is deferred. The RPM is unsigned.

References used for this design: [Go build flags](https://pkg.go.dev/cmd/go),
[Fedora Go packaging](https://docs.fedoraproject.org/en-US/packaging-guidelines/Golang/),
[GoReleaser RPM packaging](https://goreleaser.com/customization/package/nfpm/), and
[GitHub artifact attestations](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations).
GoReleaser/nFPM would add another versioned build tool for one target; a small
Python standard-library script plus the installed RPM tool keeps package contents
and metadata inspectable. A Makefile-only pipeline would make license aggregation,
input validation and deterministic archive handling harder to review.
