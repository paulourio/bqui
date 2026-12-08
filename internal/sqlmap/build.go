package sqlmap

import (
	"context"
	"errors"
	"strconv"

	"github.com/paulourio/bqui/internal/plan"
)

// Bounds of one map.
const (
	// MaxMapStages bounds the stages one map covers (the graph's own
	// node limit); later stages get no boxes.
	MaxMapStages = 2_000
	// MaxBoxesPerStage bounds one stage's boxes; the rest are counted in
	// StageBoxes.More.
	MaxBoxesPerStage = 256
	// MaxBoxes bounds the boxes of one map; stages past it get none.
	MaxBoxes = 65_536
)

// Kind says what a box covers.
type Kind uint8

// The kinds of boxes. Declaration order also breaks ties when two boxes
// cover the exact same span (spans.go): higher values win so outer
// clauses (e.g. KFilter, KWindow) precede inner KColumn references.
const (
	KTable Kind = iota
	KColumn
	KAggregate
	KFunction
	KGroupBy
	KJoin
	KFilter
	KSort
	KWindow
	KLimit
	KTarget
)

var kindNames = [...]string{"Table", "Column", "Aggregate", "Function", "GroupBy", "Join", "Filter", "Sort", "Window", "Limit", "Target"}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}

	return "Kind(" + strconv.Itoa(int(k)) + ")"
}

// Box is one part of the statement a stage computes.
type Box struct {
	Start, End     int32 // bytes in the statement text
	Start16, End16 int32 // UTF-16 code units, for NSTextView
	Kind           Kind
	Step           int16 // the stage step that drew it
	Weak           bool  // found by name and shape, not traced columns
}

// StageBoxes are one stage's boxes, in source order, none inside another.
type StageBoxes struct {
	Boxes []Box
	More  int // boxes left out past MaxBoxesPerStage
}

// Map holds the boxes of every stage of one plan over one statement.
type Map struct {
	// Note says why boxes are off or partial; "" when the map is
	// complete.
	Note   string
	stages map[int64]StageBoxes
}

// Stage returns a stage's boxes (none for an unknown stage).
func (m *Map) Stage(id int64) StageBoxes {
	if m == nil {
		return StageBoxes{}
	}

	return m.stages[id]
}

// Notes shown when a map has no boxes or only some.
const (
	NoteTooLarge = "Boxes are off: the statement is over 1 MiB."
	NoteParse    = "Boxes are off: the statement does not parse."
	NoteNotOne   = "Boxes are off: the text holds more than one statement."
	NoteMismatch = "The SQL does not match this job's plan."
)

// Build indexes sql and maps every stage of p. It parses under bqlang's
// shared lock: call it off the main thread. A statement that cannot be
// indexed gives a Map with a Note and no boxes, and the index error.
func Build(ctx context.Context, sql string, p *plan.Plan) (*Map, error) {
	d, err := Index(sql)
	if err != nil {
		return &Map{Note: NoteFor(err)}, err
	}

	return d.MapPlan(ctx, p)
}

// NoteFor is the note a map shows when Index fails with err.
func NoteFor(err error) string {
	switch {
	case errors.Is(err, ErrTooLarge):
		return NoteTooLarge
	case errors.Is(err, ErrNotOne):
		return NoteNotOne
	}

	return NoteParse
}

// MapPlan maps the stages of p over an index already built: a running
// job's plan grows while its SQL stays.
func (d *Doc) MapPlan(ctx context.Context, p *plan.Plan) (*Map, error) {
	m := &Map{stages: make(map[int64]StageBoxes)}

	if d.Cut != CutNone {
		m.Note = "Boxes are off: " + d.Cut.String() + "."

		return m, nil
	}

	if p == nil || len(p.Stages) == 0 {
		return m, nil
	}

	mm := newMatcher(d, p)
	if !mm.sane() {
		m.Note = NoteMismatch

		return m, nil
	}

	total := 0

	for i, s := range p.Stages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		if i >= MaxMapStages {
			m.Note = "Boxes cover the first " + strconv.Itoa(MaxMapStages) + " stages."

			break
		}

		if total >= MaxBoxes {
			m.Note = "Boxes stop at " + strconv.Itoa(MaxBoxes) + " parts."

			break
		}

		boxes, err := mm.stage(ctx, s)
		if err != nil {
			return nil, err
		}

		sb := d.finish(boxes)
		total += len(sb.Boxes)
		m.stages[s.ID] = sb
	}

	return m, nil
}
