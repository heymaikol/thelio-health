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
	"thelio-health/internal/dashboard"
	"thelio-health/internal/health"
	"time"

	"golang.org/x/term"
)

var version = "0.1.0-dev"
var commit = "unknown"

func versionString() string {
	if commit == "unknown" {
		return version
	}
	return version + " (commit " + commit + ")"
}

func run(ctx context.Context, args []string, out, errout io.Writer) int {
	storage := len(args) > 0 && args[0] == "storage"
	explicit := len(args) > 0 && (args[0] == "check" || storage)
	if len(args) > 0 && (args[0] == "check" || storage) {
		args = args[1:]
	}
	fs := flag.NewFlagSet("thelio-health", flag.ContinueOnError)
	fs.SetOutput(errout)
	js := fs.Bool("json", false, "emit schema-versioned JSON")
	redact := fs.Bool("redact", false, "omit all collected evidence for safer sharing")
	privileged := fs.Bool("privileged", false, "storage only: require an explicit root launch; never invokes sudo")
	quick := fs.Bool("quick", false, "skip SMART and historical journal queries")
	full := fs.Bool("full", false, "also inspect previous boot, cached firmware and reboot hints")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	timeout := fs.Duration("timeout", 5*time.Second, "timeout per external command (maximum 1m)")
	ver := fs.Bool("version", false, "print version")
	fs.Usage = func() {
		fmt.Fprintln(errout, "Usage: thelio-health [check|storage] [options]\nRead-only local Linux health diagnostics.")
		fs.PrintDefaults()
	}
	if e := fs.Parse(args); e != nil {
		if e == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || (*quick && *full) || (storage && (*quick || *full)) || (*privileged && !storage) || *timeout <= 0 || *timeout > time.Minute {
		fmt.Fprintln(errout, "Invalid arguments: choose one mode; --privileged requires storage; storage excludes --quick/--full; no positional arguments; timeout in (0, 1m].")
		return 2
	}
	if *ver {
		if _, err := fmt.Fprintln(out, versionString()); err != nil {
			return 2
		}
		return 0
	}
	if os.Geteuid() == 0 && !(storage && *privileged) {
		fmt.Fprintln(errout, "Run ordinary checks as your normal user. Root execution is restricted to: thelio-health storage --privileged")
		return 2
	}
	c := health.Collector{Options: health.Options{Quick: *quick, Full: *full, StorageOnly: storage, Privileged: *privileged, Timeout: *timeout}}
	if dashboardMode(explicit, *js, os.Stdin, out) {
		_, envNoColor := os.LookupEnv("NO_COLOR")
		r, err := dashboard.Run(ctx, func(ctx context.Context) health.Report {
			// One new collector per snapshot; collectors still run sequentially.
			collector := health.Collector{Options: c.Options}
			r := collector.Collect(ctx, version)
			if *redact {
				r.Redact()
			}
			return r
		}, *noColor || envNoColor)
		if ctx.Err() != nil || err == context.Canceled {
			return 130
		}
		if err != nil {
			fmt.Fprintln(errout, "Dashboard failed:", err, "\nUse thelio-health check for a plain report.")
			return 2
		}
		return reportExit(r)
	}
	r := c.Collect(ctx, version)
	if *redact {
		r.Redact()
	}
	return outputReport(ctx, r, out, errout, *js, *noColor)
}

func dashboardMode(explicit, json bool, in *os.File, out io.Writer) bool {
	f, ok := out.(*os.File)
	return dashboardEnabled(explicit, json, term.IsTerminal(int(in.Fd())),
		ok && f == os.Stdout && term.IsTerminal(int(f.Fd())), os.Getenv("TERM"))
}

func dashboardEnabled(explicit, json, inputTTY, outputTTY bool, terminal string) bool {
	return !explicit && !json && inputTTY && outputTTY && terminal != "" && terminal != "dumb"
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
	return reportExit(r)
}

func reportExit(r health.Report) int {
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
