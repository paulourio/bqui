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
		want []Term
	}{
		{"", nil},
		{"   \t ", nil},
		{"Orders", []Term{{Text: "orders"}}},
		{"a  b", []Term{{Text: "a"}, {Text: "b"}}},
		{`"daily orders"`, []Term{{Text: "daily orders"}}},
		{`"unclosed phrase`, []Term{{Text: "unclosed phrase"}}},
		{`""`, nil},
		{"-staging", []Term{{Text: "staging", Negated: true}}},
		{"-", []Term{{Text: "-"}}},
		{`-"a b"`, []Term{{Text: "a b", Negated: true}}},
		{"sql:select", []Term{{Field: "sql", Text: "select"}}},
		{"SQL:Select", []Term{{Field: "sql", Text: "select"}}},
		{`sql:"from t"`, []Term{{Field: "sql", Text: "from t"}}},
		{"-state:error", []Term{{Field: "state", Text: "error", Negated: true}}},
		{"state:", nil},
		{`state:""`, nil},
		{"state: sql", []Term{{Text: "sql"}}},
		// Undeclared qualifiers stay bare text, including the colon.
		{"a:b", []Term{{Text: "a:b"}}},
		{"-a:b", []Term{{Text: "a:b", Negated: true}}},
		{"nope:x y", []Term{{Text: "nope:x"}, {Text: "y"}}},
		// A quote inside a bare word is not a phrase.
		{`ab"c`, []Term{{Text: `ab"c`}}},
	}
	for _, tc := range tests {
		got := Parse(tc.in, testSchema).Terms()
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

var aliasSchema = Schema{
	Fields:  []string{"j", "u", "q"},
	Aliases: map[string]string{"job": "j", "user": "u", "id": "missing"},
	Default: []string{"j", "u", "q"},
}

func TestParseAliases(t *testing.T) {
	tests := []struct {
		in   string
		want []Term
	}{
		{"j:abc", []Term{{Field: "j", Text: "abc"}}},
		{"job:abc", []Term{{Field: "j", Text: "abc"}}},
		{"JOB:Abc", []Term{{Field: "j", Text: "abc"}}},
		{"-user:ann", []Term{{Field: "u", Text: "ann", Negated: true}}},
		{`user:"ann b"`, []Term{{Field: "u", Text: "ann b"}}},
		// An alias of an undeclared field, and a dropped name, stay bare text.
		{"id:abc", []Term{{Text: "id:abc"}}},
		{"sql:abc", []Term{{Text: "sql:abc"}}},
		{"job:", nil},
	}
	for _, tc := range tests {
		got := Parse(tc.in, aliasSchema).Terms()
		if !slices.Equal(got, tc.want) {
			t.Errorf("Parse(%q) terms = %+v, want %+v", tc.in, got, tc.want)
		}
	}
	row := mapRow{"j": "bqui_9F2", "u": "ann@example.com", "q": "SELECT 1"}
	for _, in := range []string{"job:9f2", "j:9f2", "user:ann", "-user:bob"} {
		if !Parse(in, aliasSchema).Match(row) {
			t.Errorf("%q does not match %v", in, row)
		}
	}
}

func TestExtract(t *testing.T) {
	isJob := func(t Term) bool { return t.Field == "j" }
	tests := []struct {
		in, rest string
		taken    []Term
	}{
		{"", "", nil},
		{"Orders  -X", "Orders  -X", nil},
		{"j:abc Orders", "  Orders", []Term{{Field: "j", Text: "abc"}}},
		{"Orders JOB:ABC", "Orders  ", []Term{{Field: "j", Text: "abc"}}},
		{"-j: Orders", "  Orders", []Term{{Field: "j", Negated: true}}},
		{"j:", " ", []Term{{Field: "j"}}},
		{`"A b"j:x"C d"`, `"A b"  d"`, []Term{{Field: "j", Text: "x\"c"}}},
		{`"A b"j:"x"C`, `"A b" C`, []Term{{Field: "j", Text: "x"}}},
		{`u:Ann j:1 q:"Sel ect" j:2`, `u:Ann   q:"Sel ect"  `, []Term{{Field: "j", Text: "1"}, {Field: "j", Text: "2"}}},
	}
	for _, tc := range tests {
		rest, taken := Extract(tc.in, aliasSchema, isJob)
		if rest != tc.rest || !slices.Equal(taken, tc.taken) {
			t.Errorf("Extract(%q) = %q %+v, want %q %+v", tc.in, rest, taken, tc.rest, tc.taken)
		}
		// The rest parses to the terms Extract left.
		var want []Term
		for _, term := range Parse(tc.in, aliasSchema).Terms() {
			if !isJob(term) {
				want = append(want, term)
			}
		}
		if got := Parse(rest, aliasSchema).Terms(); !slices.Equal(got, want) {
			t.Errorf("Parse(rest of %q) = %+v, want %+v", tc.in, got, want)
		}
	}
}

func FuzzExtract(f *testing.F) {
	for _, seed := range []string{"", `"`, `-j:`, "j:a b", `"a"j:"b"c`, "-", "job:x -user:y"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		isJob := func(t Term) bool { return t.Field == "j" }
		rest, _ := Extract(in, aliasSchema, isJob)
		var want []Term
		for _, term := range Parse(in, aliasSchema).Terms() {
			if !isJob(term) {
				want = append(want, term)
			}
		}
		if got := Parse(rest, aliasSchema).Terms(); !slices.Equal(got, want) {
			t.Fatalf("Parse(rest %q of %q) = %+v, want %+v", rest, in, got, want)
		}
	})
}
