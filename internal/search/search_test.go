package search

import (
	"slices"
	"testing"
)

var testSchema = Schema{
	Fields:  []string{"sql", "job", "user", "state"},
	Default: []string{"sql", "job", "user"},
}

type mapRow map[string]string

func (r mapRow) Field(name string) (string, bool) {
	v, ok := r[name]
	return v, ok
}

func TestParseTerms(t *testing.T) {
	tests := []struct {
		in   string
		want []term
	}{
		{"", nil},
		{"   \t ", nil},
		{"Orders", []term{{text: "orders"}}},
		{"a  b", []term{{text: "a"}, {text: "b"}}},
		{`"daily orders"`, []term{{text: "daily orders"}}},
		{`"unclosed phrase`, []term{{text: "unclosed phrase"}}},
		{`""`, nil},
		{"-staging", []term{{text: "staging", negated: true}}},
		{"-", []term{{text: "-"}}},
		{`-"a b"`, []term{{text: "a b", negated: true}}},
		{"sql:select", []term{{field: "sql", text: "select"}}},
		{"SQL:Select", []term{{field: "sql", text: "select"}}},
		{`sql:"from t"`, []term{{field: "sql", text: "from t"}}},
		{"-state:error", []term{{field: "state", text: "error", negated: true}}},
		{"state:", nil},
		{`state:""`, nil},
		{"state: sql", []term{{text: "sql"}}},
		// Undeclared qualifiers stay bare text, including the colon.
		{"a:b", []term{{text: "a:b"}}},
		{"-a:b", []term{{text: "a:b", negated: true}}},
		{"nope:x y", []term{{text: "nope:x"}, {text: "y"}}},
		// A quote inside a bare word is not a phrase.
		{`ab"c`, []term{{text: `ab"c`}}},
	}
	for _, tc := range tests {
		got := Parse(tc.in, testSchema).terms
		if !slices.Equal(got, tc.want) {
			t.Errorf("Parse(%q) terms = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestMatch(t *testing.T) {
	rows := map[string]mapRow{
		"select": {"sql": "SELECT word FROM shakespeare", "job": "bqui_9f2", "user": "ann", "state": "done"},
		"failed": {"sql": "SELEC 1", "job": "bqui_a10", "user": "bob", "state": "error"},
		"bare":   {"sql": "SELECT 1", "job": "x", "user": "ann", "state": "done"},
		"nouser": {"sql": "SELECT 2", "job": "y", "state": "done"},
	}
	tests := []struct {
		query string
		want  []string // matching row names, in the order they are declared
	}{
		{"", []string{"select", "failed", "bare", "nouser"}},
		{"word shake", []string{"select"}},
		{"ann", []string{"select", "bare"}},
		{"ann -word", []string{"bare"}},
		{`"from shake"`, []string{"select"}},
		{`"from word"`, nil},
		{`"word from"`, []string{"select"}},
		{"sql:select", []string{"select", "bare", "nouser"}},
		{"sql:select -word", []string{"bare", "nouser"}},
		{"state:error", []string{"failed"}},
		{"-state:error", []string{"select", "bare", "nouser"}},
		// A row without the field never matches a term on it, but a negated
		// term on that field keeps the row.
		{"user:ann", []string{"select", "bare"}},
		{"-user:ann", []string{"failed", "nouser"}},
		{"bqui_9f2", []string{"select"}},
		{"sql:", []string{"select", "failed", "bare", "nouser"}},
		{"unknown:x", nil},
	}
	for _, tc := range tests {
		q := Parse(tc.query, testSchema)
		var got []string
		for _, name := range []string{"select", "failed", "bare", "nouser"} {
			if q.Match(rows[name]) {
				got = append(got, name)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("Match(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestEmpty(t *testing.T) {
	for in, want := range map[string]bool{"": true, " ": true, "state:": true, "x": false, "-x": false} {
		if got := Parse(in, testSchema).Empty(); got != want {
			t.Errorf("Parse(%q).Empty() = %v, want %v", in, got, want)
		}
	}
}

func TestDefaultsAreCopied(t *testing.T) {
	defaults := []string{"sql"}
	s := Schema{Fields: []string{"sql"}, Default: defaults}
	q := Parse("x", s)
	defaults[0] = "job"
	if q.Match(mapRow{"sql": "no", "job": "x"}) {
		t.Error("query saw a default field changed after parsing")
	}
}

func FuzzParseMatch(f *testing.F) {
	for _, seed := range []string{"", `"`, `-"`, "a:b", `sql:"x`, "-", "\"a b\" -c d:e", "é İ"} {
		f.Add(seed)
	}
	row := mapRow{"sql": "SELECT é İ", "job": "j", "user": "u", "state": "done"}
	f.Fuzz(func(_ *testing.T, in string) {
		q := Parse(in, testSchema)
		q.Match(row)
		q.Match(mapRow{})
	})
}
