package app

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

func dtEntry(ref, role string, stmt int, meta *lsp.TableMetaInfo) lsp.DocumentTableEntry {
	return lsp.DocumentTableEntry{Ref: ref, Role: role, Statement: stmt, Meta: meta}
}

func dtMeta(typ string) *lsp.TableMetaInfo { return &lsp.TableMetaInfo{Type: typ} }

func names(ts []DocTable) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Project+"/"+t.Dataset+"/"+t.Table)
	}

	return out
}

// flat lists a group's rows as "  title" lines indented by depth.
func flat(n TableTreeNode) []string {
	var out []string

	var walk func(n TableTreeNode, depth int)

	walk = func(n TableTreeNode, depth int) {
		out = append(out, strings.Repeat("  ", depth)+n.Title)
		for _, k := range n.Children {
			walk(k, depth+1)
		}
	}

	walk(n, 0)

	return out
}

func TestDocTablesOfRolesAndDedup(t *testing.T) {
	res := lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
		dtEntry("p.d.out", "write", 0, nil),
		dtEntry("p.d.src", "read", 0, nil),
		dtEntry("p.d.out", "write", 1, nil),
		dtEntry("p.d.out", "read", 1, nil),
		dtEntry("p.d.src", "read", 3, nil),
		dtEntry("p.d.src", "read", 1, nil),
		dtEntry("p.d.src", "read", 3, nil),
		dtEntry("p.D.src", "read", 2, nil), // case-sensitive: another dataset
	}}

	got := DocTablesOf(res, nil)

	if n := names(got.Groups[RoleDestination]); !slices.Equal(n, []string{"p/d/out"}) {
		t.Fatalf("destinations = %q", n)
	}

	refs := got.Groups[RoleReference]
	if n := names(refs); !slices.Equal(n, []string{"p/D/src", "p/d/out", "p/d/src"}) {
		t.Fatalf("references = %q", n)
	}

	if !slices.Equal(refs[2].Statements, []int{0, 1, 3}) {
		t.Errorf("src statements = %v", refs[2].Statements)
	}

	// The MERGE target is in both groups and each names the other role.
	dst := got.Groups[RoleDestination][0]
	if !slices.Equal(dst.Statements, []int{0, 1}) || !slices.Equal(dst.Other, []int{1}) || !slices.Equal(refs[1].Other, []int{0, 1}) {
		t.Errorf("out: %+v / %+v", dst, refs[1])
	}

	if len(refs[2].Other) != 0 {
		t.Errorf("src is never written: Other = %v", refs[2].Other)
	}

	if !strings.Contains(docTableDetail(RoleReference, refs[1]), "Also written by statements 1, 2") {
		t.Errorf("tooltip = %q", docTableDetail(RoleReference, refs[1]))
	}
}

func TestDocTablesOfKinds(t *testing.T) {
	listed := map[string]ObjectInfo{
		"p.d.v":       {ID: 42, Kind: KindView, Project: "p", Dataset: "d", Name: "v", TableType: "VIEW"},
		"p.d.events_": {ID: 43, Kind: KindShardGroup, Project: "p", Dataset: "d", Name: "events_", Shards: []string{"events_2"}},
		"p.d.m":       {ID: 44, Kind: KindMaterializedView, Project: "p", Dataset: "d", Name: "m"},
	}
	lookups := 0
	lookup := func(project, dataset, name string) (ObjectInfo, bool) {
		lookups++
		o, ok := listed[project+"."+dataset+"."+name]

		return o, ok
	}

	res := lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
		dtEntry("p.d.t", "read", 0, dtMeta("TABLE")),
		dtEntry("p.d.mv", "read", 0, dtMeta("MATERIALIZED_VIEW")),
		dtEntry("p.d.x", "read", 0, dtMeta("EXTERNAL")),
		dtEntry("p.d.s", "read", 0, dtMeta("SNAPSHOT")),
		dtEntry("p.d.vv", "read", 0, dtMeta("VIEW")),
		dtEntry("p.d.v", "read", 0, nil),            // listed: the explorer decides
		dtEntry("p.d.m", "read", 0, dtMeta("VIEW")), // metadata beats the listing
		dtEntry("p.d.u", "read", 0, nil),            // neither: a table
		dtEntry("p.d.events_*", "read", 0, nil),
		dtEntry("example.com:proj.d.t", "read", 0, nil),
	}}

	got := DocTablesOf(res, lookup)
	kinds := map[string]NodeKind{}

	for _, tb := range got.Groups[RoleReference] {
		kinds[tb.Project+"."+tb.Dataset+"."+tb.Table] = tb.Info.Kind

		if tb.Info.ID != 0 {
			t.Errorf("%s keeps explorer ID %d", tb.Table, tb.Info.ID)
		}
	}

	want := map[string]NodeKind{
		"p.d.t": KindTable, "p.d.mv": KindMaterializedView, "p.d.x": KindExternalTable, "p.d.s": KindSnapshot,
		"p.d.vv": KindView, "p.d.v": KindView, "p.d.m": KindView, "p.d.u": KindTable, "p.d.events_*": KindShardGroup,
		"example.com:proj.d.t": KindTable,
	}

	for k, w := range want {
		if kinds[k] != w {
			t.Errorf("%s: kind %v, want %v", k, kinds[k], w)
		}
	}

	if lookups == 0 {
		t.Error("lookup never used")
	}

	for _, tb := range got.Groups[RoleReference] {
		if tb.Table == "events_*" && (tb.Info.Name != "events_" || len(tb.Info.Shards) != 1 || tb.Info.SQLName() != "`p.d.events_*`") {
			t.Errorf("shard group info = %+v", tb.Info)
		}
	}
}

func TestDocTablesOfUnresolvedAndTemplated(t *testing.T) {
	res := lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
		dtEntry("d.t", "read", 0, nil),
		dtEntry("t", "write", 1, nil),
		dtEntry("__bqpls_expr_0__", "read", 2, nil),
		dtEntry("__bqpls_expr_0__", "read", 3, nil),
		dtEntry("p.{{ ds }}.t", "read", 2, nil),
		dtEntry("p.d.real", "read", 4, nil),
	}}

	got := DocTablesOf(res, nil)

	if got.Templated != [2]int{0, 2} {
		t.Errorf("templated = %v", got.Templated)
	}

	g := DocTableGroups(DocTablesView{Status: DocTablesReady, Tables: got}, "")
	want := []string{
		"Reference Tables", "  p", "    d", "      real", "  Unresolved", "    d.t",
		"  2 templated table names are not listed",
	}

	if f := flat(g[RoleReference]); !slices.Equal(f, want) {
		t.Fatalf("reference group =\n%s", strings.Join(f, "\n"))
	}

	if f := flat(g[RoleDestination]); !slices.Equal(f, []string{"Destination Tables", "  Unresolved", "    t"}) {
		t.Fatalf("destination group =\n%s", strings.Join(f, "\n"))
	}

	u := g[RoleReference].Children[1].Children[0]
	if u.Object.Kind != KindPlaceholder || u.Object.CopyText() != "" || !u.Secondary {
		t.Errorf("unresolved row = %+v", u)
	}
}

func TestDocTablesCut(t *testing.T) {
	mk := func(n int, truncated bool) lsp.DocumentTablesResult {
		res := lsp.DocumentTablesResult{Truncated: truncated}
		for i := range n {
			res.Tables = append(res.Tables, dtEntry("p.d.t"+string(rune('a'+i%26))+strings.Repeat("x", i/26), "read", i, nil))
		}

		return res
	}

	if got := DocTablesOf(mk(256, true), nil); !got.Cut {
		t.Error("256 entries, truncated: not cut")
	}

	// Columns cut alone (a short list) is not a cut table list.
	if got := DocTablesOf(mk(3, true), nil); got.Cut {
		t.Error("3 entries, truncated: cut")
	}

	if got := DocTablesOf(mk(256, false), nil); got.Cut {
		t.Error("256 entries, not truncated: cut")
	}

	g := DocTableGroups(DocTablesView{Status: DocTablesReady, Tables: DocTablesOf(mk(256, true), nil)}, "")
	for role, grp := range g {
		last := grp.Children[len(grp.Children)-1]
		if last.Key != TableKey(role, "#cut") || !strings.Contains(last.Title, "256") {
			t.Errorf("%s: last row %q", RoleName(role), last.Title)
		}
	}
}

func TestDocTableGroupsOrderAndKeys(t *testing.T) {
	base := []lsp.DocumentTableEntry{
		dtEntry("b.x.t2", "read", 0, nil), dtEntry("a.y.t1", "read", 1, nil), dtEntry("a.X.t3", "read", 2, nil),
		dtEntry("a.x.t1", "write", 3, nil), dtEntry("d.t", "read", 4, nil), dtEntry("B.x.t", "read", 5, nil),
	}
	want := DocTableGroups(DocTablesView{Status: DocTablesReady, Tables: DocTablesOf(lsp.DocumentTablesResult{Tables: base}, nil)}, "")

	rng := rand.New(rand.NewPCG(1, 2))

	for range 5 {
		perm := slices.Clone(base)
		rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })

		got := DocTableGroups(DocTablesView{Status: DocTablesReady, Tables: DocTablesOf(lsp.DocumentTablesResult{Tables: perm}, nil)}, "")
		for role := range got {
			if !SameTableTree(got[role], want[role]) {
				t.Fatalf("permutation changed the tree:\n%s", strings.Join(flat(got[role]), "\n"))
			}
		}
	}

	if f := flat(want[RoleReference]); !slices.Equal(f, []string{
		"Reference Tables", "  a", "    X", "      t3", "    y", "      t1", "  B", "    x", "      t", "  b", "    x", "      t2",
		"  Unresolved", "    d.t",
	}) {
		t.Fatalf("order =\n%s", strings.Join(f, "\n"))
	}

	seen := map[string]bool{}

	var walk func(n TableTreeNode)

	walk = func(n TableTreeNode) {
		if seen[n.Key] {
			t.Errorf("duplicate key %q", n.Key)
		}

		seen[n.Key] = true

		for _, k := range n.Children {
			walk(k)
		}
	}

	walk(want[0])
	walk(want[1])
}

func TestDocTableGroupsFilter(t *testing.T) {
	res := lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
		dtEntry("bigquery-public-data.samples.shakespeare", "read", 0, nil),
		dtEntry("bigquery-public-data.samples.natality", "read", 0, nil),
		dtEntry("smoke-proj.scratch.summary", "read", 0, nil),
	}}
	v := DocTablesView{Status: DocTablesReady, Tables: DocTablesOf(res, nil)}

	for _, tc := range []struct {
		filter string
		want   []string
	}{
		{"shakes", []string{"Reference Tables", "  bigquery-public-data", "    samples", "      shakespeare"}},
		{"samples", []string{"Reference Tables", "  bigquery-public-data", "    samples", "      natality", "      shakespeare"}},
		{"zzz", []string{"Reference Tables", "  No matches"}},
	} {
		if f := flat(DocTableGroups(v, tc.filter)[RoleReference]); !slices.Equal(f, tc.want) {
			t.Errorf("filter %q =\n%s", tc.filter, strings.Join(f, "\n"))
		}
	}

	// The empty filter is the identity.
	if f := flat(DocTableGroups(v, "")[RoleReference]); len(f) != 8 {
		t.Errorf("unfiltered =\n%s", strings.Join(f, "\n"))
	}
}

func TestDocTableGroupsStatus(t *testing.T) {
	one := DocTablesOf(lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{dtEntry("p.d.t", "read", 0, nil)}}, nil)

	for _, tc := range []struct {
		name string
		v    DocTablesView
		dst  []string
		ref  []string
	}{
		{"none", DocTablesView{Status: DocTablesNone}, []string{"No query open"}, []string{"No query open"}},
		{"waiting", DocTablesView{Status: DocTablesWaiting, Tables: one}, []string{"Analyzing…"}, []string{"Analyzing…"}},
		{"failed", DocTablesView{Status: DocTablesFailed, Err: errors.New("timeout")}, []string{"✕ timeout"}, []string{"✕ timeout"}},
		{"empty", DocTablesView{Status: DocTablesReady}, []string{"This query writes no tables"}, []string{"This query reads no tables"}},
		{
			"syntax empty",
			DocTablesView{Status: DocTablesReady, SyntaxError: true},
			[]string{"No tables found", syntaxNote},
			[]string{"No tables found", syntaxNote},
		},
		{
			"syntax with tables",
			DocTablesView{Status: DocTablesReady, SyntaxError: true, Tables: one},
			[]string{"No tables found", syntaxNote},
			[]string{"p", syntaxNote},
		},
		{
			// An empty group never claims "no tables" above the cut note.
			"cut",
			DocTablesView{Status: DocTablesReady, Tables: DocTables{Groups: one.Groups, Cut: true}},
			[]string{"No tables found", cutNote},
			[]string{"p", cutNote},
		},
		{
			"templated",
			DocTablesView{Status: DocTablesReady, Tables: DocTables{Templated: [2]int{0, 1}}},
			[]string{"This query writes no tables"},
			[]string{"No tables found", "1 templated table name is not listed"},
		},
	} {
		g := DocTableGroups(tc.v, "")

		for role, want := range [2][]string{tc.dst, tc.ref} {
			var got []string

			for _, c := range g[role].Children {
				got = append(got, c.Title)

				if c.Kind == KindPlaceholder && (!c.Secondary || c.Object.Kind != KindPlaceholder) {
					t.Errorf("%s: note %q is not a placeholder row: %+v", tc.name, c.Title, c)
				}
			}

			if !slices.Equal(got, want) {
				t.Errorf("%s: %s = %q, want %q", tc.name, RoleName(role), got, want)
			}
		}
	}
}

const (
	syntaxNote = "Statements with syntax errors are not listed"
	cutNote    = "Only the first 256 table references are listed"
)

func TestSameTableTree(t *testing.T) {
	res := func(m *lsp.TableMetaInfo, extra ...lsp.DocumentTableEntry) DocTablesView {
		r := lsp.DocumentTablesResult{Tables: append([]lsp.DocumentTableEntry{dtEntry("p.d.t", "read", 0, m), dtEntry("p.d.o", "write", 0, nil)}, extra...)}

		return DocTablesView{Status: DocTablesReady, Tables: DocTablesOf(r, nil)}
	}

	a := DocTableGroups(res(nil), "")
	if b := DocTableGroups(res(nil), ""); !SameTableTree(a[0], b[0]) || !SameTableTree(a[1], b[1]) {
		t.Error("identical input differs")
	}

	// Metadata that changes the kind (and icon).
	if b := DocTableGroups(res(dtMeta("VIEW")), ""); SameTableTree(a[RoleReference], b[RoleReference]) {
		t.Error("kind change not seen")
	}

	// Tooltip only: a statement inserted above renumbers "Read by
	// statement N" and changes nothing else.
	moved := lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{dtEntry("p.d.t", "read", 1, nil), dtEntry("p.d.o", "write", 0, nil)}}
	if c := DocTableGroups(DocTablesView{Status: DocTablesReady, Tables: DocTablesOf(moved, nil)}, ""); SameTableTree(a[RoleReference], c[RoleReference]) {
		t.Error("tooltip-only change not seen")
	}

	b := DocTableGroups(res(dtMeta("TABLE")), "")

	// A change in the other group leaves this one alone.
	if !SameTableTree(a[RoleDestination], b[RoleDestination]) {
		t.Error("destination changed with a reference-only change")
	}
}

func TestStatementList(t *testing.T) {
	if got := statementList([]int{1}); got != "statement 2" {
		t.Error(got)
	}

	sts := make([]int, 12)
	for i := range sts {
		sts[i] = i
	}

	if got := statementList(sts); got != "statements 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, and 2 more" {
		t.Error(got)
	}
}

func TestRoleNames(t *testing.T) {
	for role := range 2 {
		if r, ok := RoleOf(RoleName(role)); !ok || r != role {
			t.Errorf("role %d round trip", role)
		}
	}

	if _, ok := RoleOf("jobs"); ok {
		t.Error("unknown role accepted")
	}
}
