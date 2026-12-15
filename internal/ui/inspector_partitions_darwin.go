package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/formatter"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// The inspector's Partitions tab lists the partitions of a table, or of a
// view's base table, newest first (app.Runner.Partitions). A view with
// several partitioned base tables offers them in a pop-up. Listings stay
// for the session, a few at a time: showing a table again shows its
// listing without a query, and Refresh runs it again.

// Bounds of the tab's memory: listings (each at most
// app.MaxPartitionRows rows) and the base tables found per view.
const (
	partitionRunsMax  = 8
	partitionPlansMax = 32
)

// Texts of the tab.
const (
	partitionsFinding      = "Finding the tables this view reads…"
	partitionsWaiting      = "Click ↻ to list the partitions. Each listing runs an INFORMATION_SCHEMA query."
	partitionsRefreshTip   = "List the partitions again"
	partitionsSchemaSource = "From INFORMATION_SCHEMA.PARTITIONS"
)

// partitionsTab is the Partitions tab's state. It lives on the main
// thread.
type partitionsTab struct {
	holder  objc.ID // the tab
	bar     objc.ID // picker, source and refresh, above the grid
	picker  objc.ID // the view's base tables (hidden for one)
	source  objc.ID // where the listing comes from
	refresh objc.ID
	message objc.ID // finding the tables, or why there is no listing
	pane    *ResultsPane

	forID string              // FullID of the object shown or being planned
	gen   uint64              // bumps on every plan, so stale answers are dropped
	plans lru[*partitionPlan] // by FullID
	runs  lru[*app.Run]       // by FullID and table; each run is owned here
	stop  context.CancelFunc  // cancels the plan in flight
	// armed is set once the user picks the tab or refreshes it. Until
	// then a tab restored at launch waits for Refresh instead of running
	// a billed query unasked.
	armed bool
}

// partitionPlan is an object's tables and the one shown.
type partitionPlan struct {
	targets []app.PartitionTarget
	chosen  int
	// columns are the partition columns read from the copy of
	// INFORMATION_SCHEMA.PARTITIONS for targets whose metadata cannot be
	// read, by target index, once Query Partitions needed them.
	columns map[int]app.PartitionColumn
}

// dataPanes are the inspector's result grids, the preview's and the
// Partitions tab's: theme, zoom, formats and pricing apply to both.
func (p *InspectorPane) dataPanes() []*ResultsPane { return []*ResultsPane{p.preview, p.parts.pane} }

// newPartitions builds the Partitions tab.
func (p *InspectorPane) newPartitions() objc.ID {
	t := &partitionsTab{
		plans: newLRU[*partitionPlan](partitionPlansMax, nil),
		runs:  newLRU(partitionRunsMax, func(r *app.Run) { r.Release() }),
	}
	p.parts = t

	t.pane = newResultsPane(p.post)
	t.pane.Notify = p.host.notify
	t.pane.NotifyError = p.host.notifyError
	t.pane.Fail = p.host.fail
	t.pane.Inspect = p.host.onPreviewInspect
	t.pane.RowMenu = p.partitionsMenu
	t.pane.SetEmptyText("")

	t.picker = appkit.MenuPopUp(false)
	appkit.SetToolTip(t.picker, "The base table whose partitions show")
	t.source = appkit.SecondaryLabel("")
	objc.Msg(t.source, "setLineBreakMode:", lineBreakTruncatingTail)
	appkit.SetHuggingPriority(t.source, 0, hugLowest)
	appkit.SetCompressionResistance(t.source, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	t.refresh = appkit.IconButton(appkit.Icon{Symbol: "arrow.clockwise"}, partitionsRefreshTip, p.RefreshPartitions)
	t.bar = appkit.HStack(6, t.picker, t.source, t.refresh)

	t.message = appkit.SecondaryLabel("")
	t.holder = appkit.NewCanvas(nil)
	appkit.SetCanvasFocusable(t.holder, true)

	for _, v := range []objc.ID{t.bar, t.pane.View} {
		appkit.UseAutoLayout(v)
		objc.Msg(t.holder, "addSubview:", v)
	}

	appkit.AddCenteredWrapping(t.holder, t.message, inspectorCenteredInset)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(t.bar, "topAnchor"), appkit.Anchor(t.holder, "topAnchor"), 0),
		appkit.Equal(appkit.Anchor(t.bar, "leadingAnchor"), appkit.Anchor(t.holder, "leadingAnchor"), inspectorInset),
		appkit.Equal(appkit.Anchor(t.bar, "trailingAnchor"), appkit.Anchor(t.holder, "trailingAnchor"), -inspectorInset),
		appkit.Equal(appkit.Anchor(t.pane.View, "topAnchor"), appkit.Anchor(t.bar, "bottomAnchor"), 6),
		appkit.Equal(appkit.Anchor(t.pane.View, "leadingAnchor"), appkit.Anchor(t.holder, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(t.pane.View, "trailingAnchor"), appkit.Anchor(t.holder, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(t.pane.View, "bottomAnchor"), appkit.Anchor(t.holder, "bottomAnchor"), 0),
	)
	appkit.SetHidden(t.holder, true)
	p.showPartitionsMessage("")

	return t.holder
}

// PartitionsPane is the Partitions tab's results pane.
func (p *InspectorPane) PartitionsPane() *ResultsPane { return p.parts.pane }

// PartitionsState is what the Partitions tab shows (smoke checks): its
// message ("" when a listing shows), the pop-up's tables and the chosen
// one, and the source line.
func (p *InspectorPane) PartitionsState() (message string, tables []string, chosen int, source string) {
	t := p.parts
	if !objc.Send[bool](t.message, "isHidden") {
		message = objc.GoString(objc.Msg(t.message, "stringValue"))
	}

	if plan := t.plans.peek(t.forID); plan != nil {
		for _, tg := range plan.targets {
			tables = append(tables, tg.Table.String())
		}

		chosen = plan.chosen
	}

	return message, tables, chosen, objc.GoString(objc.Msg(t.source, "stringValue"))
}

// PartitionsPicker is the pop-up of a view's base tables (smoke checks).
func (p *InspectorPane) PartitionsPicker() objc.ID { return p.parts.picker }

// showPartitionsMessage shows text in place of the listing ("": the
// listing shows). The refresh button stays, so a failed search can run
// again.
func (p *InspectorPane) showPartitionsMessage(text string) {
	t := p.parts
	appkit.SetString(t.message, text)
	appkit.SetHidden(t.message, text == "")
	appkit.SetHidden(t.pane.View, text != "")
	appkit.SetHidden(t.picker, text != "" || objc.Send[int64](t.picker, "numberOfItems") < 2)
	appkit.SetHidden(t.source, text != "")
}

// resetPartitions forgets the shown object: the next showing of the tab
// plans again (from the plans kept, when there is one).
func (p *InspectorPane) resetPartitions() {
	t := p.parts
	if t.stop != nil {
		t.stop()
		t.stop = nil
	}

	t.gen++
	t.forID = ""
	t.pane.Reset() // the run stays in t.runs, which owns it
	p.showPartitionsMessage("")
}

// forgetPartitions drops what the tab keeps of the object id: the next
// showing finds its tables and lists them again.
func (p *InspectorPane) forgetPartitions(id string) {
	t := p.parts
	if t.forID == id {
		p.resetPartitions()
	}

	t.plans.drop(id)
	t.runs.dropWhere(func(k string) bool { return strings.HasPrefix(k, id+"\x00") })
}

// closePartitions releases every listing kept (window closed).
func (p *InspectorPane) closePartitions() {
	p.resetPartitions()
	p.parts.pane.releaseShades()
	p.parts.runs.clear()
	p.parts.plans.clear()
}

// preparePartitions shows the current object's partitions: its tables
// from the plan kept, or found off the main thread, then the chosen
// table's listing.
func (p *InspectorPane) preparePartitions() {
	t := p.parts
	id := p.current.FullID()

	if p.table == nil || t.forID == id {
		return // metadata is loading (layoutLoaded shows the tab again), or shown
	}

	rn := p.runner()
	if rn == nil || p.host.app == nil {
		return
	}

	t.forID = id
	t.gen++

	if !t.armed {
		p.showPartitionsMessage(partitionsWaiting)

		return
	}

	if plan, ok := t.plans.get(id); ok {
		p.showPartitionPlan(plan)

		return
	}

	base, err := p.host.app.previewRequest(p.table.Location)
	if err != nil {
		p.showPartitionsMessage(err.Error())

		return
	}

	if p.table.Type == "VIEW" { // a materialized view lists its own
		p.showPartitionsMessage(partitionsFinding)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.stop = cancel
	gen, ref, meta := t.gen, p.current.ObjectRef(), p.table

	go func() {
		defer cancel()

		targets, err := rn.PartitionTargets(ctx, ref, meta, base)

		p.post(func() {
			if gen != t.gen {
				return
			}

			t.stop = nil

			if err != nil {
				p.showPartitionsMessage(partitionsErrorText(err))

				return
			}

			plan := &partitionPlan{targets: targets}
			t.plans.put(id, plan)
			p.showPartitionPlan(plan)
		})
	}()
}

// partitionsErrorText is what the tab says when it has no tables.
func partitionsErrorText(err error) string {
	switch {
	case errors.Is(err, app.ErrNotPartitioned):
		_, why, _ := strings.Cut(err.Error(), app.ErrNotPartitioned.Error()+": ")

		return "No partitions: " + why + "."
	case errors.Is(err, context.DeadlineExceeded):
		return "Finding the tables this view reads took longer than " + app.PartitionPlanTimeout.String() + "."
	default:
		pr := app.Explain(err)
		if pr.Detail == "" || pr.Summary() == pr.Detail {
			return pr.Summary()
		}

		return pr.Summary() + ": " + pr.Detail
	}
}

// showPartitionPlan fills the pop-up with plan's tables and shows the
// chosen one's listing.
func (p *InspectorPane) showPartitionPlan(plan *partitionPlan) {
	t := p.parts
	items := p.partitionPickerItems(plan)

	appkit.SetPopUpMenu(t.picker, items, plan.chosen)
	p.showPartitionsOf(plan.targets[plan.chosen])
}

func (p *InspectorPane) partitionPickerItems(plan *partitionPlan) []appkit.MenuItem {
	items := make([]appkit.MenuItem, len(plan.targets))

	for i, tg := range plan.targets {
		title := tg.Table.String()
		if tg.Column != "" {
			title += " · " + tg.Column
		}

		idx := i
		items[i] = appkit.MenuItem{
			Title:   title,
			Checked: func() bool { return idx == plan.chosen },
			Run: func() {
				if p.parts.plans.peek(p.current.FullID()) == plan && plan.chosen != idx {
					plan.chosen = idx
					appkit.SetPopUpMenu(p.parts.picker, p.partitionPickerItems(plan), plan.chosen)
					p.showPartitionsOf(plan.targets[idx])
				}
			},
		}
	}

	return items
}

// PopUpPartitionsPicker opens the base-table picker menu for a View over
// multiple partitioned tables.
func (p *InspectorPane) PopUpPartitionsPicker() bool {
	if p == nil || p.parts == nil || p.parts.picker == objc.Nil {
		return false
	}

	plan := p.parts.plans.peek(p.parts.forID)
	if plan == nil || len(plan.targets) <= 1 {
		return false
	}

	appkit.PopUpMenu(p.parts.picker, p.partitionPickerItems(plan))

	return true
}

// showPartitionsOf shows target's listing: the one kept, unless it
// failed, or a new one.
func (p *InspectorPane) showPartitionsOf(target app.PartitionTarget) {
	t := p.parts
	key := t.forID + "\x00" + target.Table.String()
	snap := p.host.app.partitionSnapshot()

	p.showPartitionsMessage("")
	appkit.SetString(t.source, partitionsSource(target, snap))

	if r, ok := t.runs.get(key); ok {
		if st := r.Snapshot().State; st != app.RunFailed && st != app.RunCancelled {
			t.pane.ShowShared(r, nil) // t.runs owns it
			t.pane.ShowStyles(partitionStyles())

			return
		}

		t.runs.drop(key)
	}

	rn := p.runner()
	if rn == nil || p.table == nil {
		return
	}

	base, err := p.host.app.previewRequest(p.table.Location)
	if err != nil {
		p.showPartitionsMessage(err.Error())

		return
	}

	r := rn.Partitions(target, base, snap)
	t.runs.put(key, r)
	t.pane.ShowShared(r, nil)
	t.pane.ShowStyles(partitionStyles())
}

// partitionStyles are the listing's default formats: its row counts as
// whole numbers with grouped digits, its sizes in whole byte units
// (0 decimals). They last while the listing shows; the Format and
// Precision menus change them as on any grid.
func partitionStyles() colstyle.Styles {
	var s colstyle.Styles

	set := func(cols []string, f colstyle.Format) {
		for _, c := range cols {
			s, _, _ = s.With(c, colstyle.Style{Format: f}) // a few short names: within the limits
		}
	}

	set(app.PartitionRowColumns, colstyle.Format{Kind: colstyle.FormatQuantity})
	set(app.PartitionByteColumns, colstyle.Format{Kind: colstyle.FormatBytes, Precision: colstyle.Decimals(0)})

	return s
}

// partitionsSource says where target's listing comes from.
func partitionsSource(target app.PartitionTarget, snap app.PartitionSnapshot) string {
	switch {
	case target.Readable:
		return partitionsSchemaSource
	case snap.ID != "":
		return "From " + snap.ID + ": you cannot read this table"
	default:
		return "You cannot read this table"
	}
}

// RefreshPartitions lists the shown table's partitions again, or looks
// for a view's tables again when that failed.
func (p *InspectorPane) RefreshPartitions() {
	t := p.parts
	t.armed = true
	id := t.forID

	if id == "" {
		return
	}

	plan, ok := t.plans.get(id)
	if !ok {
		t.forID = ""
		p.preparePartitions()

		return
	}

	target := plan.targets[plan.chosen]
	t.pane.Reset()
	t.runs.drop(t.forID + "\x00" + target.Table.String())
	p.showPartitionsOf(target)
}

// partitionSnapshot is the copy of INFORMATION_SCHEMA.PARTITIONS the
// user file names ([ui.catalog] information_schema_partitions_table).
func (a *App) partitionSnapshot() app.PartitionSnapshot {
	o := bqconfig.DefaultLSPOptions()
	a.catalogIndexInput().Settings.ApplyLSP(o)

	return app.PartitionSnapshotOf(o)
}

// Titles of the listing's Query Partition(s) item, by the rows it reads.
const (
	queryPartitionTitle  = "Query Partition"
	queryPartitionsTitle = "Query Partitions"
)

// partitionsMenu is the listing's own context menu item for a
// right-click on line row: Query Partition for one row, Query Partitions
// for a selection of several. It reads only the selection's size.
func (p *InspectorPane) partitionsMenu(row int) []appkit.MenuItem {
	if p.editorShell() == nil || p.parts.plans.peek(p.parts.forID) == nil {
		return nil
	}

	n := 1

	sel := p.parts.pane.Table.Selection()
	if sel.Contains(row) {
		n = sel.Count()
	}

	sel.Close()

	title := queryPartitionTitle
	if n > 1 {
		title = queryPartitionsTitle
	}

	return []appkit.MenuItem{{Title: title, Symbol: "magnifyingglass", Run: func() { p.QueryPartitions(row) }}}
}

// QueryPartitions writes a query of the partitions selected in the
// listing, or of line row's when it lies outside the selection: into the
// editor's statement at the cursor when that statement only reads the
// same table (SELECT * FROM it), else as a new statement at the end. A
// table whose metadata cannot be read has its partition column read once
// from the copy of INFORMATION_SCHEMA.PARTITIONS, off the main thread. A
// selection it cannot filter is refused in the status bar.
func (p *InspectorPane) QueryPartitions(row int) {
	p.queryPartitions(row, false)
}

// QueryPartitionsInNewQuery writes a query of the selected partitions (or of
// line row's when outside the selection) into a brand-new query and focuses
// the editor.
func (p *InspectorPane) QueryPartitionsInNewQuery(row int) {
	p.queryPartitions(row, true)
}

func (p *InspectorPane) queryPartitions(row int, newQuery bool) {
	t := p.parts
	sh := p.editorShell()
	plan := t.plans.peek(t.forID)

	if sh == nil || plan == nil || p.table == nil {
		return
	}

	picks, err := p.partitionPicks(row)
	if err != nil {
		p.notifyPartitionQuery(err)

		return
	}

	i := plan.chosen
	target := plan.targets[i]

	listed, known := plan.columns[i]
	snap := p.host.app.partitionSnapshot()

	if target.Column != "" || known || snap.ID == "" {
		p.queryPartitionsOf(sh, plan, i, picks, listed, newQuery)

		return
	}

	rn := p.runner()
	if rn == nil {
		return
	}

	base, err := p.host.app.previewRequest(p.table.Location)
	if err != nil {
		p.notifyPartitionQuery(err)

		return
	}

	sh.status("Reading the partition column of " + target.Table.String() + " from " + snap.ID + "…")

	id := t.forID

	go func() {
		col, err := rn.CopyPartitionColumn(context.Background(), target, base, snap)

		p.post(func() {
			if t.forID != id || t.plans.peek(id) != plan || plan.chosen != i {
				return // the tab moved on
			}

			if err != nil {
				p.notifyPartitionQuery(err)

				return
			}

			if plan.columns == nil {
				plan.columns = make(map[int]app.PartitionColumn)
			}

			plan.columns[i] = col
			p.queryPartitionsOf(sh, plan, i, picks, col, newQuery)
		})
	}()
}

// queryPartitionsOf writes the query of picks in plan's table i, whose
// partition column a copy names as listed (zero: none or not needed).
func (p *InspectorPane) queryPartitionsOf(sh *Shell, plan *partitionPlan, i int, picks []app.PartitionPick,
	listed app.PartitionColumn, newQuery bool,
) {
	table, col, err := app.PartitionQuerySource(p.current.ObjectRef(), p.table, plan.targets[i], listed)

	var where string
	if err == nil {
		where, err = app.PartitionWhere(col, picks)
	}

	if err != nil {
		p.notifyPartitionQuery(err)

		return
	}

	if newQuery {
		query := app.PartitionQuerySQL(table, where, sh.printOptions())
		sh.OpenSQLInNewQuery(table.Table, query)
		objc.Msg(sh.Window, "makeKeyAndOrderFront:", objc.Nil)
		sh.Editor.Focus()

		return
	}

	sh.addPartitionQuery(table, where)
}

// notifyPartitionQuery says in the status bar why Query Partitions
// wrote nothing.
func (p *InspectorPane) notifyPartitionQuery(err error) {
	msg := err.Error()
	p.host.notifyError(strings.ToUpper(msg[:1]) + msg[1:] + ".")
}

// partitionPicks reads the partitions of the selected listing lines (or
// of line row alone, outside the selection).
func (p *InspectorPane) partitionPicks(row int) ([]app.PartitionPick, error) {
	pane := p.parts.pane
	label := pane.ColumnIndex("partition")

	if pane.grid == nil || label < 0 {
		return nil, fmt.Errorf("%w: the listing has not loaded", app.ErrPartitionQuery)
	}

	lines := []int{row}

	sel := pane.Table.Selection()
	if sel.Contains(row) {
		// A listing has at most app.MaxPartitionRows lines.
		lines = sel.Rows(0, make([]int, 0, app.MaxPartitionRows))
	}

	sel.Close()

	var picks []app.PartitionPick

	for _, l := range lines {
		c, pos, err := pane.grid.Cell(pane.gridLine(int64(l)), label)
		if err != nil || c.Kind != results.Value || len(picks) > 0 && picks[len(picks)-1].Row == pos.Row {
			continue // a row's later line
		}

		v, _ := c.V.(string)
		picks = append(picks, app.PartitionPick{Row: pos.Row, Label: v})
	}

	return picks, nil
}

// addPartitionQuery writes the filter where on table into the editor:
// into the statement at the cursor when it only reads table (SELECT *
// FROM table, as the explorer's Query writes it), else as a new query at
// the end, formatted either way. The statement is found and the SQL
// formatted off the main thread; an edit the editor refuses (the text
// changed meanwhile) appends instead.
func (s *Shell) addPartitionQuery(table bq.TableRef, where string) {
	doc, tab, uri := s.Workspace.DocKey(), s.Workspace.Tab(), s.Editor.ActiveURI()
	project := s.Editor.Configured().DefaultProject

	focus := func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil) // from an inspector window too
		s.Editor.Focus()
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), statementTimeout)
		defer cancel()

		opts := s.printOptions()

		var (
			cand  editor.Candidate
			found bool
		)

		if strings.TrimSpace(tab.SQL) != "" && uri != "" {
			cand, found = s.partitionEdit(ctx, uri, tab, table, project, where, opts)
		}

		// Also the fallback when the editor refuses the edit.
		query := app.PartitionQuerySQL(table, where, opts)

		s.main(func() {
			if s.Workspace.DocKey() != doc {
				s.status("Query not changed: another query opened meanwhile.")

				return
			}

			appendNew := func() {
				s.Editor.AppendText(query)
				focus()
			}

			if !found {
				appendNew()

				return
			}

			s.Editor.ApplyEdits(doc, []editor.Candidate{cand}, func(a editor.EditsApplied) {
				if !a.OK {
					appendNew()

					return
				}

				focus()
				s.status("Added the partition filter to the query.")
			})
		})
	}()
}

// partitionEdit is the edit that puts the filter where on table into the
// statement at tab's cursor, formatted with opts, when that statement only
// reads table; found is false otherwise. It waits for the editor's
// statements, so it runs off the main thread.
func (s *Shell) partitionEdit(ctx context.Context, uri string, tab store.Tab, table bq.TableRef, project, where string,
	opts *formatter.PrintOptions,
) (editor.Candidate, bool) {
	sts, err := s.Editor.Bridge.Statements(ctx, uri)
	if err != nil {
		return editor.Candidate{}, false
	}

	st, ok := editor.StatementAt(sts, tab.SQL, tab.CursorLine, tab.CursorCol)
	if !ok {
		return editor.Candidate{}, false
	}

	text, ok := app.AddPartitionWhere(st.Text, table, project, where, opts)
	if !ok {
		return editor.Candidate{}, false
	}

	return editor.Candidate{
		Range: st.Range, Text: st.Text,
		Edits: []editor.TextEdit{{Range: st.Range, Text: text}},
	}, true
}
