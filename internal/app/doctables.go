package app

import (
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/catalog"
	"github.com/paulourio/bqlang/lsp"
)

// maxServerDocTables is bqpls' cap on bqpls/documentTables entries
// (analysis.MaxDocumentTableEntries, internal to bqlang).
const maxServerDocTables = 256

// maxStatementsListed bounds the statement numbers a table's tooltip names.
const maxStatementsListed = 10

// Document table roles, indexing DocTables.Groups and DocTableGroups;
// RoleTemp is the Temp Tables group (TempTableGroup).
const (
	RoleDestination = 0 // tables the query writes
	RoleReference   = 1 // tables the query reads
	RoleTemp        = 2 // temp tables the query creates, and its result
)

// roleKeys are the group keys of the roles.
var roleKeys = [3]string{"dst", "ref", "tmp"}

// RoleName names a role in the saved layout and in smoke checks.
func RoleName(role int) string { return [3]string{"destination", "reference", "temp"}[role] }

// RoleOf parses RoleName; false for anything else.
func RoleOf(name string) (int, bool) {
	switch name {
	case "destination":
		return RoleDestination, true
	case "reference":
		return RoleReference, true
	case "temp":
		return RoleTemp, true
	}

	return 0, false
}

// unresolvedTitle names the pseudo-project of names bqpls could not
// complete (no billing project or default_project applied).
const unresolvedTitle = "Unresolved"

// DocTable is one table the open document reads or writes.
type DocTable struct {
	// Project and Dataset are "" when no default applied; Table is the
	// last path segment ("events_*" for a wildcard).
	Project, Dataset, Table string
	// Info is the object for the explorer's actions: what the explorer
	// lists under the same name, else built from the ref and metadata.
	Info ObjectInfo
	// Cached reports bqpls had metadata (meta != nil); Type, Rows and
	// Bytes come from it.
	Cached      bool
	Type        string
	Rows, Bytes *int64
	Statements  []int // 0-based, ascending, deduplicated
	Other       []int // statements of the other role, if the table has both
}

// Resolved reports whether the table has a project and dataset.
func (t DocTable) Resolved() bool { return t.Project != "" && t.Dataset != "" }

// DocTables is the open document's tables by role.
type DocTables struct {
	Groups [2][]DocTable // by RoleDestination, RoleReference
	// Cut reports the server's list stopped at its 256-entry cap.
	Cut bool
	// Templated counts the distinct table names per role dropped because
	// they contain a template.
	Templated [2]int
}

// ObjectLookup finds what the explorer has listed under a name
// (project, dataset, table or shard prefix).
type ObjectLookup func(project, dataset, name string) (ObjectInfo, bool)

// DocTablesOf turns a bqpls/documentTables reply into the two groups.
// Entries with the same role and the same exact path merge; a table with
// both roles is listed in both groups. Names keep their case: BigQuery
// dataset and table names are case-sensitive. lookup may be nil.
func DocTablesOf(res lsp.DocumentTablesResult, lookup ObjectLookup) DocTables {
	var out DocTables

	out.Cut = res.Truncated && len(res.Tables) >= maxServerDocTables

	type key struct {
		role                    int
		project, dataset, table string
	}

	index := map[key]int{}
	templated := [2]map[string]bool{{}, {}}

	for _, e := range res.Tables {
		role := RoleReference
		if e.Role == "write" {
			role = RoleDestination
		}

		if isTemplated(e.Ref) {
			templated[role][e.Ref] = true

			continue
		}

		ref, err := catalog.ParseTableRef(e.Ref)
		if err != nil {
			continue
		}

		k := key{role, ref.Project, ref.Dataset, ref.Table}
		if i, ok := index[k]; ok {
			t := &out.Groups[role][i]
			t.Statements = append(t.Statements, e.Statement)
			mergeMeta(t, e.Meta)

			continue
		}

		t := DocTable{Project: ref.Project, Dataset: ref.Dataset, Table: ref.Table, Statements: []int{e.Statement}}
		mergeMeta(&t, e.Meta)
		index[k] = len(out.Groups[role])
		out.Groups[role] = append(out.Groups[role], t)
	}

	for role := range out.Groups {
		out.Templated[role] = len(templated[role])

		for i := range out.Groups[role] {
			t := &out.Groups[role][i]
			slices.Sort(t.Statements)
			t.Statements = slices.Compact(t.Statements)
			t.Info = tableInfo(*t, lookup)
		}
	}

	// Cross-reference before sorting: index holds positions in input order.
	for role := range out.Groups {
		for i := range out.Groups[role] {
			t := &out.Groups[role][i]
			if j, ok := index[key{1 - role, t.Project, t.Dataset, t.Table}]; ok {
				t.Other = out.Groups[1-role][j].Statements
			}
		}
	}

	for role := range out.Groups {
		slices.SortFunc(out.Groups[role], compareDocTables)
	}

	return out
}

// isTemplated reports a name that holds a template: bqpls' placeholder
// for a bare template, or template delimiters left in a quoted path.
func isTemplated(ref string) bool {
	return strings.Contains(ref, "__bqpls_") || strings.Contains(ref, "{{") || strings.Contains(ref, "{%")
}

func mergeMeta(t *DocTable, m *lsp.TableMetaInfo) {
	if m == nil || t.Cached {
		return
	}

	t.Cached, t.Type, t.Rows, t.Bytes = true, m.Type, m.NumRows, m.NumBytes
}

// tableInfo is the object behind a table row. Metadata decides the kind;
// without it, the explorer's listing does, and otherwise it is a table.
func tableInfo(t DocTable, lookup ObjectLookup) ObjectInfo {
	if !t.Resolved() {
		return ObjectInfo{Kind: KindPlaceholder, Project: t.Project, Dataset: t.Dataset, Name: t.Table}
	}

	name, shard := strings.CutSuffix(t.Table, "*")

	info := ObjectInfo{Kind: KindTable, Project: t.Project, Dataset: t.Dataset, Name: name}
	if lookup != nil {
		if o, ok := lookup(t.Project, t.Dataset, name); ok {
			info = o
			info.ID = 0
		}
	}

	switch {
	case shard:
		info.Kind = KindShardGroup
	case t.Cached:
		info.Kind, info.TableType = tableKind(t.Type), t.Type
	}

	return info
}

func compareDocTables(a, b DocTable) int {
	if a.Resolved() != b.Resolved() {
		if a.Resolved() {
			return -1
		}

		return 1
	}

	// Case-insensitive, then exact, per component: names that differ only
	// in case stay apart, so each project and dataset is one run.
	for _, p := range [][2]string{{a.Project, b.Project}, {a.Dataset, b.Dataset}, {a.Table, b.Table}} {
		if c := strings.Compare(strings.ToLower(p[0]), strings.ToLower(p[1])); c != 0 {
			return c
		}

		if c := strings.Compare(p[0], p[1]); c != 0 {
			return c
		}
	}

	return 0
}

// DocTablesStatus is where the document tables of the open query stand.
type DocTablesStatus int

// Document tables states.
const (
	DocTablesNone    DocTablesStatus = iota // no query open
	DocTablesWaiting                        // bqpls has not analysed it yet
	DocTablesReady
	DocTablesFailed
)

// TableTreeNode is one row of the Destination, Referenced or Temp Tables
// group.
type TableTreeNode struct {
	// Key is stable whatever the input order: the role and path
	// components joined by \x1f ("dst\x1fp\x1fd\x1ft"); notes and status
	// rows use a "#" component, which no project name has.
	Key       string
	Kind      NodeKind // KindSection (group), KindProject, KindDataset, table kinds, KindPlaceholder
	Title     string
	Detail    string // tooltip
	Secondary bool   // dimmed: status rows, notes, unresolved names
	// Object is the explorer object of a project, dataset or table row
	// (ID 0: not an explorer node). Unresolved tables have
	// KindPlaceholder.
	Object   ObjectInfo
	Children []TableTreeNode
	// Temp is set on the Temp Tables group's temp table and result rows.
	Temp *TempRef
}

// DocTablesView is everything the two groups show.
type DocTablesView struct {
	Status      DocTablesStatus
	Err         error
	Tables      DocTables
	Temps       DocTemps
	SyntaxError bool // the open document has a bqpls "syntax" diagnostic
}

const keySep = "\x1f"

// TableKey builds a table tree key from a role and path components.
func TableKey(role int, parts ...string) string {
	return strings.Join(append([]string{roleKeys[role]}, parts...), keySep)
}

// The notes a group shows when a statement of the query does not parse.
const (
	SyntaxReadNote  = "Tables of statements with syntax errors are found by name"
	SyntaxWriteNote = "Statements with syntax errors are not listed"
)

// DocTableGroups builds the Destination Tables and Referenced Tables
// groups. filter (lower case, "" for none) keeps rows whose title contains
// it, their ancestors, and every row under a matching project or dataset.
func DocTableGroups(v DocTablesView, filter string) [2]TableTreeNode {
	return [2]TableTreeNode{docTableGroup(v, RoleDestination, filter), docTableGroup(v, RoleReference, filter)}
}

var groupTitles = [2][2]string{
	{"Destination Tables", "Tables the open query writes"},
	{"Referenced Tables", "Tables the open query reads"},
}

func docTableGroup(v DocTablesView, role int, filter string) TableTreeNode {
	g := TableTreeNode{Key: roleKeys[role], Kind: KindSection, Title: groupTitles[role][0], Detail: groupTitles[role][1]}

	// Notes and status rows carry a placeholder object: nothing to inspect.
	note := func(id, text, tip string) TableTreeNode {
		return TableTreeNode{
			Key: TableKey(role, "#"+id), Kind: KindPlaceholder, Title: text, Detail: tip, Secondary: true,
			Object: ObjectInfo{Kind: KindPlaceholder},
		}
	}

	tables := v.Tables.Groups[role]
	if v.Status != DocTablesReady {
		tables = nil
	}

	g.Children = filterTableTree(tableTree(role, tables), filter)

	if len(g.Children) == 0 {
		var text string

		switch {
		case v.Status == DocTablesNone:
			text = "No query open"
		case v.Status == DocTablesWaiting:
			text = "Analyzing…"
		case v.Status == DocTablesFailed:
			text = "✕ Could not list the tables"
			if v.Err != nil {
				text = "✕ " + v.Err.Error()
			}
		case len(tables) > 0:
			text = "No matches"
		case v.SyntaxError || v.Tables.Cut || v.Tables.Templated[role] > 0:
			// Some statements went unread: the notes below say which, so
			// the group cannot claim the query has no tables.
			text = "No tables found"
		case role == RoleDestination:
			text = "This query writes no tables"
		default:
			text = "This query reads no tables"
		}

		g.Children = append(g.Children, note("state", text, text))
	}

	if v.Status != DocTablesReady {
		return g
	}

	// For a statement it cannot parse, bqpls lists the tables named after
	// FROM, JOIN and TABLE as read (since bqlang v1.13.0), and none as
	// written.
	switch {
	case v.SyntaxError && role == RoleDestination:
		g.Children = append(g.Children, note("syntax", SyntaxWriteNote,
			"bqpls lists no written tables for a statement it cannot parse."))
	case v.SyntaxError:
		g.Children = append(g.Children, note("syntax", SyntaxReadNote,
			"For a statement it cannot parse, bqpls lists the tables named after FROM, JOIN and TABLE; other tables it reads may be missing."))
	}

	if n := v.Tables.Templated[role]; n > 0 {
		text := Count(uint64(n)) + " templated table names are not listed"
		if n == 1 {
			text = "1 templated table name is not listed"
		}

		g.Children = append(g.Children, note("templated", text, "A table name that holds a template is known only when the template is rendered."))
	}

	if v.Tables.Cut {
		g.Children = append(g.Children, note("cut", "Only the first "+strconv.Itoa(maxServerDocTables)+" table references are listed",
			"bqpls returns at most "+strconv.Itoa(maxServerDocTables)+" table references per query; tables of later statements are left out."))
	}

	return g
}

// tableTree nests sorted tables as project › dataset › table, with the
// unresolved names last under one pseudo-project.
func tableTree(role int, tables []DocTable) []TableTreeNode {
	var (
		out        []TableTreeNode
		unresolved []TableTreeNode
	)

	for _, t := range tables {
		if !t.Resolved() {
			name := t.Table
			if t.Dataset != "" {
				name = t.Dataset + "." + t.Table
			}

			unresolved = append(unresolved, TableTreeNode{
				Key: TableKey(role, "#unresolved", name), Kind: KindPlaceholder, Title: name,
				Detail: name + "\n" + docTableDetail(role, t), Secondary: true, Object: t.Info,
			})

			continue
		}

		if len(out) == 0 || out[len(out)-1].Object.Project != t.Project {
			out = append(out, TableTreeNode{
				Key: TableKey(role, t.Project), Kind: KindProject, Title: t.Project, Detail: t.Project,
				Object: ObjectInfo{Kind: KindProject, Project: t.Project},
			})
		}

		p := &out[len(out)-1]
		if len(p.Children) == 0 || p.Children[len(p.Children)-1].Object.Dataset != t.Dataset {
			p.Children = append(p.Children, TableTreeNode{
				Key: TableKey(role, t.Project, t.Dataset), Kind: KindDataset, Title: t.Dataset, Detail: t.Project + "." + t.Dataset,
				Object: ObjectInfo{Kind: KindDataset, Project: t.Project, Dataset: t.Dataset},
			})
		}

		d := &p.Children[len(p.Children)-1]
		d.Children = append(d.Children, TableTreeNode{
			Key: TableKey(role, t.Project, t.Dataset, t.Table), Kind: t.Info.Kind, Title: t.Table,
			Detail: t.Project + "." + t.Dataset + "." + t.Table + "\n" + docTableDetail(role, t), Object: t.Info,
		})
	}

	if len(unresolved) > 0 {
		out = append(out, TableTreeNode{
			Key: TableKey(role, "#unresolved"), Kind: KindProject, Title: unresolvedTitle, Secondary: true,
			Detail:   "Set a billing project or default_project to resolve these names",
			Object:   ObjectInfo{Kind: KindPlaceholder},
			Children: unresolved,
		})
	}

	return out
}

// docTableDetail is a table row's tooltip below its name: what the cache
// knows, then which statements use it in each role.
func docTableDetail(role int, t DocTable) string {
	var lines []string

	switch {
	case !t.Resolved():
		lines = append(lines, "No project or dataset applies to this name")
	case t.Cached:
		parts := []string{t.Info.Kind.String()}
		if t.Rows != nil {
			parts = append(parts, Count(uint64(max(*t.Rows, 0)))+" rows")
		}

		if t.Bytes != nil {
			parts = append(parts, Bytes(*t.Bytes))
		}

		lines = append(lines, strings.Join(parts, " · "))
	case role == RoleDestination:
		lines = append(lines, "Not loaded, or the table does not exist yet")
	default:
		lines = append(lines, "Not loaded yet")
	}

	verbs := [2]string{"Written", "Read"}
	lines = append(lines, verbs[role]+" by "+statementList(t.Statements))

	if len(t.Other) > 0 {
		lines = append(lines, "Also "+strings.ToLower(verbs[1-role])+" by "+statementList(t.Other))
	}

	return strings.Join(lines, "\n")
}

// statementList names 0-based statements 1-based: "statement 2",
// "statements 1, 3", at most maxStatementsListed of them.
func statementList(sts []int) string {
	word := "statements "
	if len(sts) == 1 {
		word = "statement "
	}

	var parts []string
	for _, s := range sts[:min(len(sts), maxStatementsListed)] {
		parts = append(parts, strconv.Itoa(s+1))
	}

	if n := len(sts) - maxStatementsListed; n > 0 {
		parts = append(parts, "and "+strconv.Itoa(n)+" more")
	}

	return word + strings.Join(parts, ", ")
}

// filterTableTree keeps the rows filter shows: a title match, every row
// under a match, and the ancestors of a match.
func filterTableTree(nodes []TableTreeNode, filter string) []TableTreeNode {
	if filter == "" {
		return nodes
	}

	var out []TableTreeNode

	for _, n := range nodes {
		if strings.Contains(strings.ToLower(n.Title), filter) {
			out = append(out, n)

			continue
		}

		if kids := filterTableTree(n.Children, filter); len(kids) > 0 {
			n.Children = kids
			out = append(out, n)
		}
	}

	return out
}

// SameTableTree reports whether two nodes render identically: keys,
// kinds, titles, tooltips, objects and children.
func SameTableTree(a, b TableTreeNode) bool {
	if a.Key != b.Key || a.Kind != b.Kind || a.Title != b.Title || a.Detail != b.Detail ||
		a.Secondary != b.Secondary || !sameObject(a.Object, b.Object) || len(a.Children) != len(b.Children) ||
		(a.Temp == nil) != (b.Temp == nil) || a.Temp != nil && *a.Temp != *b.Temp {
		return false
	}

	for i := range a.Children {
		if !SameTableTree(a.Children[i], b.Children[i]) {
			return false
		}
	}

	return true
}

func sameObject(a, b ObjectInfo) bool {
	return a.ID == b.ID && a.Kind == b.Kind && a.Project == b.Project && a.Dataset == b.Dataset &&
		a.Name == b.Name && a.TableType == b.TableType && slices.Equal(a.Shards, b.Shards)
}
