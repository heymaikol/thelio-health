# Correctness audit — 2026-09-26

## Verdict

The original code had substantive correctness and reliability bugs despite its
passing tests. The reproduced issues below are fixed and covered by regression
tests. This is a usable, conservative v1, suitable for proceeding with focused
feature development; it is not a comprehensive hardware diagnostic or a claim of
broad production validation across Linux distributions.

All source files, fixtures, tests, README, design document, module/license files,
ignore rules and CI configuration were read. Audit scope included the original
requirements, independent normal-user host commands, adversarial parsing/privacy
fixtures, actual subprocesses and the complete validation gates. No packages,
services, firmware, privileges or system configuration were changed. Audit output,
Go caches, temporary files and subprocess state/cache directories were confined
to `.audit/` inside the repository.

## Verified problems and focused fixes

| Class | Problem reproduced | Fix |
| --- | --- | --- |
| Real bug: false positives | `BTRFS.*corrupt/error` classified informational text and all-zero counters as CRITICAL; a registered thermal critical trip point became WARNING. | Narrow event signatures. Persisted nonzero Btrfs counters remain INFO; new errors are distinguished. |
| Reliability / lost evidence | One malformed journal record discarded the entire sample. Legitimate binary MESSAGE arrays were rejected. Large messages could be replaced with null by journalctl. | Request `--all`, decode byte arrays, retain valid records, report incomplete coverage. Ambiguous duplicate values are not guessed. |
| Real bug: false negatives | Missing GPU utilization/temperature data stopped the independent limit query. An active thermal limit was discarded when another reason was unsupported. | Preserve available metrics and active limit evidence; unsupported or malformed fields receive separate UNKNOWN coverage. Validate column counts and PCI identifiers. |
| Real bug: false negatives | SMART permission/partial-command failures suppressed valid failing health fields. A signal exit could be mistaken for SMART bitmask bits. Valid NVMe status without generic `smart_status` was UNKNOWN. | Evaluate independent status and coverage, preserve failing status bits even when JSON is unavailable, reject non-bitmask exits, evaluate NVMe critical-warning status directly. |
| Reliability | One invalid mount/unit record hid valid siblings; nonzero findmnt exit discarded usable capacity results. Invalid inode counters were silently skipped. | Preserve valid records alongside UNKNOWN coverage; report invalid/missing inode data. |
| Real bug: missing alarm evidence | Generic temperature alarms and fan minimum alarms were ignored. A latched critical alarm could produce a critical finding without showing the asserted flag. | Read supported alarm variants, validate Boolean flags, show exact asserted flags, preserve alarms even when the associated reading is inaccessible, and explain latched events. |
| Reliability / misleading values | Wrong memory units, duplicate fields, inconsistent swap totals and negative ECC counters could be accepted. An invalid RAM report prevented independent ECC collection. | Validate the relevant proc fields, show missing swap data as unknown, reject invalid counters, always collect ECC independently. Unknown core topology is no longer displayed as zero physical cores. |
| Real bug: crash detection | Coredumps depended on the English substring `dumped core`. | Query and count systemd's documented coredump MESSAGE_ID. |
| Policy problem | A large filesystem with substantial space left could be CRITICAL solely because less than 2% remained. Historical log entries could imply ongoing failure or indefinitely affect current health. | Percentage headroom ≤10% is WARNING; no available capacity/inodes is CRITICAL. Recent error records are WARNING, with historical wording. Previous-boot events older than 24 hours or of unknown age are INFO. |
| Missing v1 interpretation | The host's previous-boot F2FS checkpoint stall was only included in a generic warning count. | Recognize the concrete checkpoint-stall message as historical I/O evidence. Recognizable kernel fault/lockup signatures also get explicit findings. |
| Reliability: process cleanup | A command leader could exit while a child retained stdout/stderr; `WaitDelay` closed pipes but left the child alive. | Terminate the remaining process group on `ErrWaitDelay`. Tests inspect child state after both timeout and early-parent-exit cases. |
| Reporting / policy | A failed unit and the degraded manager counted twice; failure time/result were absent. | Retain unit WARNING regardless of age, add systemd failure properties, show recovery between observations, use manager INFO when failed units explain it. No ABRT allowlist. |
| Privacy usability | Redaction removed the explanation for unavailable checks. | Keep only allowlisted availability reasons, such as `permission_denied`, while removing all observed evidence. Do not claim anonymization. |
| Reliability / weak tests | CLI JSON/exit paths, output-write failures and partial data had little meaningful coverage. | Added report-output tests, version-write error handling and adversarial collector-level regressions. CI now checks formatting explicitly. |

The ATA pending-sector interpretation now also requires a recognized attribute
name, rather than assigning universal meaning to vendor-specific numeric IDs.
DNF JSON must agree with its exit status; an absent cache has its own reason.

The newly added regression suite was first run against the original code and
failed on the substantive parsing, interpretation and alarm issues. The original
fixture assumptions were corrected where they had encoded the bug (for example,
rejecting valid binary journal messages or expecting every historical I/O event
to be critical). This was not a coverage-percentage exercise.

## Actual host comparison

All requested commands were exercised as the normal user outside the development
sandbox, before and after fixes:

```sh
./bin/thelio-health
./bin/thelio-health check --full
./bin/thelio-health --json
./bin/thelio-health --json --redact
./bin/thelio-health check --quick --json
./bin/thelio-health check --full --json
```

All returned exit **1**, correctly reflecting the failed unit. JSON parsed cleanly,
reports contained unique finding IDs, and ordinary/redacted reports preserved the
same finding IDs and severities. The no-tools PATH run returned **3 / UNKNOWN**.
Subprocess XDG state/cache directories were redirected inside the repository to
avoid writing host logs/caches. The reboot query was additionally checked using a
repository-local copy of the existing host DNF cache; it still reported missing
cache for the enabled Fedora repository. No refresh was attempted.

| Observation | Independent verification / result |
| --- | --- |
| CPU | `lscpu --json` agrees with `/proc/cpuinfo`: i5-13400, 16 logical CPUs, 10 reported cores. Load averages remain below the policy threshold; the test correctly avoids dividing this hybrid CPU's thread count by two. |
| Memory | `/proc/meminfo` and `/proc/pressure/memory` agree with about 31.1 GiB usable RAM, roughly 19.8 GiB available, 0.2 GiB swap used and zero full PSI avg60 at the audit snapshot. Cache and swap alone are not warnings. |
| Filesystems | Independent `findmnt` data and Python `os.statvfs` agreed exactly on total bytes, available bytes, total inodes and available inodes for `/`, `/home`, `/boot`, `/boot/efi` and `/mnt/games`. The report uses available/total capacity, not df's differently defined used percentage. |
| Storage discovery | `lsblk --json --nodeps` identified SATA `sda`, NVMe `nvme0n1` and zram. The utility correctly excluded zram from physical-drive SMART requests. |
| SMART | Direct smartctl requests for both drives returned exit 2 / permission denied. UNKNOWN is correct; drive health was not verified and no sudo was used. |
| NVIDIA | Direct CSV queries agreed with RTX 3060, about 75–76°C, active workload and around 3–3.6 GiB VRAM in use. All three thermal/power-brake reasons were Not Active. A separate temperature query reported 93°C maximum operating, 95°C slowdown and 98°C shutdown. No universal temperature threshold was inferred. |
| Sensors | Raw hwmon values/limits agree with the report, including System76 fan tachometers. The Wi-Fi temperature read returned ENODATA (errno 61), correctly UNKNOWN. Implausible secondary NVMe limits remain excluded from temperature policy. |
| Systemd | `is-system-running`, failed-unit JSON, unit properties and unit logs agree with the ABRT finding below. |
| Journal | The recent current-boot sample contained no priority 0–4 records or recognized health events. The previous boot contained a 9,443 ms F2FS checkpoint stall on September 23, now explicitly visible as INFO rather than a claim of current disk failure. Other unclassified historical warnings remain counted for manual review. |
| Coredumps | Independent journal query by coredump MESSAGE_ID returned no visible events in the selected window. This is not proof that no application ever crashed. |
| Firmware/reboot | Independent cached fwupd query returned an empty Devices array. DNF cache-only query returned no usable reboot JSON and a missing-repository-cache error. INFO for firmware metadata and UNKNOWN for reboot are accurate. |

Measurements are snapshots and may change between calls. The independent NVIDIA
probe initially used an invalid `-x -d` combination; it was corrected to
`nvidia-smi -q -d TEMPERATURE`, which succeeded. That probe mistake was not an
application bug.

## ABRT investigation

The finding is **real and still relevant**. Read-only evidence:

- `ActiveState=failed`, `SubState=failed`, `Result=exit-code`.
- `ExecMainStatus=1`, `UnitFileState=enabled`, `Restart=no`, `NRestarts=0`.
- Started September 25, 2026 at 13:45:09 CDT; exited at 13:45:11 CDT.
- Journal: `abrt-dump-journal-oops: Cannot read journal data.`
- The unit runs the ABRT kernel-log watcher; systemd currently returns `degraded`.

The failure began during this boot and persists. Its age does not mean the enabled
watcher recovered or that the failed state is harmless. WARNING appropriately
means attention to an OS service, not a declaration of failing hardware. One such
failed unit is sufficient for an overall WARNING under the documented model.

The immediate failure mechanism is a journal-data read failure. The recorded log
does not contain the underlying errno or offending record. Upstream ABRT's source
uses this generic message when it cannot obtain a journal line; it does not prove
permissions, corruption, hardware failure or any one root cause. No restart,
failed-state reset, journal repair or log deletion was performed to test hypotheses.

## Privacy results

Host ordinary/redacted JSON was compared, and the redacted output searched for the
current username, home path, hostname, readable machine/DMI identifiers, interface
MACs, and identifiers present in ordinary evidence. No tested identifier survived.
Collector-level adversarial fixtures also inject usernames, home paths, hostnames,
IP/MAC strings, disk serials, UUID/machine-ID-like strings, PCI identifiers, journal
text and terminal control sequences. They confirm that redaction removes evidence
while preserving the diagnostic category, severity, static advice and allowlisted
availability reason. Raw command stderr is not copied into reports.

This is **evidence removal, not guaranteed anonymization or pseudonymization**.
Timestamp, version and combinations of findings can still distinguish a report.
Ordinary reports may contain identifying paths and journal text by design. Private
raw audit artifacts live under mode-0700 `.audit/`, excluded by `.gitignore`; they
are not publication fixtures.

## Remaining scope, classified honestly

- **Partial original requirement:** memory reports usable MemTotal and EDAC errors,
  not a complete installed-DIMM/ECC inventory. Userspace OOM killers are not
  comprehensively covered; the implemented OOM classifier is kernel-focused.
- **Partial original requirement:** previous-boot evidence is inspected, but this
  is not a complete failed-boot detector. General PCI/USB enumeration is context,
  not verification that every device works. Power/PSU telemetry remains unavailable
  where hardware exposes nothing trustworthy.
- **Reliability limits:** snapshots cannot establish trends, prove journal access
  is complete, detect every kernel message variant, or overcome inaccessible SMART.
  Thermistor conversion, board calibration and non-NVIDIA metrics remain limited.
  Read-only mounts are not faults without evidence of an unexpected transition.
- **Design debt:** some policies still live beside collection in domain methods;
  thresholds are fixed heuristics. Findings are structured, but evidence is text,
  not a stable numeric metrics API. These do not justify a broad rewrite now.
- **Optional enhancements, not bugs:** TUI, continuous sampling, persistence,
  native nvme-cli fallback, RAID/Btrfs metadata assessment, richer vendor support,
  packaging and GitHub publication. No speculative implementation was added.
- **Execution boundary:** installed utilities and PATH are trusted. No shell command
  construction or networking client was added. Kernel uninterruptible I/O can
  still exceed a userspace timeout. Older distro/tool compatibility is not fully
  validated by tests against Fedora 44 and synthetic fixtures.

These limits are stated in README. The next feature phase should choose among
these deliberately rather than treating the broad original research list as
already comprehensively delivered.

## Validation and repository state

Caches and test temporary directories were kept in the repository:

```sh
export GOCACHE="$PWD/.audit/go-cache"
export GOTMPDIR="$PWD/.audit/tmp"
export TMPDIR="$PWD/.audit/tmp"
gofmt -l cmd internal
go vet ./...
go test ./...
go test -race -cover ./...
go build -buildvcs=false -o bin/thelio-health ./cmd/thelio-health
```

All passed; gofmt listed no files. CI's `go test -race ./...` was also run and
passed. Final reported coverage: CLI 81.5%, health package 89.3%; this is context,
not the acceptance criterion. The repository now has 50 named test functions,
including existing helpers. The binary was rebuilt after the audit fixes.

`git status --short -- .` and `git rev-parse --show-toplevel` return 128: **not a
Git repository**, both in the sandbox and on the host. `git diff --stat -- .`
therefore cannot provide a normal diff (exit 129). No Git repository or history
was invented. `.audit/baseline.json` preserves pre-audit sources, and
`.audit/changes.diff` contains the actual before/after patch, including new source
and documentation files; generated caches, private evidence and the binary are
excluded. The source-change manifest is in `.audit/change-summary.json`.

## References used to verify interface semantics

- [systemd journalctl JSON format](https://www.freedesktop.org/software/systemd/man/255/journalctl.html): byte arrays, duplicate fields, and output limits.
- [systemd-coredump](https://www.freedesktop.org/software/systemd/man/250/systemd-coredump.socket.html): structured coredump event ID.
- [Linux hwmon ABI](https://docs.kernel.org/hwmon/sysfs-interface.html): optional alarm variants and fault semantics.
- [coretemp](https://www.kernel.org/doc/html/latest/hwmon/coretemp.html): recommended cooling limit versus critical limit and latched alarms.
- [NVIDIA SMI](https://docs.nvidia.com/deploy/nvidia-smi/): unsupported metrics and clock-event reasons.
- [ABRT journal-oops source](https://github.com/abrt/abrt/blob/master/src/plugins/abrt-dump-journal-oops.c): the generic journal-read failure path; not proof of this host's underlying errno.
