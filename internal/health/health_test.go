package health

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, e := os.ReadFile("testdata/" + name)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func put(t *testing.T, root, path, value string) {
	t.Helper()
	p := filepath.Join(root, path)
	if e := os.MkdirAll(filepath.Dir(p), 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(value), 0644); e != nil {
		t.Fatal(e)
	}
}
func machine(t *testing.T) *Collector {
	t.Helper()
	root := t.TempDir()
	for p, v := range map[string]string{
		"/proc/cpuinfo": "processor : 0\nmodel name : Fixture CPU\nphysical id : 0\ncore id : 0\n\n",
		"/proc/loadavg": "0.10 0.20 0.30 1/100 1",
		"/proc/meminfo": string(fixture(t, "meminfo.txt")), "/proc/pressure/memory": string(fixture(t, "psi.txt")),
		"/sys/devices/system/cpu/cpufreq/policy0/scaling_governor": "powersave", "/sys/devices/system/cpu/cpufreq/policy0/scaling_min_freq": "800000", "/sys/devices/system/cpu/cpufreq/policy0/scaling_max_freq": "4600000",
		"/sys/devices/system/cpu/cpu0/thermal_throttle/core_throttle_count": "0",
		"/sys/devices/system/edac/mc/mc0/ce_count":                          "0", "/sys/devices/system/edac/mc/mc0/ue_count": "0",
		"/sys/class/hwmon/hwmon0/name": "coretemp", "/sys/class/hwmon/hwmon0/temp1_input": "55000", "/sys/class/hwmon/hwmon0/temp1_max": "80000", "/sys/class/hwmon/hwmon0/temp1_crit": "100000",
		"/sys/class/hwmon/hwmon0/fan1_input": "0", "/sys/class/hwmon/hwmon0/in0_alarm": "0",
		"/sys/bus/pci/devices/0000:01:00.0/class": "0x030000", "/sys/bus/pci/devices/0000:01:00.0/vendor": "0x10de",
		"/sys/class/net/eth0/operstate": "up", "/sys/class/net/wlan0/operstate": "down",
		"/sys/class/dmi/id/sys_vendor": "Fixture", "/sys/class/dmi/id/product_name": "Desktop", "/sys/class/dmi/id/bios_version": "1.0",
		"/etc/os-release": "PRETTY_NAME=\"Fedora Linux Fixture\"", "/proc/sys/kernel/osrelease": "6.0", "/proc/uptime": "3600.0 2000.0",
	} {
		put(t, root, p, v)
	}
	c := &Collector{Root: root, Options: Options{Timeout: time.Second}}
	c.Run = func(ctx context.Context, name string, args ...string) Result {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("command missing deadline")
		}
		switch name {
		case "findmnt":
			return Result{Stdout: fixture(t, "mounts.json")}
		case "lsblk":
			return Result{Stdout: []byte(`{"blockdevices":[{"name":"nvme0n1","type":"disk"},{"name":"zram0","type":"disk"}]}`)}
		case "smartctl":
			return Result{Stdout: fixture(t, "smart-healthy.json")}
		case "nvidia-smi":
			if strings.Contains(strings.Join(args, " "), "query-gpu=name") {
				return Result{Stdout: fixture(t, "gpu.csv")}
			}
			return Result{Stdout: []byte("Not Active, Not Active, Not Active\n")}
		case "systemctl":
			if args[0] == "is-system-running" {
				return Result{Stdout: []byte("running\n")}
			}
			return Result{Stdout: []byte("[]")}
		case "journalctl":
			if strings.Contains(strings.Join(args, " "), "MESSAGE_ID="+coredumpMessageID) {
				return Result{}
			}
			return Result{Stdout: []byte(`{"MESSAGE":"Linux version fixture","PRIORITY":"6"}`)}
		case "fwupdmgr":
			return Result{Stdout: []byte(`{"Devices":[]}`)}
		case "dnf5":
			return Result{Stdout: []byte(`[{"type":"reboot","reboot_required":false}]`)}
		default:
			t.Errorf("unexpected command %s %v", name, args)
			return Result{Failure: "tool unavailable"}
		}
	}
	return c
}
func get(t *testing.T, r Report, id string) Finding {
	t.Helper()
	for _, f := range r.Findings {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("missing finding %s", id)
	return Finding{}
}
func TestHealthyMachine(t *testing.T) {
	c := machine(t)
	c.Options.Full = true
	r := c.Collect(context.Background(), "test")
	if r.Overall != Pass {
		t.Fatalf("overall %s: %+v", r.Overall, r.Findings)
	}
	for _, f := range r.Findings {
		if f.Severity == Warning || f.Severity == Critical || f.Severity == Unknown {
			t.Errorf("unexpected %+v", f)
		}
	}
	b, _ := json.Marshal(r)
	if bytes.Contains(b, []byte("DO-NOT-EXPORT")) {
		t.Fatal("SMART serial leaked")
	}
	if get(t, r, "thermals.fan.1").Severity != Info {
		t.Fatal("zero RPM should not be failure")
	}
}
func TestHardwareFailures(t *testing.T) {
	c := machine(t)
	put(t, c.Root, "/sys/class/hwmon/hwmon0/temp1_input", "105000")
	put(t, c.Root, "/sys/devices/system/edac/mc/mc0/ue_count", "1")
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		switch n {
		case "smartctl":
			return Result{Code: 8, Stdout: fixture(t, "smart-failing.json")}
		case "journalctl":
			return Result{Stdout: fixture(t, "journal.jsonl")}
		case "systemctl":
			if a[0] == "is-system-running" {
				return Result{Code: 1, Stdout: []byte("degraded")}
			}
			return Result{Stdout: []byte(`[{"unit":"example.service","active":"failed","sub":"failed"}]`)}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	for id, want := range map[string]Severity{"thermals.temperature.0": Critical, "storage.smart.0": Critical, "os.journal.oom": Info, "os.journal.xid": Warning, "os.journal.io": Warning, "os.units.0": Warning} {
		if got := get(t, r, id).Severity; got != want {
			t.Errorf("%s=%s want %s", id, got, want)
		}
	}
	for _, f := range r.Findings {
		if (f.Severity == Critical || f.Severity == Warning) && (f.Why == "" || f.Next == "" || f.Evidence == "") {
			t.Errorf("unexplained finding %+v", f)
		}
	}
}
func TestUnavailableIsNotFailure(t *testing.T) {
	for _, reason := range []string{"tool unavailable", "permission denied", "timed out or canceled"} {
		t.Run(reason, func(t *testing.T) {
			c := machine(t)
			c.Run = func(context.Context, string, ...string) Result { return Result{Failure: reason} }
			r := c.Collect(context.Background(), "test")
			if r.Overall != Unknown {
				t.Fatal(r.Overall)
			}
			for _, id := range []string{"gpu.driver", "storage.mounts", "os.systemd", "os.journal"} {
				if f := get(t, r, id); f.Severity != Unknown || !strings.Contains(f.Evidence, reason) {
					t.Fatal(f)
				}
			}
		})
	}
}
func TestSMARTMissingToolAndPermission(t *testing.T) {
	for _, reason := range []string{"tool unavailable", "permission denied"} {
		c := machine(t)
		old := c.Run
		c.Run = func(ctx context.Context, n string, a ...string) Result {
			if n == "smartctl" {
				return Result{Failure: reason}
			}
			return old(ctx, n, a...)
		}
		r := c.Collect(context.Background(), "test")
		if f := get(t, r, "storage.smart.0"); f.Severity != Unknown || !strings.Contains(f.Evidence, reason) {
			t.Fatal(f)
		}
	}
}
func TestNoNVIDIA(t *testing.T) {
	c := machine(t)
	put(t, c.Root, "/sys/bus/pci/devices/0000:01:00.0/vendor", "0x1002")
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "nvidia-smi" {
			t.Fatal("queried absent NVIDIA")
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "gpu.presence").Severity != Info {
		t.Fatal("missing GPU is not an error")
	}
}
func TestLowSpaceAndInodes(t *testing.T) {
	c := machine(t)
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "findmnt" {
			return Result{Stdout: []byte(`{"filesystems":[{"target":"/","fstype":"ext4","options":"rw","size":1000,"avail":0,"ino.total":"1000","ino.avail":"50"}]}`)}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "storage.fs.0").Severity != Critical || get(t, r, "storage.fs.0.inodes").Severity != Warning {
		t.Fatal(r)
	}
}
func TestMalformedOutput(t *testing.T) {
	for _, bad := range []string{"{", "null", "{}"} {
		t.Run(bad, func(t *testing.T) {
			c := machine(t)
			c.Run = func(context.Context, string, ...string) Result { return Result{Stdout: []byte(bad)} }
			r := c.Collect(context.Background(), "test")
			if r.Overall != Unknown {
				t.Fatal(r.Overall)
			}
			for _, id := range []string{"gpu.metrics", "storage.mounts", "os.units", "os.journal.parse"} {
				if get(t, r, id).Severity != Unknown {
					t.Fatal(id)
				}
			}
		})
	}
}
func TestParserValidation(t *testing.T) {
	if _, e := ParseMeminfo("MemTotal: 100 kB\nMemAvailable: 200 kB"); e == nil {
		t.Fatal("invalid available")
	}
	if _, e := ParseMeminfo("MemTotal: NaN kB\nMemAvailable: 10 kB"); e == nil {
		t.Fatal("NaN accepted")
	}
	for _, s := range []string{"", "full avg60=NaN", "full avg60=101", "full avg10=0"} {
		if _, e := ParsePSI(s, "full"); e == nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"", "GPU, invalid, 0, 0, 10", "GPU, 50, 101, 0, 10", "GPU, 50, 0, 20, 10"} {
		if _, e := ParseGPU([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
	if _, e := ParseJournal([]byte(`{"MESSAGE":["duplicate","values"]}`)); e == nil {
		t.Fatal("ambiguous message accepted")
	}
}
func TestPolicyBoundaries(t *testing.T) {
	for _, v := range []struct {
		available, psi float64
		want           Severity
	}{{60, 0, Pass}, {5, 0, Pass}, {9, 2, Warning}, {1, 12, Critical}} {
		if s := MemorySeverity(v.available, v.psi); s != v.want {
			t.Fatal(v, s)
		}
	}
	for _, v := range []struct {
		temp, max, crit float64
		want            Severity
	}{{60, 80, 100, Pass}, {80, 80, 100, Warning}, {100, 80, 100, Critical}, {90, 0, 0, Info}, {70, 65261, 0, Info}} {
		if s := ThermalSeverity(v.temp, v.max, v.crit); s != v.want {
			t.Fatal(v, s)
		}
	}
}
func TestSMARTBitmask(t *testing.T) {
	for _, v := range []struct {
		code int
		want Severity
	}{{0, Pass}, {8, Critical}, {16, Critical}, {64, Pass}, {12, Critical}} {
		c := &Collector{}
		s, e := ParseSMART(fixture(t, "smart-healthy.json"))
		if e != nil {
			t.Fatal(e)
		}
		c.evaluateSMART("smart", "fixture", s, v.code)
		if c.report.Findings[0].Severity != v.want {
			t.Fatal(v, c.report)
		}
	}
}
func TestJournalCoverage(t *testing.T) {
	c := machine(t)
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "journalctl" {
			return Result{}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "os.journal").Severity != Unknown {
		t.Fatal("empty journal claimed healthy")
	}
}
func TestRedactionAndTerminalControls(t *testing.T) {
	r := Report{Findings: []Finding{{ID: "test", Category: "CPU", Severity: Warning, Summary: "Warning", Evidence: "SECRET\x1b[2J\nunsafe", Source: "procfs"}}}
	r.Finish()
	var b bytes.Buffer
	Render(&b, r, false)
	if strings.Contains(b.String(), "\x1b") {
		t.Fatal("terminal injection")
	}
	r.Redact()
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "SECRET") {
		t.Fatal("redaction failed")
	}
	if r.Overall != Warning {
		t.Fatal("redaction changed severity")
	}
}
func TestQuickMode(t *testing.T) {
	c := machine(t)
	c.Options.Quick = true
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "smartctl" || n == "journalctl" || n == "fwupdmgr" || n == "dnf5" {
			t.Fatal("quick ran", n)
		}
		return old(ctx, n, a...)
	}
	c.Collect(context.Background(), "test")
}
func TestRunnerHelper(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--health-helper" {
		return
	}
	switch os.Args[len(os.Args)-1] {
	case "descendant", "orphan":
		child := exec.Command(os.Args[0], "-test.run=^TestRunnerHelper$", "--", "--health-helper", "sleep")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stdout, child.Process.Pid)
		if os.Args[len(os.Args)-1] == "descendant" {
			time.Sleep(5 * time.Second)
		}
	case "sleep":
		time.Sleep(5 * time.Second)
	case "permission":
		fmt.Fprintln(os.Stderr, "Permission denied")
		os.Exit(1)
	case "secure-env":
		cwd, _ := os.Getwd()
		fmt.Printf("%s|%s|%s|%s|%s", os.Getenv("PATH"), os.Getenv("HOME"), os.Getenv("LD_PRELOAD"), os.Getenv("PYTHONPATH"), cwd)
	case "locale":
		fmt.Fprint(os.Stdout, os.Getenv("LC_ALL"))
	case "large":
		fmt.Print(strings.Repeat("x", 5*1024*1024))
	}
	os.Exit(0)
}
func TestExecute(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct{ mode, failure string }{{"sleep", "timed out or canceled"}, {"permission", "permission denied"}, {"locale", ""}, {"large", "output limit exceeded"}} {
		t.Run(v.mode, func(t *testing.T) {
			duration := 3 * time.Second
			if v.mode == "sleep" {
				duration = 50 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), duration)
			defer cancel()
			r := Execute(ctx, exe, "-test.run=^TestRunnerHelper$", "--", "--health-helper", v.mode)
			if r.Failure != v.failure {
				t.Fatalf("failure=%q, code=%d, stdout length=%d", r.Failure, r.Code, len(r.Stdout))
			}
			if v.mode == "large" && len(r.Stdout) > 4*1024*1024 {
				t.Fatal("output cap exceeded")
			}
			if v.mode == "locale" && string(r.Stdout) != "C" {
				t.Fatal(string(r.Stdout))
			}
		})
	}
	if r := Execute(context.Background(), "thelio-health-nonexistent-command-123"); r.Failure != "tool unavailable" {
		t.Fatal(r)
	}
	p := filepath.Join(t.TempDir(), "not-executable")
	os.WriteFile(p, []byte("data"), 0600)
	if r := Execute(context.Background(), p); r.Failure != "permission denied" {
		t.Fatal(r)
	}
}

func TestEmptyJournalMessage(t *testing.T) {
	entries, err := ParseJournal([]byte("{\"MESSAGE\":\"\",\"PRIORITY\":\"6\"}\n{\"MESSAGE\":\"NVRM: Xid 79\",\"PRIORITY\":\"3\"}"))
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	if _, err := ParseJournal([]byte(`{"PRIORITY":"6"}`)); err == nil {
		t.Fatal("missing MESSAGE accepted")
	}
}
func TestFullModeAndHistoricalEvidence(t *testing.T) {
	c := machine(t)
	c.Options.Full = true
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "dnf5" {
			return Result{Code: 1, Stdout: []byte(`[{"type":"reboot","reboot_required":true}]`)}
		}
		if n == "journalctl" && strings.Contains(strings.Join(a, " "), "--boot=-1") {
			return Result{Stdout: fixture(t, "journal.jsonl")}
		}
		if n == "fwupdmgr" {
			return Result{Stdout: []byte(`{"Devices":[{"Releases":[{}]}]}`)}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "os.reboot").Severity != Warning || get(t, r, "os.journal.previous.io").Severity != Info || get(t, r, "hardware.firmware").Severity != Info {
		t.Fatal("incorrect full-mode findings")
	}
}
func TestGPULimits(t *testing.T) {
	c := machine(t)
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "nvidia-smi" && strings.Contains(strings.Join(a, " "), "reasons") {
			return Result{Stdout: []byte("Active, Not Active, Not Active")}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "gpu.limits.0").Severity != Warning {
		t.Fatal("thermal slowdown missed")
	}
}
func TestTruncatedJournal(t *testing.T) {
	c := machine(t)
	old := c.Run
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if n == "journalctl" {
			return Result{Stdout: []byte(strings.Repeat("{\"MESSAGE\":\"Linux\",\"PRIORITY\":\"6\"}\n", 2001))}
		}
		return old(ctx, n, a...)
	}
	r := c.Collect(context.Background(), "test")
	if get(t, r, "os.journal.truncated").Severity != Unknown {
		t.Fatal("truncation hidden")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("fixture write error") }
func TestOutputFailure(t *testing.T) {
	if Render(failingWriter{}, Report{}, false) == nil {
		t.Fatal("write error hidden")
	}
}

func TestUnreadableCapabilities(t *testing.T) {
	c := machine(t)
	os.Remove(filepath.Join(c.Root, "sys/bus/pci/devices/0000:01:00.0/vendor"))
	put(t, c.Root, "/sys/devices/system/cpu/cpufreq/policy0/scaling_min_freq", "malformed")
	r := c.Collect(context.Background(), "test")
	if get(t, r, "gpu.inventory").Severity != Unknown || get(t, r, "cpu.frequency.0").Severity != Unknown {
		t.Fatal("missing capability treated as valid")
	}
}
