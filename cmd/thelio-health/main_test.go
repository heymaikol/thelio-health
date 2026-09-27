package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
