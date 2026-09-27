# thelio-health

Read-only, offline Linux workstation health diagnostics. Answers **what needs
attention, what looks normal, and what could not be checked**. Built first for a
System76 Thelio on Fedora, without requiring System76 or NVIDIA hardware.

Version 0.1 is an initial usable CLI, not a hardware certification tool. No
health score, telemetry, automatic repairs, package installation, or internally invoked `sudo`.

## Build and run

Initial supported release target: **Fedora 44, Linux amd64 (x86_64)**.
Other distributions and architectures are not claimed as supported releases.
Development requires Go 1.23 or newer, Git and Make; release builds use the exact
tested Go version in `.go-version`. Go modules fetch the pinned terminal UI dependencies
on the first build; the application itself remains offline.

```sh
make build
./bin/thelio-health
./bin/thelio-health check --quick
./bin/thelio-health check --full
./bin/thelio-health --json
./bin/thelio-health --json --redact > report.json
./bin/thelio-health --no-color
```

`make build` only builds `bin/thelio-health`; it does not install anything or
need root. `--version` includes the version and commit (with `-dirty` for a
modified checkout). Direct `go build` remains possible but lacks injected commit
metadata. Set `GOCACHE` to a writable directory if your default cache is read-only.

## Local Linux installation and uninstall

Check for an existing installation first: `command -v thelio-health` and
`type -a thelio-health`. Do not overwrite a manual or RPM-managed copy blindly.
After `make build`, choose one installation method:

```sh
# Per-user; ensure ~/.local/bin is on PATH.
make install PREFIX="$HOME/.local"
make uninstall PREFIX="$HOME/.local"

# Or system-local (build as your ordinary user first).
sudo make install
sudo make uninstall
```

The default prefix is `/usr/local`; `DESTDIR` supports an isolated staging root,
for example `make install DESTDIR=/tmp/thelio-stage PREFIX=/usr`. Install refuses
an existing path. Uninstall removes only a binary identical to `bin/thelio-health`,
so keep that build until uninstalling; it leaves shared directories intact.
No service or background process is installed.

## Fedora RPM and release verification

From a downloaded release directory containing both artifacts and `SHA256SUMS`:

```sh
sha256sum --check SHA256SUMS
rpm -qpi thelio-health-0.1.0-1.x86_64.rpm
rpm -qpl thelio-health-0.1.0-1.x86_64.rpm
sudo rpm -i thelio-health-0.1.0-1.x86_64.rpm
thelio-health --version
# Later:
sudo rpm -e thelio-health
```

The upstream RPM is unsigned; verify checksums from the trusted release location
before installing. Checksums alone do not authenticate the publisher. `rpm -i`
installs only this package and does not fetch diagnostic tools. The executable
is `/usr/bin/thelio-health`, with license notices and documentation under
`/usr/share`. RPM installation/uninstallation does not grant privileges or modify
SMART, sudoers, udev, services, timers, or PolicyKit configuration.

Alternatively, extract `thelio-health_0.1.0_linux_amd64.tar.gz` into an empty
directory and run `./thelio-health` there without installation. The archive also
includes license notices, this README and reproducible-build metadata.

Optional tools listed below remain optional: missing or inaccessible tools mean
UNKNOWN/partial coverage, not a broken installation. No optional RPM dependencies
are installed automatically. Privileged SMART remains a separate explicit command:

```sh
sudo thelio-health storage --privileged
```

Build local candidate artifacts with `python3 scripts/release.py --preview v0.1.0`
(requires the pinned Go version, Python 3 and Fedora `rpm-build`). See the short
[release process](docs/releasing.md) for tagged builds, CI, reproducibility limits,
and publishing a reviewed draft. No release has been published by these scripts.

## Modes and output

| Mode | Scope |
| --- | --- |
| Default / `check` | Current metrics, SMART, GPU, sensors, systemd, current-boot kernel and crash evidence from the last 24 hours |
| `--quick` | Current metrics and systemd; skips SMART and historical journal queries |
| `storage` | Physical-drive health only; optional `--privileged` requires an explicit root launch |
| `--full` | Default checks plus the previous boot's kernel sample, cached fwupd update metadata, and DNF5 reboot hint |

`--timeout=5s` sets each external command's deadline (maximum 1 minute).
Commands run sequentially; this is not an overall scan deadline. Output per
command stream is capped at 4 MiB. Ctrl-C cancels command execution.

Text groups warnings and critical findings first, then categories and unavailable
checks. Colors are automatic on terminals; `NO_COLOR` and `--no-color` disable
them. Every warning includes evidence, its source, why it matters, and a safe next
step. Full details are also available as JSON.

```text
thelio-health 0.1.0-dev  •  WARNING  •  coverage: partial  •  standard
0 critical · 1 warning · 2 unavailable. Snapshot of selected checks.
```

An unavailable tool is never converted into a drive or GPU failure.

## Interactive dashboard

Run `thelio-health` in a terminal for a navigable snapshot. The top shows the
engine's overall severity, coverage, problem/unavailable counts, and (when space
permits) the platform and snapshot time. WARNING and CRITICAL findings come first,
with observed evidence directly beneath them. An UNKNOWN entry opens unavailable
checks; category entries show counts of the original severity labels. Enter a
category to browse its findings, or a finding to read its evidence, source,
reasoning and next action. History stays INFO wherever the engine says INFO.

| Keys | Action |
| --- | --- |
| Up/Down or `j`/`k` | Move through entries; scroll finding details/help |
| Enter | Inspect the selected finding or category |
| Esc or `q` | Back; quit from the overview |
| Ctrl-C | Cancel collection and quit from anywhere |
| `r` | Collect a new snapshot, keeping the previous snapshot visible |
| `?` | Toggle help |

Collection is sequential, with a visible collecting state. Refresh is manual;
there is no polling, automatic SMART loop, trend storage, or background process.
Repeated refresh presses during collection are ignored. Selection is retained by
category/check ID when that entry remains present. IDs containing device indices
are not persistent hardware identities. Quick/full selection, timeouts, and
redaction persist across refreshes. Help returns to the same detail scroll position.
On short screens, refresh status stays on the first line alongside the previous
overall severity. Screens smaller than 20 columns or 6 rows show a resize hint.

Interactive selection rules:

- Default command (including `--quick`, `--full`, `--redact`, or `--no-color`)
  opens the dashboard only when **both stdin and stdout are TTYs** and `TERM` is
  neither empty nor `dumb`.
- Explicit `check` and `storage` commands always produce deterministic reports.
- `--json` always produces JSON only, including in a terminal. `--json --redact`
  retains its existing privacy behavior.
- Redirecting/piping either stdin or stdout gives normal text output. For example,
  `thelio-health | cat` never waits for dashboard input.
- Normal quit returns the last completed report's existing exit code; quitting
  before the first snapshot returns 0. Ctrl-C returns 130. Terminal setup errors
  return 2 with advice to use `thelio-health check`.

Narrow screens use the same vertical list, reduce identity details, and wrap
finding details. List previews may be clipped; Enter reveals the full text.
There are no Unicode borders or color-only severity meanings. `NO_COLOR` (when
set) and `--no-color` disable colors; selection remains marked with reverse video.
For screen readers, basic terminals, or a linear scrollback report, use
`thelio-health check --no-color`.

The dashboard remains unprivileged and never invokes sudo. SMART permission
failures remain UNKNOWN. Privileged storage is a separate explicit operation:
`sudo ./bin/thelio-health storage --privileged`. The dashboard does not import
that report or remember a previous privileged run.

## Health interpretation

| Severity | Meaning |
| --- | --- |
| PASS | The named observation passed its specific policy |
| INFO | Context or a signal without a defensible fault threshold |
| WARNING | Evidence deserves investigation; failure is not established |
| CRITICAL | A reported failure, integrity error, hardware critical limit, or severe resource shortage |
| UNKNOWN | Missing, inaccessible, invalid, unsupported, or incomplete data |

Overall severity is CRITICAL if any critical finding exists, otherwise WARNING
if any warning exists. With no detected problems, any UNKNOWN finding makes the
overall result UNKNOWN, with `coverage: partial`. Otherwise it is PASS when at
least one check passed. UNKNOWN means **incomplete assessment**, not unhealthy.
“Complete for selected checks” means every selected implemented diagnostic
obtained usable evidence. It does not mean every SMART attribute or possible
storage failure mode was assessed. A PASS is not a claim that every component is healthy.

Exit codes: **0** no detected issues in completed selected checks; **1** warning
or critical finding; **2** usage/report-writing error; **3** incomplete assessment
without detected issues; **130** canceled. JSON is written even for exits 1 or 3.

## What it checks

| Area | Interfaces and interpretation |
| --- | --- |
| CPU | `/proc/cpuinfo`, load averages, cpufreq policies, thermal throttle counters. Warns when both 5- and 15-minute load exceed 1.5× logical CPUs. Load includes I/O wait; it is not CPU utilization. Historical throttle counts and governors are context. |
| Memory | `MemAvailable`, RAM and swap totals, memory PSI, EDAC corrected/uncorrected counters, kernel and structured systemd OOM evidence. Ordinary cache and swap use are not failures. |
| Storage | Local mounted filesystem byte/inode availability through `findmnt`; read-only mounts as context; physical disks through `lsblk`; ATA/SCSI/NVMe SMART through `smartctl` JSON. |
| GPU | PCI capability detection; NVIDIA temperature, utilization, VRAM and thermal/power-brake reasons through `nvidia-smi`; Xid evidence from kernel logs. Non-NVIDIA machines skip NVIDIA queries. |
| Thermals | hwmon temperatures, device limits and alarms; fan RPM and explicit controller fault/alarm flags. System76 IO fans work through the standard interface. |
| OS | Release, kernel, uptime, failed systemd units including mounts with failure time/result, degraded state, bounded kernel journal classification, structured systemd-coredump events. Full mode adds previous-boot evidence and DNF5 reboot recommendations. |
| Network | Non-loopback link states and recognized network-driver errors; failed NetworkManager units appear in systemd results. No DNS, ping, speed test, or external traffic. |
| Hardware / power | Non-unique DMI platform fields, PCI/USB counts, voltage alarm flags, recognized ACPI/power errors. Full mode queries firmware releases from existing local metadata. |

Resource policies are explicit heuristics: space/inodes warn at ≤10% remaining,
critical only when none remain. A low percentage on a large drive does not
by itself establish critical exhaustion. Memory warns for <10% available plus ≥1% full PSI over 60 seconds,
or ≥10% full PSI independently; <2% available plus ≥10% full PSI is critical.
Failing SMART/prefail status and NVMe reliability/read-only/backup/persistent-memory warning bits are critical; NVMe spare/temperature warning bits warrant WARNING;
lifetime media errors, recognized ATA pending/uncorrectable sector attributes,
and consumed endurance warrant review. Vendor-specific ATA IDs alone are not interpreted.
Historical SMART errors are not automatically current failures. Recent journal
errors warrant WARNING, not an unsupported claim of an ongoing failure. Previous-
boot events older than 24 hours, or with unknown age, are INFO; recent ones retain
their rule severity, except OOM evidence from previous boots, which is always INFO. Persisted Btrfs counters are INFO unless separate new-error
evidence exists. Log matches count records, which can repeat the same incident.

One currently failed system unit can legitimately make the overall state WARNING.
Failure age is shown when systemd exposes it; age alone does not prove harmlessness.
The degraded manager state is INFO when failed units already explain it, avoiding
double counting. A unit that has recovered between queries is reported as INFO.
There is no service-name allowlist or automatic reset of failed states.

Temperatures use exposed device limits, not a universal CPU/GPU cutoff. Values
outside plausible sensor ranges and impossible limits are rejected or ignored.
Uncalibrated motherboard voltage readings are not interpreted. Zero fan RPM
alone is INFO. NVIDIA idle and software power caps are not fault conditions.

## Optional Fedora packages

Package names were checked against Fedora package records and the development
machine. The program does not install anything.

| Package / utility | Benefit |
| --- | --- |
| `util-linux-core` / `findmnt`, `util-linux` / `lsblk` | Local filesystem capacity and block-device enumeration |
| `smartmontools` / `smartctl` | SMART and NVMe health; normally needs device access |
| NVIDIA driver-provided `nvidia-smi` | NVIDIA metrics; use the tool matching your existing driver installation |
| `systemd` / `systemctl`, `journalctl` | Services and historical kernel evidence |
| `fwupd` / `fwupdmgr` | Full-mode cached firmware update information |
| `dnf5-plugins` / `dnf5 needs-restarting` | Full-mode reboot hint; JSON support and existing repository cache are required |
| `lm_sensors` / `sensors` | Useful manual cross-check with board-specific labels/calibration; not required by the direct hwmon collector |
| `nvme-cli` / `nvme` | Useful manual NVMe diagnostics; v1 obtains NVMe health via smartctl, so it is not a runtime requirement |
| `dmidecode` | Manual SMBIOS/ECC inventory when permitted; v1 reads safe sysfs DMI fields instead |

No `sensors-detect`, device self-tests, SMART enable commands, firmware refresh,
update commands, or power profile changes are run.

## Permissions and offline behavior

Run as your ordinary user first. `/proc` and hwmon commonly work without root.
SMART often does not. Journal access depends on distribution policy, groups,
retention and namespace. Systemd/fwupd D-Bus access may be blocked in sandboxes.
Root execution is accepted only for `storage --privileged`, described below.
The program never escalates itself or changes access controls.

`smartctl -n standby,2` avoids waking supported sleeping ATA disks for diagnostics;
unsupported devices/controllers may still spin up. All device commands request
information, never repairs or self-tests.

Full mode uses DNF5 `--cacheonly` and suppresses fwupd metadata/remote/report
prompts. It never requests refresh, downloads or uploads. Missing cache is
UNKNOWN, not a reason to go online. Installed utilities/daemons may maintain
their own operational logs; thelio-health does not change system configuration.
A kernel task blocked in uninterruptible I/O may outlive a userspace timeout.

## Optional privileged storage diagnostics

Start with ordinary checks. Permission denied, unavailable tools, sleeping drives,
unsupported devices and incomplete responses remain UNKNOWN. Filesystem availability
is independent of physical-drive health.

```sh
./bin/thelio-health storage
# Only after reviewing and trusting this binary:
sudo ./bin/thelio-health storage --privileged
sudo ./bin/thelio-health storage --privileged --json --redact
```

The program never invokes sudo or prompts for a password. Without effective UID 0,
`storage --privileged` returns an UNKNOWN report (exit 3) with rerun instructions;
JSON stays valid JSON. `--full` never elevates. `check --privileged` is rejected;
`storage` does not accept `--quick` or `--full`. Root launches of ordinary checks
are rejected so other collectors are not accidentally given broader access.

This is one root process, **not privilege separation**. Its scope is restricted to
physical-drive discovery and read-only SMART/NVMe queries. The only subprocesses are:

```text
/usr/bin/lsblk --json --nodeps --output NAME,TYPE
/usr/sbin/smartctl -n standby,2 -H -A -j -i -c -l error -l selftest -- /dev/sdX
/usr/sbin/smartctl -n standby,2 -H -A -j -i -c -d nvme,0xffffffff -- /dev/nvmeXnY
```

`hdX` is also supported. Commands use explicit argv, deadlines and bounded output.
The privileged runner rejects other commands/arguments, ignores PATH and inherited
child environment settings, runs children from `/`, and requires root-owned
executables and directories without group/other write access. Device nodes must
be non-symlink whole block devices matching sysfs major/minor numbers. There is no
user-supplied device/file path, report-file option, temporary file, credential store,
self-test, SMART enable command, repair, or permission change. Shell redirection is
performed by your shell; avoid wrapping output redirection in a root shell.

You must trust the binary you launch, installed smartmontools/lsblk, their system
configuration/libraries, and the root administrator. These checks are not a sandbox
against malicious root or compromised firmware. A diagnostic read can still wake
some controllers; `-n` only avoids this where supported. System audit facilities
may record the explicit sudo launch. No telemetry or network access is requested.

Discovery includes whole SATA/SAS/USB disks and NVMe namespaces independently of
mounts, including parents of encrypted/LVM volumes and unmounted/removable disks.
Partitions, device-mapper layers, loop and zram are not queried. Other disk interfaces
are UNKNOWN. One broadcast health query per NVMe controller avoids duplicate
namespace reports. Hardware RAID, multipath, NVMe fabrics and unusual bridges are
not fully mapped; a virtual SCSI disk may simply report unsupported SMART.

smartctl JSON is the canonical source for both ATA/SCSI and NVMe. nvme-cli is not
invoked as a fallback: it normally has the same permission requirement, and a second
source adds duplicate evidence and parsing work. Missing smartctl remains UNKNOWN.

Policy: an available overall status or NVMe warning byte can support PASS for that
observation. Command/parse failures prevent a healthy verdict while preserving
independent failure evidence. SMART exit bits are a bitmask, not a boolean failure.
Bits 3/4 indicate failure/prefail; bits 0–2 indicate unavailable/partial coverage;
bits 5–7 are historical INFO. NVMe spare below the drive threshold, endurance used
at least 100%, lifetime media integrity errors, and recognized ATA pending or
uncorrectable attributes warrant WARNING. Lifetime media errors merit investigation
but do not prove a new error occurred today. Reallocated sectors, unsafe shutdowns,
error-log entry counts, power cycles/hours and busy time are historical INFO;
nonzero counters alone are not current failures. No generic ATA SSD wear formula or
universal drive temperature limit is used. Firmware's NVMe temperature warning is
interpreted alongside exposed composite limits. A PASS cannot predict future failure.

Storage history includes recognized ATA UDMA CRC counters (transport/link history),
database-identified WD Blue SA510 unexpected power losses, ATA error-log counts,
and NVMe lifetime counters as INFO. No baseline is stored: the program cannot tell
whether these counters are increasing. SMART self-test failures not superseded
by a later successful extended test warrant WARNING for investigation, with age
and current condition unknown. A successful old test does not establish current
health. Reading self-test logs never starts a test.

NVMe composite temperatures are compared with controller-provided composite
limits. Individual sensors are displayed; a sensor at or above the composite
warning reference gets INFO explaining that its own limit is unavailable.
Controller temperature warning bits still warrant WARNING. Neither a universal
SSD cutoff nor a generic ATA temperature threshold is imposed.

## JSON and privacy

JSON schema version 1 contains `schema_version`, `version`, `generated_at`,
`mode`, `overall`, `coverage`, `redacted`, and `findings`. Each finding includes
`id`, `category`, `severity`, `summary`, `evidence`, `source`, and optional `why`,
`next`, and an allowlisted `reason` for unavailable checks. IDs identify checks within a report; numeric device indices are not
persistent hardware identities. Consumers should tolerate additional fields and
finding IDs. Evidence is explanatory text, not a stable metrics API.

Default reports are **local diagnostic reports, not anonymized exports**.
The collector does not intentionally export serial numbers, MAC/IP addresses,
UUIDs, hostnames or usernames. Mount paths, unit names, hardware models and raw
matched journal messages can still identify a machine or person.

Use `--redact` before sharing. It removes **all collected evidence**, preserving
static check IDs, summaries, severities, sources, availability reasons and advice. This sacrifices
measurements and exact troubleshooting details instead of relying on incomplete
regular-expression redaction. Timestamp, program version and selected mode remain.
This is evidence removal, **not guaranteed anonymization**: the combination of
check categories, findings, timestamp and version can still be distinctive.
Review even a redacted report before publication. Nothing is uploaded.

## Limits and next steps

- One snapshot, no background monitoring or baselines. Throttle/error counters
  can be historical. CPU topology fields depend on architecture.
- Filesystem checks cover ext2/3/4, XFS, Btrfs, VFAT, F2FS and ZFS mounts visible
  in this namespace. No network/FUSE probes, unmounted partition checks, RAID
  assessment, Btrfs metadata accounting, quota analysis, or filesystem scrubs.
  Btrfs and VFAT may expose no fixed inode pool.
- Read-only mounts can be intentional. V1 only escalates recognized filesystem
  error evidence; it does not infer failed mounts from `/etc/fstab` expectations.
- No memory test. No EDAC counters does not tell us whether ECC is installed.
- hwmon labels and limits can be wrong or require board calibration. Thermistor
  voltage channels are skipped. Non-NVIDIA GPUs get hwmon and journal coverage;
  proprietary vendor diagnostics are not implemented.
- Kernel matching is deliberately specific. Other warning/error priorities are
  counted as INFO for manual review. Current boot is limited to the last 24 hours
  and newest 2,000 records; previous boot to its newest 2,000. Truncation, empty
  kernel/OOM samples, and access limitations are reported. Binary journal messages are decoded; malformed or ambiguous records add an
  UNKNOWN coverage finding while other valid records are still evaluated. Older boots and userspace
  OOM killers other than systemd-oomd are not covered. Structured OOM coverage depends
  on systemd emitting its unit OOM catalog IDs; no matching record is not proof that
  no kill occurred. Coredumps use systemd's structured MESSAGE_ID rather than English message text; reporting still depends
  on journald retention and configuration.
- Offline firmware metadata cannot establish update freshness. System76 firmware
  management and `system76-power` controls are intentionally not invoked. No
  reliable general-purpose desktop PSU health test is available here.
- No expected network configuration is assumed: unplugged Wi-Fi or unused
  virtual interfaces are ordinary context. Link up does not prove connectivity.
- Live validation covered both a restricted development namespace and the host
  as the normal user. GPU/systemd checks worked on the host; SMART device access
  remained permission-denied and ECC/PSU telemetry was not exposed.

The terminal dashboard consumes the same report as text and JSON, without
changing collection or health policy.
See [design and interface research](docs/design.md) for the choices behind v1.

## Development

```sh
go test ./...
go test -race -cover ./...
go vet ./...
```

Tests use synthetic fixtures and temporary proc/sys trees. They cover healthy
and failing systems, OOM/Xid/I/O evidence, overheating, low disk/inodes, SMART
bitmasks and partial failures, failed/recovered units, missing GPU/tools, permission failures, malformed data,
empty/truncated journals, redaction, output errors, process deadlines and output
limits, inherited-pipe cleanup, stale events, and adversarial identifiers. No actual
hardware access is needed for unit tests. See [the audit](docs/audit.md) for verified
problems, fixes, host evidence, and remaining scope gaps.

MIT licensed. This project is independent of System76, Fedora and NVIDIA.

### OOM evidence and time

The bounded kernel query also selects systemd's unit kernel-OOM and systemd-oomd
kill MESSAGE_IDs, restricted to `_COMM=systemd`. This works with localized message
text and covers both system and visible user managers. No extra dependency or
privilege is required. Kernel and manager records are aggregated into one OOM
finding per boot sample; their counts are **records, not independent incidents**.

- Current boot, confirmed timestamp within the last 24 hours: WARNING, labeled a
  recent event. This means work was affected, not that memory is still exhausted.
- Previous boot (full mode), older events, missing/invalid/future timestamps: INFO.
- No matching records in a successfully decoded, nonempty, untruncated sample:
  INFO, explicitly limited to visible evidence. Retention/access may still be incomplete.
- Empty, unavailable, malformed, restricted or truncated evidence: UNKNOWN coverage;
  useful records are still evaluated, without a no-event conclusion.

The 24-hour window is an attention policy, not a hardware failure threshold.
Current pressure remains a separate PSI/MemAvailable check. A retained failed
service is also a distinct current state, even if its failure began with an OOM.
Redaction removes OOM messages and timestamps in evidence, preserving severity and
recent/historical summaries; it does not promise anonymization.
