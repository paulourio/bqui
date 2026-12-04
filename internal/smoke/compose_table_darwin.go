package smoke

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// composeTable are the results of the box's model picker and of Compose
// from a table's menu.
type composeTable struct {
	// The model picker inside the box: the box before and after picking
	// big-1, the user file after, the status bar segment after, and the
	// agent's process before and after (a switch keeps it).
	PickerBefore, PickerAfter composeBox
	PickerFile, PickerSegment string
	PidBefore, PidAfter       int
	// Then deep-1-high, a model listed per effort level: the box with
	// its level picker, the user file and the segment after.
	LevelBox                composeBox
	LevelFile, LevelSegment string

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

// agentPid is the pid of the one running agent CLI, 0 for none.
func agentPid(s *ui.Shell) int {
	if a := s.ComposeService().Agents(context.Background()); len(a) == 1 {
		return a[0].Pid
	}

	return 0
}

// composeTableFlow picks another model inside the box, then composes
// from a table's context menu: in a new query, then twice in the current
// one. The agent is warm from the steps before.
func composeTableFlow(s *ui.Shell, d composeDriver, user string) {
	r := &d.r.More.Table

	// The model picker: the status bar step left small-1 selected.
	d.probe("open", "")
	r.PickerBefore = d.until(func(b composeBox) bool { return b.Agent != nil || b.Phase == "stopped" })
	r.PidBefore = agentPid(s)
	d.probe("model", "big-1")
	r.PickerAfter = d.until(func(b composeBox) bool { return b.ModelID == "big-1" && b.Switching == "" })
	r.PickerSegment = segmentTitle(s, "✦ fake · Big 1")
	r.PidAfter = agentPid(s)

	if b, err := os.ReadFile(user); err == nil {
		r.PickerFile = string(b)
	}

	d.probe("model", "deep-1-high")
	r.LevelBox = d.until(func(b composeBox) bool { return b.ModelID == "deep-1-high" && b.Switching == "" })
	r.LevelSegment = segmentTitle(s, "✦ fake · Deep 1 (High)")

	if b, err := os.ReadFile(user); err == nil {
		r.LevelFile = string(b)
	}

	d.probe("close", "")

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

	rep.check("compose-box-effort", r.LevelBox.Agent != nil && r.LevelBox.Agent.Model == "Deep 1 (High)" &&
		slices.Equal(r.LevelBox.Efforts, []string{"Low", "✓High"}) && r.LevelBox.Warning == "" &&
		strings.Contains(r.LevelFile, `model = "deep-1"`) && strings.Contains(r.LevelFile, `effort = "high"`) &&
		r.LevelSegment == "✦ fake · Deep 1 (High)",
		"box %+v, levels %q, warning %q; file has deep-1 %v and high %v; segment %q", r.LevelBox.Agent, r.LevelBox.Efforts,
		r.LevelBox.Warning, strings.Contains(r.LevelFile, `"deep-1"`), strings.Contains(r.LevelFile, `"high"`), r.LevelSegment)
	rep.check("compose-box-model", r.PickerBefore.Models == 3 && r.PickerBefore.ModelID == "small-1" &&
		r.PickerAfter.ModelID == "big-1" && r.PickerAfter.Agent != nil && r.PickerAfter.Agent.Model == "Big 1" &&
		r.PickerAfter.Warning == "" && strings.Contains(r.PickerFile, `model = "big-1"`) &&
		r.PickerSegment == "✦ fake · Big 1" && r.PidBefore != 0 && r.PidAfter == r.PidBefore,
		"before %d models, %q; after %q %+v, warning %q; file has big-1: %v; segment %q; pid %d -> %d",
		r.PickerBefore.Models, r.PickerBefore.ModelID, r.PickerAfter.ModelID, r.PickerAfter.Agent, r.PickerAfter.Warning,
		strings.Contains(r.PickerFile, "big-1"), r.PickerSegment, r.PidBefore, r.PidAfter)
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
