package search

import (
	"slices"
	"strings"
	"testing"
)

// labeledRow is a row with a name and labels.
type labeledRow struct {
	name   string
	labels map[string]string
}

func (r labeledRow) Field(name string) (string, bool) { return r.name, name == "name" }

func (r labeledRow) RowLabels() map[string]string { return r.labels }

func TestLabelTerms(t *testing.T) {
	rows := []Row{
		labeledRow{"prod", map[string]string{"team": "Data-Eng", "env": "prod"}},
		labeledRow{"são", map[string]string{"região": "São Paulo"}},
		labeledRow{"bare", nil},
		mapRow{"name": "unlabeled"}, // not Labeled
	}
	tests := []struct {
		query string
		want  []string
	}{
		{"l:team=data", []string{"prod"}},
		{"label:TEAM=eng", []string{"prod"}},
		{"l:env", []string{"prod"}},
		{"l:=prod", []string{"prod"}},
		{"l:team=prod", nil}, // key and value must hold on one label
		{"l:regiao=sao", []string{"são"}},
		{"l:REGIÃO", []string{"são"}},
		// Rows without labels fail a positive l: and pass a negated one.
		{"-l:env=prod", []string{"são", "bare", "unlabeled"}},
		{"-label:regiao", []string{"prod", "bare", "unlabeled"}},
		// l:= names neither key nor value and adds nothing.
		{"l:=", []string{"prod", "são", "bare", "unlabeled"}},
	}
	for _, tc := range tests {
		q := Parse(tc.query, grammar)
		var got []string
		for _, r := range rows {
			if q.Match(r) {
				name, _ := r.Field("name")
				got = append(got, name)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q kept %v, want %v", tc.query, got, tc.want)
		}
	}

	if got := Parse("l:=", grammar).Terms(); len(got) != 0 {
		t.Errorf("l:= terms = %+v", got)
	}

	if LabelHit(nil, "env") || !LabelHit(map[string]string{"env": ""}, "env") {
		t.Error("LabelHit misreads nil or empty-valued labels")
	}
}

var (
	jobBox     = Box{Kinds: Jobs, Noun: "jobs"}
	sidebarBox = Box{Kinds: Catalog | Queries, Skip: []string{"q"}, Noun: "the sidebar"}
	pickerBox  = Box{Kinds: AllKinds, Noun: "Telescope"}
)

func TestBoxFilterAndNote(t *testing.T) {
	tests := []struct {
		box   Box
		query string
		kept  []string // fields of the kept terms
		note  string
	}{
		{jobBox, "w:fin state:done", []string{"state"}, "w: doesn't apply to jobs"},
		{jobBox, "w:fin ds:x -tb:y orders", []string{""}, "w:, ds: and tb: don't apply to jobs"},
		{jobBox, "ds:x w:fin", nil, "ds: and w: don't apply to jobs"},
		// Repeats are named once, and an alias by its canonical prefix.
		{jobBox, "ds:a ds:b", nil, "ds: doesn't apply to jobs"},
		{Box{Kinds: Catalog, Noun: "the catalog"}, "job:x user:y", nil, "j: and u: don't apply to the catalog"},
		// An empty value adds no term and so no note.
		{jobBox, "w: state:done", []string{"state"}, ""},
		{jobBox, "past:1d l:env", []string{"past", "l"}, ""},
		{sidebarBox, "q:select orders", []string{""}, "q: doesn't apply to the sidebar"},
		{sidebarBox, "j:x orders", []string{""}, "j: doesn't apply to the sidebar"},
		{sidebarBox, "past:1d", []string{"past"}, CatalogWindowNote},
		{sidebarBox, "j:x past:1d", []string{"past"}, "j: doesn't apply to the sidebar · " + CatalogWindowNote},
		// A -between: hide window is not a positive window: no sentence.
		{sidebarBox, "-between:3d-1d", []string{"between"}, ""},
		{pickerBox, "w:fin state:done past:1d", []string{"w", "state", "past"}, CatalogWindowNote},
		{Box{Kinds: Jobs | Queries, Noun: "jobs or queries"}, "tb:x past:1d", []string{"past"}, "tb: doesn't apply to jobs or queries"},
	}
	for _, tc := range tests {
		q := Parse(tc.query, grammar)
		var kept []string
		for _, term := range tc.box.Filter(q).Terms() {
			kept = append(kept, term.Field)
		}
		if !slices.Equal(kept, tc.kept) {
			t.Errorf("%s %q kept %q, want %q", tc.box.Noun, tc.query, kept, tc.kept)
		}
		if got := tc.box.Note(q); got != tc.note {
			t.Errorf("%s %q note = %q, want %q", tc.box.Noun, tc.query, got, tc.note)
		}
	}

	// The filtered query still runs the rest of the search.
	q := jobBox.Filter(Parse("ds:x done", grammar))
	if !q.Match(mapRow{"name": "done"}) {
		t.Error("filtered query lost its bare term")
	}
}

func TestHelpFor(t *testing.T) {
	for _, p := range prefixes {
		names := append([]string{p.Name}, p.Aliases...)
		qualifier, _, _ := strings.Cut(p.Example, ":")
		if p.Name == "" || p.Matches == "" || p.Scope == 0 || !slices.Contains(names, qualifier) {
			t.Errorf("prefix entry %+v lacks a description, a scope or an example of its own", p)
		}
	}

	help := HelpFor(jobBox)
	for _, want := range []string{
		"\"Two words\"", "-word hides",
		"j: or job:  job ID, as job:bquxjob_1a2b\n",
		"l: or label:  label: key=value, key or =value, as l:team=data\n",
		"past:  created or changed in the last span (units m, h, d, w), as past:10h\n",
		"Not used here: ds:, tb:, w:\n",
		"Example: daily p:prod -l:team=data",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("job help lacks %q:\n%s", want, help)
		}
	}

	if strings.Contains(help, CatalogWindowNote) || strings.Contains(help, "(jobs") {
		t.Errorf("job help names the catalog or a scope:\n%s", help)
	}

	help = HelpFor(sidebarBox)
	for _, want := range []string{
		"tb:  table, view, model or routine name (tables), as tb:orders\n",
		"l: or label:  label: key=value, key or =value (datasets, tables, queries), as l:team=data\n",
		"w:  workbook name or path (queries), as w:finance\n",
		"Not used here: j:, u:, q:, state:, type:, error:\n",
		CatalogWindowNote,
	} {
		if !strings.Contains(help, want) {
			t.Errorf("sidebar help lacks %q:\n%s", want, help)
		}
	}

	help = HelpFor(pickerBox)
	if strings.Contains(help, "Not used here") || !strings.Contains(help, "p:  project ID (catalog, jobs), as p:prod") {
		t.Errorf("Telescope help:\n%s", help)
	}
}

func TestNewGrammarDeclaresTheTable(t *testing.T) {
	s := NewGrammar("name", "detail")
	var names []string
	for _, p := range prefixes {
		names = append(names, p.Name)
	}
	if !slices.Equal(s.Fields, names) || !slices.Equal(s.Default, []string{"name", "detail"}) {
		t.Errorf("grammar = %+v", s)
	}
	if s.Aliases["job"] != "j" || s.Aliases["user"] != "u" || s.Aliases["label"] != "l" || len(s.Aliases) != 3 {
		t.Errorf("aliases = %v", s.Aliases)
	}

	for field, want := range map[string]Kind{"tb": Tables, "w": Queries | Snapshots, "": AllKinds, "name": AllKinds} {
		if got := Applies(field); got != want {
			t.Errorf("Applies(%q) = %v, want %v", field, got, want)
		}
	}

	if got := ScopeText(Catalog | Jobs); got != "Catalog, Jobs" {
		t.Errorf("ScopeText = %q", got)
	}
	if got := ScopeText(Datasets | Tables | Snapshots); got != "Datasets, Tables, Snapshots" {
		t.Errorf("ScopeText = %q", got)
	}
}
