//go:build darwin

package smoke

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// sqlErrorsResult captures the window title split and how SQL errors are
// shown: the error bar and the gutter dots, with the estimate under the
// editor unchanged in place.
type sqlErrorsResult struct {
	Title, Subtitle  string
	WantTitle        string
	WantSubtitle     string
	Cost             string
	CostBelow        bool // the estimate sits under the editor and the error bar
	CostMoved        bool // the error bar moved or resized the estimate
	BarShown         bool
	BarTitle, Detail string
	GutterErrors     int
	JumpedLine       int  // 0-based cursor line after clicking the first link
	JumpFocused      bool // the editor has focus after the click
	LinkCursor       bool // the link is a pointing-hand link button
	ClearedBar       bool
	ClearedGutter    bool
	ClearedCost      string
	Shot, Err        string
}

const (
	sqlErrorsBad  = "SELECT 1 AS ok;\nSELEC broken FROM nowhere;\n"
	sqlErrorsGood = "SELECT 1 AS ok;\n"
)

func sqlErrorsFlow(s *ui.Shell, dir string) sqlErrorsResult {
	var r sqlErrorsResult

	var costBefore appkit.Rect

	onMain(func() {
		costBefore = appkit.ViewFrameIn(s.Cost, objc.Nil)
		r.Title = objc.GoString(objc.Msg(s.Window, "title"))
		r.Subtitle = objc.GoString(objc.Msg(s.Window, "subtitle"))

		if q, ok := s.Workspace.CurrentQuery(); ok {
			r.WantTitle, r.WantSubtitle = q.Workbook, q.Name
		}

		s.Editor.SetText(sqlErrorsBad)
	})

	shown := waitMain(loadTimeout, func() bool { return s.SQLErrors.Visible() && s.Editor.GutterErrors() > 0 })
	if !shown {
		r.Err = "no error bar or gutter dot"
	}

	time.Sleep(settleDelay)
	onMain(func() {
		r.Cost = s.CostText()
		cost := appkit.ViewFrameIn(s.Cost, objc.Nil)
		editor := appkit.ViewFrameIn(s.Editor.Web.View, objc.Nil)
		bar := appkit.ViewFrameIn(s.SQLErrors.View, objc.Nil)
		// Window coordinates grow upward.
		r.CostBelow = cost.Origin.Y+cost.Size.Height <= bar.Origin.Y && bar.Origin.Y+bar.Size.Height <= editor.Origin.Y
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
		s.Editor.SetText(sqlErrorsGood)
	})

	r.ClearedBar = waitMain(loadTimeout, func() bool { return !s.SQLErrors.Visible() })
	r.ClearedGutter = waitMain(loadTimeout, func() bool { return s.Editor.GutterErrors() == 0 })
	onMain(func() { r.ClearedCost = s.CostText() })

	return r
}

func sqlErrorsChecks(rep *Report, r sqlErrorsResult) {
	rep.check("window-title-workbook", r.WantTitle != "" && r.Title == r.WantTitle && strings.HasPrefix(r.Subtitle, r.WantSubtitle),
		"title %q subtitle %q (want %q / %q)", r.Title, r.Subtitle, r.WantTitle, r.WantSubtitle)
	rep.check("sql-errors-shown", r.Err == "" && r.BarShown && r.BarTitle == "1 error in this query" &&
		strings.HasPrefix(r.Detail, "Line 2, column 1 Syntax error") && r.GutterErrors == 1 && !strings.HasPrefix(r.Shot, "✕"),
		"bar %v %q %q, gutter error lines %d, %s %s", r.BarShown, r.BarTitle, r.Detail, r.GutterErrors, r.Shot, r.Err)
	rep.check("cost-under-editor", r.CostBelow && !r.CostMoved && !strings.Contains(r.Cost, "error"),
		"estimate %q under editor and error bar %v, moved by the error bar %v", r.Cost, r.CostBelow, r.CostMoved)
	rep.check("sql-errors-link", r.JumpedLine == 1 && r.JumpFocused && r.LinkCursor,
		"cursor line %d (want 1, 0-based), editor focused %v, pointing-hand link %v", r.JumpedLine, r.JumpFocused, r.LinkCursor)
	rep.check("sql-errors-cleared", r.ClearedBar && r.ClearedGutter && !strings.Contains(r.ClearedCost, "error"),
		"bar hidden %v, gutter cleared %v, estimate %q", r.ClearedBar, r.ClearedGutter, r.ClearedCost)
}
