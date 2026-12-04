package lineageview

import (
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/lineage"
)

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
