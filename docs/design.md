# V1 design and interface research

## Language and scope

Go provides a single binary, structured subprocess cancellation, mature JSON/XML/
CSV support and straightforward fixture tests. Python offers fast iteration but
adds an interpreter/runtime distribution concern. Rust supports equally strong
native deployment but adds implementation complexity without a corresponding
benefit for this read-only, mostly interface-driven utility. Go is therefore the
choice; v1 has no third-party modules.

A one-shot CLI is the first vertical slice: collect → parse → evaluate → report.
There is no plugin framework, daemon, database, score, repair subsystem or TUI.
The project name remains `thelio-health`. MIT is the initial license choice.

## Code organization

| Layer | Location | Responsibility |
| --- | --- | --- |
| Entry point | `cmd/thelio-health` | Flags, cancellation, output selection, exit codes |
| Collection/capabilities | `internal/health/collect.go` and domain files | Read proc/sys, enumerate available hardware, orchestrate fixed command queries |
| Subprocess boundary | `internal/health/runner.go` | Explicit argv, locale, bounded stdout/stderr, deadlines, process-group cancellation, missing/permission errors |
| Adapters/policy | Domain files | Parse tool/proc formats into typed observations; evaluate named policies |
| Findings/rendering | `internal/health/model.go` | Schema, explainable aggregation, sorting, redaction and terminal output |
| Tests | `internal/health/*_test.go`, `testdata` | Fixture trees and injected Runner; real subprocess failure-path tests |

Files share a small internal package. Parse and threshold functions are separate
from collection; no commands live in rendering. `Collector.Root` redirects
filesystem reads in tests and `Runner` replaces subprocesses. These seams let
policies be tested without duplicating a whole operating system abstraction.
Findings keep observed variable data in `Evidence` so redaction can remove it
structurally. User-facing descriptions and advice are static.

## Interface decisions and sources

Research combines installed Fedora 44 command help/manuals, safe local probes,
and these upstream references. No host diagnostics were transmitted for research.

| Area | Decision / source |
| --- | --- |
| CPU/memory | Read procfs and sysfs. Use [PSI](https://www.kernel.org/doc/html/latest/accounting/psi.html) for sustained memory stalls; `MemAvailable` avoids confusing reclaimable cache with pressure. cpufreq governor/frequency and cumulative throttle counters do not alone establish a fault. |
| Temperatures/fans | Use [hwmon sysfs ABI](https://docs.kernel.org/hwmon/sysfs-interface.html). Temperature values are usually millidegrees, limits optional, alarm flags hardware-defined. Board-specific scaling and labeling remain limitations; generic voltage interpretation is deferred. |
| Storage capacity | Installed util-linux `findmnt --list-columns` verified `SIZE`, `AVAIL`, `INO.TOTAL`, `INO.AVAIL`; byte counts can be numeric while inode counts are strings. A subprocess bounds filesystem queries and excludes network/FUSE mounts. |
| Drive health | [smartctl manual](https://github.com/smartmontools/smartmontools/blob/main/src/smartctl.8.in), also checked against installed 7.5 manual. Exit status is a bitmask, not a Boolean: access errors and health evidence must be handled independently. Smartmontools already provides NVMe health, avoiding duplicate nvme-cli adapters in v1. |
| GPU | [NVIDIA SMI documentation](https://docs.nvidia.com/deploy/nvidia-smi/). Explicit CSV fields; unsupported fields become unavailable without suppressing independent active-limit evidence. Try current clock-event terminology then legacy throttle terminology. Only thermal and external power-brake reasons are actionable here; idle/utilization power limiting is normal. |
| OS | Installed systemd 259 and local journal JSON probes. Specific kernel event patterns carry severity; priority alone does not. A missing/empty journal cannot prove no historical errors. Mixed-validity journal records preserve useful evidence and declare incomplete coverage. Failed units include mount failures, with current state and failure time/result where exposed. |
| Reboot | [DNF5 needs-restarting](https://dnf5.readthedocs.io/en/stable/dnf5_plugins/needs_restarting.8.html). JSON boolean is required; exit 1 alone is ambiguous with errors. `--cacheonly` avoids repository refresh, and absent cache remains UNKNOWN. |
| Firmware | [fwupdmgr upstream manual](https://github.com/fwupd/fwupd/blob/main/src/fwupdmgr.md) and installed 2.1.7 help. JSON with metadata, remote and unreported-history checks suppressed. Only existing metadata is consulted; freshness is not claimed. |
| System76 | Local `system76_io` hwmon exposes two fan tachometers. Standard hwmon provides useful support without vendor commands. No stable vendor-specific health query was needed for v1. |
| Hardware/power | sysfs DMI avoids privileged dmidecode and unique identifiers. PCI/USB enumeration is context, not a pass/fail test. Alarm flags and kernel evidence are useful; generic PSU diagnosis is not defensible. |
| Network | sysfs operstate and kernel driver errors; expectations are not inferred from inactive interfaces. Deep connectivity work stays in Network Doctor. |

Fedora package verification:
[smartmontools](https://packages.fedoraproject.org/pkgs/smartmontools/smartmontools/),
[nvme-cli](https://packages.fedoraproject.org/pkgs/nvme-cli/nvme-cli/),
[lm_sensors](https://packages.fedoraproject.org/pkgs/lm_sensors/lm_sensors/),
[fwupd](https://packages.fedoraproject.org/pkgs/fwupd/fwupd/),
[dnf5-plugins](https://packages.fedoraproject.org/pkgs/dnf5/dnf5-plugins/).
Installed RPM ownership verified util-linux tooling. No package was installed.

## Observed host constraints

Development host: Fedora 44, Intel i5-13400 (16 logical CPUs/10 reported cores),
about 31 GiB usable RAM, NVMe and SATA storage, System76 IO fans. The development
sandbox has a separate mount/device/access view: system mounts appear read-only,
GPU/device nodes are inaccessible, and system D-Bus calls are denied. Those are
coverage limits, not evidence that the workstation is failing.

The NVMe hwmon driver exposed a secondary temperature limit of roughly 65,262°C;
v1 ignores implausible limits. The current kernel sample was readable. An empty
MESSAGE in previous-boot JSON is a valid record and must not invalidate the scan.
DNF reboot inspection lacked existing repository cache under this user/sandbox;
the program preserves UNKNOWN rather than refreshing or guessing from exit 1.

## Deliberate boundaries

V1 uses documented heuristic resource thresholds, device-supplied thermal limits,
and narrow event classifiers. It does not establish long-term trends, manufacture
hardware certainty from inventory, or claim all warning-priority logs are faults.
Further work should be driven by actual host reports: persistent sampling for
throttle/error deltas, richer non-NVIDIA support, board calibration through
libsensors, then a TUI if useful. Keep every new warning tied to a specific
observation, defensible interpretation, and safe next action.

## Validation result

The binary built on Fedora 44; `go vet ./...`, fixture tests and race tests passed.
Core package statement coverage was 87%. Quick/full/JSON/redacted/plain-text
smoke tests passed in the development namespace.

A subsequent read-only run outside the sandbox, still as the normal user,
validated the NVIDIA and systemd adapters against real host access. It reported
systemd degraded with `abrt-oops.service` failed. NVIDIA metrics and performance
limit queries succeeded with no active thermal or hardware power-brake reasons.
SMART remained permission-denied; ECC and PSU telemetry were not exposed. These
observations describe a development-time snapshot, not the machine's ongoing
state. No service, package, firmware or configuration was changed.

## Correctness audit

The initial implementation and its 87% coverage were not sufficient validation.
The [subsequent audit](audit.md) documents reproduced false positives, discarded
partial evidence, parser assumptions and subprocess cleanup failures, plus fixes.
Hardware identity remains outside policy: no ABRT-specific suppression, no
universal GPU temperature threshold, and no NVIDIA requirement.

The ordinary command runner uses installed programs from PATH, so its trust boundary
is the local execution environment; it is not a sandbox for malicious utilities.
The internal package remains intentionally small. Some collection and policy
remain co-located in domain methods; this is design debt, not a reason for an
unrelated framework rewrite. Tests now exercise collector-level consequences as
well as standalone parsers.


## OOM coverage follow-up

Selected structured OOM evidence over speculative failed-boot inference. The host
runs systemd 259 with active systemd-oomd, and the installed systemd message catalog
provides `d989611b15e44c9dbf31e3c81256e4ed` (oomd kill) and
`fe6faa94e7774663a0da52717891d8ef` (kernel OOM observed by the manager).
See the [upstream catalog](https://github.com/systemd/systemd/blob/v259/catalog/systemd.catalog.in)
and [systemd-oomd documentation](https://www.freedesktop.org/software/systemd/man/latest/systemd-oomd.service.html).

The existing journal adapter now queries kernel transport OR these structured IDs
from systemd, with the existing timeout/output/record limits. A small OOM policy
function aggregates both sources and interprets timestamps; renderers are unchanged.
A single sample avoids duplicate kernel/manager OOM alerts. It deliberately does not
claim to correlate individual incidents. Invalid or future dates cannot raise an
OOM warning. Prior-boot OOM is always historical INFO; current-boot events only warn
with a confirmed age of at most 24 hours. Ordinary non-OOM journal policies remain
unchanged. Truncated samples no longer emit a no-events PASS alongside their UNKNOWN.

Host investigation found no EDAC controllers and root-readable-only raw DMI tables:
ECC remains unavailable, not absent. SMART still requires device permissions.
The previous journal ends with shutdown, filesystem sync and journal-stop messages;
these prove shutdown began, not that it completed. The watchdog-not-stopped message
in that sequence does not establish a watchdog reset. Boot history, missing final
messages and generic prior warnings are not reliable failed-boot verdicts. No new
boot-health heuristic or DIMM inventory was added. General journal completeness
cannot be established from a bounded unprivileged query.


## Explicit privileged storage scope

`storage --privileged` is deliberately a separate report, not a switch expanding
all collectors' privileges. It reuses drive discovery, JSON adapters, policy and
rendering. Root ordinary checks are rejected. The small privileged runner accepts
only fixed discovery/SMART argv, validates system executable ownership and device
nodes, and uses a minimal child environment. No daemon/helper/IPC, privilege drop,
setuid installation or credential handling is introduced. The user explicitly
trusts and launches the whole storage-only process as root. Root-controlled system
paths are the trust boundary; preventing a hostile root race is out of scope.

A `StorageOnly` branch is the only collection routing change: mount checks and all
other domain collectors are bypassed. The general runner's timeout, process-group
termination and output bounds are reused. CLI has no arbitrary root paths or output
files. Redaction continues to remove all evidence; static condition summaries keep
fault categories useful without retaining identifiers or raw SMART fragments.

Physical disks already appear in nodeps lsblk output despite LVM/encryption above
them. Query known whole sd/hd/NVMe names, omit logical layers and deduplicate NVMe
controllers. Explicit `-d nvme,0xffffffff` matters: smartctl 7.5 can otherwise select
namespace-specific health. No nvme-cli fallback is needed for the host's smartctl 7.5.
Unsupported topology stays a documented coverage limitation.

References: [smartctl upstream manual](https://github.com/smartmontools/smartmontools/blob/main/src/smartctl.8.in)
for JSON, standby, namespace selection and exit bitmask;
[libnvme SMART definitions](https://github.com/linux-nvme/libnvme/blob/master/src/nvme/types.h)
for warning bits, endurance and lifetime counters. Historical bitmask records and
reallocated counts are INFO rather than unaged warnings. Incomplete successful
fields cannot erase UNKNOWN coverage. Current warning bits and corroborated
failure evidence remain actionable; no universal temperature/wear formulas added.


Host validation: ordinary default/full/JSON/redacted modes retained their existing
WARNING from the failed ABRT service and UNKNOWN SMART access. The discovered
physical devices are a WD Blue SA510 SATA SSD and Samsung 990 EVO NVMe SSD; encrypted
volumes above both did not interfere with discovery. An explicit completed-feature
attempt using `sudo -n -- ./bin/thelio-health storage --privileged --json` stopped
with `sudo: a password is required`. At that stage no privileged storage evidence was obtained;
the subsequent user-run validation is recorded below. Fixtures validate both
protocol policies and secure subprocess behavior. Run the documented command from
an authorized terminal to complete hardware validation; do not infer health from
these fixture results.


## Post-validation storage audit

The user's privileged run on WD Blue SA510 2.5 2TB and Samsung SSD 990 EVO 1TB
reported PASS with complete selected-check coverage, corroborated by independent
smartctl 7.5 output. The audit found evidence omissions, not a false healthy
conclusion for those supplied values. The original `-H -A` query did not request
ATA logs or NVMe capabilities; status-bit handling alone therefore did not cover
ATA error/self-test logs. Queries now additionally read identification,
capabilities and (ATA only) existing error/self-test logs. No tests are executed.

Policy and authoritative semantics:

- ATA ID 199 plus exact `UDMA_CRC_Error_Count` label is lifetime transport/link
  history, INFO even when nonzero; it is not NAND/media-failure evidence.
- Unexpected power losses are INFO only with ID 174, exact
  `Unexpected_Power_Loss` label, smartctl database identification, and the
  validated WD Blue SA510 model family. No arbitrary vendor ID interpretation.
  The installed `/usr/share/smartmontools/drivedb.h` (7.5/6204, 2026-07-20)
  matches SA510 2TB and explicitly
  maps 174 to this raw counter. The release database documents the same attribute
  mapping for the earlier SA510 1000GB entry; see the upstream
  [drive database](https://github.com/smartmontools/smartmontools/blob/RELEASE_7_5/smartmontools/drivedb.h).
  This is context like NVMe unsafe shutdowns, not a claim of identical protocol
  semantics or data loss. Neither counter establishes whether events continue.
- ATA summary/extended error-log counts are INFO, including zero. Historical
  exit bits remain INFO as fallback. No current warning is inferred from count.
- Standard/extended self-test JSON supplies total failures and failures outdated
  by a newer successful extended test. Unoutdated failures warrant investigation
  (WARNING), not a claim of current failure or recency. Superseded failures stay
  INFO. Success adds no current-health credit. Missing counters are not zeros;
  malformed counters make coverage partial. Aborted/in-progress tests do not
  increment smartctl's failure totals. We do not invent wall-clock age from
  wrapping power-on-hour timestamps. See smartctl 7.5's
  [ATA JSON producer](https://github.com/smartmontools/smartmontools/blob/RELEASE_7_5/smartmontools/ataprint.cpp).
- Composite temperature limits apply to composite temperature; sensor locations
  and accuracy are implementation-specific. Crossing a composite reference with
  an individual sensor is visible INFO, not an invented sensor-specific failure.
  Actual controller warning bits still apply. Composite warning/critical limits
  produce WARNING/CRITICAL respectively. No universal SSD/ATA limit is introduced.
  Sources: [smartctl NVMe JSON producer](https://github.com/smartmontools/smartmontools/blob/RELEASE_7_5/smartmontools/nvmeprint.cpp)
  and [libnvme definitions](https://github.com/linux-nvme/libnvme/blob/master/src/nvme/types.h).

`smart-wd-sa510.json` and `smart-samsung-990-evo.json` are minimal reconstructions
from the values supplied in the validation report, using smartctl 7.5's JSON
layout. They are not copies of the full raw documents, which were not provided.
The SATA fixture retains only the reported successful extended-test entry;
unprovided timestamps and identifiers are omitted. Serial numbers, WWNs, EUI-64,
namespace identifiers and raw messages are absent. Privacy regression tests inject
synthetic identifiers and verify ordinary JSON, human output and redacted JSON.

Coverage still describes usable evidence for implemented selected diagnostics,
not exhaustive SMART interpretation. All new fields are allowlisted; identification
is used only for policy gating and is never copied into reports.

Audit validation: gofmt check, `go vet ./...`, `go test ./...`,
`go test -race ./...`, binary build and `git diff --check` passed with
`GOCACHE=/tmp/thelio-health-go-cache` (the default cache was sandbox read-only).
All three rebuilt privileged report modes were attempted with `sudo -n` outside
the sandbox and stopped at `sudo: a password is required`. Therefore no new live
report or live redaction result was obtained in this session. The supplied host
report remains the latest live evidence; fixture replay remains PASS with SATA
CRC/power-loss/error-log INFO and visible NVMe sensor temperatures. A terminal
rerun of the rebuilt binary is still required for post-change hardware validation.


## Interactive dashboard (post-storage validation)

The UI is confined to `internal/dashboard`; `internal/health` has no terminal UI
imports or policy changes. The command selects a renderer after argument/root
validation. Default mode requires terminal stdin and stdout and a usable TERM;
explicit commands and JSON always retain their existing renderer. The UI receives
completed reports through a collection function; a fresh collector runs sequentially
in one worker, and widget mutations run on tview's event loop. Refresh does not
change modes or acquire privileges. UNKNOWN remains missing/partial evidence;
category summaries are counts, not independently calculated health verdicts.
The engine has no structured per-finding age field, so the UI retains temporal
wording from evidence/summary rather than guessing age from IDs or severity.

### Terminal technology decision

| Option | Fit and tradeoff |
| --- | --- |
| Bubble Tea / Lip Gloss | A strong message/model testing approach and flexible styling. The reviewed Bubble Tea v1.3.10 requires Go 1.24 and brings a larger module tree; the newer v2 API is another integration choice. We do not need its animation/styling ecosystem for this snapshot browser. |
| tview v0.42.0 / tcell v2.8.1 | Chosen: existing keyboard lists, wrapped scrolling text, terminal capability handling, resize events and simulation screens cover the interaction. Compatible with the project's Go 1.23 baseline; nine external modules total. Callbacks require event-loop discipline, which the UI encapsulates. |
| Small in-house ANSI renderer | Fewer modules initially, but would own raw input, restoration, escape decoding, resize, Unicode cell widths and scrolling. Too much terminal framework maintenance for this task. |

Upstream sources inspected: [tview](https://github.com/rivo/tview),
[tview's pinned module](https://github.com/rivo/tview/blob/v0.42.0/go.mod),
[Bubble Tea's reviewed module](https://github.com/charmbracelet/bubbletea/blob/v1.3.10/go.mod),
and [Lip Gloss's reviewed module](https://github.com/charmbracelet/lipgloss/blob/v1.1.0/go.mod).
These are pinned-version comparisons, not claims about all future releases.
Both libraries provide established terminal support; neither makes a full-screen
UI universally screen-reader friendly. Explicit `check --no-color` remains the
accessible linear alternative. Our layout uses no boxes or decorative Unicode,
preserves severity text, and uses default terminal colors in monochrome mode.

There is no ticker, animation loop, hardware polling, or redraw timer in our UI.
tview blocks on events/updates while idle. Collection displays a loading label;
previous results stay navigable until the new report arrives. Quit cancels the
collection context and lets the worker complete before normal terminal shutdown.
No progress percentage or collector concurrency was added.

### Dependency/license audit

All pinned module LICENSE files were inspected locally. Direct imports are tview,
tcell and x/term; the remaining six modules are transitive. No Bubbles, Lip Gloss,
logging library, configuration framework or testing framework was added.

| Module | Version | License |
| --- | --- | --- |
| github.com/rivo/tview | v0.42.0 | MIT |
| github.com/gdamore/tcell/v2 | v2.8.1 | Apache-2.0 |
| golang.org/x/term | v0.28.0 | BSD-3-Clause |
| github.com/gdamore/encoding | v1.0.1 | Apache-2.0 |
| github.com/lucasb-eyer/go-colorful | v1.2.0 | MIT |
| github.com/mattn/go-runewidth | v0.0.16 | MIT |
| github.com/rivo/uniseg | v0.4.7 | MIT |
| golang.org/x/sys | v0.29.0 | BSD-3-Clause |
| golang.org/x/text | v0.21.0 | BSD-3-Clause |

`go mod tidy` records the direct/indirect split; `go.sum` contains nine module
content checksums plus module-graph metadata checksums (including older versions
required by upstream modules). Those metadata entries do not add compiled packages. Binary redistributors must retain the applicable
upstream license/notices. Dependencies affect rendering only; no optional
system utility becomes a mandatory diagnostic dependency.

### Dashboard validation

Targeted model and simulated-screen tests cover ordering, healthy/critical states,
UNKNOWN, historical INFO, empty categories, long evidence/service names, escaping,
redaction, selection/help/refresh behavior, canceled collection, and terminal sizes
24x12, 40x18, 80x24 and 120x30. Routing tests cover terminal flags, explicit commands,
JSON and piped streams. Collection failures are tested as the engine's UNKNOWN
findings rather than inventing a separate UI error severity.

Formatting, vet, all tests, race tests, module tidy, diff checks and the production
build passed using writable Go caches under `/tmp`. Live unprivileged Thelio checks
confirmed `check`, `check --full`, JSON, redacted JSON, storage and piped default
output. JSON and explicit checks were also exercised with terminal stdin/stdout,
and returned without keyboard input or dashboard escape sequences.

The actual dashboard was exercised in a terminal with keyboard inspection,
unavailable/category navigation, refresh, quitting and live resizing between
100x30, 40x18, 24x12 and 80x24. The final narrow layout retains the failed service
name beneath the WARNING label. The host snapshot had 50 findings: 0 CRITICAL,
1 WARNING (`abrt-oops.service`), 5 UNKNOWN; systemd degraded was INFO, NVIDIA and
memory pressure passed, and the visible sample contained no OOM evidence.
Unprivileged SMART stayed UNKNOWN. No privileged diagnostic or sudo command was
executed. An idle three-second sample observed zero additional process CPU ticks;
this is a smoke check, not a performance guarantee.
