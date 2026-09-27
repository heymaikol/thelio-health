package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"thelio-health/internal/health"
	"time"
)

var version = "0.1.0-dev"

func run(ctx context.Context, args []string, out, errout io.Writer) int {
	if len(args) > 0 && args[0] == "check" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("thelio-health", flag.ContinueOnError)
	fs.SetOutput(errout)
	js := fs.Bool("json", false, "emit schema-versioned JSON")
	redact := fs.Bool("redact", false, "omit all collected evidence for safer sharing")
	quick := fs.Bool("quick", false, "skip SMART and historical journal queries")
	full := fs.Bool("full", false, "also inspect previous boot, cached firmware and reboot hints")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	timeout := fs.Duration("timeout", 5*time.Second, "timeout per external command (maximum 1m)")
	ver := fs.Bool("version", false, "print version")
	fs.Usage = func() {
		fmt.Fprintln(errout, "Usage: thelio-health [check] [options]\nRead-only local Linux health diagnostics.")
		fs.PrintDefaults()
	}
	if e := fs.Parse(args); e != nil {
		if e == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || (*quick && *full) || *timeout <= 0 || *timeout > time.Minute {
		fmt.Fprintln(errout, "Invalid arguments: choose one mode, no positional arguments, timeout in (0, 1m].")
		return 2
	}
	if *ver {
		if _, err := fmt.Fprintln(out, version); err != nil {
			return 2
		}
		return 0
	}
	c := health.Collector{Options: health.Options{Quick: *quick, Full: *full, Timeout: *timeout}}
	r := c.Collect(ctx, version)
	if *redact {
		r.Redact()
	}
	return outputReport(ctx, r, out, errout, *js, *noColor)
}

func outputReport(ctx context.Context, r health.Report, out, errout io.Writer, js, noColor bool) int {
	if js {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if e := enc.Encode(r); e != nil {
			fmt.Fprintln(errout, "Could not write report:", e)
			return 2
		}
	} else {
		color := false
		if f, ok := out.(*os.File); ok {
			info, e := f.Stat()
			color = e == nil && info.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
		}
		_, envNoColor := os.LookupEnv("NO_COLOR")
		if e := health.Render(out, r, color && !noColor && !envNoColor); e != nil {
			fmt.Fprintln(errout, "Could not write report:", e)
			return 2
		}
	}
	if ctx.Err() != nil {
		return 130
	}
	if r.Overall == health.Warning || r.Overall == health.Critical {
		return 1
	}
	if r.Overall == health.Unknown {
		return 3
	}
	return 0
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
