package health

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Options struct {
	Quick, Full, StorageOnly, Privileged bool
	Timeout                              time.Duration
}
type Collector struct {
	Root    string
	Run     Runner
	Options Options
	report  Report
	ctx     context.Context
}

func (c *Collector) path(p string) string { return filepath.Join(c.Root, p) }
func (c *Collector) read(p string) (string, error) {
	b, e := os.ReadFile(c.path(p))
	return strings.TrimSpace(string(b)), e
}
func (c *Collector) glob(p string) []string {
	v, _ := filepath.Glob(c.path(p))
	for i := range v {
		if c.Root != "" {
			v[i] = "/" + strings.TrimPrefix(strings.TrimPrefix(v[i], c.Root), "/")
		}
	}
	return v
}
func (c *Collector) number(p string) (float64, error) {
	s, e := c.read(p)
	if e != nil {
		return 0, e
	}
	return number(s)
}
func number(s string) (float64, error) {
	n, e := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if e == nil && (n != n || n > 1e30 || n < -1e30) {
		return 0, fmt.Errorf("nonfinite or out-of-range number")
	}
	return n, e
}
func (c *Collector) add(id, cat string, s Severity, title, evidence, source, why, next string) {
	c.report.Findings = append(c.report.Findings, Finding{ID: id, Category: cat, Severity: s, Summary: title, Evidence: evidence, Source: source, Why: why, Next: next})
}
func (c *Collector) unknown(id, cat, source, reason string) {
	c.add(id, cat, Unknown, "Check unavailable", reason, source, "", "Run locally with access to this interface; optional tools and permissions are documented in README.")
	// Only allowlisted classifications survive redaction, never arbitrary stderr.
	code := "unavailable"
	for _, v := range []struct{ pattern, code string }{{"permission denied", "permission_denied"}, {"tool unavailable", "missing_tool"}, {"timed out", "timeout"}, {"canceled", "canceled"}, {"cache unavailable", "cache_unavailable"}} {
		if strings.Contains(strings.ToLower(reason), v.pattern) {
			code = v.code
			break
		}
	}
	c.report.Findings[len(c.report.Findings)-1].Reason = code
}
func (c *Collector) command(name string, args ...string) Result {
	if c.ctx.Err() != nil {
		return Result{Failure: "canceled"}
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.Options.Timeout)
	defer cancel()
	return c.Run(ctx, name, args...)
}
func failure(r Result) string {
	if r.Failure != "" {
		return r.Failure
	}
	return fmt.Sprintf("command exited %d; no reliable result", r.Code)
}
func (c *Collector) Collect(ctx context.Context, version string) Report {
	c.ctx = ctx
	if c.Run == nil {
		c.Run = Execute
		if c.Options.Privileged {
			c.Run = ExecuteStorage
		}
	}
	if c.Options.Timeout <= 0 {
		c.Options.Timeout = 5 * time.Second
	}
	mode := "standard"
	if c.Options.Quick {
		mode = "quick"
	}
	if c.Options.Full {
		mode = "full"
	}
	c.report = Report{SchemaVersion: 1, Version: version, GeneratedAt: time.Now().UTC(), Mode: mode, Findings: []Finding{}}
	if c.Options.StorageOnly {
		c.report.Mode = "storage"
		if c.Options.Privileged {
			c.report.Mode = "storage-privileged"
		}
		if c.Options.Privileged && os.Geteuid() != 0 {
			c.unknown("storage.privilege", "Storage", "effective UID", "Explicit privileged storage mode requires root; no commands were run. After reviewing the binary, run: sudo ./bin/thelio-health storage --privileged (append --json or --redact as needed). The program never invokes sudo.")
			c.report.Findings[len(c.report.Findings)-1].Next = "After reviewing the binary, run: sudo ./bin/thelio-health storage --privileged; append --json and --redact as needed."
		} else {
			c.driveHealth()
		}
		c.report.Finish()
		return c.report
	}
	c.cpu()
	c.memory()
	c.storage()
	c.thermals()
	c.gpu()
	c.osChecks()
	c.network()
	c.hardware()
	c.report.Finish()
	return c.report
}
