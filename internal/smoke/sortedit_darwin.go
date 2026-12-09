//go:build darwin

package smoke

import (
	"fmt"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// Queries the sort edits start from: no ORDER BY, and a LIMIT (which gets
// a pipe step so it keeps its rows).
const (
	sortEditSQL        = "SELECT order_id, total FROM orders"
	sortEditOrdinalSQL = "SELECT order_id, total FROM orders ORDER BY 1, 2"
	sortEditPipeSQL    = "SELECT order_id, total FROM orders LIMIT 50"
)

// sortEditResult captures sorts writing their order into the query.
type sortEditResult struct {
	Err                  string
	Edited, Undone       bool
	AfterUndo            bool // a sort right after the undo edits again
	Text, Status         string
	OrdinalFirst         bool
	OrdinalTwice         bool
	OrdinalText          string
	PipeFirst, PipeTwice bool
	PipeText             string
	Stale                bool
	StaleText, StaleMsg  string
	Never                bool
	NeverText            string
	NoArrows, Arrows     bool // the query's own order on the titles: none, then the edited query's
	ArrowState           string
}

// sortEditFlow runs queries from the editor and sorts their results by
// the column-title menu: the query gains the order, one undo removes it,
// a LIMIT query gets a pipe step that a second sort rewrites, an editor
// changed since the run is left alone, and the "never" setting edits
// nothing.
func sortEditFlow(s *ui.Shell) sortEditResult {
	var r sortEditResult

	sqlIs := func(want string) func() bool { return func() bool { return s.Workspace.Tab().SQL == want } }
	sortBy := func(col, item string) {
		onMain(func() { s.Results.RunHeaderMenuItem(s.Results.ColumnIndex(col), item) })
	}
	run := func(sql string) bool {
		if err := runEditorAtCursor(s, sql, 0, 0, nil); err != nil {
			r.Err = err.Error()

			return false
		}

		return true
	}

	if !run(sortEditSQL) {
		return r
	}

	arrows := func() (id, total appkit.SortDir) {
		p := s.Results

		return p.SortIndicator(p.ColumnIndex("order_id")), p.SortIndicator(p.ColumnIndex("total"))
	}

	time.Sleep(settleDelay) // the query's order is read off the main thread
	onMain(func() { a, b := arrows(); r.NoArrows = a == appkit.SortNone && b == appkit.SortNone })

	sortBy("total", "Sort Descending")
	r.Edited = waitMain(loadTimeout, sqlIs(sortEditSQL+" ORDER BY total DESC"))

	onMain(func() {
		r.Text, r.Status = s.Workspace.Tab().SQL, s.Message().Text
		s.Editor.Edit("undo")
	})

	r.Undone = waitMain(loadTimeout, sqlIs(sortEditSQL))

	// The undo went back to the run's own text: a sort edits it again.
	sortBy("total", "Sort Ascending")
	r.AfterUndo = waitMain(loadTimeout, sqlIs(sortEditSQL+" ORDER BY total"))

	// An ORDER BY with positional indexes: clicking replaces the matched
	// ordinal and keeps the others, then clicking the remaining column
	// replaces its ordinal too.
	if !run(sortEditOrdinalSQL) {
		return r
	}

	sortBy("total", "Sort Descending")
	r.OrdinalFirst = waitMain(loadTimeout, sqlIs(sortEditSQL+" ORDER BY total DESC, 1"))
	sortBy("order_id", "Sort Ascending")
	r.OrdinalTwice = waitMain(loadTimeout, sqlIs(sortEditSQL+" ORDER BY order_id, total DESC"))
	onMain(func() { r.OrdinalText = s.Workspace.Tab().SQL })

	// A LIMIT query: a pipe step, which the next sort of the same result
	// rewrites (the run's baseline moved with the first edit).
	if !run(sortEditPipeSQL) {
		return r
	}

	sortBy("total", "Sort Descending")
	r.PipeFirst = waitMain(loadTimeout, sqlIs(sortEditPipeSQL+" |> ORDER BY total DESC"))
	sortBy("order_id", "Sort Ascending")
	r.PipeTwice = waitMain(loadTimeout, sqlIs(sortEditPipeSQL+" |> ORDER BY order_id, total DESC"))
	onMain(func() { r.PipeText = s.Workspace.Tab().SQL })

	// The edited query, run again, shows its own order on the titles.
	if !run(r.PipeText) {
		return r
	}

	r.Arrows = waitMain(loadTimeout, func() bool { a, b := arrows(); return a == appkit.SortAscending && b == appkit.SortDescending })
	onMain(func() { a, b := arrows(); r.ArrowState = fmt.Sprintf("order_id %d, total %d", a, b) })

	// Typing after the run: the edit would land on other text.
	if !run(sortEditSQL) {
		return r
	}

	// A space typed at the cursor (the start): reported like typing.
	onMain(func() { s.Editor.InsertText(" ") })
	waitMain(loadTimeout, sqlIs(" "+sortEditSQL))
	sortBy("total", "Sort Descending")
	r.Stale = waitMain(loadTimeout, func() bool { return strings.Contains(s.Message().Text, "edited after the run") })
	onMain(func() { r.StaleText, r.StaleMsg = s.Workspace.Tab().SQL, s.Message().Text })

	// The setting at never.
	onMain(func() { s.SetSortEditsMode(app.SortEditsNever) })

	if !run(sortEditSQL) {
		return r
	}

	var before string

	onMain(func() { before = s.Workspace.Tab().SQL })
	sortBy("total", "Sort Descending")
	time.Sleep(settleDelay)
	onMain(func() {
		r.NeverText = s.Workspace.Tab().SQL
		r.Never = r.NeverText == before && !strings.HasPrefix(s.Message().Text, "Added ORDER BY")
		s.SetSortEditsMode(app.SortEditsAlways)
	})

	return r
}

func sortEditChecks(rep *Report, r sortEditResult) {
	rep.check("results-sort-edit", r.Err == "" && r.Edited && strings.HasPrefix(r.Status, "Added ORDER BY total DESC"),
		"err %q, text %q, status %q", r.Err, r.Text, r.Status)
	rep.check("results-sort-edit-undo", r.Undone && r.AfterUndo,
		"one undo gave back the query %v; a sort after it edited again %v", r.Undone, r.AfterUndo)
	rep.check("results-sort-edit-ordinal", r.OrdinalFirst && r.OrdinalTwice,
		"first %v, second %v, text %q", r.OrdinalFirst, r.OrdinalTwice, r.OrdinalText)
	rep.check("results-sort-edit-pipe", r.PipeFirst && r.PipeTwice, "first %v, second %v, text %q", r.PipeFirst, r.PipeTwice, r.PipeText)
	rep.check("results-sort-edit-stale", r.Stale && r.StaleText == " "+sortEditSQL,
		"message %q, text %q", r.StaleMsg, r.StaleText)
	rep.check("results-sort-edit-never", r.Never, "text %q", r.NeverText)
	rep.check("results-initial-arrows", r.NoArrows && r.Arrows, "none before an ORDER BY %v; after the edit's run %v (%s)",
		r.NoArrows, r.Arrows, r.ArrowState)
}
