package lineageview

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// TestVariableNodes: a script variable draws as its name with the var
// badge, its tooltip says what it is (script or block variable), the
// edge out of it takes the Variable style and Names leaves it alone.
func TestVariableNodes(t *testing.T) {
	sc, err := NewScene(build(t,
		"DECLARE sample_keys ARRAY<STRING> DEFAULT (SELECT ARRAY_AGG(cd) FROM ext.src);",
		"BEGIN\n  DECLARE b INT64 DEFAULT (SELECT 1 FROM ext.src);\n  SELECT b;\nEND;",
		"SELECT cd FROM ext.big WHERE cd IN UNNEST(sample_keys);",
	), time.Time{}, 0, "acme")
	if err != nil {
		t.Fatal(err)
	}

	keys, b := find(t, sc, "sample_keys"), find(t, sc, "b")

	for nm := range numNames {
		if got := sc.Title(keys, nm); got != "sample_keys" {
			t.Errorf("%s: title %q", NamesKey(nm), got)
		}
	}

	if got := Badges(sc.Node(keys)); !slices.Equal(got, []string{"var"}) {
		t.Errorf("badges %q", got)
	}

	if got := sc.Tooltip(keys); got != "Script variable sample_keys" {
		t.Errorf("tooltip %q", got)
	}

	if got := sc.Tooltip(b); got != "Block variable (BEGIN … END) b" {
		t.Errorf("block tooltip %q", got)
	}

	use := find(t, sc, "5 · SELECT")
	if st := EdgeStyle(sc, dag.Route{From: keys, To: use}); st != Variable {
		t.Errorf("variable edge style %v", st)
	}

	// The control: a table's edge into the same box is plain.
	if st := EdgeStyle(sc, dag.Route{From: find(t, sc, "acme.ext.big"), To: use}); st != Plain {
		t.Errorf("table edge style %v", st)
	}
}

// tableTitles are the titles of sc's table and temp table nodes in
// detail nm, sorted.
func tableTitles(sc *Scene, nm Names) []string {
	var out []string

	for i := range int32(sc.Len()) {
		if n := sc.Node(i); n != nil && (n.Kind == lineage.KindTable || n.Kind == lineage.KindTemp) {
			out = append(out, sc.Title(i, nm))
		}
	}

	slices.Sort(out)

	return out
}

func TestTableNames(t *testing.T) {
	const reads = "CREATE TEMP TABLE t AS SELECT id FROM a.sales.orders JOIN b.raw.orders USING (id) " +
		"JOIN sales.orders USING (id) JOIN acme.sales.items USING (id);"

	cases := []struct {
		name, project string
		want          [numNames][]string
	}{{
		// sales.orders is acme.sales.orders: the default project fills it in.
		name: "project", project: "acme",
		want: [numNames][]string{
			NameOnly:    {"a.sales.orders", "acme.sales.orders", "items", "raw.orders", "temp t"},
			NameDataset: {"a.sales.orders", "acme.sales.orders", "raw.orders", "sales.items", "temp t"},
			NameFull:    {"a.sales.orders", "acme.sales.items", "acme.sales.orders", "b.raw.orders", "temp t"},
		},
	}, {
		// No default project: sales.orders stays as written, and differs
		// from a.sales.orders only in full.
		name: "no project",
		want: [numNames][]string{
			NameOnly:    {"a.sales.orders", "items", "raw.orders", "sales.orders", "temp t"},
			NameDataset: {"a.sales.orders", "raw.orders", "sales.items", "sales.orders", "temp t"},
			NameFull:    {"a.sales.orders", "acme.sales.items", "b.raw.orders", "sales.orders", "temp t"},
		},
	}}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sc, err := NewScene(build(t, reads), time.Time{}, 0, c.project)
			if err != nil {
				t.Fatal(err)
			}

			for nm := range numNames {
				if got := tableTitles(sc, nm); !slices.Equal(got, c.want[nm]) {
					t.Errorf("%s: %q, want %q", NamesKey(nm), got, c.want[nm])
				}
			}
		})
	}
}

// TestBoxLabelNames: a box that writes a table names it as the table's
// node does, clashes and the default project included; a box without a
// written table keeps its label.
func TestBoxLabelNames(t *testing.T) {
	sc, err := NewScene(build(t,
		"CREATE TABLE `a.sales.orders` AS SELECT 1 AS id;",
		"INSERT INTO b.raw.orders SELECT id FROM a.sales.orders;",
		"CREATE OR REPLACE VIEW sales.v AS SELECT id FROM b.raw.orders;",
		"SELECT id FROM sales.v;",
	), time.Time{}, 0, "acme")
	if err != nil {
		t.Fatal(err)
	}

	want := [numNames][]string{
		NameOnly:    {"1 · CREATE TABLE sales.orders", "2 · INSERT INTO raw.orders", "3 · CREATE VIEW v", "4 · SELECT"},
		NameDataset: {"1 · CREATE TABLE sales.orders", "2 · INSERT INTO raw.orders", "3 · CREATE VIEW sales.v", "4 · SELECT"},
		NameFull:    {"1 · CREATE TABLE a.sales.orders", "2 · INSERT INTO b.raw.orders", "3 · CREATE VIEW acme.sales.v", "4 · SELECT"},
	}

	for nm := range numNames {
		var got []string

		for i := range int32(sc.Len()) {
			if n := sc.Node(i); n != nil && n.Kind == lineage.KindBox {
				got = append(got, sc.Title(i, nm))
			}
		}

		slices.Sort(got)

		if !slices.Equal(got, want[nm]) {
			t.Errorf("%s: %q, want %q", NamesKey(nm), got, want[nm])
		}
	}
}

// TestTableNamesNoClash is the control: distinct short names stay short,
// and a table's versions are one table, not a clash.
func TestTableNamesNoClash(t *testing.T) {
	sc, err := NewScene(build(t,
		"CREATE TEMP TABLE t AS SELECT id FROM p.d.events JOIN p.e.users USING (id);",
		"INSERT INTO p.d.events SELECT id FROM t;",
		"SELECT id FROM p.d.events;",
	), time.Time{}, 0, "p")
	if err != nil {
		t.Fatal(err)
	}

	for _, title := range tableTitles(sc, NameOnly) {
		switch title {
		case "events", "events #2", "users", "temp t":
		default:
			t.Errorf("title %q under Name; all: %q", title, tableTitles(sc, NameOnly))
		}
	}
}

func TestTooltipAndFullName(t *testing.T) {
	sc, err := NewScene(build(t, "SELECT id FROM sales.orders;"), time.Time{}, 0, "acme")
	if err != nil {
		t.Fatal(err)
	}

	i := int32(-1)

	for j := range int32(sc.Len()) {
		if sc.Title(j, NameOnly) == "orders" {
			i = j
		}
	}

	if i < 0 {
		t.Fatalf("no orders node: %q", tableTitles(sc, NameOnly))
	}

	if got := sc.FullName(i); got != "acme.sales.orders" {
		t.Errorf("FullName %q", got)
	}

	if got := sc.Tooltip(i); got != "acme.sales.orders" {
		t.Errorf("Tooltip %q", got)
	}
}

func TestNamesKeys(t *testing.T) {
	for nm := range numNames {
		if got := ParseNames(NamesKey(nm)); got != nm {
			t.Errorf("ParseNames(NamesKey(%d)) = %d", nm, got)
		}
	}

	for _, s := range []string{"", "Full", "table", "x"} {
		if got := ParseNames(s); got != DefaultNames {
			t.Errorf("ParseNames(%q) = %d, want the default", s, got)
		}
	}
}

func TestLastParts(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"a.b.c", 1, "c"},
		{"a.b.c", 2, "b.c"},
		{"a.b.c", 3, "a.b.c"},
		{"a.b.c", 9, "a.b.c"},
		{"c", 1, "c"},
		{"", 1, ""},
		{"p:x.d.t", 2, "d.t"},
	} {
		if got := lastParts(c.in, c.n); got != c.want {
			t.Errorf("lastParts(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestBoxTargetNameWithWithAndSpaces(t *testing.T) {
	sc, err := NewScene(build(t,
		"CREATE TABLE `my ds`.orders AS WITH c AS (SELECT id FROM src) SELECT id FROM c;",
	), time.Time{}, 0, "acme")
	if err != nil {
		t.Fatal(err)
	}

	var got string
	for i := range int32(sc.Len()) {
		if n := sc.Node(i); n != nil && n.Kind == lineage.KindBox {
			got = sc.Title(i, NameFull)
		}
	}

	if want := "1 · CREATE TABLE acme.my ds.orders"; got != want {
		t.Fatalf("Title = %q, want %q", got, want)
	}
}

// TestTitleTempTableAndSpacedDataset: a temp table does not force the permanent table of the same
// name to show its dataset, and a dataset name with a space stays
// whole in a statement box's title.
func TestTitleTempTableAndSpacedDataset(t *testing.T) {
	var b lineage.Builder

	// CREATE TEMP TABLE orders does not clash with prod.sales.orders.
	g1, err := b.Build(context.Background(), []lsp.StatementInfo{
		{Text: "CREATE TEMP TABLE orders AS SELECT * FROM prod.sales.orders;"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sc1, err := NewScene(g1, time.Now(), 1, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if got := sc1.Title(0, NameOnly); got != "orders" {
		t.Errorf("sole permanent table prod.sales.orders was falsely forced to disambiguate against CREATE TEMP orders: got NameOnly=%q, want \"orders\"", got)
	}

	// `my ds` stays whole in the title.
	g2, err := b.Build(context.Background(), []lsp.StatementInfo{
		{Text: "CREATE TABLE `my ds`.orders AS SELECT * FROM src;"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sc2, err := NewScene(g2, time.Now(), 1, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if got := sc2.Title(1, NameFull); got != "1 · CREATE TABLE proj.my ds.orders" {
		t.Fatalf("box title corrupted by LastIndexByte(' ') on dataset with space: got %q, want %q",
			got, "1 · CREATE TABLE proj.my ds.orders")
	}
}
