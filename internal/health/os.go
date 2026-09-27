package health

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Unit struct {
	Unit   string `json:"unit"`
	Active string `json:"active"`
	Sub    string `json:"sub"`
}

func ParseUnits(b []byte) ([]Unit, error) {
	var records []json.RawMessage
	if err := json.Unmarshal(b, &records); err != nil {
		return nil, err
	}
	if records == nil {
		return nil, fmt.Errorf("missing unit array")
	}
	units := []Unit{}
	invalid := false
	for _, raw := range records {
		var u Unit
		if json.Unmarshal(raw, &u) != nil || u.Unit == "" || u.Active != "failed" {
			invalid = true
			continue
		}
		units = append(units, u)
	}
	if invalid {
		return units, fmt.Errorf("invalid failed unit record")
	}
	return units, nil
}

type JournalEntry struct {
	Message   string `json:"MESSAGE"`
	Priority  string `json:"PRIORITY"`
	Timestamp string `json:"__REALTIME_TIMESTAMP"`
	MessageID string `json:"MESSAGE_ID"`
	Comm      string `json:"_COMM"`
}

// Return usable records even when an independent record is malformed. Callers
// must report the accompanying error as incomplete coverage.
func ParseJournal(b []byte) ([]JournalEntry, error) {
	var entries []JournalEntry
	scanner := bufio.NewScanner(bytes.NewReader(b))
	scanner.Buffer(make([]byte, 4096), 4*1024*1024)
	invalid := 0
	for scanner.Scan() {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var raw struct {
			Message   json.RawMessage `json:"MESSAGE"`
			Priority  string          `json:"PRIORITY"`
			Timestamp string          `json:"__REALTIME_TIMESTAMP"`
			MessageID string          `json:"MESSAGE_ID"`
			Comm      string          `json:"_COMM"`
		}
		if json.Unmarshal(scanner.Bytes(), &raw) != nil {
			invalid++
			continue
		}
		e := JournalEntry{Priority: raw.Priority, Timestamp: raw.Timestamp, MessageID: raw.MessageID, Comm: raw.Comm}
		if len(raw.Message) == 0 || bytes.Equal(raw.Message, []byte("null")) {
			invalid++
			continue
		}
		if err := json.Unmarshal(raw.Message, &e.Message); err != nil {
			var data []byte
			if len(raw.Message) == 0 || raw.Message[0] != '[' || json.Unmarshal(raw.Message, &data) != nil {
				invalid++
				continue
			}
			e.Message = string(data)
		}
		entries = append(entries, e)
	}
	if invalid > 0 || scanner.Err() != nil {
		return entries, fmt.Errorf("journal contains unreadable records")
	}
	return entries, nil
}

type journalRule struct {
	ID, Category, Title, Pattern, Why, Next string
	Severity                                Severity
}

// ponytail: narrow message patterns miss unrecognized events; add proven signatures or structured event IDs as reports warrant.
var journalRules = []journalRule{
	{"storage-history", "Storage", "Persisted filesystem error counters", `(?i)BTRFS info.*bdev .* errs:.*(wr|rd|flush|corrupt|gen) [1-9][0-9]*`, "Btrfs logs persisted counters at mount; nonzero lifetime counts alone do not establish a new error.", "Review backups and whether device error counters are increasing.", Info},
	{"kernel-fault", "OS", "Kernel fault or lockup recorded", `(?i)(^BUG:|^Oops:|kernel panic - not syncing|watchdog: BUG: soft lockup|INFO: task .* blocked for more than)`, "The kernel recorded a fault or blocked task; review the event time and subsequent recovery.", "Inspect the full kernel trace and correlate it with workload and driver changes.", Warning},
	{"storage-stall", "Storage", "Filesystem checkpoint stall recorded", `(?i)F2FS-fs.*(checkpoint was blocked for|blocked on checkpoint for) [1-9][0-9]* ms`, "The filesystem reported a delayed checkpoint; this indicates a past I/O stall, not proven media corruption.", "Compare event times with workload, storage errors and recurring stalls.", Warning},
	{"oom", "Memory", "Kernel out-of-memory event", `(?i)(out of memory: killed process|oom-kill:|memory cgroup out of memory)`, "The kernel terminated work to recover memory; this is historical evidence.", "Review memory consumers and cgroup limits around the recorded event.", Warning},
	{"xid", "GPU", "NVIDIA Xid event", `(?i)NVRM: Xid`, "The NVIDIA driver logged a GPU error; an Xid is not by itself proof of hardware failure.", "Review the Xid code and driver version in journalctl -k; correlate with crashes and workload.", Warning},
	{"io", "Storage", "Kernel storage error", `(?i)(I/O error, dev|buffer I/O error|blk_update_request:.*error|nvme.*(I/O.*timeout|controller is down)|EXT4-fs error|BTRFS (error|critical) \(|XFS.*(corruption detected|metadata I/O error)|remounting filesystem read-only)`, "The journal records an I/O or filesystem error; this historical event alone does not establish an ongoing failure.", "Verify backups; inspect the affected device and journal before attempting repairs.", Warning},
	{"mce", "CPU", "Hardware error reported", `(?i)(\[Hardware Error\]|machine check exception|mce:.*hardware error)`, "The kernel reported a machine-check or hardware error; corrected and uncorrected cases need different follow-up.", "Review the full event and EDAC details; investigate recurring errors with hardware diagnostics.", Warning},
	{"thermal", "Thermals", "Kernel thermal event", `(?i)(temperature above threshold|critical temperature reached|thermal.*(critical temperature reached|throttling activated))`, "The kernel recorded a thermal limit event.", "Inspect airflow and fan operation and compare current temperature readings.", Warning},
	{"network", "Network", "Network driver error", `(?i)(NETDEV WATCHDOG|transmit queue.*timed out|iwlwifi.*(microcode.*error|firmware.*crash))`, "A network device or its driver reported a failure.", "Review device logs; use Network Doctor if connectivity is affected.", Warning},
	{"power", "Power", "Kernel power-management error", `(?i)(PM:.*failed to (suspend|resume)|ACPI.*(BIOS Error|AE_ERROR)|power supply.*(failure|failed))`, "The kernel recorded a power or firmware interface error; severity depends on recurrence and symptoms.", "Correlate with suspend/resume behavior and review firmware release notes.", Warning},
}

func (c *Collector) osChecks() {
	release, _ := c.read("/etc/os-release")
	name := "Linux"
	for _, l := range strings.Split(release, "\n") {
		if strings.HasPrefix(l, "PRETTY_NAME=") {
			name = strings.Trim(strings.TrimPrefix(l, "PRETTY_NAME="), "\"")
		}
	}
	kernel, _ := c.read("/proc/sys/kernel/osrelease")
	up, _ := c.read("/proc/uptime")
	f := strings.Fields(up)
	uptime := "unavailable"
	if len(f) > 0 {
		n, e := number(f[0])
		if e == nil {
			uptime = fmt.Sprintf("%.1f hours", n/3600)
		}
	}
	c.add("os.release", "OS", Info, "Operating system", fmt.Sprintf("%s; kernel %s; uptime %s", name, kernel, uptime), "os-release, procfs", "", "")
	r := c.command("systemctl", "is-system-running")
	state := strings.TrimSpace(string(r.Stdout))
	if r.Failure != "" || (state != "running" && state != "degraded") {
		c.unknown("os.systemd", "OS", "systemctl", failure(r)+"; system state not confirmed")
	} else {
		sev := Pass
		why, next := "", ""
		if state == "degraded" {
			sev = Warning
			why = "systemd reports failed units."
			next = "Review failed units and their journals before restarting any service."
		}
		c.add("os.systemd", "OS", sev, "System manager state", state, "systemctl is-system-running", why, next)
	}
	r = c.command("systemctl", "list-units", "--state=failed", "--all", "--output=json", "--no-pager")
	units, e := ParseUnits(r.Stdout)
	if r.Failure != "" || r.Code != 0 {
		c.unknown("os.units", "OS", "systemctl", failure(r))
	} else if e != nil && len(units) == 0 {
		c.unknown("os.units", "OS", "systemctl", "Malformed unit JSON; a newer systemd may be needed")
	} else if len(units) == 0 {
		c.add("os.units", "OS", Pass, "No failed system units", "0 failed units", "systemctl list-units", "", "")
	} else {
		if e != nil {
			c.unknown("os.units.parse", "OS", "systemctl", "Some failed-unit records are invalid")
		}
		// The manager state and its failed units describe the same issue.
		for i := range c.report.Findings {
			if c.report.Findings[i].ID == "os.systemd" && state == "degraded" {
				c.report.Findings[i].Severity = Info
			}
		}
		for i, u := range units {
			evidence := u.Unit + " (" + u.Sub + ")"
			detail := c.command("systemctl", "show", "--property=ActiveState,SubState,Result,StateChangeTimestamp,ExecMainStatus", "--", u.Unit)
			props := map[string]string{}
			if detail.Failure == "" && detail.Code == 0 {
				for _, line := range strings.Split(string(detail.Stdout), "\n") {
					p := strings.SplitN(line, "=", 2)
					if len(p) == 2 {
						props[p[0]] = p[1]
					}
				}
			}
			for _, key := range []string{"ActiveState", "Result", "ExecMainStatus", "StateChangeTimestamp"} {
				if props[key] != "" {
					evidence += "; " + key + "=" + props[key]
				}
			}
			severity := Warning
			if state := props["ActiveState"]; state == "active" || state == "inactive" {
				severity = Info
				evidence += "; unit state changed after enumeration"
			}
			c.add(fmt.Sprintf("os.units.%d", i), "OS", severity, "System unit failure state", evidence, "systemctl list-units/show", "systemd retains failure state until recovery or reset; age alone does not establish that a failure is harmless. This is a service issue, not evidence of hardware failure.", "Inspect the named unit's status and journal, including the failure time; determine whether it is required before choosing any recovery action.")
		}
	}
	if c.Options.Quick {
		c.add("os.journal.skipped", "OS", Info, "Journal checks skipped", "Quick mode omits historical events", "mode", "", "")
	} else {
		c.journal("0", false)
		if c.Options.Full {
			c.journal("-1", true)
		}
		c.crashes()
	}
	if c.Options.Full {
		c.reboot()
	}
}
func (c *Collector) journal(boot string, previous bool) {
	id := "os.journal"
	if previous {
		id += ".previous"
	}
	args := []string{"--boot=" + boot, "--output=json", "--all", "--no-pager", "--lines=2001", "--output-fields=MESSAGE,PRIORITY,__REALTIME_TIMESTAMP,MESSAGE_ID,_COMM"}
	if !previous {
		args = append(args, "--since=-24h")
	}
	// One sample combines kernel and manager OOM evidence, avoiding duplicate alerts.
	args = append(args, "_TRANSPORT=kernel", "+", "_COMM=systemd", "MESSAGE_ID="+oomdMessageID, "MESSAGE_ID="+unitOOMMessageID)
	r := c.command("journalctl", args...)
	if r.Failure != "" || r.Code != 0 {
		if len(r.Stdout) == 0 {
			c.unknown(id, "OS", "journalctl", failure(r))
			return
		}
		c.unknown(id+".query", "OS", "journalctl", failure(r))
	}
	entries, e := ParseJournal(r.Stdout)
	if e != nil {
		c.unknown(id+".parse", "OS", "journalctl", "Some journal records could not be decoded; valid records are still evaluated")
		if len(entries) == 0 {
			return
		}
	}
	if len(entries) == 0 {
		c.unknown(id, "OS", "journalctl", "No visible kernel or OOM entries in requested window; access, retention, or a quiet window cannot be distinguished")
		return
	}
	if len(r.Stderr) > 0 {
		c.unknown(id+".access", "OS", "journalctl", "Journal reported restricted or incomplete access")
	}
	truncated := len(entries) >= 2001
	if truncated {
		c.unknown(id+".truncated", "OS", "journalctl", "Journal window exceeded 2000 records; only newest entries evaluated")
		entries = entries[len(entries)-2000:]
	}
	patterns := make([]*regexp.Regexp, len(journalRules))
	for i, rule := range journalRules {
		patterns[i] = regexp.MustCompile(rule.Pattern)
	}
	matches := make([][]JournalEntry, len(journalRules))
	other := 0
	for _, entry := range entries {
		matched := false
		structuredOOM := entry.Comm == "systemd" && (entry.MessageID == oomdMessageID || entry.MessageID == unitOOMMessageID)
		for i, pattern := range patterns {
			if (structuredOOM && journalRules[i].ID == "oom") || (!structuredOOM && pattern.MatchString(entry.Message)) {
				matches[i] = append(matches[i], entry)
				matched = true
				break
			}
		}
		if !matched && (entry.Priority == "0" || entry.Priority == "1" || entry.Priority == "2" || entry.Priority == "3" || entry.Priority == "4") {
			other++
		}
	}
	found := false
	for i, events := range matches {
		if len(events) == 0 {
			continue
		}
		found = true
		rule := journalRules[i]
		if rule.ID == "oom" {
			c.oomFinding(id+".oom", boot, previous, events)
			continue
		}
		last := events[len(events)-1]
		sev := rule.Severity
		eventTime, timeErr := strconv.ParseInt(last.Timestamp, 10, 64)
		stamp := "unavailable"
		if timeErr == nil && eventTime > 0 {
			stamp = time.UnixMicro(eventTime).UTC().Format(time.RFC3339)
		}
		if previous && (timeErr != nil || eventTime <= 0 || time.UnixMicro(eventTime).Before(c.report.GeneratedAt.Add(-24*time.Hour)) || time.UnixMicro(eventTime).After(c.report.GeneratedAt)) {
			sev = Info
		}
		c.add(id+"."+rule.ID, rule.Category, sev, rule.Title, fmt.Sprintf("boot %s; %d matching record(s); latest UTC=%s: %s", boot, len(events), stamp, last.Message), "journalctl kernel/OOM JSON", rule.Why+" Journal evidence is historical; previous-boot events older than 24 hours or of unknown age are context only.", rule.Next)
	}
	if !found && e == nil && r.Failure == "" && r.Code == 0 && len(r.Stderr) == 0 && other == 0 && !truncated {
		c.add(id, "OS", Pass, "No recognized health events in visible kernel/OOM sample", fmt.Sprintf("boot %s; %d records examined; bounded window, not a complete hardware test", boot, len(entries)), "journalctl kernel/OOM JSON", "", "")
	}
	if e == nil && r.Failure == "" && r.Code == 0 && len(r.Stderr) == 0 && !truncated {
		hasOOM := false
		for i, events := range matches {
			if journalRules[i].ID == "oom" && len(events) > 0 {
				hasOOM = true
			}
		}
		if !hasOOM {
			c.add(id+".oom", "Memory", Info, "No OOM evidence in visible sample", "boot "+boot+"; bounded kernel and systemd OOM sample; absence does not prove complete retention or access", "journalctl kernel/OOM JSON", "", "")
		}
	}
	if other > 0 {
		c.add(id+".unclassified", "OS", Info, "Other kernel warnings need context", fmt.Sprintf("%d unclassified priority 0–4 entries; inspect journalctl -k -b %s -p warning", other, boot), "journalctl kernel/OOM JSON", "Kernel log priority alone is not proof of an unhealthy machine.", "")
	}
}

const coredumpMessageID = "fc2e22bc6ee647b6b90729ab34a250b1"

func (c *Collector) crashes() {
	r := c.command("journalctl", "--boot=0", "--since=-24h", "--output=json", "--all", "--no-pager", "--lines=101", "--output-fields=MESSAGE,PRIORITY,__REALTIME_TIMESTAMP,MESSAGE_ID", "MESSAGE_ID="+coredumpMessageID)
	if r.Failure != "" || r.Code != 0 {
		c.unknown("os.crashes.query", "OS", "journalctl", failure(r))
		if len(r.Stdout) == 0 {
			return
		}
	}
	entries, err := ParseJournal(r.Stdout)
	if err != nil {
		c.unknown("os.crashes.parse", "OS", "journalctl", "Some crash records could not be decoded")
	}
	count := 0
	for _, entry := range entries {
		if entry.MessageID == coredumpMessageID {
			count++
		}
	}
	sev := Info
	why, next := "", ""
	if count > 0 {
		sev = Warning
		why = "Applications crashed in the visible journal window; this need not indicate hardware failure."
		next = "Review coredumpctl list locally; investigate recurring crashes and affected applications."
	}
	if err == nil || count > 0 {
		c.add("os.crashes", "OS", sev, "Recent application crash evidence", fmt.Sprintf("%d coredump events in up to 101 visible records, current boot / last 24h", count), "journalctl MESSAGE_ID", why, next)
	}
	if len(r.Stderr) > 0 || len(entries) >= 101 {
		c.unknown("os.crashes.coverage", "OS", "journalctl", "Crash journal coverage restricted or truncated")
	}
}

func (c *Collector) reboot() {
	r := c.command("dnf5", "--cacheonly", "needs-restarting", "--json")
	var v []struct {
		Type     string `json:"type"`
		Required *bool  `json:"reboot_required"`
	}
	if r.Failure != "" || (r.Code != 0 && r.Code != 1) {
		c.unknown("os.reboot", "OS", "dnf5 needs-restarting", failure(r))
		return
	}
	if len(r.Stdout) == 0 && strings.Contains(string(r.Stderr), "Cache-only enabled but no cache") {
		c.unknown("os.reboot", "OS", "dnf5 needs-restarting", "Local repository cache unavailable in offline mode")
		return
	}
	if json.Unmarshal(r.Stdout, &v) != nil || len(v) != 1 || v[0].Type != "reboot" || v[0].Required == nil {
		c.unknown("os.reboot", "OS", "dnf5 needs-restarting", "Reboot-hint JSON unavailable; cached repository metadata may be absent, or the installed DNF JSON format unsupported")
		return
	}
	if (*v[0].Required && r.Code != 1) || (!*v[0].Required && r.Code != 0) {
		c.unknown("os.reboot", "OS", "dnf5 needs-restarting", "Reboot JSON conflicts with command exit status")
		return
	}
	sev := Pass
	why, next := "", ""
	if *v[0].Required {
		sev = Warning
		why = "DNF reports core package updates installed since boot."
		next = "Save work and schedule a reboot to apply the updated components."
	}
	c.add("os.reboot", "OS", sev, "Package update reboot hint", fmt.Sprintf("reboot recommended=%t; cached local package data", *v[0].Required), "dnf5 needs-restarting JSON", why, next)
}

// Stable systemd catalog IDs, also shipped in /usr/lib/systemd/catalog/systemd.catalog.
const oomdMessageID = "d989611b15e44c9dbf31e3c81256e4ed"
const unitOOMMessageID = "fe6faa94e7774663a0da52717891d8ef"

// Aggregate records, not incident counts: kernel and systemd can describe the same kill.
func (c *Collector) oomFinding(id, boot string, previous bool, events []JournalEntry) {
	severity := Info
	title := "Historical OOM evidence (age unconfirmed)"
	latest := time.Time{}
	sample := events[len(events)-1].Message
	kernel, manager, oomd := 0, 0, 0
	for _, entry := range events {
		switch {
		case entry.Comm == "systemd" && entry.MessageID == oomdMessageID:
			oomd++
		case entry.Comm == "systemd" && entry.MessageID == unitOOMMessageID:
			manager++
		default:
			kernel++
		}
		micros, err := strconv.ParseInt(entry.Timestamp, 10, 64)
		if err != nil || micros <= 0 {
			continue
		}
		stamp := time.UnixMicro(micros)
		if stamp.After(c.report.GeneratedAt) {
			continue
		}
		if stamp.After(latest) {
			latest, sample = stamp, entry.Message
		}
	}
	stamp := "unavailable"
	if !latest.IsZero() {
		stamp = latest.UTC().Format(time.RFC3339)
		title = "Historical OOM evidence"
		if !previous && !latest.Before(c.report.GeneratedAt.Add(-24*time.Hour)) {
			severity = Warning
			title = "Recent OOM event in current boot"
		}
	}
	c.add(id, "Memory", severity, title,
		fmt.Sprintf("boot %s; kernel records=%d; systemd kernel-OOM records=%d; systemd-oomd records=%d (not incident counts); latest confirmed UTC=%s: %s", boot, kernel, manager, oomd, stamp, sample),
		"journalctl kernel/OOM JSON",
		"Work was affected by memory exhaustion or a memory-pressure policy. A cgroup limit can trigger a kill even with free host RAM. This does not establish ongoing pressure or faulty RAM. Previous-boot, older than 24h, and unconfirmed-age events are context only.",
		"Review the affected workload and cgroup limits at the event time; compare current available memory and PSI before changing configuration.")
}
