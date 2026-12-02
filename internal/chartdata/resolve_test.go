package chartdata

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/results"
)

// columns builds leaf columns from "name:TYPE" specs; a trailing "*"
// marks a repeated column.
func columns(specs ...string) []results.Column {
	cols := make([]results.Column, len(specs))
	for i, s := range specs {
		name, typ, _ := strings.Cut(s, ":")
		rep := strings.HasSuffix(typ, "*")
		cols[i] = results.Column{Name: name, Type: strings.TrimSuffix(typ, "*"), Path: []int{i}, Repeated: rep}
	}

	return cols
}

func noteKinds(ns []Note) []NoteKind {
	var ks []NoteKind
	for _, n := range ns {
		ks = append(ks, n.Kind)
	}

	return ks
}

func hasNote(ns []Note, k NoteKind, text string) bool {
	for _, n := range ns {
		if n.Kind == k && n.Text == text {
			return true
		}
	}

	return false
}

var salesCols = columns("day:DATE", "country:STRING", "revenue:FLOAT64", "orders:INT64", "tags:STRING*")

func TestResolveAsConfigured(t *testing.T) {
	p := Picks{Kind: Bar, X: "country", Y: []string{"revenue", "orders"}, Breakdown: "day", Order: YDesc}

	r := Resolve(&p, salesCols)
	if r.NoChart != "" || r.X != 1 || !reflect.DeepEqual(r.Y, []int{2, 3}) || r.Breakdown != 0 || r.Class != Band || r.Auto {
		t.Fatalf("Resolve = %+v", r)
	}

	if len(r.Notes) != 0 || len(r.Missing) != 0 || r.Picks.Order != YDesc {
		t.Fatalf("notes %v missing %v order %v", r.Notes, r.Missing, r.Picks.Order)
	}

	// Line over a DATE X is continuous.
	p = Picks{X: "day", Y: []string{"revenue"}}
	if r := Resolve(&p, salesCols); r.Class != Continuous {
		t.Fatalf("line over DATE: class %v", r.Class)
	}
}

func TestResolveSomeYMissing(t *testing.T) {
	p := Picks{X: "day", Y: []string{"revenue", "profit", "orders", "margin"}}

	r := Resolve(&p, salesCols)
	if r.NoChart != "" || !reflect.DeepEqual(r.Y, []int{2, 3}) {
		t.Fatalf("Resolve = %+v", r)
	}

	if !reflect.DeepEqual(r.Missing, []string{"profit", "margin"}) || !hasNote(r.Notes, NoteMissing, "Not in this result: profit, margin") {
		t.Fatalf("missing %v notes %v", r.Missing, r.Notes)
	}
}

func TestResolveNoChart(t *testing.T) {
	cases := []struct {
		p       Picks
		msg     string
		missing []string
	}{
		{Picks{X: "week", Y: []string{"revenue", "profit"}, Breakdown: "region"}, "No chart: X column week is not in this result. Also not in it: profit, region.", []string{"week", "profit", "region"}},
		{Picks{X: "tags", Y: []string{"revenue"}}, "No chart: X column tags is not in this result.", []string{"tags"}},
		{Picks{X: "day", Y: []string{"profit", "margin"}}, "No chart: none of the Y columns (profit, margin) is in this result.", []string{"profit", "margin"}},
		{Picks{X: "day"}, "No chart: pick a Y column.", nil},
		{Picks{Y: []string{"revenue"}}, "No chart: pick an X column.", nil},
	}

	for _, c := range cases {
		r := Resolve(&c.p, salesCols)
		if r.NoChart != c.msg || r.X != -1 || r.Y != nil || r.Breakdown != -1 || !reflect.DeepEqual(r.Missing, c.missing) {
			t.Errorf("Resolve(%+v) = %+v; want %q missing %v", c.p, r, c.msg, c.missing)
		}
	}
}

func TestResolveBreakdownMissing(t *testing.T) {
	p := Picks{X: "day", Y: []string{"revenue"}, Breakdown: "region"}

	r := Resolve(&p, salesCols)
	if r.NoChart != "" || r.Breakdown != -1 || !reflect.DeepEqual(r.Missing, []string{"region"}) {
		t.Fatalf("Resolve = %+v", r)
	}

	if !hasNote(r.Notes, NoteNoBreakdown, "Not in this result: region (drawn without breakdown)") {
		t.Fatalf("notes %v", r.Notes)
	}

	p.Breakdown = "day" // the X column
	if r = Resolve(&p, salesCols); r.Breakdown != -1 || len(r.Missing) != 0 || noteKinds(r.Notes)[0] != NoteNoBreakdown {
		t.Fatalf("breakdown = X: %+v", r)
	}
}

func TestResolveYTypeChanged(t *testing.T) {
	cols := columns("day:DATE", "revenue:STRING", "orders:INT64")
	p := Picks{X: "day", Y: []string{"revenue", "orders"}}

	r := Resolve(&p, cols)
	if !reflect.DeepEqual(r.Y, []int{2}) || !reflect.DeepEqual(r.Missing, []string{"revenue"}) {
		t.Fatalf("STRING Y with Sum: %+v", r)
	}

	p.Agg = Count
	if r = Resolve(&p, cols); !reflect.DeepEqual(r.Y, []int{1, 2}) || len(r.Missing) != 0 {
		t.Fatalf("STRING Y with Count: %+v", r)
	}
}

func TestResolveXTypeChanged(t *testing.T) {
	p := Picks{X: "day", Y: []string{"revenue"}}

	r := Resolve(&p, columns("day:STRING", "revenue:FLOAT64"))
	if r.NoChart != "" || r.Class != Band || len(r.Notes) != 0 {
		t.Fatalf("DATE X now STRING: %+v", r)
	}
}

func TestResolveOrderFallback(t *testing.T) {
	p := Picks{Kind: Bar, X: "day", Y: []string{"revenue"}, Order: YAsc}

	r := Resolve(&p, salesCols)
	if r.Picks.Order != XAsc || !hasNote(r.Notes, NoteOrderFallback, "Sorted by X: Y order needs a category X") {
		t.Fatalf("Y order on DATE: %+v", r)
	}

	if p.Order != YAsc {
		t.Fatal("Resolve changed the caller's picks")
	}

	p.X = "country"
	if r = Resolve(&p, salesCols); r.Picks.Order != YAsc || len(r.Notes) != 0 {
		t.Fatalf("Y order on STRING: %+v", r)
	}
}

func TestResolveLogFallback(t *testing.T) {
	for _, k := range []Kind{Stacked, Heatmap} {
		p := Picks{Kind: k, X: "country", Y: []string{"revenue"}, Scale: Log10}
		if r := Resolve(&p, salesCols); r.Picks.Scale != Linear {
			t.Errorf("%v: scale %v", k, r.Picks.Scale)
		}
	}

	p := Picks{Kind: Bar, X: "country", Y: []string{"revenue"}, Scale: Log10}
	if r := Resolve(&p, salesCols); r.Picks.Scale != Log10 {
		t.Errorf("bar: scale %v", r.Picks.Scale)
	}
}

func TestResolvePercentFallback(t *testing.T) {
	for _, k := range []Kind{Line, Bar, Stacked, Heatmap} {
		p := Picks{Kind: k, X: "country", Y: []string{"revenue"}, Scale: Percent}
		want := Linear
		if k == Bar || k == Stacked {
			want = Percent
		}

		if r := Resolve(&p, salesCols); r.Picks.Scale != want || len(r.Notes) != 0 {
			t.Errorf("%v: scale %v, notes %v; want %v", k, r.Picks.Scale, r.Notes, want)
		}
	}
}

func TestResolveAutomatic(t *testing.T) {
	r := Resolve(nil, columns("order_id:INT64", "created_at:TIMESTAMP", "items:INT64*", "name:STRING", "total:FLOAT64"))
	if !r.Auto || r.NoChart != "" {
		t.Fatalf("auto: %+v", r)
	}

	want := Picks{X: "created_at", Y: []string{"total"}} // order_id is an id
	if !r.Picks.Equal(want) || r.X != 1 || !reflect.DeepEqual(r.Y, []int{4}) || r.Class != Continuous {
		t.Fatalf("auto picks %+v (%+v), want %+v", r.Picks, r, want)
	}

	// STRING X: bars.
	if p, ok := Automatic(columns("name:STRING", "n:INT64")); !ok || p.Kind != Bar || p.X != "name" {
		t.Fatalf("STRING X: %+v", p)
	}

	// No time or text column: the first number column is X.
	if p, ok := Automatic(columns("a:INT64", "b:FLOAT64", "c:BOOL")); !ok || p.X != "a" || !reflect.DeepEqual(p.Y, []string{"b"}) || p.Kind != Line {
		t.Fatalf("number X: %+v %v", p, ok)
	}

	// Nothing to chart.
	for _, cols := range [][]results.Column{columns("a:INT64"), columns("s:STRING"), columns("v:INT64*", "s:STRING"), nil} {
		if r := Resolve(nil, cols); r.NoChart == "" || !r.Auto || r.X != -1 {
			t.Errorf("Resolve(nil, %v) = %+v", cols, r)
		}
	}
}

// TestAutomaticSkipsIDs: INT64 columns named id or *_id (any case, the
// STRUCT leaf name) are not automatic Y; when only ids are left they are.
func TestAutomaticSkipsIDs(t *testing.T) {
	cols := columns("day:DATE", "id:INT64", "user_ID:INT64", "customer.Id:INT64", "acid:INT64",
		"score_id:FLOAT64", "rows:INT64", "id_count:INT64")

	p, ok := Automatic(cols)
	if want := []string{"acid", "score_id", "rows", "id_count"}; !ok || !reflect.DeepEqual(p.Y, want) {
		t.Fatalf("Y = %v, want %v", p.Y, want)
	}

	// Only ids: the old rule, so the result still charts.
	p, ok = Automatic(columns("day:DATE", "id:INT64", "order_id:INT64"))
	if !ok || !reflect.DeepEqual(p.Y, []string{"id", "order_id"}) {
		t.Fatalf("ids only: Y = %v, ok %v", p.Y, ok)
	}

	// An id can still be picked by hand.
	hand := Picks{X: "day", Y: []string{"id"}}
	if r := Resolve(&hand, cols); r.NoChart != "" || !reflect.DeepEqual(r.Y, []int{1}) {
		t.Fatalf("picked id: %+v", r)
	}
}

func TestResolveAutomaticYLimit(t *testing.T) {
	specs := []string{"day:DATE"}
	for i := range MaxY + 1 {
		specs = append(specs, fmt.Sprintf("n%02d:INT64", i))
	}

	r := Resolve(nil, columns(specs[:MaxY+1]...)) // 32 number columns
	if len(r.Y) != MaxY || len(r.Notes) != 0 {
		t.Fatalf("32 number columns: %d Y, notes %v", len(r.Y), r.Notes)
	}

	r = Resolve(nil, columns(specs...)) // 33
	if len(r.Y) != MaxY || r.Picks.Y[MaxY-1] != "n31" || !hasNote(r.Notes, NoteAutoY, "Automatic choice uses the first 32 number columns") {
		t.Fatalf("33 number columns: %d Y, notes %v", len(r.Y), r.Notes)
	}
}

func TestUsable(t *testing.T) {
	cols := columns("s:STRING", "n:NUMERIC", "b:BIGNUMERIC", "f:FLOAT64", "t:TIMESTAMP", "r:INT64*")
	wantY := []bool{false, true, true, true, false, false}

	for i, c := range cols {
		if got := Usable(c, RoleY, Sum); got != wantY[i] {
			t.Errorf("Usable(%s, Y, Sum) = %v", c.Name, got)
		}

		rep := c.Repeated
		if Usable(c, RoleY, Count) == rep || Usable(c, RoleX, Sum) == rep || Usable(c, RoleBreakdown, Avg) == rep {
			t.Errorf("%s: Count/X/breakdown usable unless repeated", c.Name)
		}
	}
}

func TestMenusFor(t *testing.T) {
	cols := columns("day:DATE", "revenue:STRING", "orders:INT64")
	p := Picks{X: "day", Y: []string{"profit", "orders", "revenue"}, Breakdown: "region"}

	m := MenusFor(p, cols)

	wantY := []Item{
		{Name: "day", Usable: false},
		{Name: "revenue", Picked: true, Missing: true}, // present, no longer a number
		{Name: "orders", Picked: true, Usable: true},
		{Name: "profit", Picked: true, Missing: true},
	}
	if !reflect.DeepEqual(m.Y, wantY) {
		t.Fatalf("Y menu = %+v", m.Y)
	}

	if len(m.X) != 3 || !m.X[0].Picked || m.X[0].Missing {
		t.Fatalf("X menu = %+v", m.X)
	}

	if last := m.Breakdown[len(m.Breakdown)-1]; len(m.Breakdown) != 4 || last != (Item{Name: "region", Picked: true, Missing: true}) {
		t.Fatalf("breakdown menu = %+v", m.Breakdown)
	}

	if m := MenusFor(Picks{}, cols); len(m.X) != 3 || len(m.Breakdown) != 3 {
		t.Fatalf("no picks: %+v", m)
	}
}
