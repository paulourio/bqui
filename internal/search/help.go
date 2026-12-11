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

// kindNames names the kinds in ScopeText's order.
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

// ScopeText names the kinds in k as docs/search-grammar.md section 2.1
// writes them: "Catalog" stands for all three catalog kinds.
func ScopeText(k Kind) string {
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
	// JobsOnly marks a qualifier that BigQuery jobs alone honor: catalog
	// objects and workbooks ignore it.
	JobsOnly bool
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
		Scope: windowScope, JobsOnly: true,
	},
	{
		Name: "between", Matches: "created or changed between two ages ago", Example: "between:30d-15d",
		Scope: windowScope, JobsOnly: true,
	},
}

// Applies returns the kinds of object the qualifier field describes, or
// AllKinds for a bare term ("") and for a field the table does not name,
// such as a box's default fields.
func Applies(field string) Kind {
	if p, ok := Describe(field); ok {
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

// Describe returns the documentation of the qualifier name (not a synonym).
func Describe(name string) (Prefix, bool) {
	i := slices.IndexFunc(prefixes, func(p Prefix) bool { return p.Name == name })
	if i < 0 {
		return Prefix{}, false
	}

	return prefixes[i], true
}

// NewSchema returns a schema accepting the named qualifiers, each with the
// synonyms the prefix table gives it, and searching defaults with a bare
// term.
func NewSchema(defaults []string, fields ...string) Schema {
	s := Schema{Fields: slices.Clone(fields), Default: slices.Clone(defaults)}
	for _, f := range fields {
		p, _ := Describe(f)
		for _, a := range p.Aliases {
			if s.Aliases == nil {
				s.Aliases = make(map[string]string)
			}
			s.Aliases[a] = f
		}
	}

	return s
}

// Undocumented returns the qualifiers s accepts that the prefix table does
// not describe (tests keep it empty for every search box).
func Undocumented(s Schema) []string {
	var out []string
	for _, f := range s.Fields {
		if _, ok := Describe(f); !ok {
			out = append(out, f)
		}
	}

	return out
}

// Help is the search-syntax help for a box parsing with s: the rules every
// box shares, then one line per qualifier s accepts, in the schema's order.
func Help(s Schema) string {
	var b strings.Builder
	b.WriteString(sharedRules)
	if len(s.Fields) == 0 {
		return strings.TrimSuffix(b.String(), "\n")
	}

	b.WriteString("\nPrefixes:\n")
	var examples []string
	jobsOnly := false
	for _, f := range s.Fields {
		p, ok := Describe(f)
		b.WriteString(f + ":")
		for _, a := range sortedAliases(s, f) {
			b.WriteString(" or " + a + ":")
		}
		if ok {
			b.WriteString("  " + p.Matches)
			if p.JobsOnly {
				b.WriteString(" (jobs only)")
				jobsOnly = true
			}
			if p.Example != "" {
				b.WriteString(", as " + p.Example)
				if len(examples) < 2 {
					examples = append(examples, p.Example)
				}
			}
		}
		b.WriteByte('\n')
	}

	if jobsOnly {
		b.WriteString("past: and between: apply to BigQuery jobs only.\n")
	}
	// The example shows a word, a prefix and, when there is a second one, a
	// negated prefix.
	if len(examples) > 0 {
		ex := "daily " + examples[0]
		if len(examples) > 1 {
			ex += " -" + examples[1]
		}
		b.WriteString("\nExample: " + ex)
	}

	return strings.TrimSuffix(b.String(), "\n")
}

// sharedRules opens every box's help.
const sharedRules = "Every word must match, ignoring case and accents. \"Two words\" matches a phrase.\n" +
	"-word hides what it matches; a search of only -words starts from everything.\n"

// CatalogWindowNote says that time windows find no catalog object yet:
// catalog results have no times until bqlang supplies them.
//
// phase 2: delete once SearchPredicate.Window (bqlang v1.30.0) is sent.
const CatalogWindowNote = "past: and between: don't search the catalog yet."

// HelpFor is the search-syntax help of box b: the rules every box shares,
// then one line per qualifier b applies, in the prefix table's order, with
// the kinds it describes when they are not all of b's, and the qualifiers
// b ignores.
func HelpFor(b Box) string {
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
			buf.WriteString(" (" + strings.ToLower(ScopeText(in)) + ")")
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
		buf.WriteString(CatalogWindowNote + "\n")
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

// sortedAliases returns the synonyms s declares for field, sorted.
func sortedAliases(s Schema, field string) []string {
	var out []string
	for a, f := range s.Aliases {
		if f == field {
			out = append(out, a)
		}
	}
	slices.Sort(out)

	return out
}
