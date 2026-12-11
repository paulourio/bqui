package search

import (
	"slices"
	"strings"
	"testing"
)

func TestNewSchemaAliasesFromPrefixTable(t *testing.T) {
	s := NewSchema([]string{"j"}, "j", "u", "past")
	if s.Aliases["job"] != "j" || s.Aliases["user"] != "u" || len(s.Aliases) != 2 {
		t.Errorf("aliases = %v", s.Aliases)
	}

	if got := Parse("JOB:x user:y past:1d", s).Terms(); len(got) != 3 || got[0].Field != "j" || got[1].Field != "u" || got[2].Field != "past" {
		t.Errorf("terms = %+v", got)
	}

	// A schema without l: keeps label: as text.
	if got := Parse("label:x", s).Terms(); len(got) != 1 || got[0].Field != "" {
		t.Errorf("label: without l: = %+v", got)
	}
}

func TestHelp(t *testing.T) {
	for _, p := range prefixes {
		names := append([]string{p.Name}, p.Aliases...)
		qualifier, _, _ := strings.Cut(p.Example, ":")
		if p.Name == "" || p.Matches == "" || !slices.Contains(names, qualifier) {
			t.Errorf("prefix entry %+v lacks a description or an example of its own", p)
		}
	}

	s := NewSchema(nil, "j", "past", "between")
	help := Help(s)
	for _, want := range []string{
		"\"Two words\"", "-word hides",
		"j: or job:  job ID, as job:bquxjob_1a2b",
		"past:  created or changed in the last span (units m, h, d, w) (jobs only), as past:10h",
		"between:  created or changed between two ages ago (jobs only), as between:30d-15d",
		"past: and between: apply to BigQuery jobs only.",
		"Example: daily job:bquxjob_1a2b -past:10h",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}

	if got := Undocumented(Schema{Fields: []string{"j", "nope"}}); len(got) != 1 || got[0] != "nope" {
		t.Errorf("Undocumented = %v", got)
	}

	// A schema without prefixes has only the shared rules, and a catalog
	// schema says nothing about jobs-only windows.
	if h := Help(Schema{}); strings.Contains(h, "Prefixes") {
		t.Errorf("empty schema help:\n%s", h)
	}

	if h := Help(NewSchema(nil, "p", "ds", "tb")); strings.Contains(h, "jobs only") {
		t.Errorf("catalog help names jobs-only windows:\n%s", h)
	}
}
