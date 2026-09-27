// Package dashboard renders health reports without collecting or evaluating them.
package dashboard

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"thelio-health/internal/health"
)

type row struct {
	key, title, subtitle, category string
	finding                        *health.Finding
}

type snapshot struct {
	report health.Report
	err    error
}

type dashboard struct {
	app                                        *tview.Application
	root                                       *tview.Flex
	header, footer, detail                     *tview.TextView
	list                                       *tview.List
	report                                     health.Report
	rows                                       []row
	category, finding                          string
	help, busy, quitting, interrupted, noColor bool
	selection                                  map[string]string
	collect                                    func(context.Context) health.Report
	ctx                                        context.Context
	cancel                                     context.CancelFunc
	workers                                    sync.WaitGroup
	completed                                  *tcell.EventKey
	results                                    chan snapshot
	collectionErr                              error
	helpRow, helpColumn                        int
}

// Run owns the terminal until the user quits. Collection is serialized and
// canceled on exit. No collector or command is chosen by this package.
func Run(ctx context.Context, collect func(context.Context) health.Report, noColor bool) (health.Report, error) {
	d := newDashboard(collect, noColor)
	return d.run(ctx)
}

func (d *dashboard) run(ctx context.Context) (health.Report, error) {
	d.ctx, d.cancel = context.WithCancel(ctx)
	defer func() {
		d.cancel()
		d.workers.Wait()
	}()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			d.app.QueueEvent(tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModNone))
		case <-done:
		}
	}()
	// Starting on the first input-loop update avoids collecting if terminal setup fails.
	started := false
	d.app.SetBeforeDrawFunc(func(s tcell.Screen) bool {
		w, h := s.Size()
		if !started {
			started = true
			d.refresh()
		}
		if w < 20 || h < 6 {
			s.Clear()
			tview.Print(s, "Too small", 0, 0, w, tview.AlignLeft, tcell.ColorDefault)
			tview.Print(s, "Resize; q back/quit", 0, 1, w, tview.AlignLeft, tcell.ColorDefault)
			return true
		}
		d.layout(w, h)
		return false
	})
	err := d.app.Run()
	if err == nil {
		err = d.collectionErr
	}
	if d.interrupted {
		return d.report, context.Canceled
	}
	return d.report, err
}

func newDashboard(collect func(context.Context) health.Report, noColor bool) *dashboard {
	d := &dashboard{app: tview.NewApplication(), collect: collect, noColor: noColor, selection: map[string]string{}, results: make(chan snapshot, 1), completed: tcell.NewEventKey(tcell.KeyNUL, 0, 0)}
	text := func() *tview.TextView {
		v := tview.NewTextView().SetTextColor(tcell.ColorDefault).SetDynamicColors(false).SetWrap(true).SetWordWrap(true)
		v.SetBackgroundColor(tcell.ColorDefault)
		return v
	}
	d.header, d.footer, d.detail = text(), text(), text()
	d.list = tview.NewList().SetUseStyleTags(!noColor, false).SetWrapAround(false).
		SetMainTextStyle(tcell.StyleDefault).SetSecondaryTextStyle(tcell.StyleDefault).
		SetSelectedStyle(tcell.StyleDefault.Reverse(true)).SetHighlightFullLine(true)
	d.list.SetBackgroundColor(tcell.ColorDefault)
	d.list.SetSelectedFunc(func(i int, _, _ string, _ rune) { d.inspect(i) })
	d.root = tview.NewFlex().SetDirection(tview.FlexRow)
	d.root.SetBackgroundColor(tcell.ColorDefault)
	d.root.AddItem(d.header, 6, 0, false).AddItem(d.list, 0, 1, true).AddItem(d.footer, 2, 0, false)
	d.app.SetRoot(d.root, true).SetFocus(d.list).SetInputCapture(d.key)
	return d
}

// All model/widget mutations occur on tview's event loop. Only collection runs
// off that loop; a second refresh is ignored while a snapshot is in flight.
func (d *dashboard) refresh() {
	if d.busy || d.quitting {
		return
	}
	d.busy = true
	d.workers.Add(1)
	go func() {
		defer d.workers.Done()
		result := snapshot{}
		defer func() {
			if recover() != nil {
				// Do not expose panic values, which may contain collected private data.
				result.err = fmt.Errorf("health collection panicked")
			}
			d.results <- result
			// QueueEvent does not wait for the UI to acknowledge the result, unlike
			// QueueUpdateDraw. A stopped UI must not strand the collection worker.
			d.app.QueueEvent(d.completed)
		}()
		result.report = d.collect(d.ctx)
	}()
}

func (d *dashboard) accept(report health.Report) {
	d.remember()
	d.report = report
	if d.finding != "" && d.selectedFinding() == nil {
		d.finding = ""
	}
	d.rebuild()
}

func (d *dashboard) remember() {
	i := d.list.GetCurrentItem()
	if i >= 0 && i < len(d.rows) {
		d.selection[d.category] = d.rows[i].key
	}
}

func (d *dashboard) rebuild() {
	d.rows = reportRows(d.report, d.category)
	d.list.Clear()
	selected := 0
	for i, r := range d.rows {
		title := clean(r.title)
		if !d.noColor {
			title = tview.Escape(title)
			if r.finding != nil {
				switch r.finding.Severity {
				case health.Critical:
					title = "[red::b]" + title + "[-::-]"
				case health.Warning:
					title = "[yellow::b]" + title + "[-::-]"
				case health.Unknown:
					title = "[aqua]" + title + "[-]"
				}
			}
		}
		d.list.AddItem(title, clean(r.subtitle), 0, nil)
		if r.key == d.selection[d.category] {
			selected = i
		}
	}
	d.list.SetCurrentItem(selected)
	d.showBody()
}

func (d *dashboard) selectedFinding() *health.Finding {
	for i := range d.report.Findings {
		f := &d.report.Findings[i]
		if findingKey(*f) == d.finding {
			return f
		}
	}
	return nil
}

func (d *dashboard) showBody() {
	d.root.RemoveItem(d.list).RemoveItem(d.detail).RemoveItem(d.footer)
	var body tview.Primitive = d.list
	if d.help {
		d.detail.SetText(helpText)
		body = d.detail
	} else if f := d.selectedFinding(); f != nil {
		d.detail.SetText(findingText(*f, d.report))
		body = d.detail
	} else if len(d.rows) == 0 {
		d.detail.SetText("No findings in this view.\n\nNo health conclusion can be drawn from an empty view.\nPress q to go back or r to refresh.")
		body = d.detail
	}
	d.root.AddItem(body, 0, 1, true).AddItem(d.footer, 2, 0, false)
	d.app.SetFocus(body)
}

func (d *dashboard) inspect(i int) {
	if i < 0 || i >= len(d.rows) {
		return
	}
	d.remember()
	r := d.rows[i]
	if r.finding != nil {
		d.finding = findingKey(*r.finding)
	} else {
		d.category = r.category
	}
	d.detail.ScrollToBeginning()
	d.rebuild()
}

func (d *dashboard) key(e *tcell.EventKey) *tcell.EventKey {
	if e == d.completed {
		result := <-d.results
		d.busy = false
		if result.err != nil {
			d.collectionErr = result.err
			d.quit()
		} else if d.quitting {
			d.app.Stop()
		} else {
			d.accept(result.report)
		}
		return nil
	}
	d.remember()
	if e.Key() == tcell.KeyCtrlC {
		d.interrupted = true
		d.quit()
		return nil
	}
	switch {
	case e.Key() == tcell.KeyEscape || e.Rune() == 'q':
		switch {
		case d.help:
			d.help = false
			d.showBody()
			d.detail.ScrollTo(d.helpRow, d.helpColumn)
			return nil
		case d.finding != "":
			d.finding = ""
		case d.category != "":
			d.remember()
			d.category = ""
		default:
			d.quit()
			return nil
		}
		d.rebuild()
		return nil
	case e.Rune() == '?':
		if !d.help {
			d.helpRow, d.helpColumn = d.detail.GetScrollOffset()
		}
		d.help = !d.help
		d.showBody()
		if d.help {
			d.detail.ScrollToBeginning()
		} else {
			d.detail.ScrollTo(d.helpRow, d.helpColumn)
		}
		return nil
	case e.Rune() == 'r':
		d.refresh()
		return nil
	case e.Rune() == 'j':
		return tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone)
	case e.Rune() == 'k':
		return tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone)
	}
	return e
}

func (d *dashboard) quit() {
	d.quitting = true
	d.cancel()
	if !d.busy {
		d.app.Stop()
	}
}

func (d *dashboard) layout(width, height int) {
	title := "thelio-health | collecting"
	counts := countFindings(d.report.Findings)
	if d.report.SchemaVersion != 0 {
		title = string(d.report.Overall) + " | thelio-health"
	}
	if d.busy {
		title = string(d.report.Overall) + " | refreshing..."
		if d.report.SchemaVersion == 0 {
			title = "Collecting checks..."
		}
	}
	if d.quitting {
		title = "Canceling collection..."
	}
	lines := []string{title}
	if d.report.SchemaVersion != 0 {
		if width < 40 {
			lines = append(lines, fmt.Sprintf("%d critical", counts[health.Critical]), fmt.Sprintf("%d warning", counts[health.Warning]), fmt.Sprintf("%d unavailable", counts[health.Unknown]))
		} else {
			lines = append(lines, fmt.Sprintf("%d critical / %d warning / %d unavailable", counts[health.Critical], counts[health.Warning], counts[health.Unknown]))
		}
		lines = append(lines, "Coverage: "+d.report.Coverage)
		if width >= 70 && height >= 20 {
			for _, f := range d.report.Findings {
				if f.ID == "hardware.platform" {
					lines = append(lines, clean(f.Evidence))
					break
				}
			}
			lines = append(lines, fmt.Sprintf("%s snapshot %s | %d findings", clean(d.report.Mode), d.report.GeneratedAt.Local().Format("15:04:05"), len(d.report.Findings)))
		}
	}
	status := fmt.Sprintf("Overview | %d/%d | Enter inspect", min(d.list.GetCurrentItem()+1, len(d.rows)), len(d.rows))
	if width < 40 {
		status = "Enter inspect | ? help"
	}
	if d.category != "" {
		status = "Category: " + categoryName(d.category)
	}
	if d.finding != "" {
		status = "Finding details | up/down scroll"
	}
	if d.help {
		status = "Help | up/down scroll"
	}
	if counts[health.Warning]+counts[health.Critical] == 0 && d.category == "" && !d.help && d.finding == "" && d.report.SchemaVersion != 0 {
		status = "No WARNING or CRITICAL findings"
	}
	if d.busy {
		status = "Previous snapshot shown; checks running"
		if d.report.SchemaVersion == 0 {
			status = "Sequential checks; Ctrl-C cancels"
		}
	}
	if d.quitting {
		status = "Canceling collection..."
	}
	lines = append(lines, status)
	// Bound the header so even short terminals retain space for the first problem.
	maxHeader := max(1, height/2)
	wrapped := []string{}
	for _, line := range lines {
		wrapped = append(wrapped, tview.WordWrap(tview.Escape(clean(line)), max(1, width))...)
	}
	if len(wrapped) > maxHeader {
		wrapped = wrapped[:maxHeader]
	}
	// Escape is only needed by WordWrap's tag parser; the TextView treats data literally.
	for i := range wrapped {
		wrapped[i] = tview.Unescape(wrapped[i])
	}
	d.header.SetText(strings.Join(wrapped, "\n"))
	d.root.ResizeItem(d.header, len(wrapped), 0)
	footer := "up/down j/k move | Enter inspect | q/Esc back/quit | r refresh | ? help"
	if width < 70 {
		footer = "j/k move  Enter inspect\nq back/quit  r refresh  ? help"
	}
	footerHeight := 2
	if width < 28 {
		footer = "q quit/back  ? help"
		footerHeight = 1
	}
	d.footer.SetText(footer)
	d.root.ResizeItem(d.footer, min(footerHeight, max(1, height/4)), 0)
}

func findingKey(f health.Finding) string { return f.Category + "/" + f.ID }

func countFindings(findings []health.Finding) map[health.Severity]int {
	counts := map[health.Severity]int{}
	for _, f := range findings {
		counts[f.Severity]++
	}
	return counts
}

func countText(findings []health.Finding) string {
	c := countFindings(findings)
	parts := []string{}
	for _, s := range []health.Severity{health.Critical, health.Warning, health.Unknown, health.Pass, health.Info} {
		if c[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c[s], s))
		}
	}
	return strings.Join(parts, " / ")
}

// Ordering is presentation only. Never derive a new severity for a category.
func reportRows(report health.Report, category string) []row {
	findings := append([]health.Finding(nil), report.Findings...)
	order := map[health.Severity]int{health.Critical: 0, health.Warning: 1, health.Unknown: 2, health.Info: 3, health.Pass: 4}
	sort.SliceStable(findings, func(i, j int) bool { return order[findings[i].Severity] < order[findings[j].Severity] })
	rows := []row{}
	categories := map[string][]health.Finding{}
	for i := range findings {
		f := &findings[i]
		categories[f.Category] = append(categories[f.Category], *f)
		include := f.Severity == health.Critical || f.Severity == health.Warning
		if category == "@unavailable" {
			include = f.Severity == health.Unknown
		} else if category != "" {
			include = f.Category == category
		}
		if include {
			rows = append(rows, row{key: findingKey(*f), title: string(f.Severity) + "  " + f.Summary, subtitle: f.Evidence, finding: f})
		}
	}
	if category != "" {
		return rows
	}
	if n := countFindings(findings)[health.Unknown]; n > 0 {
		rows = append(rows, row{key: "@unavailable", title: fmt.Sprintf("UNKNOWN  %d unavailable checks", n), subtitle: "Incomplete evidence, not an unhealthy component; Enter to inspect", category: "@unavailable"})
	}
	names := make([]string, 0, len(categories))
	for name := range categories {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rows = append(rows, row{key: "category/" + name, title: categoryName(name), subtitle: countText(categories[name]), category: name})
	}
	return rows
}

func categoryName(name string) string {
	switch name {
	case "OS":
		return "System / Services / Kernel / Journal"
	case "Hardware":
		return "Firmware / Hardware"
	case "@unavailable":
		return "Unavailable checks (UNKNOWN)"
	default:
		return clean(name)
	}
}

func findingText(f health.Finding, r health.Report) string {
	parts := []string{string(f.Severity) + " | " + f.Summary, "Category: " + categoryName(f.Category) + "\nCheck: " + f.ID}
	if f.Severity == health.Unknown {
		parts = append(parts, "Coverage: unavailable or partial evidence; this is not a failure verdict.")
	}
	parts = append(parts, "Report coverage: "+r.Coverage, "Observed evidence\n"+f.Evidence, "Source\n"+f.Source)
	if f.Reason != "" {
		parts = append(parts, "Availability reason\n"+f.Reason)
	}
	if f.Why != "" {
		parts = append(parts, "Why it matters\n"+f.Why)
	}
	if f.Next != "" {
		parts = append(parts, "Next action\n"+f.Next)
	}
	return strings.Join(mapClean(parts), "\n\n")
}

func mapClean(parts []string) []string {
	for i, part := range parts {
		lines := strings.Split(part, "\n")
		for j := range lines {
			lines[j] = clean(lines[j])
		}
		parts[i] = strings.Join(lines, "\n")
	}
	return parts
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, s)
}

const helpText = `THELIO HEALTH

up/down or j/k  Move through findings, categories or detail text
Enter           Inspect the selected finding or category
Esc or q        Back; quit from the overview
Ctrl-C          Cancel collection and quit from anywhere
r               Collect a fresh snapshot (one at a time)
?               Toggle this help

WARNING and CRITICAL findings lead the overview. UNKNOWN means unavailable or incomplete evidence, not an unhealthy component. Categories show counts using the engine's original labels; no health score is calculated.

Enter a finding for evidence, source, reasoning and next action. Historical context is preserved from the engine. A successful observation or old test is not a guarantee of future health.

Refresh reruns the selected mode sequentially, with the same per-command timeout. The previous snapshot stays available while collecting. There is no automatic polling or trend database.

Privileged storage stays separate. The dashboard never runs sudo or elevates access. After reviewing the binary, run the existing command separately:
sudo ./bin/thelio-health storage --privileged

Coverage means usable evidence for the selected implemented checks, not every possible failure mode. Quick/full selection and redaction persist across refreshes.

For linear output or screen readers, use:
thelio-health check --no-color
JSON is always noninteractive: thelio-health --json
`
