//go:build darwin

package ui

import (
	"context"
	"errors"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// Menu titles and paths for adding derived columns to the right.
const (
	AddColumnMenuTitle = "Add Column to Right"
	AddRollingMeanPath = AddColumnMenuTitle + appkit.MenuPathSep + "Rolling Mean…"
	AddRollingMaxPath  = AddColumnMenuTitle + appkit.MenuPathSep + "Rolling Max…"
	AddAccSumPath      = AddColumnMenuTitle + appkit.MenuPathSep + "Acc. Sum"
	AddECDFPath        = AddColumnMenuTitle + appkit.MenuPathSep + "ECDF"
)

// ColumnDeriver runs derived-column queries over a finished job's result table.
type ColumnDeriver interface {
	DeriveBase() (app.DeriveRequest, error)
	PrepareDerive(ctx context.Context, req app.DeriveRequest) (bq.QueryRequest, error)
	StartDerive(base *app.Run, q bq.QueryRequest) *app.Run
}

type resultDerive struct {
	gen       int
	preparing bool
	alias     string
	spec      sqlorder.ExtendSpec
	srcFmt    colstyle.Format
	cancel    context.CancelFunc
	job       *app.Run
	jobSnap   app.RunSnapshot
	pop       *derivePopover
}

func (d *resultDerive) release() {
	if d.pop != nil {
		d.pop.release()
		d.pop = nil
	}
}

func (d *resultDerive) rescaleUI() {
	if d.pop != nil {
		d.pop.rescaleUI()
	}
}

// DerivePending reports whether a derived-column dry-run or job is active.
func (p *ResultsPane) DerivePending() bool {
	return p.derive.preparing || p.derive.job != nil
}

// CancelDerive cancels any in-flight derived-column dry-run or job.
func (p *ResultsPane) CancelDerive() {
	p.stopDerive()
	p.setStatus()

	if p.OnDeriveState != nil {
		p.OnDeriveState()
	}
}

func (d *resultDerive) clearJob() {
	d.job = nil
	d.jobSnap = app.RunSnapshot{}
	d.alias = ""
	d.spec = sqlorder.ExtendSpec{}
	d.srcFmt = colstyle.Format{}
}

func (p *ResultsPane) stopDerive() {
	p.derive.gen++
	p.derive.preparing = false

	if p.derive.cancel != nil {
		p.derive.cancel()
		p.derive.cancel = nil
	}

	j := p.derive.job
	p.derive.clearJob()

	if j != nil {
		j.Release()
	}
}

func (p *ResultsPane) dropDerive() {
	p.stopDerive()

	if p.derive.pop != nil {
		p.derive.pop.close()
	}
}

func (p *ResultsPane) deriveStatus() string {
	if !p.DerivePending() || p.derive.alias == "" {
		return ""
	}

	text := "adding " + p.derive.alias + "…"
	if p.derive.job != nil {
		text += " " + seconds(p.derive.jobSnap.Elapsed)
	}

	return text
}

func (p *ResultsPane) addColumnMenuItem(i int) appkit.MenuItem {
	it := appkit.MenuItem{Title: AddColumnMenuTitle, Symbol: "tablecells.badge.ellipsis"}
	if i < 0 || i >= len(p.cols) {
		return it
	}

	col := p.cols[i]
	if col.Repeated || !col.Numeric() {
		return it
	}

	if p.Deriver == nil || p.snap.State != app.RunDone {
		return it
	}

	if namedColumn(p.cols, col.Name) < 0 {
		it.Submenu = &appkit.Menu{Items: []appkit.MenuItem{{Title: "Column name is ambiguous"}}}

		return it
	}

	rows, _, _ := p.baseGrid().Size()
	pr := p.sort.probe

	ok, reason := app.DeriveEligibility(app.TierInput{
		Rows: rows, Total: p.snap.TotalRows, Complete: p.allLoaded(), Kind: p.snap.Kind,
		Col: col, Dest: p.snap.ResultTable, DestKnown: pr.known, DestGone: pr.res.Gone, DestRows: pr.res.Rows,
	})
	if !ok {
		if reason != "" {
			it.Submenu = &appkit.Menu{Items: []appkit.MenuItem{{Title: reason}}}
		}

		return it
	}

	it.Submenu = &appkit.Menu{Items: []appkit.MenuItem{
		{Title: "Rolling Mean…", Run: func() { p.triggerDerive(i, sqlorder.ExtendRollingMean) }},
		{Title: "Rolling Max…", Run: func() { p.triggerDerive(i, sqlorder.ExtendRollingMax) }},
		{Title: "Acc. Sum", Run: func() { p.triggerDerive(i, sqlorder.ExtendAccSum) }},
		{Title: "ECDF", Run: func() { p.triggerDerive(i, sqlorder.ExtendECDF) }},
	}}

	return it
}

func (p *ResultsPane) triggerDerive(colIdx int, kind sqlorder.ExtendKind) {
	if p.Deriver == nil || p.run == nil || colIdx < 0 || colIdx >= len(p.cols) {
		return
	}

	col := p.cols[colIdx]
	colPath := strings.Split(col.Name, ".")
	colNames := p.colNames()

	sql := runSQL(p.shownSnap())
	if p.OnInferOrderBy != nil {
		if docSQL := p.OnInferOrderBy(); docSQL != "" {
			sql = docSQL
		}
	}

	activeOrder := p.activeGridOrderText()

	p.derive.gen++
	gen := p.derive.gen
	run := p.run

	go func() {
		inferred := sqlorder.InferOrderBy(sql, colNames)
		if inferred == "" {
			inferred = activeOrder
		}

		var items []sqlorder.OrderItem
		if inferred != "" && (kind == sqlorder.ExtendAccSum || kind == sqlorder.ExtendECDF) {
			parsed, err := sqlorder.ParseOrderBy(inferred, colNames)
			if err == nil {
				items = parsed
			}
		}

		p.post(func() {
			if p.derive.gen != gen || p.run != run {
				return
			}

			p.handleDeriveChoice(colIdx, col.Name, colPath, colNames, kind, inferred, items)
		})
	}()
}

func (p *ResultsPane) handleDeriveChoice(colIdx int, colName string, colPath, colNames []string, kind sqlorder.ExtendKind, inferred string, items []sqlorder.OrderItem) {
	switch kind {
	case sqlorder.ExtendRollingMean, sqlorder.ExtendRollingMax:
		title := "Rolling Mean — " + colName
		if kind == sqlorder.ExtendRollingMax {
			title = "Rolling Max — " + colName
		}

		p.openDerivePopover(colIdx, title, inferred, true, colNames, func(winSize int, ord []sqlorder.OrderItem) {
			p.startDerive(colIdx, sqlorder.ExtendSpec{
				Kind: kind, ColPath: colPath, WindowSize: winSize, OrderBy: ord,
			})
		})
	case sqlorder.ExtendAccSum:
		if len(items) > 0 {
			p.startDerive(colIdx, sqlorder.ExtendSpec{
				Kind: kind, ColPath: colPath, OrderBy: items,
			})

			return
		}

		p.openDerivePopover(colIdx, "Acc. Sum — "+colName, "", false, colNames, func(_ int, ord []sqlorder.OrderItem) {
			p.startDerive(colIdx, sqlorder.ExtendSpec{
				Kind: kind, ColPath: colPath, OrderBy: ord,
			})
		})
	case sqlorder.ExtendECDF:
		if len(items) == 0 {
			items = []sqlorder.OrderItem{sqlorder.OrderItemForPath(colPath, false)}
		}

		p.startDerive(colIdx, sqlorder.ExtendSpec{
			Kind: kind, ColPath: colPath, OrderBy: items,
		})
	}
}

func (p *ResultsPane) openDerivePopover(colIdx int, title, inferred string, showWindow bool, colNames []string, onConfirm func(int, []sqlorder.OrderItem)) {
	if p.derive.pop == nil {
		p.derive.pop = &derivePopover{p: p}
	}

	p.derive.pop.open(colIdx, title, inferred, showWindow, colNames, onConfirm)
}

func (p *ResultsPane) activeGridOrderText() string {
	if p.sort.key.On && p.sort.key.Col >= 0 && p.sort.key.Col < len(p.cols) {
		path := strings.Split(p.cols[p.sort.key.Col].Name, ".")

		return sqlorder.OrderItemForPath(path, p.sort.key.Desc).Format(false)
	}

	return ""
}

func (p *ResultsPane) colNames() []string {
	names := make([]string, len(p.cols))
	for i, c := range p.cols {
		names[i] = c.Name
	}

	return names
}

func (p *ResultsPane) startDerive(srcColIdx int, spec sqlorder.ExtendSpec) {
	if p.Deriver == nil || p.run == nil || p.snap.Job == nil || p.snap.ResultTable == nil {
		return
	}

	req, err := p.Deriver.DeriveBase()
	if err != nil {
		p.fail("Could not add column", err)

		return
	}

	srcFmt := p.styleOf(srcColIdx).Format

	p.stopDerive()

	spec.Alias = sqlorder.DeriveAlias(spec.Kind, spec.ColPath, spec.WindowSize, p.colNames())
	req.Job, req.Table, req.Spec = *p.snap.Job, *p.snap.ResultTable, spec

	p.derive.gen++
	gen := p.derive.gen
	ctx, cancel := context.WithCancel(context.Background())
	p.derive.cancel = cancel
	p.derive.preparing = true
	p.derive.alias = spec.Alias
	req.Confirm = func(billed int64) bool { return p.confirmDeriveCost(ctx, billed) }

	srcRun := p.run
	drv := p.Deriver

	p.setStatus()

	if p.OnDeriveState != nil {
		p.OnDeriveState()
	}

	go func() {
		q, err := drv.PrepareDerive(ctx, req)

		p.post(func() { p.deriveReady(gen, srcRun, srcFmt, spec, q, err) })
	}()
}

func (p *ResultsPane) deriveReady(gen int, srcRun *app.Run, srcFmt colstyle.Format, spec sqlorder.ExtendSpec, q bq.QueryRequest, err error) {
	if gen != p.derive.gen || srcRun != p.run {
		return
	}

	p.derive.cancel = nil
	p.derive.preparing = false

	if err != nil {
		p.derive.clearJob()
		p.deriveFailed(err)
		p.setStatus()

		if p.OnDeriveState != nil {
			p.OnDeriveState()
		}

		return
	}

	p.derive.spec = spec
	p.derive.srcFmt = srcFmt
	run := p.Deriver.StartDerive(p.run, q)
	p.derive.job = run
	p.setStatus()

	if p.OnDeriveState != nil {
		p.OnDeriveState()
	}

	p.deriveUpdate(run)
}

func (p *ResultsPane) applyDerivedStyle(srcFmt colstyle.Format, spec sqlorder.ExtendSpec) {
	if spec.Kind == sqlorder.ExtendECDF {
		st := colstyle.Style{Format: colstyle.Format{Kind: colstyle.FormatPercent}}
		if p.colouredCount() < colstyle.MaxBackgroundColumns {
			st.Background = colstyle.Background{Kind: colstyle.BackgroundMinAvgMax}
		}

		p.setStyleByName(spec.Alias, st)

		return
	}

	if srcFmt != (colstyle.Format{}) {
		p.setStyleByName(spec.Alias, colstyle.Style{Format: srcFmt})
	}
}

func (p *ResultsPane) deriveUpdate(r *app.Run) {
	if r != p.derive.job {
		return
	}

	snap := r.Snapshot()
	p.derive.jobSnap = snap

	switch snap.State {
	case app.RunFailed, app.RunCancelled:
		p.derive.clearJob()
		r.Release()

		if snap.State == app.RunFailed {
			p.deriveFailed(app.DeriveFailure(snap.Err))
		}

		p.setStatus()

		if p.OnDeriveState != nil {
			p.OnDeriveState()
		}

		return
	case app.RunRunning, app.RunFetching, app.RunDone:
	}

	g := snap.Grid
	if g == nil {
		if snap.State == app.RunDone {
			p.derive.clearJob()
			r.Release()
		}

		p.setStatus()

		if p.OnDeriveState != nil {
			p.OnDeriveState()
		}

		return
	}

	_, lines, _ := g.Size()
	if lines > 0 || snap.State == app.RunDone {
		p.promoteDerived(r, snap, g, lines)

		return
	}

	p.setStatus()
}

func (p *ResultsPane) promoteDerived(r *app.Run, snap app.RunSnapshot, g *results.Grid, lines int64) {
	prevID := 0
	if p.run != nil {
		prevID = p.run.Snapshot().ID
	}

	spec, srcFmt := p.derive.spec, p.derive.srcFmt
	p.derive.clearJob()

	p.dropSort()
	p.dropRun()

	p.run = r
	p.release = r.Release
	p.snap = snap
	p.grid = g
	p.cols = g.Columns()
	p.lines = lines
	p.fontSize = p.Table.FontSize()
	p.problem = false
	p.bannerID, p.noteID = 0, 0

	p.Banner.Hide()
	p.sample.Set("")
	appkit.SetHidden(p.Table.Scroll, len(p.cols) == 0)
	appkit.SetHidden(p.empty, len(p.cols) > 0)

	p.src.forget()
	p.Table.SetColumns(p.columns())
	p.Table.Reload()
	p.applyDerivedStyle(srcFmt, spec)
	p.applyStyles()
	p.startQueryOrder()
	p.SyncExportButton()
	p.setStatus()
	p.tick()

	if p.OnDerivePromote != nil {
		p.OnDerivePromote(prevID, r)
	}

	if p.OnDeriveEdit != nil {
		p.OnDeriveEdit(spec)
	}

	if p.OnDeriveState != nil {
		p.OnDeriveState()
	}
}

func (p *ResultsPane) deriveFailed(err error) {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, app.ErrDeriveDeclined):
	case errors.Is(err, app.ErrResultExpired):
		p.sort.probe.known, p.sort.probe.res = true, app.TableProbe{Gone: true}
		p.notify(app.ReasonExpired)
	default:
		p.fail("Could not add column", err)
	}
}

func (p *ResultsPane) confirmDeriveCost(ctx context.Context, billed int64) bool {
	answer := make(chan bool, 1)

	p.post(func() {
		if ctx.Err() != nil {
			answer <- false

			return
		}

		answer <- p.askDerive(billed)
	})

	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		return false
	}
}

func (p *ResultsPane) askDerive(billed int64) bool {
	if p.confirmDerive != nil {
		return p.confirmDerive(billed)
	}

	return appkit.Confirm("Add column on the server?",
		"About "+app.Bytes(billed)+" will be billed to add this column on the server.",
		"Add", "Cancel") == appkit.AlertFirst
}

// SetDeriveConfirm overrides the server cost confirmation dialog (smoke/tests).
func (p *ResultsPane) SetDeriveConfirm(answer func(billed int64) bool) { p.confirmDerive = answer }
