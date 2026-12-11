//go:build darwin

package smoke

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// pagingResult captures on-demand fetching, auto-fit, Add Project and the
// inspector's editor actions.
type pagingResult struct {
	FirstRows, AfterScroll int64
	FirstMore              bool
	Status                 string
	ColWidth, HeaderWidth  float64
	Added                  bool
	ClickEdited            bool   // double-clicking a table changed the buffer
	ActionsShown           bool   // the inspector shows the copy button and actions
	ActionsRow             string // where the actions sit ("" when on the title row)
	Tips                   []string
	Hover                  string // how the icons fail to glow on hover ("" when they do)
	CopyText, WantCopy     string // what the copy button copies, and the table ID
	Inserted, Queried      bool   // Insert Reference / Query edited the buffer
	Focused                bool   // the editor has focus after Insert Reference
	ActErr                 string
	Err                    string
}

func pagingFlow(s *ui.Shell) pagingResult {
	var r pagingResult

	// 30,000 rows page over REST: only the first window loads.
	run := waitRun(s, func() { s.SelectTab(ui.TabResults); s.RunSQL("SELECT order_id, customer FROM orders LIMIT 30000") })
	if run == nil {
		r.Err = "no run"

		return r
	}

	waitMain(loadTimeout, func() bool { _, more := s.Results.LoadedRows(); return more })
	onMain(func() {
		r.FirstRows, r.FirstMore = s.Results.LoadedRows()
		r.Status = s.Status()
		r.ColWidth = s.Results.ColumnWidth(0)
		r.HeaderWidth = appkit.TextWidth("order_id", appkit.FontHeader)
		s.Results.Table.ScrollToEnd()
	})

	// Scrolling near the end fetches the next window.
	waitMain(loadTimeout, func() bool { n, _ := s.Results.LoadedRows(); return n > r.FirstRows })
	onMain(func() { r.AfterScroll, _ = s.Results.LoadedRows() })

	// Add Project (Other…): pinned and shown, then removed again.
	onMain(func() {
		s.AddProject("smoke-extra-project")
		_, r.Added = s.Explorer.Model.Find("smoke-extra-project", "", "")
		s.UnpinProject("smoke-extra-project")
	})

	// Double-clicking a table shows it but leaves the buffer alone; the
	// inspector's actions edit it and focus the editor.
	m := s.Explorer.Model

	for _, ds := range []string{"", "samples"} {
		var id uint64

		onMain(func() {
			id, _ = m.Find("bigquery-public-data", ds, "")
			m.Expand(id)
			s.Explorer.Outline.Expand(id, false)
		})
		waitMain(loadTimeout, func() bool { return m.Loaded(id) })
	}

	var (
		info   app.ObjectInfo
		before string
	)

	onMain(func() {
		before = s.Workspace.Tab().SQL

		id, ok := m.Find("bigquery-public-data", "samples", "shakespeare")
		if !ok {
			return
		}

		info, _ = m.Info(id)
		s.SelectSidebar(ui.SidebarExplorer)
		objc0(s)
		s.Explorer.Outline.Select(id)
		s.Explorer.Activate(id)
	})

	if info.Name == "" {
		r.ActErr = "shakespeare not in the explorer"

		return r
	}

	waitMain(loadTimeout, func() bool { return s.Inspector.Current().FullID() == info.FullID() })

	time.Sleep(settleDelay)
	onMain(func() {
		r.ClickEdited = s.Workspace.Tab().SQL != before
		copyButton, actions := s.Inspector.ActionViews()
		r.ActionsShown = !objc.Send[bool](copyButton, "isHidden") && !objc.Send[bool](actions, "isHidden")
		r.ActionsRow = actionsRowProblem(s.Inspector.View, s.Inspector.TitleView(), copyButton, actions)
		icons := shownIcons(actions)
		r.Hover = hoverProblem(append([]objc.ID{copyButton}, icons...))
		for _, v := range icons {
			r.Tips = append(r.Tips, objc.GoString(objc.Msg(v, "toolTip")))
		}
		r.CopyText, r.WantCopy = s.Inspector.CopyText(), info.FullID()
		s.Inspector.InsertCurrent()
	})

	r.Inserted = waitMain(loadTimeout, func() bool { return strings.Contains(s.Workspace.Tab().SQL, info.SQLName()) })
	onMain(func() {
		r.Focused = s.EditorFocused()
		s.Inspector.QueryCurrent()
	})

	r.Queried = waitMain(loadTimeout, func() bool { return strings.Contains(s.Workspace.Tab().SQL, "FROM "+info.SQLName()) })

	return r
}

// maxActionsWidth bounds the action group: four icons (Query, Insert
// Reference, Refresh, Open in New Window), their spacing and 12 pt to spare.
const maxActionsWidth = 114

// actionsRowProblem describes how the inspector's actions miss their
// place: centered on the copy button (the title's first line), just after
// it as one icon group, and at the pane's trailing edge, with the title
// filling the row before them. It returns "" when they are in place.
func actionsRowProblem(pane, title, copyButton, actions objc.ID) string {
	inPane := func(v objc.ID) appkit.Rect {
		return objc.Send[appkit.Rect](pane, "convertRect:fromView:", objc.Send[appkit.Rect](v, "bounds"), v)
	}
	t, c, a := inPane(title), inPane(copyButton), inPane(actions)
	paneW := objc.Send[appkit.Rect](pane, "bounds").Size.Width
	gap := paneW - (a.Origin.X + a.Size.Width)

	switch {
	case t.Size.Width < c.Origin.X-t.Origin.X-12 || t.Origin.X+t.Size.Width > c.Origin.X:
		return fmt.Sprintf("title x %.0f+%.0f, copy button x %.0f", t.Origin.X, t.Size.Width, c.Origin.X)
	case math.Abs((a.Origin.Y+a.Size.Height/2)-(c.Origin.Y+c.Size.Height/2)) > 1:
		return fmt.Sprintf("actions y %.0f+%.0f, copy button y %.0f+%.0f", a.Origin.Y, a.Size.Height, c.Origin.Y, c.Size.Height)
	case a.Origin.X < c.Origin.X+c.Size.Width:
		return fmt.Sprintf("actions x %.0f overlap the copy button ending at %.0f", a.Origin.X, c.Origin.X+c.Size.Width)
	case a.Size.Width > maxActionsWidth:
		return fmt.Sprintf("actions stretched to %.0fpt", a.Size.Width)
	case a.Origin.X-(c.Origin.X+c.Size.Width) > 12:
		return fmt.Sprintf("copy button ends %.0fpt before the actions", a.Origin.X-(c.Origin.X+c.Size.Width))
	case gap < 0 || gap > 16:
		return fmt.Sprintf("actions end %.0fpt from the trailing edge", gap)
	}

	return ""
}

// shownIcons returns the action group's buttons that are not hidden (the
// group holds every action; each object shows only its own).
func shownIcons(actions objc.ID) []objc.ID {
	var out []objc.ID

	for _, v := range objc.ArrayItems(objc.Msg(actions, "arrangedSubviews")) {
		if !objc.Send[bool](v, "isHidden") {
			out = append(out, v)
		}
	}

	return out
}

// hoverProblem sends each icon button the pointer's enter and exit
// events: it must highlight on enter and clear on exit, with a neutral
// glyph (never the accent color) in both states.
func hoverProblem(buttons []objc.ID) string {
	for _, b := range buttons {
		tip := objc.GoString(objc.Msg(b, "toolTip"))
		rest := appkit.IconTint(b)

		objc.Msg(b, "mouseEntered:", objc.Nil)
		onFill, onTint := appkit.IconHovered(b), appkit.IconTint(b)
		objc.Msg(b, "mouseExited:", objc.Nil)
		offFill, offTint := appkit.IconHovered(b), appkit.IconTint(b)

		if rest != "rest" || !onFill || onTint != "hover" || offFill || offTint != "rest" {
			return fmt.Sprintf("%s: tint %s at rest; on enter fill %v tint %s; on exit fill %v tint %s",
				tip, rest, onFill, onTint, offFill, offTint)
		}
	}

	return ""
}

// objc0 moves focus to the explorer first, so the editor focus check
// proves that Insert Reference moves it.
func objc0(s *ui.Shell) { s.SidebarOutline().Focus() }

func pagingChecks(rep *Report, r pagingResult) {
	rep.check("results-paging", r.Err == "" && r.FirstMore && r.FirstRows >= app.DefaultFetchWindow && r.FirstRows < 30000 &&
		strings.Contains(r.Status, "of 30,000 rows loaded") && r.AfterScroll > r.FirstRows,
		"first window %d (more %v), after scrolling %d; status %q %s", r.FirstRows, r.FirstMore, r.AfterScroll, r.Status, r.Err)
	rep.check("results-autofit", r.ColWidth >= r.HeaderWidth, "order_id column %.0fpt (header text %.0fpt)", r.ColWidth, r.HeaderWidth)
	rep.check("explorer-add-project", r.Added, "added %v", r.Added)
	rep.check("explorer-doubleclick-no-insert", r.ActErr == "" && !r.ClickEdited, "buffer changed %v %s", r.ClickEdited, r.ActErr)
	rep.check("inspector-actions", r.ActionsShown && r.CopyText == r.WantCopy && r.Inserted && r.Queried && r.Focused,
		"shown %v, copies %q (want %q), inserted %v, queried %v, editor focused %v",
		r.ActionsShown, r.CopyText, r.WantCopy, r.Inserted, r.Queried, r.Focused)
	rep.check("inspector-actions-row", r.ActionsRow == "" && strings.Join(r.Tips, "|") == "Query in Current Query (⌘-click: Query in New Query)|Insert Reference|Refresh|Open in New Window",
		"tooltips %q %s", r.Tips, r.ActionsRow)
	rep.check("inspector-icons-hover", r.Hover == "", "%s", r.Hover)
}
