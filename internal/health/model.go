package health

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode"
)

type Severity string

const (
	Pass     Severity = "PASS"
	Info     Severity = "INFO"
	Warning  Severity = "WARNING"
	Critical Severity = "CRITICAL"
	Unknown  Severity = "UNKNOWN"
)

type Finding struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	Severity Severity `json:"severity"`
	Summary  string   `json:"summary"`
	Evidence string   `json:"evidence"`
	Source   string   `json:"source"`
	Why      string   `json:"why,omitempty"`
	Next     string   `json:"next,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}
type Report struct {
	SchemaVersion int       `json:"schema_version"`
	Version       string    `json:"version"`
	GeneratedAt   time.Time `json:"generated_at"`
	Mode          string    `json:"mode"`
	Overall       Severity  `json:"overall"`
	Coverage      string    `json:"coverage"`
	Redacted      bool      `json:"redacted"`
	Findings      []Finding `json:"findings"`
}

func rank(s Severity) int {
	switch s {
	case Critical:
		return 0
	case Warning:
		return 1
	case Unknown:
		return 2
	case Info:
		return 3
	default:
		return 4
	}
}
func (r *Report) Finish() {
	r.Overall = Pass
	r.Coverage = "complete for selected checks"
	unavailable := false
	evaluated := false
	for _, f := range r.Findings {
		if f.Severity == Unknown {
			unavailable = true
		}
		if f.Severity == Pass {
			evaluated = true
		}
		if f.Severity == Warning && r.Overall != Critical {
			r.Overall = Warning
		}
		if f.Severity == Critical {
			r.Overall = Critical
		}
	}
	if unavailable {
		r.Coverage = "partial"
	}
	if r.Overall == Pass && (unavailable || !evaluated) {
		r.Overall = Unknown
	}
	sort.SliceStable(r.Findings, func(i, j int) bool { return rank(r.Findings[i].Severity) < rank(r.Findings[j].Severity) })
}
func (r *Report) Redact() {
	r.Redacted = true
	for i := range r.Findings {
		r.Findings[i].Evidence = "[redacted; inspect locally for details]"
	}
}
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, s)
}
func Render(destination io.Writer, r Report, color bool) error {
	var w bytes.Buffer
	fmt.Fprintf(&w, "thelio-health %s  •  %s  •  coverage: %s  •  %s\n", r.Version, r.Overall, r.Coverage, r.Mode)
	counts := map[Severity]int{}
	for _, f := range r.Findings {
		counts[f.Severity]++
	}
	fmt.Fprintf(&w, "%d critical · %d warning · %d unavailable. Snapshot of selected checks.\n", counts[Critical], counts[Warning], counts[Unknown])
	for _, category := range []string{"Attention", "CPU", "Memory", "Storage", "GPU", "Thermals", "OS", "Hardware", "Power", "Network", "Unavailable"} {
		printed := false
		for _, f := range r.Findings {
			group := f.Category
			if f.Severity == Warning || f.Severity == Critical {
				group = "Attention"
			}
			if f.Severity == Unknown {
				group = "Unavailable"
			}
			if group != category {
				continue
			}
			if !printed {
				fmt.Fprintf(&w, "\n%s\n", category)
				printed = true
			}
			label := string(f.Severity)
			if color {
				c := "36"
				if f.Severity == Warning {
					c = "33"
				}
				if f.Severity == Critical {
					c = "31"
				}
				if f.Severity == Pass {
					c = "32"
				}
				label = "\x1b[" + c + "m" + label + "\x1b[0m"
			}
			if f.Severity == Warning || f.Severity == Critical {
				fmt.Fprintf(&w, "  %s %s [%s]\n    %s\n    Source: %s\n    Why: %s\n    Next: %s\n", label, clean(f.Summary), f.ID, clean(f.Evidence), f.Source, f.Why, f.Next)
			} else {
				fmt.Fprintf(&w, "  %s %s: %s [%s]\n", label, clean(f.Summary), clean(f.Evidence)+reasonText(f.Reason), f.ID)
			}
		}
	}

	_, err := destination.Write(w.Bytes())
	return err
}

func reasonText(reason string) string {
	if reason == "" {
		return ""
	}
	return " (" + reason + ")"
}
