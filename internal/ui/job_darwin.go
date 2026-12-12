//go:build darwin

package ui

import (
	"context"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// The Job tab's texts before anything ran, and for a run without a job.
const (
	jobPaneEmpty = "Run a query to see its job information."
	jobPaneNoJob = "This run has no BigQuery job (previews read tables directly)."
)

// JobPane shows "Job information" for the current run.
type JobPane struct {
	View    objc.ID
	Outline *appkit.Outline

	be     app.JobsBackend
	fmt    app.Formatter
	src    *detailsSource
	fit    *columnFit
	note   objc.ID
	gen    int
	cancel context.CancelFunc // cancels the last GetJob fetch
	post   func(func())       // the window's main-thread dispatch (Shell.main)
	// shell is the window, for the SQL row's menu (nil: built alone).
	shell *Shell
}

func newJobPane(be app.JobsBackend, post func(func())) *JobPane {
	p := &JobPane{be: be, src: &detailsSource{post: post}, post: post}
	p.Outline = appkit.NewOutline(p.src, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "key", Title: "Property", Width: 140, MinWidth: 70},
			{ID: "value", Title: "Value", Width: 280, MinWidth: 100},
		},
		AutomaticRowHeights: true,
		NoHorizontalScroll:  true,
		OnExpanded:          func(uint64) { p.fit.Soon() },
		OnCollapse:          func(uint64) { p.fit.Soon() },
		Menu:                p.menu,
	})
	p.fit = newColumnFit(p.Outline, post, detailsFitOptions)
	p.note = appkit.SecondaryLabel(jobPaneEmpty)

	p.View = appkit.NewView()
	appkit.AddFilling(p.View, p.Outline.Scroll, 0)
	appkit.AddCenteredWrapping(p.View, p.note, 16)
	appkit.SetHidden(p.Outline.Scroll, true)

	return p
}

// SetPricing sets the slot-time price and currency shown in Statistics.
func (p *JobPane) SetPricing(pr app.Pricing) { p.fmt.Pricing = pr }

// ShowJob loads and displays a job (main thread).
func (p *JobPane) ShowJob(ref bq.JobRef) {
	gen, f := p.loading(), p.fmt
	fetchCtx, fetchCancel := context.WithCancel(context.Background())
	p.cancel = fetchCancel

	go func() {
		ctx, cancel := context.WithTimeout(fetchCtx, metadataTimeout)
		defer cancel()

		job, err := p.be.GetJob(ctx, ref)
		p.format(f, gen, job, err)
	}()
}

// ShowJobDetails displays a job already fetched (a run's last job
// snapshot), without asking BigQuery again (main thread).
func (p *JobPane) ShowJobDetails(job *bigquery.Job) {
	gen, f := p.loading(), p.fmt

	go p.format(f, gen, job, nil)
}

// ShowSections displays sections made without a job (a statement
// group's summary).
func (p *JobPane) ShowSections(sections []app.Section) { p.apply(p.loading(), sections, nil) }

// ShowJobResult displays an already-fetched job or error (sharing a single
// GetJob RPC with InspectorPane).
func (p *JobPane) ShowJobResult(job *bigquery.Job, err error) {
	gen, f := p.loading(), p.fmt
	if err != nil {
		p.apply(gen, nil, err)

		return
	}

	go p.format(f, gen, job, nil)
}

func (p *JobPane) cancelFetch() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
}

// Close cancels any in-flight GetJob fetch when the owning window closes.
// A Format SQL result that lands later is dropped too (src.gen).
func (p *JobPane) Close() {
	p.cancelFetch()
	p.gen++
	p.src.gen++
}

func (p *JobPane) loading() int {
	p.cancelFetch()
	p.gen++

	appkit.SetString(p.note, "Loading job information…")
	appkit.SetHidden(p.note, false)
	appkit.SetHidden(p.Outline.Scroll, true)

	return p.gen
}

// format builds job's sections off the main thread (formatting and
// highlighting the SQL can take a while), then shows them.
func (p *JobPane) format(f app.Formatter, gen int, job *bigquery.Job, err error) {
	var sections []app.Section
	if err == nil {
		sections = f.JobSections(job)
	}

	p.post(func() { p.apply(gen, sections, err) })
}

func (p *JobPane) menu(item uint64) []appkit.MenuItem {
	r, ok := p.src.rows[item]
	if !ok {
		return nil
	}

	if r.Body != nil {
		return p.src.sqlMenu(item, p.shell, redrawDetails(p.Outline, p.fit))
	}

	if r.Table != nil && p.shell != nil {
		return p.shell.tableMenu(*r.Table)
	}

	return []appkit.MenuItem{{Title: "Copy Value", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(r.Value) }}}
}

// Clear shows the placeholder (runs without a job, e.g. previews).
func (p *JobPane) Clear(msg string) {
	p.cancelFetch()
	p.gen++
	appkit.SetString(p.note, msg)
	appkit.SetHidden(p.note, false)
	appkit.SetHidden(p.Outline.Scroll, true)
}

// Rows reports visible rows (smoke checks).
func (p *JobPane) Rows() int64 { return p.Outline.Rows() }

// NoteView returns the placeholder note label (smoke checks).
func (p *JobPane) NoteView() objc.ID { return p.note }

func (p *JobPane) apply(gen int, sections []app.Section, err error) {
	if gen != p.gen {
		return
	}

	if err != nil {
		appkit.SetString(p.note, "Could not load the job: "+err.Error())

		return
	}

	p.src.set(sections)
	p.Outline.Reload(0)
	p.Outline.Expand(0, true)
	appkit.SetHidden(p.note, true)
	appkit.SetHidden(p.Outline.Scroll, false)
	p.fit.Fit(true)
}
