package plan

import (
	"strconv"
	"testing"
)

const shakespeare = "bigquery-public-data.samples.shakespeare"

func TestTablesFixture(t *testing.T) {
	t.Parallel()

	p := fixture(t)
	tables, dropped := p.Tables()

	want := []TableNode{{shakespeare, 0, 164656, false}, {shakespeare, 1, 164656, false}, {shakespeare, 9, 164656, true}}
	if dropped != 0 || len(tables) != len(want) {
		t.Fatalf("tables %+v, dropped %d", tables, dropped)
	}

	for i, w := range want {
		if tables[i] != w {
			t.Errorf("table %d = %+v, want %+v", i, tables[i], w)
		}
	}
}

func TestTableRecords(t *testing.T) {
	t.Parallel()

	read := func(srcs ...string) []Step {
		var out []Step
		for _, s := range srcs {
			out = append(out, Step{Kind: "READ", Substeps: []string{"$1", "FROM " + s}})
		}

		return out
	}

	p := &Plan{byID: map[int64]int{0: 0, 1: 1}, Stages: []Stage{
		{ID: 0, RecordsWritten: 10, Steps: read("a.b.c")},
		{ID: 1, RecordsRead: 25, Inputs: []int64{0}, Steps: read("a.b.c", "__stage00_output")},
	}}

	if n, ok := p.TableRecords(p.Stages[1]); !ok || n != 15 {
		t.Errorf("one table and a stage input: %d %v, want 15", n, ok)
	}

	p.Stages[1].RecordsRead = 5
	if _, ok := p.TableRecords(p.Stages[1]); ok {
		t.Error("a negative remainder counted")
	}

	two := Stage{RecordsRead: 5, Steps: read("a.b.c", "d.e.f")}
	if _, ok := p.TableRecords(two); ok {
		t.Error("two tables counted")
	}
}

func TestLayoutTableNodes(t *testing.T) {
	t.Parallel()

	l := fixture(t).Layout()

	for _, n := range l.Nodes {
		if n.Table < 0 {
			continue
		}

		tbl := l.Tables[n.Table]
		reader := l.Nodes[tbl.Stage]

		if n.ID != TableID(TableIndex(n.ID)) || n.Layer != reader.Layer-1 || n.Y+n.H >= reader.Y || n.H != TableHeight || !n.Out {
			t.Errorf("table node %+v for %+v, reader at layer %d y %v", n, tbl, reader.Layer, reader.Y)
		}

		for _, m := range l.Nodes {
			if m != n && m.Layer == n.Layer && n.X < m.X+m.W && m.X < n.X+n.W {
				t.Errorf("table node %d overlaps %d", n.ID, m.ID)
			}
		}
	}

	if !l.Nodes[0].Out || l.Nodes[13].Out {
		t.Errorf("Out: S00 %v, S0D %v", l.Nodes[0].Out, l.Nodes[13].Out)
	}
}

func TestLayoutTableCap(t *testing.T) {
	t.Parallel()

	for _, n := range []int{MaxTableNodes, MaxTableNodes + 1} {
		var subs []Step
		for i := range n {
			subs = append(subs, Step{Kind: "READ", Substeps: []string{"$1", "FROM p.d.t" + strconv.Itoa(i)}})
		}

		p := oneStage(subs...)
		l := p.Layout()

		if len(l.Tables) != min(n, MaxTableNodes) || l.DroppedTables != n-min(n, MaxTableNodes) {
			t.Errorf("%d tables: %d drawn, %d dropped", n, len(l.Tables), l.DroppedTables)
		}
	}
}
