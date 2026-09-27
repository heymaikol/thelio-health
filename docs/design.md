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

The command runner still uses installed programs from PATH, so its trust boundary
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
