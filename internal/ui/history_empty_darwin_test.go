//go:build darwin

package ui

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// The jobs list says why it is empty: loading while the first page is on
// its way, no match for a search, and nothing once rows show. The note is
// centred over the jobs table.
func TestHistoryEmptyStates(t *testing.T) {
	s := newReleaseShell(t)
	p := s.History

	note := func() (string, bool) {
		var (
			text  string
			shown bool
		)

		onMain(t, func() { text, shown = p.NoteText() })

		return text, shown
	}

	var (
		loading                   string
		loadingShown, countHidden bool
	)

	// The first page's reply is posted to a later main-thread turn: read
	// the note in this one.
	onMain(t, func() {
		s.SelectTab(TabHistory)
		p.SetScope(HistoryScopeMine)
		loading, loadingShown = p.NoteText()
		countHidden = hidden(p.count)
	})

	if loading != "Loading jobs…" || !loadingShown || !countHidden {
		t.Errorf("while loading: note %q shown %v, count hidden %v; want \"Loading jobs…\" shown, count hidden",
			loading, loadingShown, countHidden)
	}

	waitMain(t, "the first jobs page", func() bool { return len(p.Rows()) > 0 })

	if text, shown := note(); shown {
		t.Errorf("with rows: note %q shown, want hidden", text)
	}

	onMain(t, func() { countHidden = hidden(p.count) })

	if countHidden {
		t.Error("with rows: the header count is hidden")
	}

	// Every other reload path says loading too, not "no jobs": the
	// refresh button, Show History and the refresh after a run.
	for _, c := range []struct {
		name   string
		reload func()
	}{
		{"refresh", p.Reload},
		{"Show History", s.ShowHistory},
		{"after a run", p.RefreshIfShown},
	} {
		var (
			text   string
			isShow bool
		)

		onMain(t, func() {
			c.reload()
			text, isShow = p.NoteText()
		})

		if text != "Loading jobs…" || !isShow {
			t.Errorf("%s: note %q shown %v, want \"Loading jobs…\" shown", c.name, text, isShow)
		}

		waitMain(t, "the jobs after "+c.name, func() bool { return len(p.Rows()) > 0 })
	}

	onMain(t, func() { p.SetFilter("zzz-no-such-job") })

	if text, shown := note(); text != "No jobs match." || !shown {
		t.Errorf("no match: note %q shown %v, want \"No jobs match.\" shown", text, shown)
	}

	onMain(t, func() {
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		jobs := objc.Msg(p.NoteView(), "superview")
		b := appkit.ViewBounds(jobs)
		f := appkit.ViewFrameIn(p.NoteView(), jobs)

		dx := f.Origin.X + f.Size.Width/2 - b.Size.Width/2
		dy := f.Origin.Y + f.Size.Height/2 - b.Size.Height/2

		if b.Size.Width == 0 || math.Abs(dx) > 1 || math.Abs(dy) > 1 {
			t.Errorf("note %+v is not centred in the jobs view %+v (dx %.1f, dy %.1f)", f, b, dx, dy)
		}

		p.SetFilter("")
	})

	if text, shown := note(); shown {
		t.Errorf("filter cleared: note %q shown, want hidden", text)
	}

	// Project jobs come in pages: a search with no match among the loaded
	// ones pages on until every job is loaded, then says no job matches.
	onMain(t, func() { p.SetScope(HistoryScopeProject) })
	waitMain(t, "the first project page", func() bool { return len(p.Model.Rows()) > 0 && !p.Model.Loading() })

	var (
		first     int
		searching string
	)

	onMain(t, func() {
		first = len(p.Model.Rows())
		p.SetFilter("zzz-no-such-job")
		searching, _ = p.NoteText() // the next page's reply comes later
	})

	if searching != "Searching older jobs…" {
		t.Errorf("while the search pages on: note %q, want \"Searching older jobs…\"", searching)
	}

	waitMain(t, "the search to page through", func() bool { return !p.Model.HasMore() && !p.Model.Loading() })

	var all int

	onMain(t, func() { all = len(p.Model.Rows()) })

	if text, shown := note(); first >= 120 || all != 120 || text != "No jobs match." || !shown {
		t.Errorf("project search: %d then %d jobs loaded (want fewer, then 120), note %q shown %v",
			first, all, text, shown)
	}

	onMain(t, func() { p.SetFilter("") })
}
