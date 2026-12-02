package smoke

import (
	"os"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// composeTable are the results of Compose from a table's menu.
type composeTable struct {
	// Compose in New Query…: whether a new query opened, the box, and
	// the prompt the fake agent received.
	NewQueryOpened bool
	NewBox         composeBox
	NewPrompt      string

	// Compose in Current Query… twice: the box stays on the same query
	// and gathers both tables.
	SameQuery  bool
	CurrentBox composeBox
	MenuRan    [3]bool // the object menu had each item
}

// composeTableTurn is the fake agent's answer to the table request.
const composeTableTurn = "<answer>It counts the picked table's rows.</answer>"

// composeTableFlow composes from a table's context menu: in a new
// query, then twice in the current one. The agent is warm from the steps
// before.
func composeTableFlow(s *ui.Shell, d composeDriver) {
	r := &d.r.More.Table

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		d.r.Err = "no query for the table step"

		return
	}

	table := func(name string) app.ObjectInfo {
		return app.ObjectInfo{Kind: app.KindTable, Project: "p", Dataset: "d", Name: name}
	}

	// Compose in New Query…
	onMain(func() { r.MenuRan[0] = s.RunObjectMenuItem(table("picked"), "Compose in New Query…") })

	var created string

	waitMain(loadTimeout, func() bool {
		cur, _ := s.Workspace.CurrentQuery()
		created = cur.Path

		return cur.Path != q.Path
	})

	r.NewQueryOpened = created != q.Path
	r.NewBox = d.until(func(b composeBox) bool { return b.Open && (b.Agent != nil || b.Phase == "stopped") })

	_, before := recordCounts(d.r.record)
	d.probe("send", "count its rows")
	d.until(func(b composeBox) bool { return b.Phase == "answer" || b.Phase == "stopped" })

	if _, prompts := recordCounts(d.r.record); len(prompts) > len(before) {
		r.NewPrompt = prompts[len(prompts)-1]
	}

	d.probe("close", "")

	// Back to the flow's query, and the new one removed.
	onMain(func() { s.OpenLibraryQuery(q.Path) })
	waitMain(loadTimeout, func() bool { cur, _ := s.Workspace.CurrentQuery(); return cur.Path == q.Path })

	if r.NewQueryOpened {
		_ = os.Remove(created)

		onMain(s.Workbooks.Reload)
	}

	// Compose in Current Query… twice: the open box takes the second
	// table too.
	onMain(func() { r.MenuRan[1] = s.RunObjectMenuItem(table("second"), "Compose in Current Query…") })
	d.until(func(b composeBox) bool { return b.Open && len(b.Tables) == 1 })
	onMain(func() { r.MenuRan[2] = s.RunObjectMenuItem(table("third"), "Compose in Current Query…") })
	r.CurrentBox = d.until(func(b composeBox) bool { return len(b.Tables) == 2 })

	cur, _ := s.Workspace.CurrentQuery()
	r.SameQuery = cur.Path == q.Path

	d.probe("close", "")
}

func composeTableChecks(rep *Report, m composeMore) {
	r := m.Table

	rep.check("compose-table-new-query", r.MenuRan[0] && r.NewQueryOpened && r.NewBox.Open && r.NewBox.FocusInBox &&
		slices.Equal(r.NewBox.Tables, []string{"p.d.picked"}) && strings.HasPrefix(r.NewBox.Placeholder, "Ask for a query on p.d.picked") &&
		strings.Contains(r.NewPrompt, "-- picked: p.d.picked"),
		"menu %v, new query %v, box open %v focus %v tables %q placeholder %q; prompt has the picked table: %v",
		r.MenuRan[0], r.NewQueryOpened, r.NewBox.Open, r.NewBox.FocusInBox, r.NewBox.Tables, r.NewBox.Placeholder,
		strings.Contains(r.NewPrompt, "-- picked: p.d.picked"))
	rep.check("compose-table-current-query", r.MenuRan[1] && r.MenuRan[2] && r.SameQuery &&
		slices.Equal(r.CurrentBox.Tables, []string{"p.d.second", "p.d.third"}),
		"menu %v, same query %v, tables %q", r.MenuRan[1:], r.SameQuery, r.CurrentBox.Tables)
}
