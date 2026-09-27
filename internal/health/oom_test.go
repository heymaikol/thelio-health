package health

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestOOMPolicy(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, stamp string
		previous    bool
		want        Severity
	}{
		{"recent", fmt.Sprint(now.Add(-time.Hour).UnixMicro()), false, Warning},
		{"boundary", fmt.Sprint(now.Add(-24 * time.Hour).UnixMicro()), false, Warning},
		{"old", fmt.Sprint(now.Add(-25 * time.Hour).UnixMicro()), false, Info},
		{"previous recent", fmt.Sprint(now.Add(-time.Hour).UnixMicro()), true, Info},
		{"missing", "", false, Info}, {"invalid", "oops", false, Info},
		{"future", fmt.Sprint(now.Add(time.Hour).UnixMicro()), false, Info},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Collector{report: Report{GeneratedAt: now}}
			c.oomFinding("oom", "0", tc.previous, []JournalEntry{{Message: "private workload", Timestamp: tc.stamp, Comm: "systemd", MessageID: oomdMessageID}})
			f := get(t, c.report, "oom")
			if f.Severity != tc.want || !strings.Contains(f.Evidence, "systemd-oomd records=1") {
				t.Fatal(f)
			}
			c.report.Redact()
			b, _ := json.Marshal(c.report)
			if strings.Contains(string(b), "private workload") {
				t.Fatal("OOM evidence leaked")
			}
		})
	}
}

func TestOOMJournal(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	b := string(fixture(t, "oom.jsonl"))
	b = strings.ReplaceAll(b, "RECENT", fmt.Sprint(now.Add(-time.Hour).UnixMicro()))
	for _, tc := range []struct {
		name       string
		result     Result
		want       Severity
		limitation bool
	}{
		{"combined", Result{Stdout: []byte(b)}, Warning, false},
		{"partial", Result{Stdout: []byte(b + "\n{bad")}, Warning, true},
		{"nonzero useful", Result{Code: 1, Stdout: []byte(b)}, Warning, true},
		{"restricted useful", Result{Stdout: []byte(b), Stderr: []byte("restricted")}, Warning, true},
		{"missing", Result{Failure: "tool unavailable"}, Unknown, true},
		{"permission", Result{Failure: "permission denied"}, Unknown, true},
		{"timeout", Result{Failure: "timed out"}, Unknown, true},
		{"malformed", Result{Stdout: []byte("{bad")}, Unknown, true},
		{"empty", Result{}, Unknown, true},
		{"no event", Result{Stdout: []byte(`{"MESSAGE":"Linux version fixture","PRIORITY":"6"}`)}, Info, false},
		{"wrong sender", Result{Stdout: []byte(`{"MESSAGE":"localized text","MESSAGE_ID":"d989611b15e44c9dbf31e3c81256e4ed","_COMM":"other"}`)}, Info, false},
		{"truncated", Result{Stdout: []byte(strings.Repeat("{\"MESSAGE\":\"ordinary\"}\n", 2001))}, Unknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Collector{ctx: context.Background(), Options: Options{Timeout: time.Second}, report: Report{GeneratedAt: now}}
			c.Run = func(ctx context.Context, n string, args ...string) Result {
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("unbounded command")
				}
				joined := strings.Join(args, " ")
				if n != "journalctl" || !strings.Contains(joined, "_TRANSPORT=kernel + _COMM=systemd MESSAGE_ID="+oomdMessageID+" MESSAGE_ID="+unitOOMMessageID) || !strings.Contains(joined, "--since=-24h") {
					t.Fatal(args)
				}
				return tc.result
			}
			c.journal("0", false)
			oom, unknown := 0, false
			for _, f := range c.report.Findings {
				if f.Severity == Unknown {
					unknown = true
				}
				if f.ID == "os.journal.oom" {
					oom++
					if f.Severity != tc.want {
						t.Fatal(f)
					}
					if tc.name == "combined" && (!strings.Contains(f.Evidence, "kernel records=1; systemd kernel-OOM records=1; systemd-oomd records=1") || !strings.Contains(f.Summary, "Recent")) {
						t.Fatal(f)
					}
				}
			}
			if unknown != tc.limitation || (tc.want == Unknown && oom != 0) || (tc.want != Unknown && oom != 1) {
				t.Fatalf("unexpected findings %+v", c.report.Findings)
			}
		})
	}
}

func TestOOMUnorderedEvidence(t *testing.T) {
	now := time.Now().UTC()
	c := &Collector{report: Report{GeneratedAt: now}}
	c.oomFinding("oom", "0", false, []JournalEntry{
		{Message: "recent", Timestamp: fmt.Sprint(now.Add(-time.Hour).UnixMicro())},
		{Message: "old", Timestamp: "1000000"},
		{Message: "invalid", Timestamp: "oops"},
	})
	f := get(t, c.report, "oom")
	if f.Severity != Warning || !strings.HasSuffix(f.Evidence, ": recent") {
		t.Fatal(f)
	}
}

func TestPreviousBootOOMIsHistorical(t *testing.T) {
	now := time.Now().UTC()
	c := &Collector{ctx: context.Background(), Options: Options{Timeout: time.Second}, report: Report{GeneratedAt: now}}
	c.Run = func(_ context.Context, _ string, args ...string) Result {
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "--boot=-1") || strings.Contains(joined, "--since=") {
			t.Fatal(args)
		}
		b, _ := json.Marshal(JournalEntry{Message: "BUG: workload name is not a kernel fault", Timestamp: fmt.Sprint(now.Add(-time.Minute).UnixMicro()), Comm: "systemd", MessageID: oomdMessageID})
		return Result{Stdout: b}
	}
	c.journal("-1", true)
	f := get(t, c.report, "os.journal.previous.oom")
	if f.Severity != Info || f.Summary != "Historical OOM evidence" {
		t.Fatal(f)
	}
	for _, f := range c.report.Findings {
		if f.Severity == Warning || f.Severity == Critical {
			t.Fatal(f)
		}
	}
}
