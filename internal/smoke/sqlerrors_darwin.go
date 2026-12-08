//go:build darwin

package smoke

import (
	"math"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// sqlErrorsResult captures the window title split and how SQL errors are
// shown: the error bar and the gutter dots, with the estimate in the
// status bar unchanged in place.
type sqlErrorsResult struct {
	Title, Subtitle  string
	WantTitle        string
	WantSubtitle     string
	Cost             string // the estimate shown with the error bar ("" when hidden)
	CostBefore       string // and before it
	CostInBar        bool   // the estimate sits in the status bar
	CostMoved        bool   // the error bar moved or resized the estimate
	BarShown         bool
	BarTitle, Detail string
	GutterErrors     int
	JumpedLine       int  // 0-based cursor line after clicking the first link
	JumpFocused      bool // the editor has focus after the click
	LinkCursor       bool // the link is a pointing-hand link button
	ClearedBar       bool
	ClearedGutter    bool
	ClearedCost      string
	EditorGap        float64 // editor bottom over its area's bottom, error bar hidden
	DotShown         bool    // typing showed the edited dot
	DotCleared       bool    // the autosave cleared it
	DotErr           string  // the autosave's error
	Shot, Err        string
}

const (
	sqlErrorsBad  = "SELECT 1 AS ok;\nSELEC broken FROM nowhere;\n"
	sqlErrorsGood = "SELECT 1 AS ok;\n"
)

func sqlErrorsFlow(s *ui.Shell, dir string) sqlErrorsResult {
	var r sqlErrorsResult

	var costBefore appkit.Rect

	edited := func() bool { return objc.Send[bool](s.Window, "isDocumentEdited") }

	// Start from a clean document so window-edited-dot observes this flow's
	// own edit rather than any pending autosave left by an earlier flow.
	_ = s.Workspace.Flush()
	waitMain(loadTimeout, func() bool { return !edited() })

	onMain(func() {
		r.CostBefore, costBefore = showEstimate(s)
		r.Title = objc.GoString(objc.Msg(s.Window, "title"))
		r.Subtitle = objc.GoString(objc.Msg(s.Window, "subtitle"))

		if q, ok := s.Workspace.CurrentQuery(); ok {
			r.WantTitle, r.WantSubtitle = q.Name, q.Workbook
		}

		s.Editor.SetTextAt("", 0, 0)
		s.Editor.InsertText(sqlErrorsBad)
	})

	r.DotShown = waitMain(loadTimeout, edited)

	shown := waitMain(loadTimeout, func() bool { return s.SQLErrors.Visible() && s.Editor.GutterErrors() > 0 })
	if !shown {
		r.Err = "no error bar or gutter dot"
	}

	time.Sleep(settleDelay)
	onMain(func() {
		var cost appkit.Rect

		r.Cost, cost = showEstimate(s)
		bar := appkit.ViewFrameIn(s.Bar.View, objc.Nil)
		r.CostInBar = plainEstimate(r.CostBefore) && plainEstimate(r.Cost) &&
			cost.Size.Width > 0 && cost.Origin.X >= bar.Origin.X && cost.Origin.X+cost.Size.Width <= bar.Origin.X+bar.Size.Width &&
			cost.Origin.Y >= bar.Origin.Y && cost.Origin.Y+cost.Size.Height <= bar.Origin.Y+bar.Size.Height
		r.CostMoved = cost.Origin.Y != costBefore.Origin.Y || cost.Size.Height != costBefore.Size.Height
		r.BarShown = s.SQLErrors.Visible()
		r.BarTitle, _, _ = s.SQLErrors.Text()
		r.Detail = strings.Join(s.SQLErrors.LinkRows(), "\n")
		r.GutterErrors = s.Editor.GutterErrors()

		r.Shot = "sql-errors.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		// Clicking "Line 2, column 1" moves the cursor there and focuses
		// the editor (focus starts in the explorer to prove the move).
		s.Explorer.Outline.Focus()
		r.LinkCursor = appkit.IsLinkButton(s.SQLErrors.LinkButton(0))
		objc.Msg(s.SQLErrors.LinkButton(0), "performClick:", objc.Nil)
	})

	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().CursorLine == 1 })
	onMain(func() {
		r.JumpedLine, r.JumpFocused = s.Workspace.Tab().CursorLine, s.EditorFocused()
		s.Editor.SetTextAt("", 0, 0)
		s.Editor.InsertText(sqlErrorsGood)
	})

	r.ClearedBar = waitMain(loadTimeout, func() bool { return !s.SQLErrors.Visible() })
	r.ClearedGutter = waitMain(loadTimeout, func() bool { return s.Editor.GutterErrors() == 0 })
	onMain(func() {
		r.ClearedCost = s.CostText()

		// The editor fills its area: no strip under it any more.
		layoutWindow(s.Window)
		ed := s.Editor.Web.View
		area := objc.Msg(objc.Msg(ed, "superview"), "superview")
		r.EditorGap = appkit.ViewFrameIn(ed, objc.Nil).Origin.Y - appkit.ViewFrameIn(area, objc.Nil).Origin.Y
	})

	// The autosave (off the main thread) clears the edited dot.
	waitMain(loadTimeout, func() bool { return strings.TrimSpace(s.Workspace.Tab().SQL) == strings.TrimSpace(sqlErrorsGood) })

	if err := s.Workspace.Flush(); err != nil {
		r.DotErr = err.Error()
	}

	r.DotCleared = waitMain(loadTimeout, func() bool { return !edited() })

	return r
}

func sqlErrorsChecks(rep *Report, r sqlErrorsResult) {
	rep.check("window-title-query", r.WantTitle != "" && r.Title == r.WantTitle && r.Subtitle == r.WantSubtitle,
		"title %q subtitle %q (want the query %q over its workbook %q)", r.Title, r.Subtitle, r.WantTitle, r.WantSubtitle)
	rep.check("window-edited-dot", r.DotShown && r.DotCleared && r.DotErr == "",
		"dot shown on typing %v, cleared after the autosave %v %s", r.DotShown, r.DotCleared, r.DotErr)
	rep.check("sql-errors-shown", r.Err == "" && r.BarShown && r.BarTitle == "1 error in this query" &&
		strings.HasPrefix(r.Detail, "Line 2, column 1 Syntax error") && r.GutterErrors == 1 && !strings.HasPrefix(r.Shot, "✕"),
		"bar %v %q %q, gutter error lines %d, %s %s", r.BarShown, r.BarTitle, r.Detail, r.GutterErrors, r.Shot, r.Err)
	rep.check("cost-in-status-bar", r.CostInBar && !r.CostMoved && !strings.Contains(r.Cost, "error"),
		"estimate %q (before the error bar %q) in the status bar %v, moved by the error bar %v", r.Cost, r.CostBefore, r.CostInBar, r.CostMoved)
	rep.check("editor-fills-area", r.ClearedBar && math.Abs(r.EditorGap) <= 0.5,
		"editor bottom %.1f pt above its area's bottom (error bar hidden %v)", r.EditorGap, r.ClearedBar)
	rep.check("sql-errors-link", r.JumpedLine == 1 && r.JumpFocused && r.LinkCursor,
		"cursor line %d (want 1, 0-based), editor focused %v, pointing-hand link %v", r.JumpedLine, r.JumpFocused, r.LinkCursor)
	rep.check("sql-errors-cleared", r.ClearedBar && r.ClearedGutter && !strings.Contains(r.ClearedCost, "error"),
		"bar hidden %v, gutter cleared %v, estimate %q", r.ClearedBar, r.ClearedGutter, r.ClearedCost)
}

// sqlErrorsEstimate is the estimate the flow gives the open query when
// bqpls has given it none.
const sqlErrorsEstimate = "Est. 1.00 GiB ($0.01)"

// plainEstimate reports whether text is an estimate with no warning.
func plainEstimate(text string) bool { return text != "" && !strings.Contains(text, "⚠") }

// showEstimate makes sure the open document shows an estimate: without
// one from bqpls (the label hides), it gives one, with the document's
// URI as bqpls reports it and the last report's SQL errors, which drive
// the error bar. A hidden label can still have a jump baseline from an
// earlier report, so the estimate carries no byte count: it starts no
// cost jump warning, whose editor note would replace the error bar. It
// lays the window out and returns the label's text ("" while hidden) and
// frame. A later cost report may replace the estimate, so callers measure
// in the same turn. Main thread.
func showEstimate(s *ui.Shell) (string, appkit.Rect) {
	if !appkit.IsVisible(s.Cost) {
		c := s.LastCost()
		c.URI = (&url.URL{Scheme: "file", Path: s.Workspace.DocPath()}).String()
		c.TotalBytesProcessed = 0
		c.Statements = []app.CostStatement{{Label: sqlErrorsEstimate, Source: "dry_run"}}
		s.ApplyCost(c)
	}

	layoutWindow(s.Window)

	if !appkit.IsVisible(s.Cost) {
		return "", appkit.ViewFrameIn(s.Cost, objc.Nil)
	}

	return s.CostText(), appkit.ViewFrameIn(s.Cost, objc.Nil)
}
