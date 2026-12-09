package search

import (
	"slices"
	"strings"
)

// Prefix documents one qualifier: the name a schema declares, its synonyms,
// what it matches and an example. Every search box's help comes from these
// entries, so a qualifier reads the same wherever it is accepted.
type Prefix struct {
	Name    string
	Aliases []string
	Matches string
	Example string
	// JobsOnly marks a qualifier that BigQuery jobs alone honor: catalog
	// objects and workbooks ignore it.
	JobsOnly bool
}

// prefixes is the one table of qualifier names, synonyms and descriptions
// (docs/search-grammar.md, section 2.1). NewSchema reads its synonyms and
// Help its descriptions.
var prefixes = []Prefix{
	{Name: "p", Matches: "project ID", Example: "p:prod"},
	{Name: "ds", Matches: "dataset name", Example: "ds:sales"},
	{Name: "tb", Matches: "table, view, model or routine name", Example: "tb:orders"},
	{Name: "j", Aliases: []string{"job"}, Matches: "job ID", Example: "job:bquxjob_1a2b"},
	{Name: "u", Aliases: []string{"user"}, Matches: "user email", Example: "u:ann"},
	{Name: "q", Matches: "SQL text", Example: `q:"group by"`},
	{Name: "w", Matches: "workbook name or path", Example: "w:finance"},
	{Name: "l", Aliases: []string{"label"}, Matches: "label: key=value, key or =value", Example: "l:team=data"},
	{Name: "state", Matches: "job state: done, running or error", Example: "state:error"},
	{Name: "type", Matches: "job type: QUERY, LOAD, COPY or EXTRACT", Example: "type:load"},
	{Name: "error", Matches: "error message", Example: "error:quota"},
	{Name: "past", Matches: "created in the last span (units m, h, d, w)", Example: "past:10h", JobsOnly: true},
	{Name: "between", Matches: "created between two ages ago", Example: "between:30d-15d", JobsOnly: true},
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
	b.WriteString("Every word must match, ignoring case and accents. \"Two words\" matches a phrase.\n")
	b.WriteString("-word hides what it matches; a search of only -words starts from everything.\n")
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
