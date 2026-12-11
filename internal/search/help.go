package search

import (
	"slices"
	"strings"
)

// Kind is a set of the kinds of object the search boxes list. A qualifier's
// Scope says which kinds it describes, and a Box's Kinds which it lists.
type Kind uint8

// The kinds of object. Tables means every dataset leaf (tables, views,
// models, routines); Jobs includes local runs.
const (
	Projects Kind = 1 << iota
	Datasets
	Tables
	Jobs
	Queries
	Snapshots

	// Catalog is the BigQuery catalog: projects, datasets and their leaves.
	Catalog = Projects | Datasets | Tables
	// AllKinds is every kind.
	AllKinds = Catalog | Jobs | Queries | Snapshots
)

// kindNames names the kinds in scopeText's order.
var kindNames = []struct {
	k    Kind
	name string
}{
	{Projects, "Projects"},
	{Datasets, "Datasets"},
	{Tables, "Tables"},
	{Jobs, "Jobs"},
	{Queries, "Queries"},
	{Snapshots, "Snapshots"},
}

// scopeText names the kinds in k as docs/search-grammar.md section 2.1
// writes them: "Catalog" stands for all three catalog kinds.
func scopeText(k Kind) string {
	var names []string
	if k&Catalog == Catalog {
		names = append(names, "Catalog")
		k &^= Catalog
	}

	for _, n := range kindNames {
		if k&n.k != 0 {
			names = append(names, n.name)
		}
	}

	return strings.Join(names, ", ")
}

// Prefix documents one qualifier: its name, its synonyms, the kinds of
// object it describes, what it matches and an example. Every search box's
// grammar and help come from these entries, so a qualifier reads the same
// wherever it is typed.
type Prefix struct {
	Name    string
	Aliases []string
	Matches string
	Example string
	// Scope is the kinds of object the qualifier describes. A positive term
	// drops results of other kinds, and a box that lists none of them
	// ignores the term and says so (Box.Note).
	Scope Kind
}

// windowScope is the kinds past: and between: describe. Projects have no
// times.
const windowScope = Datasets | Tables | Jobs | Queries | Snapshots

// prefixes is the one table of qualifier names, synonyms, scopes and
// descriptions (docs/search-grammar.md, section 2.1). Its order is the
// grammar's field order and the help's line order.
var prefixes = []Prefix{
	{Name: "p", Matches: "project ID", Example: "p:prod", Scope: Catalog | Jobs},
	{Name: "ds", Matches: "dataset name", Example: "ds:sales", Scope: Datasets | Tables},
	{Name: "tb", Matches: "table, view, model or routine name", Example: "tb:orders", Scope: Tables},
	{
		Name: "l", Aliases: []string{"label"}, Matches: "label: key=value, key or =value", Example: "l:team=data",
		Scope: Datasets | Tables | Jobs | Queries,
	},
	{Name: "j", Aliases: []string{"job"}, Matches: "job ID", Example: "job:bquxjob_1a2b", Scope: Jobs},
	{Name: "u", Aliases: []string{"user"}, Matches: "user email", Example: "u:ann", Scope: Jobs},
	{Name: "q", Matches: "SQL text", Example: `q:"group by"`, Scope: Jobs | Queries | Snapshots},
	{Name: "w", Matches: "workbook name or path", Example: "w:finance", Scope: Queries | Snapshots},
	{Name: "state", Matches: "job state: done, running or error", Example: "state:error", Scope: Jobs},
	{Name: "type", Matches: "job type: QUERY, LOAD, COPY or EXTRACT", Example: "type:load", Scope: Jobs},
	{Name: "error", Matches: "error message", Example: "error:quota", Scope: Jobs},
	{
		Name: "past", Matches: "created or changed in the last span (units m, h, d, w)", Example: "past:10h",
		Scope: windowScope,
	},
	{
		Name: "between", Matches: "created or changed between two ages ago", Example: "between:30d-15d",
		Scope: windowScope,
	},
}

// Applies returns the kinds of object the qualifier field describes, or
// AllKinds for a bare term ("") and for a field the table does not name,
// such as a box's default fields.
func Applies(field string) Kind {
	if p, ok := describe(field); ok {
		return p.Scope
	}

	return AllKinds
}

// NewGrammar returns the one search grammar: every qualifier of the prefix
// table with its synonyms, in the table's order, and defaults as the fields
// a bare term searches.
func NewGrammar(defaults ...string) Schema {
	s := Schema{Default: slices.Clone(defaults), Aliases: make(map[string]string)}
	for _, p := range prefixes {
		s.Fields = append(s.Fields, p.Name)
		for _, a := range p.Aliases {
			s.Aliases[a] = p.Name
		}
	}

	return s
}

// describe returns the documentation of the qualifier name (not a synonym).
func describe(name string) (Prefix, bool) {
	i := slices.IndexFunc(prefixes, func(p Prefix) bool { return p.Name == name })
	if i < 0 {
		return Prefix{}, false
	}

	return prefixes[i], true
}

// sharedRules opens every box's help.
const sharedRules = "Every word must match, ignoring case and accents. \"Two words\" matches a phrase.\n" +
	"-word hides what it matches; a search of only -words starts from everything.\n"

// catalogTimesHelp says which times windows match catalog objects on, in
// the help of every box that lists the catalog.
const catalogTimesHelp = "past: and between: match catalog objects on the times the cache holds: " +
	"tables never opened or indexed on their creation time only, " +
	"and views also on their base tables' times."

// Help is the search-syntax help of box b: the rules every box shares,
// then one line per qualifier b applies, in the prefix table's order, with
// the kinds it describes when they are not all of b's, and the qualifiers
// b ignores.
func Help(b Box) string {
	var buf strings.Builder
	buf.WriteString(sharedRules)
	buf.WriteString("\nPrefixes:\n")

	var examples, skipped []string

	for _, p := range prefixes {
		if !b.Applies(p.Name) {
			skipped = append(skipped, p.Name+":")

			continue
		}

		buf.WriteString(p.Name + ":")
		for _, a := range p.Aliases {
			buf.WriteString(" or " + a + ":")
		}

		buf.WriteString("  " + p.Matches)
		if in := p.Scope & b.Kinds; in != b.Kinds {
			buf.WriteString(" (" + strings.ToLower(scopeText(in)) + ")")
		}

		buf.WriteString(", as " + p.Example + "\n")
		if len(examples) < 2 {
			examples = append(examples, p.Example)
		}
	}

	if len(skipped) > 0 {
		buf.WriteString("Not used here: " + strings.Join(skipped, ", ") + "\n")
	}

	if b.Applies("past") && b.Kinds&Catalog != 0 {
		buf.WriteString(catalogTimesHelp + "\n")
	}

	// The example shows a word, a prefix and, when there is a second one, a
	// negated prefix.
	if len(examples) > 0 {
		ex := "daily " + examples[0]
		if len(examples) > 1 {
			ex += " -" + examples[1]
		}

		buf.WriteString("\nExample: " + ex)
	}

	return strings.TrimSuffix(buf.String(), "\n")
}
