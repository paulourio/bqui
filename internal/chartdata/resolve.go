package chartdata

import (
	"fmt"
	"strings"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/results"
)

// Role is the place a column takes in a chart.
type Role uint8

// Roles.
const (
	RoleX Role = iota
	RoleY
	RoleBreakdown
)

// numberType reports whether typ is INT64, FLOAT64, NUMERIC or BIGNUMERIC.
func numberType(typ string) bool {
	k, err := chart.ColumnAxis(typ)

	return err == nil && k == chart.NumberAxis
}

// axisType reports whether typ goes on a number or time axis.
func axisType(typ string) bool {
	_, err := chart.ColumnAxis(typ)

	return err == nil
}

// Usable reports whether c can fill role: never a repeated column; Y
// needs INT64, FLOAT64, NUMERIC or BIGNUMERIC unless agg is Count; X and
// breakdown take any other type.
func Usable(c results.Column, r Role, agg Agg) bool {
	if c.Repeated {
		return false
	}

	return r != RoleY || agg == Count || numberType(c.Type)
}

// autoXType reports whether typ is a type the automatic choice puts on X.
func autoXType(typ string) bool {
	switch typ {
	case results.TypeDate, results.TypeDatetime, results.TypeTimestamp, results.TypeString:
		return true
	}

	return false
}

// automatic is Automatic plus how many number columns it left out.
func automatic(cols []results.Column) (p Picks, ok bool, cut int) {
	x := -1

	for i, c := range cols {
		if !c.Repeated && autoXType(c.Type) {
			x = i

			break
		}
	}

	if x < 0 { // no time or text column: X is the first number column
		for i, c := range cols {
			if !c.Repeated && numberType(c.Type) {
				x = i

				break
			}
		}
	}

	if x < 0 {
		return Picks{}, false, 0
	}

	p.Y, cut = autoY(cols, x, true)
	if len(p.Y) == 0 { // only IDs: chart them rather than nothing
		p.Y, cut = autoY(cols, x, false)
	}

	if len(p.Y) == 0 {
		return Picks{}, false, 0
	}

	p.X = cols[x].Name
	if cols[x].Type == results.TypeString {
		p.Kind = Bar
	}

	return p, true, cut
}

// autoY is the number leaf columns other than x, the first MaxY of them,
// and how many more there were; skipIDs leaves out ID columns.
func autoY(cols []results.Column, x int, skipIDs bool) (ys []string, cut int) {
	for i, c := range cols {
		if i == x || c.Repeated || !numberType(c.Type) || skipIDs && idColumn(c) {
			continue
		}

		if len(ys) == MaxY {
			cut++

			continue
		}

		ys = append(ys, c.Name)
	}

	return ys, cut
}

// idColumn reports whether c is an INT64 identifier: its leaf name (the
// last part of a STRUCT path) is "id" or ends in "_id", in any case.
// Summing ids draws nothing useful, so the automatic choice skips them.
func idColumn(c results.Column) bool {
	if c.Type != results.TypeInt64 {
		return false
	}

	name := strings.ToLower(c.Name[strings.LastIndexByte(c.Name, '.')+1:])

	return name == "id" || strings.HasSuffix(name, "_id")
}

// Automatic is the choice for a user who never picked: X = first DATE,
// DATETIME, TIMESTAMP or STRING leaf column, else the first number column;
// Y = the other number leaf columns except INT64 ids (a leaf named "id"
// or ending in "_id", any case), first MaxY, or all of them when only ids
// are left; they can still be picked by hand; Kind Line for a time or
// number X, Bar for a STRING X; Sum, XAsc, Linear, GradientMinAvgMax.
// Repeated columns are never chosen. ok is false when nothing can be
// charted. It is never stored.
func Automatic(cols []results.Column) (p Picks, ok bool) {
	p, ok, _ = automatic(cols)

	return p, ok
}

// XClass is how X positions marks.
type XClass uint8

// X classes.
const (
	Band       XClass = iota // one slot per distinct X value (bars, heatmap, category lines)
	Continuous               // a number or time axis (lines over INT64…TIMESTAMP)
)

// Resolved is picks matched by name against one result's columns.
type Resolved struct {
	Picks     Picks // effective: Automatic when auto; Order and Scale after fallback
	Auto      bool
	X         int   // index into cols; -1 when NoChart != ""
	Y         []int // usable Y columns, in pick order
	Breakdown int   // -1 for none
	Class     XClass
	Missing   []string // picked names absent or unusable here, pick order
	NoChart   string   // non-empty: why nothing is drawn, naming the columns
	Notes     []Note
}

// columnIndex maps names to their first column.
func columnIndex(cols []results.Column) map[string]int {
	idx := make(map[string]int, len(cols))
	for i, c := range cols {
		if _, dup := idx[c.Name]; !dup {
			idx[c.Name] = i
		}
	}

	return idx
}

// Resolve matches p against cols (SPEC's reconciliation table). p nil
// means the automatic choice. O(len(cols) + len(p.Y)).
func Resolve(p *Picks, cols []results.Column) Resolved {
	r := Resolved{X: -1, Breakdown: -1}

	if p == nil || p.AutoColumns {
		auto, ok, cut := automatic(cols)
		r.Auto, r.Picks = true, auto
		if p != nil {
			r.Picks = r.Picks.WithDisplay(*p)
		}

		if !ok {
			r.NoChart = "Nothing to chart: the result needs a number column and a column for X."

			return r
		}

		if cut > 0 {
			r.Notes = append(r.Notes, Note{NoteAutoY, fmt.Sprintf("Automatic choice uses the first %d number columns", MaxY)})
		}
	} else {
		r.Picks = *p
		r.Picks.Y = append([]string(nil), p.Y...)
	}

	r.resolve(cols)

	return r
}

func (r *Resolved) resolve(cols []results.Column) {
	idx := columnIndex(cols)
	p := &r.Picks
	usable := func(name string, role Role) (int, bool) {
		i, ok := idx[name]

		return i, ok && Usable(cols[i], role, p.Agg)
	}

	x, xok := usable(p.X, RoleX)

	var missingY []string

	for _, name := range p.Y {
		if i, ok := usable(name, RoleY); ok {
			r.Y = append(r.Y, i)
		} else {
			missingY = append(missingY, name)
		}
	}

	b, bok := usable(p.Breakdown, RoleBreakdown)

	if !xok && p.X != "" {
		r.Missing = append(r.Missing, p.X)
	}

	r.Missing = append(r.Missing, missingY...)
	if p.Breakdown != "" && !bok {
		r.Missing = append(r.Missing, p.Breakdown)
	}

	switch {
	case p.X == "":
		r.NoChart = "No chart: pick an X column."
	case !xok:
		r.NoChart = fmt.Sprintf("No chart: X column %s is not in this result.", p.X)
		if len(r.Missing) > 1 {
			r.NoChart += " Also not in it: " + strings.Join(r.Missing[1:], ", ") + "."
		}
	case len(p.Y) == 0:
		r.NoChart = "No chart: pick a Y column."
	case len(r.Y) == 0:
		r.NoChart = fmt.Sprintf("No chart: none of the Y columns (%s) is in this result.", strings.Join(p.Y, ", "))
	}

	if r.NoChart != "" {
		r.Y = nil

		return
	}

	r.X = x
	if len(missingY) > 0 {
		r.Notes = append(r.Notes, Note{NoteMissing, "Not in this result: " + strings.Join(missingY, ", ")})
	}

	r.resolveBreakdown(b, bok)
	r.resolveAxis(cols[x].Type)
}

func (r *Resolved) resolveBreakdown(b int, ok bool) {
	name := r.Picks.Breakdown

	switch {
	case name == "":
	case !ok:
		r.Notes = append(r.Notes, Note{NoteNoBreakdown, "Not in this result: " + name + " (drawn without breakdown)"})
	case b == r.X:
		r.Notes = append(r.Notes, Note{NoteNoBreakdown, "Breakdown " + name + " is the X column (drawn without breakdown)"})
	default:
		r.Breakdown = b
	}
}

func (r *Resolved) resolveAxis(xType string) {
	p := &r.Picks

	if p.Kind == Line && axisType(xType) {
		r.Class = Continuous
	}

	if (p.Order == YAsc || p.Order == YDesc) && axisType(xType) {
		p.Order = XAsc
		r.Notes = append(r.Notes, Note{NoteOrderFallback, "Sorted by X: Y order needs a category X"})
	}

	if !p.Kind.Offers(p.Scale) {
		p.Scale = Linear // the toolbar does not offer it: no note
	}
}

// Item is one entry of a column picker.
type Item struct {
	Name    string
	Picked  bool
	Usable  bool // enabled
	Missing bool // picked but absent or unusable here: shown greyed "(missing)"
}

// Menus are the items of the X, Y and breakdown pickers.
type Menus struct{ X, Y, Breakdown []Item }

// MenusFor lists the pickers' items: the result's columns in order, then
// the picked names this result lacks. A picked column that is present but
// unusable (a Y that is no longer a number) is Missing in place, so the
// user can remove it. O(len(cols) + len(p.Y)).
func MenusFor(p Picks, cols []results.Column) Menus {
	idx := columnIndex(cols)
	ys := make(map[string]bool, len(p.Y))

	for _, y := range p.Y {
		ys[y] = true
	}

	item := func(c results.Column, picked bool, r Role) Item {
		ok := Usable(c, r, p.Agg)

		return Item{Name: c.Name, Picked: picked, Usable: ok, Missing: picked && !ok}
	}

	m := Menus{X: make([]Item, 0, len(cols)), Y: make([]Item, 0, len(cols)), Breakdown: make([]Item, 0, len(cols))}

	for i, c := range cols {
		first := idx[c.Name] == i // a repeated name is picked once
		m.X = append(m.X, item(c, first && c.Name == p.X, RoleX))
		m.Y = append(m.Y, item(c, first && ys[c.Name], RoleY))
		m.Breakdown = append(m.Breakdown, item(c, first && c.Name == p.Breakdown, RoleBreakdown))
	}

	missing := func(name string) bool {
		_, ok := idx[name]

		return name != "" && !ok
	}

	if missing(p.X) {
		m.X = append(m.X, Item{Name: p.X, Picked: true, Missing: true})
	}

	for _, y := range p.Y {
		if missing(y) {
			m.Y = append(m.Y, Item{Name: y, Picked: true, Missing: true})
		}
	}

	if missing(p.Breakdown) {
		m.Breakdown = append(m.Breakdown, Item{Name: p.Breakdown, Picked: true, Missing: true})
	}

	return m
}
