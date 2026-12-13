//go:build darwin

package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
)

const (
	diagsInset            = 8.0
	diagsSearchW          = 220.0
	diagsSearchMinW       = 52.0
	diagsCountMinW        = 48.0
	diagsSearchPrefPrio   = float32(200)
	diagsEmptyNote        = "No problems in this query."
	diagsNoMatchNote      = "No problems match."
	diagsCopyAllTip       = "Copy All Diagnostics"
	maxDiagRememberedURIs = 32
)

var diagsFit = appkit.FitLimits{Max: 640}

// DiagnosticsPane lists the open query's bqpls errors, lint warnings/hints,
// dry-run errors, and placed run errors in the Diags bottom tab.
type DiagnosticsPane struct {
	View  objc.ID
	Table *appkit.Table

	s       *Shell
	count   objc.ID
	fixBtn  objc.ID
	copyBtn objc.ID
	search  objc.ID
	body    objc.ID
	note    objc.ID

	data   app.Diagnostics
	filter string
	shown  []app.DiagnosticRow
}

func newDiagnosticsPane(s *Shell) *DiagnosticsPane {
	p := &DiagnosticsPane{s: s}

	p.Table = appkit.NewTable(diagsSource{p}, appkit.TableOptions{
		Menu:          p.menu,
		OnDoubleClick: p.goToRow,
		OnSelect: func(rows []int) {
			if len(rows) == 1 {
				p.revealRow(rows[0])
			}
		},
		OnReclick: p.revealRow,
		Copy:      p.copyRows,
		AutoFit:   true,
		Fit:       diagsFit,
	})
	p.Table.SetColumns([]appkit.TableColumn{
		{ID: "severity", Title: "", Width: 26, MinWidth: 24, Fixed: true},
		{ID: "pos", Title: "Line", Width: 72, MinWidth: 48, Align: appkit.AlignRight},
		{ID: "code", Title: "Code", Width: 96, MinWidth: 56},
		{ID: "message", Title: "Message", Width: 520, MinWidth: 160},
	})
	appkit.SetIdentifier(p.Table.View, "diagnostics-table")

	p.count = appkit.SecondaryLabel(p.data.HeaderSummary("", 0))
	objc.Msg(p.count, "setLineBreakMode:", lineBreakTruncatingTail)
	appkit.SetCompressionResistance(p.count, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	p.fixBtn = newStatusButton("Fix All", "Fix All Lint Problems", "Fix All Lint Problems", p.fixAll)
	objc.Msg(p.fixBtn, "setImage:", appkit.SymbolImage("wand.and.stars", "Fix All"))
	objc.Msg(p.fixBtn, "setImagePosition:", statusButtonImageLeading)
	appkit.SetCompressionResistance(p.fixBtn, appkit.OrientHorizontal, appkit.PriorityRequired)

	p.copyBtn = appkit.IconButton(copyIcon, diagsCopyAllTip, p.CopyAll)
	appkit.SetCompressionResistance(p.copyBtn, appkit.OrientHorizontal, appkit.PriorityRequired)

	p.search = appkit.NewSearchField("Filter problems", p.SetFilter)

	p.body = appkit.NewView()
	appkit.AddFilling(p.body, p.Table.Scroll, 0)
	p.note = appkit.SecondaryLabel(diagsEmptyNote)
	appkit.AddCenteredWrapping(p.body, p.note, 16)

	p.View = appkit.NewView()
	for _, v := range []objc.ID{p.count, p.fixBtn, p.copyBtn, p.search, p.body} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	searchPrefW := appkit.EqualConst(appkit.Anchor(p.search, "widthAnchor"), diagsSearchW)
	objc.Msg(searchPrefW, "setPriority:", diagsSearchPrefPrio)

	top, lead, trail := appkit.Anchor(p.View, "topAnchor"), appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(p.search, "topAnchor"), top, diagsInset/2),
		appkit.Equal(appkit.Anchor(p.search, "trailingAnchor"), trail, -diagsInset),
		appkit.GreaterOrEqualConst(appkit.Anchor(p.search, "widthAnchor"), diagsSearchMinW),
		appkit.LessOrEqualConst(appkit.Anchor(p.search, "widthAnchor"), diagsSearchW),
		searchPrefW,
		appkit.Equal(appkit.Anchor(p.copyBtn, "centerYAnchor"), appkit.Anchor(p.search, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.copyBtn, "trailingAnchor"), appkit.Anchor(p.search, "leadingAnchor"), -diagsInset),
		appkit.Equal(appkit.Anchor(p.fixBtn, "centerYAnchor"), appkit.Anchor(p.search, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.fixBtn, "trailingAnchor"), appkit.Anchor(p.copyBtn, "leadingAnchor"), -diagsInset),
		appkit.Equal(appkit.Anchor(p.count, "centerYAnchor"), appkit.Anchor(p.search, "centerYAnchor"), 0),
		appkit.Equal(appkit.Anchor(p.count, "leadingAnchor"), lead, diagsInset),
		appkit.GreaterOrEqualConst(appkit.Anchor(p.count, "widthAnchor"), diagsCountMinW),
		appkit.LessOrEqual(appkit.Anchor(p.count, "trailingAnchor"), appkit.Anchor(p.fixBtn, "leadingAnchor"), -diagsInset),
		appkit.Equal(appkit.Anchor(p.body, "topAnchor"), appkit.Anchor(p.search, "bottomAnchor"), diagsInset/2),
		appkit.Equal(appkit.Anchor(p.body, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.body, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.body, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	p.syncControls()

	return p
}

// SetDiagnostics replaces the pane's diagnostics snapshot and refreshes the table.
func (p *DiagnosticsPane) SetDiagnostics(d app.Diagnostics) {
	p.data = d
	p.applyFilter()
}

// SetFilter narrows the displayed rows to those matching q.
func (p *DiagnosticsPane) SetFilter(q string) {
	if q == p.filter {
		return
	}

	p.filter = q
	p.applyFilter()
}

func (p *DiagnosticsPane) applyFilter() {
	p.shown = p.data.Filter(p.filter)
	p.Table.Reload()

	appkit.SetString(p.count, p.data.HeaderSummary(p.filter, len(p.shown)))
	appkit.SetHidden(p.note, len(p.shown) > 0)

	note := diagsEmptyNote
	if p.data.Total > 0 && strings.TrimSpace(p.filter) != "" {
		note = diagsNoMatchNote
	}

	appkit.SetString(p.note, note)
	p.syncControls()
}

func (p *DiagnosticsPane) syncControls() {
	fixable := p.s != nil && p.s.fixAllEnabled()
	objc.Msg(p.fixBtn, "setEnabled:", fixable)
	objc.Msg(p.copyBtn, "setEnabled:", len(p.shown) > 0)
}

func (p *DiagnosticsPane) fixAll() {
	if p.s != nil && p.s.Editor != nil && p.s.fixAllEnabled() {
		p.s.Editor.FixAll()
	}
}

// TabLabel returns the Diags bottom-tab segment label ("Diags" or "Diags (N)").
func (p *DiagnosticsPane) TabLabel() string {
	if p == nil {
		return bottomTabLabels[TabDiags]
	}

	return p.data.TabLabel()
}

// Rows returns the currently listed diagnostic rows (tests and smoke checks).
func (p *DiagnosticsPane) Rows() []app.DiagnosticRow { return p.shown }

// Total returns the total diagnostic count before filtering or truncation (tests/smoke).
func (p *DiagnosticsPane) Total() int { return p.data.Total }

// SummaryText returns the header summary label text (tests and smoke checks).
func (p *DiagnosticsPane) SummaryText() string { return appkit.StringValue(p.count) }

// NoteView returns the empty-state centered note view (layout checks).
func (p *DiagnosticsPane) NoteView() objc.ID { return p.note }

// HeaderViews returns the header controls in leading-to-trailing order (layout checks).
func (p *DiagnosticsPane) HeaderViews() (count, fixBtn, copyBtn, search objc.ID) {
	return p.count, p.fixBtn, p.copyBtn, p.search
}

func (p *DiagnosticsPane) row(i int) (app.DiagnosticRow, bool) {
	if i < 0 || i >= len(p.shown) {
		return app.DiagnosticRow{}, false
	}

	return p.shown[i], true
}

func (p *DiagnosticsPane) revealRow(i int) {
	r, ok := p.row(i)
	if !ok || r.Line <= 0 || p.s == nil || p.s.Editor == nil {
		return
	}

	p.s.Editor.Reveal(r.Line, max(r.Column, 1))
}

func (p *DiagnosticsPane) goToRow(i int) {
	r, ok := p.row(i)
	if !ok || r.Line <= 0 || p.s == nil || p.s.Editor == nil {
		return
	}

	p.s.Editor.GoTo(r.Line, max(r.Column, 1))
}

// GoToRow moves the editor cursor and focus to row i (tests and smoke checks).
func (p *DiagnosticsPane) GoToRow(i int) { p.goToRow(i) }

// goToDiagnostic is goToRow for the diagnostic a context menu opened on:
// the list may change before its item is chosen, so it acts only while
// the diagnostic is still listed.
func (p *DiagnosticsPane) goToDiagnostic(r app.DiagnosticRow) {
	if i := slices.Index(p.shown, r); i >= 0 {
		p.goToRow(i)
	}
}

func (p *DiagnosticsPane) copyRows(indices []int) string {
	rows := make([]app.DiagnosticRow, 0, len(indices))
	for _, idx := range indices {
		if r, ok := p.row(idx); ok {
			rows = append(rows, r)
		}
	}

	text, needed, ok := app.FormatDiagnosticsCopy(rows)
	if !ok {
		if p.s != nil {
			p.s.notify(app.ValueTooLarge(needed))
		}

		return ""
	}

	return text
}

// CopyAll copies all currently shown diagnostics to the pasteboard.
func (p *DiagnosticsPane) CopyAll() {
	if len(p.shown) == 0 {
		return
	}

	text, needed, ok := app.FormatDiagnosticsCopy(p.shown)
	if !ok {
		if p.s != nil {
			p.s.notify(app.ValueTooLarge(needed))
		}

		return
	}

	appkit.CopyToPasteboard(text)
}

func (p *DiagnosticsPane) menu(i int, _ string) []appkit.MenuItem {
	r, ok := p.row(i)
	if !ok {
		if len(p.shown) == 0 {
			return nil
		}

		return []appkit.MenuItem{
			{Title: diagsCopyAllTip, Symbol: "doc.on.clipboard", Run: p.CopyAll},
		}
	}

	var items []appkit.MenuItem
	if r.Line > 0 {
		title := fmt.Sprintf("Go to Line %d, Column %d", r.Line, max(r.Column, 1))
		items = append(items, appkit.MenuItem{
			Title:  title,
			Symbol: "arrow.right.to.line",
			Run:    func() { p.goToDiagnostic(r) },
		})
	}

	if p.s != nil && p.s.fixAllEnabled() {
		items = append(items, appkit.MenuItem{
			Title:  "Fix All Lint Problems",
			Symbol: "wand.and.stars",
			Run:    p.fixAll,
		})
	}

	if len(items) > 0 {
		items = append(items, appkit.MenuItem{})
	}

	items = append(items,
		appkit.MenuItem{
			Title:  "Copy Message",
			Symbol: "doc.on.doc",
			Run: func() {
				if len(r.Message) > app.MaxCopyBytes {
					if p.s != nil {
						p.s.notify(app.ValueTooLarge(len(r.Message)))
					}

					return
				}

				appkit.CopyToPasteboard(r.Message)
			},
		},
		appkit.MenuItem{
			Title:  "Copy Diagnostic",
			Symbol: "doc.on.doc",
			Run: func() {
				if text := p.copyRows([]int{i}); text != "" {
					appkit.CopyToPasteboard(text)
				}
			},
		},
		appkit.MenuItem{
			Title:  diagsCopyAllTip,
			Symbol: "doc.on.clipboard",
			Run:    p.CopyAll,
		},
	)

	return items
}

// Menu returns row i's context menu (tests and smoke checks).
func (p *DiagnosticsPane) Menu(i int) []appkit.MenuItem { return p.menu(i, "") }

type diagsSource struct{ p *DiagnosticsPane }

func (s diagsSource) NumberOfRows() int { return len(s.p.shown) }

func (s diagsSource) RowSeparator(int) bool { return true }

func (s diagsSource) CellText(i int, column string) appkit.CellText {
	return s.FitText(i, column)
}

func (s diagsSource) FitText(i int, column string) appkit.CellText {
	r, ok := s.p.row(i)
	if !ok {
		return appkit.CellText{}
	}

	switch column {
	case "severity":
		return diagSeverityCell(r.Severity)
	case "pos":
		return appkit.CellText{Text: r.Where(), Mono: true, Secondary: true, Right: true}
	case "code":
		return appkit.CellText{Text: r.CodeLabel(), Mono: true, Secondary: true}
	case "message":
		return appkit.CellText{Text: r.Summary, ToolTip: r.Message}
	}

	return appkit.CellText{}
}

func diagSeverityCell(sev app.DiagSeverity) appkit.CellText {
	switch sev {
	case app.DiagError:
		return appkit.CellText{
			Symbol:  "xmark.octagon.fill",
			Color:   appkit.SystemColor("systemRedColor"),
			ToolTip: sev.Label(),
		}
	case app.DiagWarning:
		return appkit.CellText{
			Symbol:  "exclamationmark.triangle.fill",
			Color:   appkit.SystemColor("systemOrangeColor"),
			ToolTip: sev.Label(),
		}
	case app.DiagInfo, app.DiagHint:
		return appkit.CellText{
			Symbol:    "info.circle",
			Secondary: true,
			ToolTip:   sev.Label(),
		}
	default:
		return appkit.CellText{
			Symbol:  "xmark.octagon.fill",
			Color:   appkit.SystemColor("systemRedColor"),
			ToolTip: "Error",
		}
	}
}

// --- Shell wiring -----------------------------------------------------------

// currentEditorRunError returns the open document's active failed run error, if any.
func (s *Shell) currentEditorRunError() *app.RunError {
	if m := s.editorRun; m != nil && m.finished && !m.cleared && m.doc == s.Workspace.DocKey() {
		return m.err
	}

	return nil
}

// uriMatchesOpenDoc reports whether uri identifies the document currently open
// in the editor.
func (s *Shell) uriMatchesOpenDoc(uri string) bool {
	if uri == "" {
		return false
	}

	if s.docPath != "" {
		return editor.SamePath(uri, s.docPath)
	}

	if s.Editor != nil {
		if active := s.Editor.ActiveURI(); active != "" {
			return strings.EqualFold(uri, active)
		}
	}

	if s.lastScratchURI != "" {
		return strings.EqualFold(uri, s.lastScratchURI)
	}

	if s.hadDocPath {
		return false
	}

	_, ok := editor.URIPath(uri)

	return ok
}

// openDocDiagnostics resolves the cached LSP diagnostics for the open document.
func (s *Shell) openDocDiagnostics() editor.DiagnosticList {
	if s.hasTestDiags {
		return s.testDiags
	}

	if s.Editor == nil || s.Editor.Bridge == nil {
		return editor.DiagnosticList{}
	}

	if s.docPath != "" {
		if active := s.Editor.ActiveURI(); active != "" && editor.SamePath(active, s.docPath) {
			return s.Editor.Bridge.Diagnostics(active)
		}

		for _, u := range slices.Backward(s.docDiagURIs) {
			if editor.SamePath(u, s.docPath) {
				return s.Editor.Bridge.Diagnostics(u)
			}
		}

		return editor.DiagnosticList{}
	}

	if active := s.Editor.ActiveURI(); active != "" {
		return s.Editor.Bridge.Diagnostics(active)
	}

	if s.lastScratchURI != "" {
		return s.Editor.Bridge.Diagnostics(s.lastScratchURI)
	}

	return editor.DiagnosticList{}
}

func (s *Shell) noteDiagnosticURI(uri string) {
	if uri == "" {
		return
	}

	if s.docPath == "" && s.uriMatchesOpenDoc(uri) {
		s.lastScratchURI = uri
	}

	if _, ok := editor.URIPath(uri); !ok {
		return
	}

	s.docDiagURIs = slices.DeleteFunc(s.docDiagURIs, func(u string) bool { return strings.EqualFold(u, uri) })
	s.docDiagURIs = append(s.docDiagURIs, uri)

	if len(s.docDiagURIs) > maxDiagRememberedURIs {
		s.docDiagURIs = slices.Delete(s.docDiagURIs, 0, len(s.docDiagURIs)-maxDiagRememberedURIs)
	}
}

func (s *Shell) costMatchesOpenDoc() bool {
	if s.lastCost.URI == "" {
		// Synthetic ApplyCost calls in tests may omit URI when targeting the open query.
		return len(s.lastCost.Errors) > 0 || s.lastCost.ErrorCount > 0
	}

	return s.uriMatchesOpenDoc(s.lastCost.URI)
}

// refreshDiagnostics recomputes the DiagnosticsPane rows and updates the Diags
// bottom-tab badge when its label changes. Main thread only.
func (s *Shell) refreshDiagnostics() {
	if s.Diags == nil {
		return
	}

	merged := app.BuildDiagnostics(
		s.openDocDiagnostics(),
		s.lastCost,
		s.costMatchesOpenDoc(),
		s.currentEditorRunError(),
	)
	s.Diags.SetDiagnostics(merged)
	s.syncDiagsTabLabel()
}

// bottomLabels returns the current bottom-tab segment labels in segment order,
// including the live Diags count badge when non-zero.
func (s *Shell) bottomLabels() []string {
	out := labelsOf(s.tabOrder, bottomTabLabels)
	if seg := segOf(s.tabOrder, TabDiags); seg >= 0 && s.Diags != nil {
		out[seg] = s.Diags.TabLabel()
	}

	return out
}

func (s *Shell) syncDiagsTabLabel() {
	if s.tabs == nil || s.tabs.View == objc.Nil || s.Diags == nil {
		return
	}

	seg := segOf(s.tabOrder, TabDiags)
	if seg < 0 || seg >= s.tabs.SegmentCount() {
		return
	}

	want := s.Diags.TabLabel()
	if s.tabs.SegmentLabel(seg) == want {
		return
	}

	s.fitBottomTabs(true)
	if s.SelectedTab() == TabDiags {
		s.scrollTabToVisible(seg)
	}
}

// ApplyDiagnostics injects a synthetic LSP DiagnosticList for the open query
// (unit tests and smoke checks; passing an empty URI clears the override).
func (s *Shell) ApplyDiagnostics(list editor.DiagnosticList) {
	s.hasTestDiags = list.URI != "" || len(list.Diagnostics) > 0 || list.Total > 0
	s.testDiags = list
	s.refreshDiagnostics()
}
