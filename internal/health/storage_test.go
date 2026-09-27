package health

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStorageHealthPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		code       int
		want       Severity
		history    bool
	}{
		{"SATA healthy", string(fixture(t, "smart-sata.json")), 0, Pass, false},
		{"overall failure", `{"smart_status":{"passed":false}}`, 8, Critical, false},
		{"prefail", `{"smart_status":{"passed":true}}`, 16, Critical, false},
		{"pending", `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":197,"name":"Current_Pending_Sector","raw":{"value":2}}]}}`, 0, Warning, false},
		{"uncorrectable", `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":198,"name":"Offline_Uncorrectable","raw":{"value":1}}]}}`, 0, Warning, false},
		{"reallocated history", `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":5,"name":"Reallocated_Sector_Ct","raw":{"value":4}}]}}`, 0, Pass, true},
		{"vendor-specific ID", `{"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":197,"name":"Vendor_Specific","raw":{"value":999}}]}}`, 0, Pass, false},
		{"NVMe healthy", string(fixture(t, "smart-healthy.json")), 0, Pass, false},
		{"NVMe reliability", `{"smart_status":{"passed":false},"nvme_smart_health_information_log":{"critical_warning":4}}`, 8, Critical, false},
		{"NVMe temperature alarm", `{"smart_status":{"passed":false},"nvme_smart_health_information_log":{"critical_warning":2}}`, 8, Warning, false},
		{"NVMe read only", `{"nvme_smart_health_information_log":{"critical_warning":8}}`, 0, Critical, false},
		{"spare", `{"nvme_smart_health_information_log":{"critical_warning":0,"available_spare":3,"available_spare_threshold":10}}`, 0, Warning, false},
		{"endurance", `{"nvme_smart_health_information_log":{"critical_warning":0,"percentage_used":100}}`, 0, Warning, false},
		{"media errors", `{"nvme_smart_health_information_log":{"critical_warning":0,"media_errors":1}}`, 0, Warning, false},
		{"lifetime", `{"nvme_smart_health_information_log":{"critical_warning":0,"unsafe_shutdowns":9,"num_err_log_entries":73,"power_cycles":10,"power_on_hours":42,"controller_busy_time":2}}`, 0, Pass, true},
		{"history bits", `{"smart_status":{"passed":true}}`, 224, Pass, true},
		{"command error", `{"smart_status":{"passed":true}}`, 4, Unknown, false},
		{"unsupported", `{}`, 2, Unknown, false},
		{"malformed", `{"smart_status":`, 0, Unknown, false},
		{"partial", `{"smart_status":{"passed":true},"nvme_smart_health_information_log":"broken"}`, 0, Unknown, false},
		{"partial retains fault", `{"smart_status":{"passed":false},"nvme_smart_health_information_log":"broken"}`, 8, Critical, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := machine(t)
			c.Options.StorageOnly = true
			override(c, "smartctl", Result{Stdout: []byte(tc.data), Code: tc.code})
			r := c.Collect(context.Background(), "test")
			f := get(t, r, "storage.smart.0")
			if f.Severity != tc.want {
				t.Fatalf("got %+v, want %s", f, tc.want)
			}
			if tc.want == Warning || tc.want == Critical {
				if f.Why == "" || f.Next == "" || !strings.Contains(f.Evidence, "nvme0n1") {
					t.Fatal("fault lacks actionable evidence", f)
				}
			}
			if tc.history && get(t, r, "storage.smart.0.history").Severity != Info {
				t.Fatal("history escalated")
			}
		})
	}
}

func TestStorageScopeDiscoveryAndRedaction(t *testing.T) {
	c := machine(t)
	c.Options.StorageOnly = true
	calls := []string{}
	c.Run = func(ctx context.Context, n string, a ...string) Result {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded command")
		}
		calls = append(calls, n)
		switch n {
		case "lsblk":
			return Result{Stdout: []byte(`{"blockdevices":[{"name":"sda","type":"disk"},{"name":"sda1","type":"part"},{"name":"dm-0","type":"crypt"},{"name":"dm-1","type":"lvm"},{"name":"loop0","type":"loop"},{"name":"zram0","type":"disk"},{"name":"vda","type":"disk"},{"name":"nvme0n1","type":"disk"},{"name":"nvme0n2","type":"disk"},{"name":"nvme0n1p1","type":"part"},{"name":"../../etc/shadow","type":"disk"},{"name":"sdb","type":"disk","rm":true}]}`)}
		case "smartctl":
			dev := a[len(a)-1]
			if dev != "/dev/sda" && dev != "/dev/sdb" && dev != "/dev/nvme0n1" {
				t.Fatal("unsafe or duplicate discovery", a)
			}
			if dev == "/dev/nvme0n1" && !strings.Contains(strings.Join(a, " "), "nvme,0xffffffff") {
				t.Fatal("namespace query not controller-wide")
			}
			return Result{Stdout: fixture(t, "smart-sata.json"), Stderr: []byte("PRIVATE-STDERR")}
		default:
			t.Fatalf("nonstorage collector reached: %s", n)
			return Result{}
		}
	}
	r := c.Collect(context.Background(), "test")
	if len(calls) != 4 {
		t.Fatal(calls)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "PRIVATE-") {
		t.Fatal("raw identifier retained", string(raw))
	}
	r.Redact()
	raw, _ = json.Marshal(r)
	for _, secret := range []string{"PRIVATE-", "/dev/", "nvme0n1", "sda", "sdb"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("redaction leak", secret)
		}
	}
}

func TestStorageUnavailable(t *testing.T) {
	for _, r := range []Result{{Failure: "tool unavailable"}, {Failure: "permission denied", Stderr: []byte("PRIVATE-SERIAL /home/private-user")}, {Failure: "timed out or canceled"}, {Code: 2, Stdout: []byte(`{"power_mode":"STANDBY"}`)}, {Code: 2, Stdout: []byte(`{"smart_support":{"available":false}}`)}} {
		c := machine(t)
		c.Options.StorageOnly = true
		override(c, "smartctl", r)
		report := c.Collect(context.Background(), "test")
		if get(t, report, "storage.smart.0").Severity != Unknown {
			t.Fatal(report)
		}
		report.Redact()
		raw, _ := json.Marshal(report)
		if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "private-user") {
			t.Fatal("stderr leak")
		}
	}
}

func TestPrivilegedSurface(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"sudo", []string{"true"}}, {"sh", []string{"-c", "true"}}, {"lsblk", []string{"--sysroot=/tmp"}},
		{"smartctl", []string{"-t", "long", "/dev/sda"}}, {"smartctl", smartArgs("../../etc/shadow")},
		{"smartctl", smartArgs("sda1")}, {"smartctl", smartArgs("disk-by-id")},
	} {
		if r := ExecuteStorage(context.Background(), tc.name, tc.args...); r.Failure == "" {
			t.Fatal("unsafe command allowed", tc)
		}
	}
	for _, p := range []string{"/etc/shadow", "/dev/null", "/dev/sda1", "/dev/../etc/shadow", "sda"} {
		if validStorageDevice(p) {
			t.Fatal("unsafe path", p)
		}
	}
	p := filepath.Join(t.TempDir(), "smartctl")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := trustedExecutable(p); err == nil {
		t.Fatal("writable executable trusted")
	}
	if os.Geteuid() != 0 {
		c := Collector{Options: Options{StorageOnly: true, Privileged: true, Timeout: time.Second}, Run: func(context.Context, string, ...string) Result {
			t.Fatal("command executed without root")
			return Result{}
		}}
		r := c.Collect(context.Background(), "test")
		if get(t, r, "storage.privilege").Severity != Unknown || r.Mode != "storage-privileged" {
			t.Fatal(r)
		}
	}
}

func TestStorageSecureEnvironmentAndTimeout(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LD_PRELOAD", "/nonexistent-private-library")
	t.Setenv("PYTHONPATH", "/private")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r := execute(ctx, true, exe, "-test.run=^TestRunnerHelper$", "--", "--health-helper", "secure-env")
	if r.Failure != "" || r.Code != 0 || string(r.Stdout) != "/usr/sbin:/usr/bin|/|||/" || len(r.Stderr) != 0 {
		t.Fatalf("unsafe environment: %+v %s", r, r.Stdout)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	r = execute(ctx2, true, exe, "-test.run=^TestRunnerHelper$", "--", "--health-helper", "descendant")
	if r.Failure != "timed out or canceled" {
		t.Fatal(r)
	}
}

func TestSMARTMissingAndInvalidFields(t *testing.T) {
	for _, data := range []string{
		`{"smart_status":{"passed":true},"temperature":{}}`,
		`{"smart_status":{"passed":true},"temperature":{"current":null}}`,
	} {
		s, err := ParseSMART([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		c := Collector{}
		c.evaluateSMART("test", "disk", s, 0)
		if strings.Contains(c.report.Findings[0].Evidence, "temperature") {
			t.Fatal("missing temperature invented")
		}
	}
	for _, data := range []string{
		`{"nvme_smart_health_information_log":{"critical_warning":256}}`,
		`{"nvme_smart_health_information_log":{"critical_warning":0,"percentage_used":-1}}`,
		`{"smart_status":{"passed":true},"temperature":{"current":-999}}`,
	} {
		if _, err := ParseSMART([]byte(data)); err == nil {
			t.Fatal("invalid field accepted", data)
		}
	}
}

func TestRedactedStorageFaultKeepsCondition(t *testing.T) {
	c := machine(t)
	c.Options.StorageOnly = true
	data := strings.ReplaceAll(string(fixture(t, "smart-sata.json")), `"value":0`, `"value":2`)
	override(c, "smartctl", Result{Stdout: []byte(data)})
	r := c.Collect(context.Background(), "test")
	r.Redact()
	f := get(t, r, "storage.smart.0")
	if f.Severity != Warning || !strings.Contains(f.Summary, "pending/uncorrectable") || f.Why == "" || f.Next == "" {
		t.Fatal("redaction lost diagnostic meaning", f)
	}
	raw, _ := json.Marshal(r)
	for _, secret := range []string{"PRIVATE-", "/dev/", "private-user", "nvme0n1"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("redaction leaked", secret)
		}
	}
}
