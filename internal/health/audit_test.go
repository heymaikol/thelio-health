package health

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func override(c *Collector, name string, result Result) {
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == name {
			return result
		}
		return old(ctx, n, a...)
	}
}
func TestAuditJournalFalsePositives(t *testing.T) {
	for _, message := range []string{
		"BTRFS info (device sda): using free-space-tree; error injection disabled",
		"BTRFS info (device sda): bdev /dev/sda errs: wr 0, rd 0, flush 0, corrupt 0, gen 0",
		"thermal thermal_zone0: registered critical trip point",
	} {
		t.Run(message, func(t *testing.T) {
			c := machine(t)
			b, _ := json.Marshal(JournalEntry{Message: message, Priority: "6"})
			override(c, "journalctl", Result{Stdout: b})
			r := c.Collect(context.Background(), "test")
			for _, f := range r.Findings {
				if strings.HasPrefix(f.ID, "os.journal") && (f.Severity == Warning || f.Severity == Critical) {
					t.Fatalf("benign message became %s: %s", f.Severity, f.Evidence)
				}
			}
		})
	}
}
func TestAuditPartialJournalPreservesEvidence(t *testing.T) {
	for _, bad := range []string{`{"MESSAGE":null}`, `{"MESSAGE":["ambiguous","duplicate"]}`, `broken`} {
		c := machine(t)
		override(c, "journalctl", Result{Stdout: []byte(bad + "\n" + `{"MESSAGE":"NVRM: Xid 79","PRIORITY":"3"}`)})
		r := c.Collect(context.Background(), "test")
		if get(t, r, "os.journal.xid").Severity != Warning || get(t, r, "os.journal.parse").Severity != Unknown {
			t.Fatal("lost event or missing coverage limitation")
		}
	}
}
func TestAuditBinaryJournal(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"MESSAGE":[`)
	for i, v := range []byte("NVRM: Xid 79\x00") {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprint(&b, int(v))
	}
	b.WriteString(`],"PRIORITY":"3"}`)
	entries, err := ParseJournal([]byte(b.String()))
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0].Message, "Xid") {
		t.Fatal(entries, err)
	}
}
func TestAuditGPUPartialDataKeepsAlarm(t *testing.T) {
	for _, metrics := range []string{"NVIDIA, 70, N/A, 10, 100", "broken"} {
		c := machine(t)
		old := c.Run
		c.Run = func(ctx context.Context, n string, a ...string) Result {
			if n == "nvidia-smi" {
				if strings.Contains(strings.Join(a, " "), "query-gpu=name") {
					return Result{Stdout: []byte(metrics)}
				}
				return Result{Stdout: []byte("Active, N/A, Not Active")}
			}
			return old(ctx, n, a...)
		}
		r := c.Collect(context.Background(), "test")
		if get(t, r, "gpu.limits.0").Severity != Warning {
			t.Fatal("active thermal limit hidden by unsupported field")
		}
	}
}
func TestAuditSMARTPartialFailure(t *testing.T) {
	c := machine(t)
	override(c, "smartctl", Result{Code: 12, Failure: "permission denied", Stdout: fixture(t, "smart-failing.json")})
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.smart.0").Severity != Critical {
		t.Fatal("valid health failure lost")
	}
	if get(t, r, "storage.smart.0.coverage").Severity != Unknown {
		t.Fatal("partial failure hidden")
	}
}
func TestAuditSMARTMissingOverall(t *testing.T) {
	c := machine(t)
	override(c, "smartctl", Result{Stdout: []byte(`{"smart_status":{},"nvme_smart_health_information_log":{"critical_warning":0,"percentage_used":2}}`)})
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.smart.0").Severity != Pass {
		t.Fatal("valid NVMe critical warning field not evaluated")
	}
}
func TestAuditInvalidMemoryAndECC(t *testing.T) {
	for _, s := range []string{"MemTotal: 100 MB\nMemAvailable: 50 MB", "MemTotal: 100 kB\nMemAvailable: 50 kB\nSwapTotal: 5 kB\nSwapFree: 6 kB", "MemTotal: 100 kB\nMemTotal: 200 kB\nMemAvailable: 50 kB"} {
		if _, err := ParseMeminfo(s); err == nil {
			t.Fatalf("invalid memory accepted: %s", s)
		}
	}
	c := machine(t)
	put(t, c.Root, "/sys/devices/system/edac/mc/mc0/ue_count", "-1")
	r := c.Collect(context.Background(), "test")
	for _, f := range r.Findings {
		if strings.Contains(f.Evidence, "ue_count") && f.Severity == Pass {
			t.Fatal("negative ECC counter passed")
		}
	}
}
func TestAuditInodeDataUnavailable(t *testing.T) {
	c := machine(t)
	override(c, "findmnt", Result{Stdout: []byte(`{"filesystems":[{"target":"/","fstype":"ext4","options":"rw","size":1000,"avail":500,"ino.total":100,"ino.avail":200}]}`)})
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.fs.0.inodes").Severity != Unknown {
		t.Fatal("invalid inode data silently omitted")
	}
}
func TestAuditThermalAlarmEvidence(t *testing.T) {
	for _, alarm := range []string{"temp1_alarm", "temp1_crit_alarm", "fan1_min_alarm"} {
		c := machine(t)
		put(t, c.Root, "/sys/class/hwmon/hwmon0/"+alarm, "1")
		r := c.Collect(context.Background(), "test")
		id := "thermals.temperature.0"
		want := Warning
		if alarm == "temp1_crit_alarm" {
			want = Critical
		}
		if alarm == "fan1_min_alarm" {
			id = "thermals.fan.1"
		}
		f := get(t, r, id)
		if f.Severity != want || !strings.Contains(f.Evidence, alarm+"=1") {
			t.Fatalf("alarm missing or unsupported by evidence: %+v", f)
		}
	}
}
func TestAuditRedactionAcrossCollectors(t *testing.T) {
	secret := "user-secret /home/user-secret host-secret 192.0.2.99 aa:bb:cc:dd:ee:ff SERIAL-secret 01234567-89ab-cdef-0123-456789abcdef 0123456789abcdef0123456789abcdef 0000:01:00.0 \x1b[2J"
	c := machine(t)
	put(t, c.Root, "/sys/class/dmi/id/product_name", secret)
	put(t, c.Root, "/sys/class/hwmon/hwmon0/temp1_label", secret)
	put(t, c.Root, "/sys/class/hwmon/hwmon0/temp1_input", "105000")
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		switch n {
		case "journalctl":
			b, _ := json.Marshal(JournalEntry{Message: "NVRM: Xid " + secret, Priority: "3"})
			return Result{Stdout: b}
		case "smartctl":
			return Result{Failure: "permission denied", Stderr: []byte(secret)}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	normal, _ := json.Marshal(r)
	if !strings.Contains(string(normal), "user-secret") {
		t.Fatal("fixture did not inject identifiers")
	}
	r.Redact()
	data, _ := json.Marshal(r)
	for _, s := range strings.Fields(secret) {
		if strings.Contains(string(data), s) {
			t.Fatalf("leaked %q", s)
		}
	}
	if get(t, r, "thermals.temperature.0").Severity != Critical || get(t, r, "os.journal.xid").Severity != Warning {
		t.Fatal("redaction removed diagnostic result")
	}
}

func TestAuditPartialLists(t *testing.T) {
	c := machine(t)
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		switch n {
		case "findmnt":
			return Result{Stdout: []byte(`{"filesystems":[{"target":"/bad","fstype":"ext4","size":"invalid"},{"target":"/good","fstype":"ext4","options":"rw","size":1000,"avail":0,"ino.total":100,"ino.avail":10}]}`)}
		case "systemctl":
			if a[0] == "list-units" {
				return Result{Stdout: []byte(`[{"bad":"entry"},{"unit":"important.service","active":"failed","sub":"failed"}]`)}
			}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.fs.0").Severity != Critical || get(t, r, "os.units.0").Severity != Warning {
		t.Fatal("valid failures lost with a malformed sibling")
	}
	if get(t, r, "storage.mounts.parse").Severity != Unknown || get(t, r, "os.units.parse").Severity != Unknown {
		t.Fatal("incomplete lists not disclosed")
	}
}
func TestAuditPartialSMARTFields(t *testing.T) {
	c := machine(t)
	override(c, "smartctl", Result{Code: 8, Stdout: []byte(`{"smart_status":{"passed":false},"nvme_smart_health_information_log":"unsupported"}`)})
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.smart.0").Severity != Critical || get(t, r, "storage.smart.0.parse").Severity != Unknown {
		t.Fatal("valid failing status lost")
	}
	c = &Collector{}
	s, _ := ParseSMART(fixture(t, "smart-healthy.json"))
	c.evaluateSMART("smart", "fixture", s, -1)
	for _, f := range c.report.Findings {
		if f.Severity == Critical {
			t.Fatal("signal interpreted as SMART status bits")
		}
	}
}
func TestAuditServicePolicy(t *testing.T) {
	for _, v := range []struct {
		current string
		want    Severity
	}{{"failed", Warning}, {"active", Info}} {
		c := machine(t)
		old := c.Run
		c.Run = func(ctx context.Context, n string, a ...string) Result {
			if n == "systemctl" {
				switch a[0] {
				case "is-system-running":
					return Result{Code: 1, Stdout: []byte("degraded")}
				case "list-units":
					return Result{Stdout: []byte(`[{"unit":"old.service","active":"failed","sub":"failed"}]`)}
				case "show":
					return Result{Stdout: []byte("ActiveState=" + v.current + "\nResult=exit-code\nExecMainStatus=1\nStateChangeTimestamp=Mon 2000-01-01 00:00:00 UTC\n")}
				}
			}
			return old(ctx, n, a...)
		}
		r := c.Collect(context.Background(), "test")
		f := get(t, r, "os.units.0")
		if f.Severity != v.want || !strings.Contains(f.Evidence, "2000-01-01") {
			t.Fatal(f)
		}
		if get(t, r, "os.systemd").Severity != Info {
			t.Fatal("manager double counted")
		}
	}
}
func TestAuditCoredumpStructuredID(t *testing.T) {
	c := machine(t)
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "journalctl" && strings.Contains(strings.Join(a, " "), "MESSAGE_ID="+coredumpMessageID) {
			b, _ := json.Marshal(JournalEntry{Message: "Localized crash text without an English trigger", MessageID: coredumpMessageID})
			return Result{Stdout: b}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "os.crashes").Severity != Warning {
		t.Fatal("structured crash missed")
	}
}
func TestAuditNoCriticalFromPercentageAlone(t *testing.T) {
	if SpaceSeverity(1) != Warning || SpaceSeverity(0) != Critical || SpaceSeverity(11) != Pass {
		t.Fatal("percentage alone should not establish critical exhaustion")
	}
}
func TestAuditCanceledCollectorDoesNotRunCommands(t *testing.T) {
	c := machine(t)
	c.Run = func(context.Context, string, ...string) Result {
		t.Fatal("command after cancellation")
		return Result{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Collect(ctx, "test")
}
func TestAuditUnknownReasonSurvivesRedaction(t *testing.T) {
	c := machine(t)
	override(c, "smartctl", Result{Failure: "permission denied"})
	r := c.Collect(context.Background(), "test")
	r.Redact()
	if get(t, r, "storage.smart.0").Reason != "permission_denied" {
		t.Fatal("redacted report loses unavailable reason")
	}
}

func TestAuditRunnerKillsDescendants(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"descendant", "orphan"} {
		t.Run(mode, func(t *testing.T) {
			timeout := 250 * time.Millisecond
			if mode == "orphan" {
				timeout = 3 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			start := time.Now()
			r := Execute(ctx, exe, "-test.run=^TestRunnerHelper$", "--", "--health-helper", mode)
			if r.Failure == "" || time.Since(start) > 4*time.Second {
				t.Fatal("unbounded subprocess or hidden failure", r.Failure)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(r.Stdout)))
			if err != nil {
				t.Fatal("child not started", err)
			}
			// Reaping belongs to the host's init; a killed child may briefly be a zombie.
			deadline := time.Now().Add(time.Second)
			for {
				b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
				if os.IsNotExist(err) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				end := strings.LastIndex(string(b), ")")
				if end >= 0 && strings.HasPrefix(string(b)[end+1:], " Z") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("surviving child", pid)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestAuditSMARTExitEvidenceWithoutJSON(t *testing.T) {
	c := machine(t)
	override(c, "smartctl", Result{Code: 8, Stdout: []byte("malformed")})
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.smart.0").Severity != Critical {
		t.Fatal("SMART failing bit lost without JSON")
	}
}
func TestAuditATAAttributesAreVendorSpecific(t *testing.T) {
	for _, v := range []struct {
		name     string
		severity Severity
	}{{"Current_Pending_Sector", Warning}, {"Vendor_Attribute", Pass}} {
		c := machine(t)
		override(c, "smartctl", Result{Stdout: []byte(fmt.Sprintf(`{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":197,"name":%q,"raw":{"value":5}}]}}`, v.name))})
		r := c.Collect(context.Background(), "test")
		if get(t, r, "storage.smart.0").Severity != v.severity {
			t.Fatal(v)
		}
	}
}
func TestAuditMalformedPCIAndVoltage(t *testing.T) {
	c := machine(t)
	put(t, c.Root, "/sys/bus/pci/devices/0000:01:00.0/class", "garbage")
	put(t, c.Root, "/sys/class/hwmon/hwmon0/in0_alarm", "2")
	r := c.Collect(context.Background(), "test")
	if get(t, r, "gpu.inventory").Severity != Unknown || get(t, r, "power.alarm.0").Severity != Unknown {
		t.Fatal("invalid capability interpreted")
	}
}
func TestAuditNonzeroMountQueryKeepsFullDisk(t *testing.T) {
	c := machine(t)
	override(c, "findmnt", Result{Code: 1, Stdout: []byte(`{"filesystems":[{"target":"/","fstype":"ext4","size":1000,"avail":0,"ino.total":100,"ino.avail":20}]}`)})
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.fs.0").Severity != Critical || get(t, r, "storage.mounts").Severity != Unknown {
		t.Fatal("partial mount output lost")
	}
}

func TestAuditHistoricalRecency(t *testing.T) {
	for _, v := range []struct {
		age  time.Duration
		want Severity
	}{{time.Hour, Warning}, {48 * time.Hour, Info}} {
		c := machine(t)
		c.Options.Full = true
		old := c.Run
		c.Run = func(ctx context.Context, n string, a ...string) Result {
			if n == "journalctl" && strings.Contains(strings.Join(a, " "), "--boot=-1") {
				b, _ := json.Marshal(JournalEntry{Message: "Oops: kernel fault", Timestamp: strconv.FormatInt(time.Now().Add(-v.age).UnixMicro(), 10), Priority: "3"})
				return Result{Stdout: b}
			}
			return old(ctx, n, a...)
		}
		r := c.Collect(context.Background(), "test")
		if get(t, r, "os.journal.previous.kernel-fault").Severity != v.want {
			t.Fatal(v)
		}
	}
}
func TestAuditPersistedBtrfsCounters(t *testing.T) {
	c := machine(t)
	b, _ := json.Marshal(JournalEntry{Message: "BTRFS info (device sda): bdev /dev/sda errs: wr 0, rd 0, flush 0, corrupt 192, gen 0", Priority: "6"})
	override(c, "journalctl", Result{Stdout: b})
	r := c.Collect(context.Background(), "test")
	if get(t, r, "os.journal.storage-history").Severity != Info {
		t.Fatal("persisted count treated as new failure")
	}
}

func TestAuditMemoryParseFailureKeepsECC(t *testing.T) {
	c := machine(t)
	put(t, c.Root, "/proc/meminfo", "invalid")
	put(t, c.Root, "/sys/devices/system/edac/mc/mc0/ue_count", "1")
	r := c.Collect(context.Background(), "test")
	found := false
	for _, f := range r.Findings {
		if strings.HasPrefix(f.ID, "memory.ecc.") && f.Severity == Critical {
			found = true
		}
	}
	if !found {
		t.Fatal("RAM parser failure suppressed independent uncorrected ECC evidence")
	}
}
func TestAuditDNFCacheReason(t *testing.T) {
	c := machine(t)
	c.Options.Full = true
	override(c, "dnf5", Result{Code: 1, Stderr: []byte("Cache-only enabled but no cache for repository \"private-name\"")})
	r := c.Collect(context.Background(), "test")
	r.Redact()
	f := get(t, r, "os.reboot")
	if f.Reason != "cache_unavailable" {
		t.Fatal(f)
	}
}

func TestAuditGPUUnexpectedColumns(t *testing.T) {
	c := machine(t)
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "nvidia-smi" && strings.Contains(strings.Join(a, " "), "reasons") {
			return Result{Stdout: []byte("Not Active, Not Active, Not Active, Active")}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "gpu.limits.0.coverage").Severity != Unknown {
		t.Fatal("column mismatch interpreted")
	}
	for _, f := range r.Findings {
		if f.Category == "GPU" && f.Severity == Warning {
			t.Fatal("extra column manufactured thermal warning")
		}
	}
}
