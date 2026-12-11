package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/app/picker"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestHistorySearchNote checks decision 3 in History: a qualifier that
// describes no job is named beside the search field, and the rest of the
// search still runs.
func TestHistorySearchNote(t *testing.T) {
	s := newReleaseShell(t)
	p := s.History

	onMain(t, func() {
		s.SelectTab(TabHistory)
		p.SetScope(HistoryScopeMine)
	})
	waitMain(t, "the first jobs page", func() bool { return len(p.Rows()) > 0 })

	var (
		want, got []app.JobRow
		text      string
		shown     bool
		id        string
	)

	onMain(t, func() {
		p.SetFilter("state:done")
		want = p.Rows()
		p.SetFilter("w:fin state:done")
		got = p.Rows()
		text, shown = p.SearchNote()
		id = objc.GoString(objc.Msg(p.searchNote, "identifier"))
	})

	if text != "w: doesn't apply to jobs" || !shown || id != "history-search-note" {
		t.Errorf("note %q shown %v id %q", text, shown, id)
	}

	if len(want) == 0 || !slices.EqualFunc(got, want, func(a, b app.JobRow) bool { return a.Ref == b.Ref }) {
		t.Errorf("w:fin state:done lists %d rows, state:done %d (want some)", len(got), len(want))
	}

	// While the note shows, the header places it between the count and the
	// search field; hidden, it takes no room.
	var withNote, withoutNote bool

	onMain(t, func() {
		withNote, withoutNote = objc.Send[bool](p.withNote[0], "isActive"), objc.Send[bool](p.withoutNote[0], "isActive")
	})

	if !withNote || withoutNote {
		t.Errorf("note shown: its constraints active %v, the plain ones %v", withNote, withoutNote)
	}

	// The Runs scope applies no prefix yet, and says so instead.
	var runs, plain string
	var plainShown bool

	onMain(t, func() {
		p.SetScope(HistoryScopeRuns)
		runs, _ = p.SearchNote()
		p.SetFilter("orders")
		plain, plainShown = p.SearchNote()
		p.SetFilter("")
		p.SetScope(HistoryScopeMine)
		text, shown = p.SearchNote()
		withNote, withoutNote = objc.Send[bool](p.withNote[0], "isActive"), objc.Send[bool](p.withoutNote[0], "isActive")
	})

	if runs != runsNote || plainShown || plain != "" {
		t.Errorf("Runs scope: note %q with prefixes, %q (shown %v) without", runs, plain, plainShown)
	}

	if shown || text != "" || withNote || !withoutNote {
		t.Errorf("cleared filter: note %q shown %v, note constraints %v, plain %v", text, shown, withNote, withoutNote)
	}
}

// below reports whether view lower sits under upper in their common
// ancestor, whatever the ancestor's flipping.
func below(lower, upper, ancestor objc.ID) bool {
	l, u := appkit.ViewFrameIn(lower, ancestor), appkit.ViewFrameIn(upper, ancestor)
	if objc.Send[bool](ancestor, "isFlipped") {
		return l.Origin.Y >= u.Origin.Y+u.Size.Height
	}

	return l.Origin.Y+l.Size.Height <= u.Origin.Y
}

// TestUnifiedSidebarSearchNote checks the sidebar's note: a job qualifier is
// named under the field, the rows are those of the rest of the search, and
// a long note never widens the sidebar.
func TestUnifiedSidebarSearchNote(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	fillWorkbook(t, lib, "orders", 2)

	keys := func() []string {
		var out []string
		for _, n := range s.unified.nodes {
			out = append(out, n.key)
		}
		slices.Sort(out)

		return out
	}

	var (
		want, got []string
		text      string
		shown     bool
		id        string
		before    float64
		after     float64
	)

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		u := s.unified
		before, _ = s.SidebarFit()
		u.SetFilter("orders")
		want = keys()
		u.SetFilter("j:x orders")
		got = keys()
		text, shown = u.SearchNote()
		id = objc.GoString(objc.Msg(u.note, "identifier"))
	})

	if text != "j: doesn't apply to the sidebar" || !shown || id != "sidebar-search-note" {
		t.Errorf("note %q shown %v id %q", text, shown, id)
	}

	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("j:x orders rows = %v, want those of orders %v", got, want)
	}

	// The list hangs below the shown note, and below the field once the
	// note hides.
	var underNote, underField bool

	onMain(t, func() {
		u := s.unified
		objc.Msg(u.View, "layoutSubtreeIfNeeded")
		underNote = below(u.Outline.Scroll, u.note, u.View)
		u.SetFilter("orders")
		objc.Msg(u.View, "layoutSubtreeIfNeeded")
		underField = below(u.Outline.Scroll, u.Filter, u.View) &&
			appkit.ViewFrameIn(u.Outline.Scroll, u.View).Size.Height > appkit.ViewFrameIn(u.note, u.View).Size.Height
	})

	if !underNote || !underField {
		t.Errorf("outline below the note %v, below the field %v", underNote, underField)
	}

	onMain(t, func() {
		s.unified.SetFilter("j:" + strings.Repeat("x", 200) + " " + strings.Repeat("u:y ", 20))
		objc.Msg(s.unified.View, "layoutSubtreeIfNeeded")
		after, _ = s.SidebarFit()
		s.unified.SetFilter("")
		text, shown = s.unified.SearchNote()
	})

	if after > before {
		t.Errorf("a long note raised the sidebar minimum from %v to %v", before, after)
	}

	if shown || text != "" {
		t.Errorf("cleared filter: note %q shown %v", text, shown)
	}
}

// TestUnifiedSidebarQueryLabels checks that l: finds a saved query by its
// header labels, read off the main thread.
func TestUnifiedSidebarQueryLabels(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	wb, err := lib.CreateWorkbook("labeled", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := lib.CreateNamedQueryID(wb.Name, "tagged", "", "/* bqui\n[labels]\nteam = \"data\"\n*/\nSELECT 2"); err != nil {
		t.Fatal(err)
	}

	if _, err := lib.CreateNamedQueryID(wb.Name, "untagged", "", "SELECT 3"); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.SetFilter("l:team=data")
	})

	waitMain(t, "the saved queries' labels", func() bool { return s.unified.QueryLabelsRead() })

	listed := func() (tagged, untagged bool) {
		onMain(t, func() {
			for _, n := range s.unified.nodes {
				tagged = tagged || strings.HasSuffix(n.key, "/tagged.sql")
				untagged = untagged || strings.HasSuffix(n.key, "/untagged.sql")
			}
		})

		return tagged, untagged
	}

	if tagged, untagged := listed(); !tagged || untagged {
		t.Errorf("l:team=data lists tagged %v, untagged %v; want only tagged", tagged, untagged)
	}

	// Negative control: another value lists neither.
	onMain(t, func() { s.unified.SetFilter("l:team=other") })

	if tagged, untagged := listed(); tagged || untagged {
		t.Errorf("l:team=other lists tagged %v, untagged %v", tagged, untagged)
	}
}

// TestPickerGrammarNote checks Telescope's status line with only Jobs
// checked: w: describes no job, so it is ignored and named.
func TestPickerGrammarNote(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.openPicker() })
	t.Cleanup(func() { onMain(t, func() { s.closePicker() }) })

	// ⌘4 (the Jobs scope) checks Jobs only, as the key does.
	onMain(t, func() {
		w := s.searchWin
		w.request.Prompt = "w:fin"
		w.selectScope(3)
		if w.request.Sources != picker.Jobs {
			t.Errorf("⌘4 checked sources %v, want Jobs", w.request.Sources)
		}
	})

	var status string

	waitMain(t, "the grammar note", func() bool {
		status = appkit.StringValue(s.searchWin.note)

		return strings.Contains(status, "w: doesn't apply to jobs")
	})

	if id := objc.GoString(objc.Msg(s.searchWin.note, "identifier")); id != "picker-status" {
		t.Errorf("status identifier %q", id)
	}
}
