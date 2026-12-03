//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// inspectorCollapsed reports whether s's inspector pane is collapsed.
func inspectorCollapsed(s *Shell) bool {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))

	return objc.Send[bool](items[inspectorItem], "isCollapsed")
}

// cellButtons returns the buttons the value cell of item shows, by tooltip.
func cellButtons(t *testing.T, o *appkit.Outline, item uint64) map[string]objc.ID {
	t.Helper()

	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	if row < 0 {
		t.Fatalf("item %d has no row", item)
	}

	col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))
	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)

	out := map[string]objc.ID{}

	var walk func(v objc.ID)

	walk = func(v objc.ID) {
		for _, sub := range objc.ArrayItems(objc.Msg(v, "subviews")) {
			if objc.Send[bool](sub, "isKindOfClass:", objc.Cls("NSButton")) {
				out[objc.GoString(objc.Msg(sub, "toolTip"))] = sub
			}

			walk(sub)
		}
	}
	walk(cell)

	return out
}

// The job inspector's Tables rows carry Copy ID and Preview buttons:
// Copy ID copies the table's ID, Preview shows the table on the
// inspector's Preview tab and opens a collapsed inspector. Other rows
// have no buttons.
func TestJobTableRowButtons(t *testing.T) {
	s := newReleaseShell(t)
	refs := runToEnd(t, s, "SELECT user_id FROM `bqui-demo.analytics.events`")

	onMain(t, func() { s.Inspector.ShowJob(*refs.run.Value().Snapshot().Job) })
	waitMain(t, "the job in the inspector", s.Inspector.JobLoaded)

	want := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "events"}

	onMain(t, func() {
		p := s.Inspector

		var referenced, other uint64

		for id, r := range p.detailsSrc.rows {
			switch {
			case r.Key == "Referenced" && r.Table != nil && r.Table.String() == want.FullID():
				referenced = id
			case r.Key == "Job ID":
				other = id
			}
		}

		if referenced == 0 || other == 0 {
			t.Fatalf("rows Referenced %d, Job ID %d: want both", referenced, other)
		}

		if b := cellButtons(t, p.details, other); len(b) != 0 {
			t.Errorf("Job ID row shows buttons %v, want none", b)
		}

		buttons := cellButtons(t, p.details, referenced)
		if buttons["Copy ID"] == objc.Nil || buttons["Preview"] == objc.Nil {
			t.Fatalf("Referenced row buttons = %v, want Copy ID and Preview", buttons)
		}

		appkit.CopyToPasteboard("-marker-")
		objc.Msg(buttons["Copy ID"], "performClick:", objc.Nil)

		if got := appkit.PasteboardString(); got != want.FullID() {
			t.Errorf("Copy ID copied %q, want %q", got, want.FullID())
		}

		s.setPaneCollapsed(inspectorItem, true)
		objc.Msg(buttons["Preview"], "performClick:", objc.Nil)
	})

	waitMain(t, "the referenced table's preview", func() bool {
		return s.Inspector.Current().FullID() == want.FullID() && s.Inspector.Segment() == segPreview &&
			s.Inspector.PreviewPane().Current() != nil
	})

	onMain(t, func() {
		if inspectorCollapsed(s) {
			t.Error("inspector still collapsed after Preview")
		}
	})
}
