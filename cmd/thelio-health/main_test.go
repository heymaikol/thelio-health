package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"thelio-health/internal/health"
)

func TestCLI(t *testing.T) {
	for _, v := range []struct {
		args     []string
		code     int
		contains string
	}{{[]string{"--help"}, 0, "Usage:"}, {[]string{"--version"}, 0, "0.1.0"}, {[]string{"check", "--quick", "--full"}, 2, "Invalid arguments"}, {[]string{"--timeout=0s"}, 2, "Invalid arguments"}, {[]string{"repair"}, 2, "Invalid arguments"}, {[]string{"--unknown"}, 2, "flag provided"}, {[]string{"check", "--privileged"}, 2, "Invalid arguments"}, {[]string{"storage", "--full"}, 2, "Invalid arguments"}, {[]string{"storage", "--quick"}, 2, "Invalid arguments"}} {
		var out, err bytes.Buffer
		if code := run(context.Background(), v.args, &out, &err); code != v.code {
			t.Fatal(v.args, code)
		}
		if !strings.Contains(out.String()+err.String(), v.contains) {
			t.Fatal(v.args, out.String(), err.String())
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("write failed") }
func TestReportOutputAndExitCodes(t *testing.T) {
	for _, v := range []struct {
		severity health.Severity
		exit     int
	}{{health.Pass, 0}, {health.Warning, 1}, {health.Critical, 1}, {health.Unknown, 3}} {
		r := health.Report{SchemaVersion: 1, Findings: []health.Finding{{ID: "test", Category: "CPU", Severity: v.severity, Summary: "Fixture", Evidence: "observed"}}}
		r.Finish()
		var out, errors bytes.Buffer
		if code := outputReport(context.Background(), r, &out, &errors, true, true); code != v.exit {
			t.Fatalf("%s exit %d", v.severity, code)
		}
		var decoded health.Report
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded.Overall != r.Overall || errors.Len() != 0 {
			t.Fatal("invalid JSON report", err)
		}
	}
	for _, js := range []bool{true, false} {
		var errors bytes.Buffer
		if outputReport(context.Background(), health.Report{}, brokenWriter{}, &errors, js, true) != 2 {
			t.Fatal("output failure swallowed")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errors bytes.Buffer
	if outputReport(ctx, health.Report{}, &out, &errors, true, true) != 130 {
		t.Fatal("cancellation exit")
	}
	if run(context.Background(), []string{"--version"}, brokenWriter{}, &errors) != 2 {
		t.Fatal("version write failure swallowed")
	}
}

func TestDashboardRouting(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	for _, v := range []struct{ explicit, json bool }{{true, false}, {false, true}, {true, true}, {false, false}} {
		var out bytes.Buffer
		if dashboardMode(v.explicit, v.json, os.Stdin, &out) {
			t.Fatal("writer must never launch dashboard", v)
		}
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if dashboardMode(v.explicit, v.json, r, os.Stdout) {
			t.Fatal("piped stdin must not launch dashboard", v)
		}
		if dashboardMode(v.explicit, v.json, os.Stdin, w) {
			t.Fatal("piped stdout must not launch dashboard", v)
		}
		r.Close()
		w.Close()
	}
	for _, term := range []string{"", "dumb"} {
		t.Setenv("TERM", term)
		if dashboardMode(false, false, os.Stdin, os.Stdout) {
			t.Fatal("basic terminal launched dashboard")
		}
	}
}

func TestInteractiveModeMatrix(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		for _, json := range []bool{false, true} {
			for _, inTTY := range []bool{false, true} {
				for _, outTTY := range []bool{false, true} {
					got := dashboardEnabled(explicit, json, inTTY, outTTY, "xterm-256color")
					want := !explicit && !json && inTTY && outTTY
					if got != want {
						t.Fatalf("explicit=%t json=%t inputTTY=%t outputTTY=%t: %t", explicit, json, inTTY, outTTY, got)
					}
				}
			}
		}
	}
	for _, terminal := range []string{"", "dumb"} {
		if dashboardEnabled(false, false, true, true, terminal) {
			t.Fatal("basic terminal entered TUI")
		}
	}
}

func TestVersionOutput(t *testing.T) {
	oldVersion, oldCommit := version, commit
	defer func() { version, commit = oldVersion, oldCommit }()
	for _, tc := range []struct{ version, commit, want string }{
		{"0.1.0-dev", "unknown", "0.1.0-dev\n"},
		{"0.1.0", "abc123", "0.1.0 (commit abc123)\n"},
		{"0.1.0-dev", "abc123-dirty", "0.1.0-dev (commit abc123-dirty)\n"},
	} {
		version, commit = tc.version, tc.commit
		var out, err bytes.Buffer
		if code := run(context.Background(), []string{"--version"}, &out, &err); code != 0 || out.String() != tc.want || err.Len() != 0 {
			t.Fatalf("version: code=%d out=%q err=%q", code, out.String(), err.String())
		}
	}
}
