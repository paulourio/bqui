package sqlmap

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/plan"
)

func checkMapLines(t *testing.T, sql string, p *plan.Plan, want ...string) {
	t.Helper()
	if got := mapLines(t, sql, p); !slices.Equal(got, want) {
		t.Errorf("SQL %s\ngot  %q\nwant %q", sql, got, want)
	}
}

func TestImplicitArrayRead(t *testing.T) {
	c := loadCase(t, "testdata/corpus/p09-unnest.json")
	sql := strings.Replace(c.SQL, "UNNEST(t.hits)", "t.hits", 1)
	checkMapLines(t, sql, c.plan(),
		`S00 Column "h.hitNumber" @7`,
		`S00 Column "t.visitId" @20`,
		"S00 Table \"`bigquery-public-data.google_analytics_sample.ga_sessions_20170801`\" @35",
		`S00 Column "t.hits" @116`,
		`S00 Filter "h.isEntrance" @134 weak`)
	const nested = "SELECT p.label FROM toy.puppets t, t.box.parts p"
	checkMapLines(t, nested, stagesPlan([]string{"S00: Read"}, []steps{{{"READ", "$1:box.parts.label", "FROM synth.toy.puppets"}}}),
		`S00 Column "p.label" @7`, `S00 Table "toy.puppets" @20`, `S00 Column "t.box.parts" @35`)
	checkMapLines(t, nested, stagesPlan([]string{"S00: Read"}, []steps{{{"READ", "$1:box.parts.mass", "FROM synth.toy.puppets"}}}),
		`S00 Table "toy.puppets" @20`, `S00 Column "t.box.parts" @35`)
}

func TestLiteralReadCopySuffix(t *testing.T) {
	const sql = "SELECT SUM(a.thread) FROM toy.spools__1_ a UNION ALL SELECT SUM(b.thread) FROM toy.spools b"
	checkMapLines(t, sql, stagesPlan([]string{"S00: Aggregate", "S01: Aggregate"}, []steps{
		{{"READ", "$1:thread", "FROM synth.toy.spools__1_"}, {"AGGREGATE", "$2 := SUM($1)"}},
		{{"READ", "$1:thread", "FROM synth.toy.spools"}, {"AGGREGATE", "$2 := SUM($1)"}},
	}),
		`S00 Aggregate "SUM(a.thread)" @7`, `S00 Table "toy.spools__1_" @26`,
		`S01 Aggregate "SUM(b.thread)" @60`, `S01 Table "toy.spools" @79`)
}

func TestQualifiedRangeVisibility(t *testing.T) {
	const derived = "SELECT toy.label, d.label FROM craft.beads toy CROSS JOIN (SELECT s.label FROM toy.spools s) d"
	checkMapLines(t, derived, stagesPlan([]string{"S00: Read", "S01: Read"}, []steps{
		{{"READ", "$1:label", "FROM synth.craft.beads"}},
		{{"READ", "$2:label", "FROM synth.toy.spools"}},
	}),
		`S00 Column "toy.label" @7`,
		`S00 Table "craft.beads" @31`,
		`S01 Column "s.label" @66`,
		`S01 Table "toy.spools" @79`)
	const correlated = "SELECT toy.label, (SELECT toy.label) FROM craft.beads toy"
	checkMapLines(t, correlated, stagesPlan([]string{"S00: Read"}, []steps{{{"READ", "$1:label", "FROM synth.craft.beads"}}}),
		`S00 Column "toy.label" @7`, `S00 Column "toy.label" @26`, `S00 Table "craft.beads" @42`)
}

func TestDatePartArgumentPositions(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want []string
	}{
		{"SAFE_DIVIDE(day, 7)", []string{`S00 Column "day" @19`, `S00 Table "toy.clock" @32`}},
		{"DATE_TRUNC(day, MONTH)", []string{`S00 Column "day" @18`, `S00 Table "toy.clock" @35`}},
		{"DATE_DIFF(day, day, DAY)", []string{`S00 Column "day" @17`, `S00 Column "day" @22`, `S00 Table "toy.clock" @37`}},
		{"toy.DATE_TRUNC(day, month)", []string{`S00 Column "day" @22`, `S00 Column "month" @27`, `S00 Table "toy.clock" @39`}},
		{"SAFE.LAST_DAY(day, WEEK(MONDAY))", []string{`S00 Column "day" @21`, `S00 Table "toy.clock" @45`}},
		{"EXTRACT(DAY FROM day)", []string{`S00 Column "day" @24`, `S00 Table "toy.clock" @34`}},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			p := stagesPlan([]string{"S00: Read"}, []steps{{{"READ", "$1:day, $2:month, $3:monday", "FROM synth.toy.clock"}}})
			checkMapLines(t, "SELECT "+tc.expr+" FROM toy.clock", p, tc.want...)
		})
	}
}

func TestCorrelatedBareColumn(t *testing.T) {
	const lookup = "SELECT ARRAY(SELECT i.weight FROM toy.spools i WHERE i.code = lookup_id) FROM toy.puppets p"
	const nested = "SELECT ARRAY(SELECT (SELECT lookup_id) FROM toy.spools i) FROM toy.puppets p"

	for _, tc := range []struct {
		name, sql string
		reads     []steps
		want      []string
	}{
		{
			name: "outer read", sql: lookup,
			reads: []steps{
				{{"READ", "$1:lookup_id", "FROM synth.toy.puppets"}},
				{{"READ", "$1:code, $2:weight", "FROM synth.toy.spools"}},
			}, want: []string{
				`S00 Column "lookup_id" @62`, `S00 Table "toy.puppets" @78`,
				`S01 Column "i.weight" @20`, `S01 Table "toy.spools" @34`, `S01 Column "i.code" @53`,
			},
		},
		{
			name: "inner shadow", sql: lookup,
			reads: []steps{
				{{"READ", "$1:lookup_id", "FROM synth.toy.puppets"}},
				{{"READ", "$1:code, $2:weight, $3:lookup_id", "FROM synth.toy.spools"}},
			}, want: []string{
				`S00 Table "toy.puppets" @78`,
				`S01 Column "i.weight" @20`, `S01 Table "toy.spools" @34`, `S01 Column "i.code" @53`, `S01 Column "lookup_id" @62`,
			},
		},
		{
			name: "unknown inner", sql: lookup,
			reads: []steps{
				{{"READ", "$1:lookup_id", "FROM synth.toy.puppets"}},
			}, want: []string{`S00 Table "toy.puppets" @78`},
		},
		{
			name: "ambiguous outer", sql: "SELECT (SELECT lookup_id) FROM toy.puppets p CROSS JOIN toy.beads b",
			reads: []steps{
				{{"READ", "$1:lookup_id", "FROM synth.toy.puppets"}},
				{{"READ", "$1:lookup_id", "FROM synth.toy.beads"}},
			}, want: []string{
				`S00 Table "toy.puppets" @31`,
				`S01 Table "toy.beads" @56`,
			},
		},
		{
			name: "nearest outer", sql: nested,
			reads: []steps{
				{{"READ", "$1:lookup_id", "FROM synth.toy.puppets"}},
				{{"READ", "$1:lookup_id", "FROM synth.toy.spools"}},
			}, want: []string{
				`S00 Table "toy.puppets" @63`,
				`S01 Column "lookup_id" @28`, `S01 Table "toy.spools" @44`,
			},
		},
		{
			name: "two levels", sql: nested,
			reads: []steps{
				{{"READ", "$1:lookup_id", "FROM synth.toy.puppets"}},
				{{"READ", "$1:weight", "FROM synth.toy.spools"}},
			}, want: []string{
				`S00 Column "lookup_id" @28`, `S00 Table "toy.puppets" @63`,
				`S01 Table "toy.spools" @44`,
			},
		},
		{
			name: "no local from", sql: "SELECT (SELECT lookup_id) FROM toy.puppets p",
			reads: []steps{
				{{"READ", "$1:lookup_id", "FROM synth.toy.puppets"}},
			}, want: []string{`S00 Column "lookup_id" @15`, `S00 Table "toy.puppets" @31`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			names := []string{"S00: Read", "S01: Read"}
			checkMapLines(t, tc.sql, stagesPlan(names[:len(tc.reads)], tc.reads), tc.want...)
		})
	}
}

func TestCorrelatedReadColumnLimit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		n      int
		listed bool
		stage  string
	}{
		{"below limit", 15, false, "S00"},
		{"at limit", 16, false, ""},
		{"listed at limit", 16, true, "S01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var projection, bindings []string
			for i := 1; i <= tc.n; i++ {
				name := fmt.Sprintf("col%d", i)
				if tc.listed && i == tc.n {
					name = "needle"
				}
				projection = append(projection, fmt.Sprintf("i.%s AS field%d", name, i))
				bindings = append(bindings, fmt.Sprintf("$%d:%s", i, name))
			}

			sql := "SELECT o.needle, ARRAY(SELECT AS STRUCT " + strings.Join(projection, ", ") +
				", needle FROM toy.beads i) FROM toy.spools o"
			p := stagesPlan([]string{"S00: Read", "S01: Read"}, []steps{
				{{"READ", "$1:needle", "FROM synth.toy.spools"}},
				{{"READ", strings.Join(bindings, ", "), "FROM synth.toy.beads"}},
			})
			got := mapLines(t, sql, p)
			suffix := fmt.Sprintf(` Column "needle" @%d`, strings.LastIndex(sql, ", needle")+2)
			for _, stage := range []string{"S00", "S01"} {
				if slices.Contains(got, stage+suffix) != (tc.stage == stage) {
					t.Errorf("bare needle should match %q: %v", tc.stage, got)
				}
			}
			if !slices.Contains(got, `S00 Column "o.needle" @7`) {
				t.Errorf("missing qualified control: %v", got)
			}
		})
	}
}

func TestUnnestElementRangeOrder(t *testing.T) {
	for _, tc := range []struct {
		from, stage string
	}{
		{"UNNEST(parts) a CROSS JOIN toy.beads i", "S00"},
		{"toy.beads i CROSS JOIN UNNEST(parts) a", "S01"},
		{"UNNEST(ARRAY(SELECT AS STRUCT parts AS color)) a CROSS JOIN toy.beads i", "S00"},
	} {
		t.Run(tc.from, func(t *testing.T) {
			sql := "SELECT ARRAY(SELECT AS STRUCT i.parts, a.color FROM " + tc.from + ") FROM toy.spools o"
			p := stagesPlan([]string{"S00: Read", "S01: Read"}, []steps{
				{{"READ", "$1:parts.color", "FROM synth.toy.spools"}},
				{{"READ", "$1:parts.color", "FROM synth.toy.beads"}},
			})
			got := mapLines(t, sql, p)
			suffixes := []string{fmt.Sprintf(` Column "parts" @%d`, strings.LastIndex(sql, "parts"))}
			if !strings.Contains(tc.from, "SELECT") {
				suffixes = append(suffixes, fmt.Sprintf(` Column "a.color" @%d`, strings.Index(sql, "a.color")))
			}
			for _, stage := range []string{"S00", "S01"} {
				for _, suffix := range suffixes {
					if slices.Contains(got, stage+suffix) != (stage == tc.stage) {
						t.Errorf("%s should belong to %s: %v", suffix, tc.stage, got)
					}
				}
			}
		})
	}
}
