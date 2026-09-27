package dashboard

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"thelio-health/internal/health"
)

func sample() health.Report {
	r := health.Report{SchemaVersion: 1, Version: "test", Mode: "standard", GeneratedAt: time.Now(), Findings: []health.Finding{
		{ID: "cpu.load", Category: "CPU", Severity: health.Pass, Summary: "CPU load"},
		{ID: "storage.history", Category: "Storage", Severity: health.Info, Summary: "Historical counters", Evidence: "CRC=9; no baseline stored"},
		{ID: "os.units.0", Category: "OS", Severity: health.Warning, Summary: "System unit failure state", Evidence: "abrt-oops.service: failed", Source: "systemctl", Why: "Retained failed unit", Next: "Inspect the named unit's status and journal"},
		{ID: "storage.smart", Category: "Storage", Severity: health.Unknown, Summary: "Check unavailable", Evidence: "permission denied", Reason: "permission_denied"},
	}}
	r.Finish()
	return r
}

func TestRowsAndPolicyPreservation(t *testing.T) {
	r := sample()
	rows := reportRows(r, "")
	if rows[0].finding.Severity != health.Warning || rows[1].category != "@unavailable" {
		t.Fatal(rows)
	}
	if len(reportRows(r, "GPU")) != 0 {
		t.Fatal("invented empty category")
	}
	if rows := reportRows(r, "Storage"); len(rows) != 2 || rows[0].finding.Severity != health.Unknown || rows[1].finding.Severity != health.Info {
		t.Fatal(rows)
	}
	r.Findings = append(r.Findings, health.Finding{ID: "critical", Category: "CPU", Severity: health.Critical, Summary: "Critical observation"})
	if reportRows(r, "")[0].finding.Severity != health.Critical {
		t.Fatal("critical must lead even an unsorted report")
	}
	if r.Findings[0].Severity != health.Warning {
		t.Fatal("rendering mutated report ordering")
	}
	unknown := reportRows(r, "@unavailable")
	if len(unknown) != 1 || !strings.Contains(findingText(*unknown[0].finding, r), "not a failure verdict") {
		t.Fatal(unknown)
	}
	history := reportRows(r, "Storage")[1].finding
	if !strings.Contains(findingText(*history, r), "INFO | Historical counters") {
		t.Fatal("historical policy changed")
	}
}

func screenText(s tcell.SimulationScreen) string {
	cells, w, h := s.GetContents()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if len(cells[y*w+x].Runes) > 0 {
				b.WriteRune(cells[y*w+x].Runes[0])
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func render(t *testing.T, d *dashboard, w, h int) (string, tcell.SimulationScreen) {
	t.Helper()
	s := tcell.NewSimulationScreen("UTF-8")
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Fini)
	s.SetSize(w, h)
	d.root.SetRect(0, 0, w, h)
	d.layout(w, h)
	d.root.Draw(s)
	s.Show()
	return screenText(s), s
}

func TestRenderingAndResize(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 24}, {60, 15}, {40, 18}, {24, 12}} {
		d := newDashboard(nil, true)
		d.accept(sample())
		text, s := render(t, d, size[0], size[1])
		for _, want := range []string{"WARNING", "UNKNOWN", "q"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%v missing %s:\n%s", size, want, text)
			}
		}
		if strings.Contains(text, "CRITICAL") {
			t.Fatal("invented critical finding")
		}
		// Monochrome still marks selection, without any explicit foreground/background colors.
		cells, _, _ := s.GetContents()
		reversed := false
		for _, cell := range cells {
			fg, bg, attrs := cell.Style.Decompose()
			if fg != tcell.ColorDefault || bg != tcell.ColorDefault {
				t.Fatalf("no-color used %v %v", fg, bg)
			}
			reversed = reversed || attrs&tcell.AttrReverse != 0
		}
		if !reversed {
			t.Fatal("selection not distinguishable without color")
		}
		before := d.rows[d.list.GetCurrentItem()].key
		render(t, d, 100, 26)
		if d.rows[d.list.GetCurrentItem()].key != before {
			t.Fatal("resize changed selection")
		}
	}
}

func TestHealthyCriticalAndEmptyViews(t *testing.T) {
	for _, severity := range []health.Severity{health.Pass, health.Critical} {
		d := newDashboard(nil, true)
		r := health.Report{SchemaVersion: 1, Findings: []health.Finding{{ID: "cpu", Category: "CPU", Severity: severity, Summary: "CPU observation"}}}
		r.Finish()
		d.accept(r)
		text, _ := render(t, d, 80, 24)
		if !strings.Contains(text, string(severity)+" | thelio-health") {
			t.Fatal(text)
		}
		if severity == health.Pass && !strings.Contains(text, "No WARNING or CRITICAL findings") {
			t.Fatal(text)
		}
	}
	d := newDashboard(nil, true)
	d.accept(health.Report{SchemaVersion: 1, Overall: health.Unknown})
	text, _ := render(t, d, 80, 24)
	if !strings.Contains(text, "No findings in this view") {
		t.Fatal(text)
	}
}

func TestDetailLongTextAndEscaping(t *testing.T) {
	d := newDashboard(nil, false)
	r := sample()
	r.Findings[0].Evidence = "[red]not-a-style\x1b[2J " + strings.Repeat("very-long-service-name-", 20) + ".service " + strings.Repeat("measured evidence ", 100) + "END-OF-EVIDENCE"
	r.Findings[0].Next = "LAST-NEXT-ACTION"
	d.accept(r)
	d.inspect(0)
	text, _ := render(t, d, 40, 18)
	if !strings.Contains(text, "WARNING") {
		t.Fatal(text)
	}
	detail := d.detail.GetText(false)
	for _, want := range []string{"[red]not-a-style", "END-OF-EVIDENCE", "LAST-NEXT-ACTION", "systemctl"} {
		if !strings.Contains(detail, want) {
			t.Fatal("lost detail", want)
		}
	}
	if strings.ContainsRune(detail, '\x1b') {
		t.Fatal("terminal control escaped sanitization")
	}
	d.detail.ScrollToEnd()
	text, _ = render(t, d, 40, 18)
	if !strings.Contains(text, "LAST-NEXT-ACTION") {
		t.Fatal("cannot scroll to end", text)
	}
}

func TestSelectionAcrossRefreshAndNavigation(t *testing.T) {
	d := newDashboard(nil, true)
	r := sample()
	d.accept(r)
	d.inspect(0)
	r.Findings = append([]health.Finding{{ID: "new", Category: "OS", Severity: health.Critical, Summary: "New problem"}}, r.Findings...)
	r.Finish()
	d.accept(r)
	if f := d.selectedFinding(); f == nil || f.ID != "os.units.0" {
		t.Fatal("detail switched to new finding")
	}
	d.key(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	if d.rows[d.list.GetCurrentItem()].finding.ID != "os.units.0" {
		t.Fatal("selection moved on refresh")
	}
	d.category = "Storage"
	d.finding = ""
	d.rebuild()
	d.list.SetCurrentItem(1)
	d.inspect(1)
	if !strings.Contains(d.detail.GetText(false), "Historical counters") {
		t.Fatal("wrong detail")
	}
	d.key(tcell.NewEventKey(tcell.KeyRune, '?', 0))
	d.key(tcell.NewEventKey(tcell.KeyRune, 'q', 0))
	if d.help || d.finding == "" {
		t.Fatal("help lost location")
	}
	d.accept(health.Report{SchemaVersion: 1})
	if d.finding != "" || len(d.rows) != 0 {
		t.Fatal("removed finding retained")
	}
}

func TestRefreshAndCollectorFailure(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 2)
	release := make(chan struct{}, 2)
	d := newDashboard(func(ctx context.Context) health.Report {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		// Collectors express errors as UNKNOWN findings, not Go errors.
		r := health.Report{SchemaVersion: 1, Findings: []health.Finding{{ID: "gpu", Category: "GPU", Severity: health.Unknown, Summary: "Check unavailable", Evidence: "command timed out", Reason: "timeout"}}}
		r.Finish()
		return r
	}, true)
	d.accept(sample())
	s := tcell.NewSimulationScreen("UTF-8")
	d.app.SetScreen(s)
	finished := make(chan error, 1)
	go func() { _, err := d.run(context.Background()); finished <- err }()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("UI stalled")
		}
	}
	wait(entered)
	// While collecting, another refresh must not create a second worker.
	checked := make(chan struct{})
	go d.app.QueueUpdate(func() {
		d.refresh()
		d.inspect(0)
		d.key(tcell.NewEventKey(tcell.KeyRune, '?', 0))
		d.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0))
		if d.report.Overall != health.Warning || d.selectedFinding() == nil {
			t.Error("refresh discarded previous report or blocked navigation")
		}
		close(checked)
	})
	wait(checked)
	if calls.Load() != 1 {
		t.Fatal("concurrent collection")
	}
	release <- struct{}{}
	updated := make(chan struct{})
	// Wait for completion through event-loop updates, without racing widget reads.
	deadline := time.After(3 * time.Second)
	for {
		ready := make(chan bool, 1)
		go d.app.QueueUpdate(func() { ready <- !d.busy })
		select {
		case ok := <-ready:
			if ok {
				close(updated)
			}
		case <-deadline:
			t.Fatal("refresh never completed")
		}
		select {
		case <-updated:
			goto complete
		default:
			time.Sleep(time.Millisecond)
		}
	}
complete:
	checked = make(chan struct{})
	go d.app.QueueUpdate(func() {
		if d.report.Overall != health.Unknown || !strings.Contains(d.rows[0].title, "UNKNOWN") {
			t.Error("collector failure misrepresented")
		}
		d.refresh()
		close(checked)
	})
	wait(checked)
	wait(entered)
	// Quit during refresh must cancel and join collection rather than hang.
	d.app.QueueEvent(tcell.NewEventKey(tcell.KeyCtrlC, 0, 0))
	select {
	case err := <-finished:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("quit hung")
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}

func TestHelpPreservesListPositionAndRedaction(t *testing.T) {
	d := newDashboard(nil, true)
	r := sample()
	r.Redact()
	d.accept(r)
	d.list.SetCurrentItem(2)
	want := d.rows[2].key
	d.key(tcell.NewEventKey(tcell.KeyRune, '?', 0))
	d.key(tcell.NewEventKey(tcell.KeyRune, 'q', 0))
	if d.rows[d.list.GetCurrentItem()].key != want {
		t.Fatal("help lost selection")
	}
	d.inspect(0)
	if strings.Contains(d.detail.GetText(false), "abrt-oops.service") {
		t.Fatal("redacted UI leaked evidence")
	}
	if !strings.Contains(d.detail.GetText(false), "redacted") {
		t.Fatal("redaction not visible")
	}
}

func TestHelpRestoresDetailScroll(t *testing.T) {
	for _, closeKey := range []rune{'?', 'q'} {
		d := newDashboard(nil, true)
		r := sample()
		r.Findings[0].Evidence = strings.Repeat("long evidence ", 200)
		d.accept(r)
		d.inspect(0)
		render(t, d, 40, 18)
		d.detail.ScrollTo(12, 0)
		d.key(tcell.NewEventKey(tcell.KeyRune, '?', 0))
		render(t, d, 40, 18)
		d.detail.ScrollTo(3, 0)
		d.key(tcell.NewEventKey(tcell.KeyRune, closeKey, 0))
		render(t, d, 40, 18)
		if row, _ := d.detail.GetScrollOffset(); row != 12 {
			t.Fatalf("help returned to row %d", row)
		}
	}
}

func TestRefreshVisibleOnShortScreens(t *testing.T) {
	for _, size := range [][2]int{{24, 6}, {40, 8}, {60, 10}, {80, 8}, {120, 8}} {
		d := newDashboard(nil, true)
		d.accept(sample())
		d.busy = true
		text, _ := render(t, d, size[0], size[1])
		if !strings.Contains(text, "refreshing") || !strings.Contains(text, "WARNING") || !strings.Contains(text, "q") {
			t.Fatalf("%v: %s", size, text)
		}
	}
}

func TestCollectionLifecycle(t *testing.T) {
	for _, mode := range []string{"screen error", "panic", "q", "escape"} {
		t.Run(mode, func(t *testing.T) {
			entered := make(chan struct{})
			exited := make(chan struct{})
			d := newDashboard(func(ctx context.Context) health.Report {
				defer close(exited)
				close(entered)
				if mode == "panic" {
					panic("private device data")
				}
				<-ctx.Done()
				return sample()
			}, true)
			s := tcell.NewSimulationScreen("UTF-8")
			d.app.SetScreen(s)
			done := make(chan error, 1)
			go func() { _, err := d.run(context.Background()); done <- err }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("collector did not start")
			}
			switch mode {
			case "screen error":
				d.app.QueueEvent(tcell.NewEventError(fmt.Errorf("screen failed")))
			case "q":
				d.app.QueueEvent(tcell.NewEventKey(tcell.KeyRune, 'q', 0))
			case "escape":
				d.app.QueueEvent(tcell.NewEventKey(tcell.KeyEscape, 0, 0))
			}
			select {
			case err := <-done:
				if w, h := s.Size(); w != 0 || h != 0 {
					t.Error("terminal screen not finalized")
				}
				if mode == "panic" && (err == nil || err.Error() != "health collection panicked") {
					t.Fatalf("panic error: %v", err)
				}
				if mode == "screen error" && (err == nil || err.Error() != "screen failed") {
					t.Fatalf("screen error: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("terminal exit stranded collector")
			}
			select {
			case <-exited:
			default:
				t.Fatal("collector not joined")
			}
		})
	}
}

func TestManyFindingsAndUnicode(t *testing.T) {
	r := sample()
	for i := 0; i < 80; i++ {
		r.Findings = append(r.Findings, health.Finding{
			ID: fmt.Sprintf("unit.%d", i), Category: "OS", Severity: health.Warning,
			Summary: "Duplicate-looking summary", Evidence: strings.Repeat("長い-service-", 20) + "/var/log/a [b]/é",
			Next: strings.Repeat("Inspect the unit and its journal. ", 100) + "END-ACTION",
		}, health.Finding{ID: fmt.Sprintf("unknown.%d", i), Category: "GPU", Severity: health.Unknown})
	}
	r.Finish()
	d := newDashboard(nil, true)
	d.accept(r)
	if d.rows[81].category != "@unavailable" {
		t.Fatal("unavailable checks displaced actionable findings")
	}
	d.list.SetCurrentItem(70)
	key := d.rows[70].key
	d.inspect(70)
	d.detail.ScrollToEnd()
	text, _ := render(t, d, 24, 12)
	if !strings.Contains(text, "END-ACTION") {
		t.Fatal("long next action inaccessible", text)
	}
	d.key(tcell.NewEventKey(tcell.KeyEscape, 0, 0))
	d.accept(r)
	if d.rows[d.list.GetCurrentItem()].key != key {
		t.Fatal("duplicate summaries lost stable ID selection")
	}
	text, _ = render(t, d, 24, 12)
	if !strings.Contains(text, "WARNING") {
		t.Fatal(text)
	}
}

type panicScreen struct {
	tcell.SimulationScreen
	finalized bool
}

func (s *panicScreen) Show() { panic("render failure") }
func (s *panicScreen) Fini() { s.finalized = true; s.SimulationScreen.Fini() }

func TestRenderPanicRestoresScreenAndJoinsCollector(t *testing.T) {
	exited := make(chan struct{})
	d := newDashboard(func(ctx context.Context) health.Report {
		defer close(exited)
		<-ctx.Done()
		return sample()
	}, true)
	s := &panicScreen{SimulationScreen: tcell.NewSimulationScreen("UTF-8")}
	d.app.SetScreen(s)
	defer func() {
		if recover() == nil || !s.finalized {
			t.Error("render panic did not finalize terminal")
		}
		select {
		case <-exited:
		default:
			t.Error("render panic did not join collection")
		}
	}()
	d.run(context.Background())
}

func TestNavigationAndResizeDoNotCollect(t *testing.T) {
	var calls atomic.Int32
	d := newDashboard(func(context.Context) health.Report {
		calls.Add(1)
		return sample()
	}, true)
	d.accept(sample())
	for _, key := range []rune{'j', 'k', '?', '?'} {
		d.key(tcell.NewEventKey(tcell.KeyRune, key, 0))
	}
	d.inspect(0)
	for _, size := range [][2]int{{24, 12}, {40, 12}, {60, 15}, {80, 24}, {120, 30}} {
		render(t, d, size[0], size[1])
	}
	if calls.Load() != 0 {
		t.Fatal("navigation or resize ran diagnostics")
	}
}

func TestTinyTerminalHint(t *testing.T) {
	entered := make(chan struct{})
	d := newDashboard(func(ctx context.Context) health.Report {
		close(entered)
		<-ctx.Done()
		return sample()
	}, true)
	s := tcell.NewSimulationScreen("UTF-8")
	d.app.SetScreen(s)
	s.SetSize(15, 4)
	done := make(chan struct{})
	go func() { d.run(context.Background()); close(done) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("UI stalled")
	}
	d.app.QueueUpdate(func() {
		if text := screenText(s); !strings.Contains(text, "Too small") || !strings.Contains(text, "Resize; q") {
			t.Error("missing resize/exit hint", text)
		}
	})
	d.app.QueueEvent(tcell.NewEventKey(tcell.KeyCtrlC, 0, 0))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tiny terminal trapped focus")
	}
}
