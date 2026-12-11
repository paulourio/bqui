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

	if !slices.EqualFunc(got, want, func(a, b app.JobRow) bool { return a.Ref == b.Ref }) {
		t.Errorf("w:fin state:done lists %d rows, state:done %d", len(got), len(want))
	}

	onMain(t, func() {
		p.SetFilter("")
		text, shown = p.SearchNote()
	})

	if shown || text != "" {
		t.Errorf("cleared filter: note %q shown %v", text, shown)
	}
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

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.SetFilter("l:team=data")
	})

	waitMain(t, "the saved queries' labels", func() bool { return s.unified.QueryLabelsRead() })

	var found bool

	onMain(t, func() {
		for _, n := range s.unified.nodes {
			if strings.HasSuffix(n.key, "tagged.sql") {
				found = true
			}
		}
	})

	if !found {
		t.Error("l:team=data does not list the labeled saved query")
	}
}

// TestPickerGrammarNote checks Telescope's status line with only Jobs
// checked: w: describes no job, so it is ignored and named.
func TestPickerGrammarNote(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.openPicker() })
	t.Cleanup(func() { onMain(t, func() { s.closePicker() }) })

	onMain(t, func() {
		w := s.searchWin
		w.request.Sources = picker.Jobs
		w.request.Prompt = "w:fin"
		w.search()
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
