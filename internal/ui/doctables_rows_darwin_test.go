//go:build darwin

package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// pumpUntil runs main-loop turns until cond holds (or a few seconds pass),
// so work posted with objc.Main lands.
func pumpUntil(t *testing.T, cond func() bool) bool {
	t.Helper()

	for range 100 {
		ok := false

		onMain(t, func() { ok = cond() })

		if ok {
			return true
		}

		time.Sleep(20 * time.Millisecond)
	}

	return false
}

// isolateTables leaves the table groups to the views a test feeds: the
// shell's own editor would otherwise replace them between main-loop turns
// (its diagnostics and syntax reports).
// The caller pumps the main loop afterwards, for reloads already posted.
func isolateTables(s *Shell) {
	s.Workbooks.tables.loader.Close()
	s.Editor.opts.OnSyntax = nil
}

// TestDocTablesNoteSelection selects status and note rows: they have
// nothing to inspect, so the inspector keeps its object.
func TestDocTablesNoteSelection(t *testing.T) {
	var s *Shell

	onMain(t, func() {
		s = newTablesShell(t)
		isolateTables(s)
	})
	pumpMain(t) // reloads the shell posted before isolateTables

	onMain(t, func() {
		s.Inspector.Show(app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "shakespeare"})

		v := tablesView("p.d.t")
		v.Tables.Cut = true
		s.Workbooks.showTablesView(v)
	})

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	p := s.Workbooks

	for _, key := range []string{app.TableKey(app.RoleDestination, "#state"), app.TableKey(app.RoleReference, "#cut")} {
		onMain(t, func() {
			id := p.tables.keyIDs[key]
			p.Outline.Focus()

			if id == 0 || !p.Outline.Select(id) {
				t.Errorf("note %q not selectable (id %d, notes %q, expanded %v, rows %d)", key, id, p.TableNotes("reference"), p.TableGroupExpanded("reference"), p.Outline.Rows())
			}
		})
		pumpMain(t)
		pumpMain(t)

		onMain(t, func() {
			if got := s.Inspector.Current(); got.FullID() != "bigquery-public-data.samples.shakespeare" {
				t.Errorf("selecting %q inspects %v %q", key, got.Kind, got.FullID())
			}
		})
	}
}

// TestDocTablesUnfoldReopensRows changes a folded group's rows, then
// opens the group: its projects and datasets open too, except a dataset
// the user folded (the control).
func TestDocTablesUnfoldReopensRows(t *testing.T) {
	var s *Shell

	onMain(t, func() {
		s = newTablesShell(t)
		isolateTables(s)
	})
	pumpMain(t) // reloads the shell posted before isolateTables

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	p := s.Workbooks

	open := func(path ...string) bool {
		id, ok := p.TableRowID("reference", path...)

		return ok && p.Outline.IsExpanded(id)
	}

	// Each step on its own main-loop turn, as clicks and query switches
	// come: NSOutlineView's collapse reports for the rows under the folded
	// group land in between.
	steps := []func(){
		func() { p.showTablesView(tablesView("p.d.t", "q.e.u")) },
		func() {
			folded, _ := p.TableRowID("reference", "q", "e")
			p.Outline.Collapse(folded, false)
		},
		func() { p.CollapseTableGroup("reference") },
		// Another query, then back, while the group is folded: its rows
		// go and come back, with one more.
		func() { p.showTablesView(app.DocTablesView{Status: app.DocTablesReady}) },
		func() { p.showTablesView(tablesView("p.d.t", "q.e.u", "r.f.v")) },
		func() { p.ExpandTableGroup("reference") },
	}

	for _, step := range steps {
		onMain(t, step)
		pumpMain(t)
	}

	want := [][]string{{"p"}, {"p", "d"}, {"q"}, {"r"}, {"r", "f"}}
	if !pumpUntil(t, func() bool {
		return !slices.ContainsFunc(want, func(path []string) bool { return !open(path...) })
	}) {
		onMain(t, func() {
			for _, path := range want {
				t.Errorf("after unfolding: %v open %v (folds %q)", path, open(path...), p.tables.folded)
			}
		})
	}

	onMain(t, func() {
		if open("q", "e") {
			t.Error("the dataset the user folded opened")
		}
	})
}
