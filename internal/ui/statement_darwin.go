//go:build darwin

package ui

import (
	"strconv"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/sqlmap"
)

// StatementPane shows the statement a job's plan belongs to, left of the
// execution graph, and boxes the parts of it the selected stage computes.
// Parsing and matching run on the mapper's worker; the main thread only
// sets the text and draws the boxes in view.
type StatementPane struct {
	View objc.ID
	Text *appkit.TextView
	// Fold folds the pane away (graphTab shows an unfold button then).
	Fold objc.ID

	note      objc.ID
	mapper    *app.SQLMapper
	sql       string
	plan      *plan.Plan
	key       uint64 // app.PlanKey of the plan last sent to the mapper
	m         *sqlmap.Map
	stage     int64 // the selected stage; -1 none
	scroll    bool  // scroll to the first box once the stage's boxes arrive
	sqlColors map[app.SQLKind]objc.ID
	onFold    func()
	// The text sits under the note while it shows, else under the title.
	belowNote, belowTitle objc.ID
}

// Statement pane geometry and text.
const (
	statementInset = 8.0
	statementTitle = "Statement"
)

// boxStroke is the boxes' color: the console's amber outline.
var boxStroke objc.ID

func statementStroke() objc.ID {
	if boxStroke == objc.Nil {
		boxStroke = objc.Retain(appkit.SystemColor("systemOrangeColor"))
	}

	return boxStroke
}

// newStatementPane builds the pane; post is the window's main-thread
// dispatch for the mapper's results.
func newStatementPane(post func(func())) *StatementPane {
	p := &StatementPane{mapper: app.NewSQLMapper(orMain(post), nil), stage: -1}
	p.Text = appkit.NewTextView()
	appkit.SetIdentifier(p.Text.View, "statement-text")

	title := appkit.BoldLabel(statementTitle, 12)
	p.Fold = appkit.IconButton(appkit.Icon{Symbol: "sidebar.left"}, "Hide Statement", func() {
		if p.onFold != nil {
			p.onFold()
		}
	})
	p.note = appkit.WrappingLabel("", 11)
	objc.Msg(p.note, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
	appkit.SetIdentifier(p.note, "statement-note")
	appkit.SetHidden(p.note, true)

	p.View = appkit.NewView()

	for _, v := range []objc.ID{title, p.Fold, p.note, p.Text.Scroll} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	in := statementInset
	anchor := appkit.Anchor
	appkit.Activate(
		appkit.Equal(anchor(title, "topAnchor"), anchor(p.View, "topAnchor"), in),
		appkit.Equal(anchor(title, "leadingAnchor"), anchor(p.View, "leadingAnchor"), in),
		appkit.Equal(anchor(p.Fold, "centerYAnchor"), anchor(title, "centerYAnchor"), 0),
		appkit.Equal(anchor(p.Fold, "trailingAnchor"), anchor(p.View, "trailingAnchor"), -in/2),
		appkit.Equal(anchor(p.note, "topAnchor"), anchor(title, "bottomAnchor"), in/2),
		appkit.Equal(anchor(p.note, "leadingAnchor"), anchor(p.View, "leadingAnchor"), in),
		appkit.Equal(anchor(p.note, "trailingAnchor"), anchor(p.View, "trailingAnchor"), -in),
		appkit.Equal(anchor(p.Text.Scroll, "leadingAnchor"), anchor(p.View, "leadingAnchor"), 0),
		appkit.Equal(anchor(p.Text.Scroll, "trailingAnchor"), anchor(p.View, "trailingAnchor"), 0),
		appkit.Equal(anchor(p.Text.Scroll, "bottomAnchor"), anchor(p.View, "bottomAnchor"), 0),
	)

	p.belowNote = objc.Retain(appkit.Equal(anchor(p.Text.Scroll, "topAnchor"), anchor(p.note, "bottomAnchor"), in/2))
	p.belowTitle = objc.Retain(appkit.Equal(anchor(p.Text.Scroll, "topAnchor"), anchor(title, "bottomAnchor"), in/2))

	// Inactive constraints belong to no view: release them with the pane.
	below := []objc.ID{p.belowNote, p.belowTitle}
	objc.Tie(p.View, func() {
		for _, c := range below {
			objc.Release(c)
		}
	})
	p.showNote("")

	return p
}

// SetJob shows the statement of a job's plan (nil: none) and maps the plan
// to it in the background. The text is set only when it changes, and the
// plan is mapped again only when it changes (a running job's polls).
func (p *StatementPane) SetJob(job *bigquery.Job, pl *plan.Plan) {
	sql := ""
	if pl != nil {
		sql = app.StatementSQL(job)
	}

	p.plan = pl

	if sql != p.sql {
		p.sql, p.key, p.m, p.stage = sql, 0, nil, -1
		p.Text.SetSpans(p.spans())
		p.apply()
	}

	if sql == "" {
		p.mapper.Cancel()

		return
	}

	k := app.PlanKey(pl)
	if k == p.key {
		return
	}

	p.key = k
	p.mapper.Map(sql, pl, func(m *sqlmap.Map) {
		p.m = m
		p.apply()
	})
}

// spans colors the statement as the editor does (the first
// app.MaxHighlightBytes; the rest plain).
func (p *StatementPane) spans() []appkit.Span {
	hl := app.HighlightSQL(p.sql)
	out := make([]appkit.Span, len(hl))

	for i, sp := range hl {
		out[i] = appkit.Span{Text: sp.Text, Color: p.sqlColors[sp.Kind]}
	}

	return out
}

// SetColors takes the theme's SQL colors and colors the text again.
func (p *StatementPane) SetColors(sql map[app.SQLKind]objc.ID) {
	p.sqlColors = sql

	if p.sql != "" {
		p.Text.ReplaceSpans(p.spans())
	}
}

// ShowStage boxes what a stage computes and, when none of its boxes is in
// view, scrolls to the first one.
func (p *StatementPane) ShowStage(id int64) {
	p.stage, p.scroll = id, true
	p.apply()
}

// apply draws the selected stage's boxes and the note.
func (p *StatementPane) apply() {
	sb := p.boxes()

	ranges := make([]appkit.Range16, 0, len(sb.Boxes))
	for _, b := range sb.Boxes {
		ranges = append(ranges, appkit.Range16{Start: int(b.Start16), End: int(b.End16)})
	}

	p.Text.SetBoxes(ranges, statementStroke())

	p.showNote(p.noteText(sb))

	if p.scroll && p.m != nil && p.stage >= 0 {
		if !p.Text.CanLayout() {
			return
		}

		p.scroll = false

		if len(ranges) > 0 && !p.Text.BoxInView() {
			p.Text.ScrollToRange(ranges[0])
		}
	}
}

// Revealed restores any scroll offset or stage-box scroll deferred while the
// pane was folded or hidden.
func (p *StatementPane) Revealed() {
	p.Text.RestorePendingScroll()
	if p.scroll {
		p.apply()
	}
}

// showNote shows a note under the title, or hides it and moves the text
// up.
func (p *StatementPane) showNote(note string) {
	objc.Msg(p.note, "setStringValue:", objc.String(note))
	appkit.SetHidden(p.note, note == "")
	on, off := p.belowTitle, p.belowNote
	if note != "" {
		on, off = off, on
	}

	objc.Msg(off, "setActive:", false) // first, so the two never conflict
	objc.Msg(on, "setActive:", true)
}

func (p *StatementPane) boxes() sqlmap.StageBoxes {
	if p.m == nil || p.stage < 0 {
		return sqlmap.StageBoxes{}
	}

	return p.m.Stage(p.stage)
}

// noteText says why boxes are off, how many were left out, or that the
// selected stage matches nothing for sure.
func (p *StatementPane) noteText(sb sqlmap.StageBoxes) string {
	switch {
	case p.m == nil || p.sql == "":
		return ""
	case p.m.Note != "":
		return p.m.Note
	case sb.More > 0:
		return "+" + strconv.Itoa(sb.More) + " more parts not boxed."
	case p.stage >= 0 && len(sb.Boxes) == 0:
		name := "this stage"
		if st, ok := p.plan.Stage(p.stage); ok {
			name = plan.ShortName(st)
		}

		return "Nothing in this statement matches " + name + " with certainty."
	}

	return ""
}

// SQL is the statement shown (smoke checks).
func (p *StatementPane) SQL() string { return p.sql }

// Note is the note shown, "" when hidden (smoke checks).
func (p *StatementPane) Note() string {
	if objc.Send[bool](p.note, "isHidden") {
		return ""
	}

	return objc.GoString(objc.Msg(p.note, "stringValue"))
}

// Mapped reports whether the mapping for the shown plan has arrived
// (smoke checks).
func (p *StatementPane) Mapped() bool { return p.m != nil }

// BoxTexts are the statement texts of the selected stage's boxes, the
// same boxes the overlay draws (smoke checks).
func (p *StatementPane) BoxTexts() []string {
	sb := p.boxes()
	out := make([]string, 0, len(sb.Boxes))

	for _, b := range sb.Boxes {
		out = append(out, p.sql[b.Start:b.End])
	}

	return out
}
