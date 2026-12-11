package app

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

// tipPlan builds a plan from stages of (kind, substeps…) steps.
func tipPlan(stages ...[][]string) *plan.Plan {
	qp := make([]*bigquery.ExplainQueryStage, len(stages))

	for i, steps := range stages {
		s := &bigquery.ExplainQueryStage{Id: int64(i), Name: "S0" + strconv.Itoa(i) + ": Stage", Status: "COMPLETE"}
		if i > 0 {
			s.InputStages = []int64{int64(i - 1)}
		}

		for _, st := range steps {
			s.Steps = append(s.Steps, &bigquery.ExplainQueryStep{Kind: st[0], Substeps: st[1:]})
		}

		qp[i] = s
	}

	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: qp}}})
}

// stubTypes types the columns of shop.sales.events.
func stubTypes(table, column string) string {
	if table != "shop.sales.events" {
		return ""
	}

	return map[string]string{"event_date": "DATE", "created_at": "TIMESTAMP", "n": "INT64"}[column]
}

// tipRuns lists a line's tooltipped runs as "text=tip", joining
// neighbouring segments that share a tooltip.
func tipRuns(line []StepSeg) []string {
	var out []string

	prev := ""

	for _, s := range line {
		switch s.Tip {
		case "":
		case prev:
			out[len(out)-1] = strings.Replace(out[len(out)-1], "=", s.Text+"=", 1)
		default:
			out = append(out, s.Text+"="+s.Tip)
		}

		prev = s.Tip
	}

	return out
}

func litTipsPlan() *plan.Plan {
	return tipPlan(
		[][]string{
			{
				"READ", "$1:event_date, $2:created_at, $3:n, $4:_PARTITIONTIME", "FROM shop.sales.events",
				"WHERE and(equal($1, 20123), greater_equal($2, 1733788800.000000000), greater($3, 20123), greater($4, 1577836800.000000000))",
			},
			{"WRITE", "$1, $2, $3", "TO __stage00_output"},
		},
		[][]string{
			{"READ", "$1, $2, $3", "FROM __stage00_output"},
			{"FILTER", "less($1, -3654)"},
			{"COMPUTE", "$10 := CAST($2 AS DATE)"},
			{"FILTER", "equal($10, 20067)"},
		},
	)
}

// stageTips renders every step of stage with types and returns each
// substep's tooltipped runs ("step.substep" → runs) in one form,
// checking that the text equals the text without types.
func stageTips(t *testing.T, p *plan.Plan, stage int64, types ColumnTypes, names bool) map[string][]string {
	t.Helper()

	st, _ := p.Stage(stage)
	sr, bare := NewStepRender(p, types), NewStepRender(p, nil)
	out := make(map[string][]string)

	for i := range st.Steps {
		b, _ := sr.Body(stage, i)
		nb, _ := bare.Body(stage, i)

		for j, line := range b.Lines(names) {
			if got, want := segText(line), segText(nb.Lines(names)[j]); got != want {
				t.Errorf("S%d step %d.%d text %q; without types %q", stage, i, j, got, want)
			}

			if runs := tipRuns(line); len(runs) > 0 {
				out[strconv.Itoa(i)+"."+strconv.Itoa(j)] = runs
			}
		}
	}

	return out
}

func TestStepLiteralTips(t *testing.T) {
	p := litTipsPlan()

	for _, names := range []bool{true, false} {
		s0 := stageTips(t, p, 0, stubTypes, names)
		want0 := map[string][]string{"0.2": {
			"20123=DATE 2025-02-04", "1733788800.000000000=TIMESTAMP 2024-12-10 00:00:00 UTC",
			"1577836800.000000000=TIMESTAMP 2020-01-01 00:00:00 UTC",
		}}

		s1 := stageTips(t, p, 1, stubTypes, names)
		want1 := map[string][]string{"1.0": {"-3654=DATE 1959-12-31"}, "3.0": {"20067=DATE 2024-12-10"}}

		for _, c := range []struct {
			got, want map[string][]string
		}{{s0, want0}, {s1, want1}} {
			if len(c.got) != len(c.want) {
				t.Errorf("names=%v: tips %q; want %q", names, c.got, c.want)
			}

			for k, w := range c.want {
				if !slices.Equal(c.got[k], w) {
					t.Errorf("names=%v: substep %s tips %q; want %q", names, k, c.got[k], w)
				}
			}
		}
	}
	// "-3654" reads as one run only when each of its segments ("-" and
	// "3654") carries the tooltip.
}

// Without a type for the column, a number gets no tooltip: only the
// pseudo-column's literal and the CAST's, whose types are fixed, have
// one.
func TestStepLiteralTipsUnknownType(t *testing.T) {
	p := litTipsPlan()
	want := []string{"1577836800.000000000=TIMESTAMP 2020-01-01 00:00:00 UTC"}

	for _, types := range []ColumnTypes{nil, func(string, string) string { return "" }} {
		got := stageTips(t, p, 0, types, false)
		if len(got) != 1 || !slices.Equal(got["0.2"], want) {
			t.Errorf("S00 tips %q; want only %q", got, want)
		}

		// The CAST's type comes from the step itself.
		if got := stageTips(t, p, 1, types, true); len(got) != 1 || !slices.Equal(got["3.0"], []string{"20067=DATE 2024-12-10"}) {
			t.Errorf("S01 tips %q; want only the CAST's", got)
		}
	}
}

// The captured p36 plan (TIMESTAMP '2020-01-01' as seconds with a
// fraction).
func TestStepLiteralTipsCapturedTimestamp(t *testing.T) {
	p := tipPlan([][]string{
		{"READ", "$1:name, $2:modified_date", "FROM bigquery-public-data.austin_bikeshare.bikeshare_stations", "WHERE greater($2, 1577836800.000000000)"},
		{"WRITE", "$1", "TO __stage00_output"},
	})
	types := func(table, column string) string {
		if table == "bigquery-public-data.austin_bikeshare.bikeshare_stations" && column == "modified_date" {
			return "TIMESTAMP"
		}

		return ""
	}

	for _, names := range []bool{true, false} {
		got := stageTips(t, p, 0, types, names)
		if want := []string{"1577836800.000000000=TIMESTAMP 2020-01-01 00:00:00 UTC"}; !slices.Equal(got["0.2"], want) {
			t.Errorf("names=%v: tips %q; want %q", names, got, want)
		}
	}
}

func TestStepLiteralTipsBound(t *testing.T) {
	const perSubstep = 250

	for _, n := range []int{maxStageLitTips, maxStageLitTips + 1} {
		filter := []string{"FILTER"}

		for from := 0; from < n; from += perSubstep {
			var sb strings.Builder

			sb.WriteString("in($1")

			for v := from; v < min(from+perSubstep, n); v++ {
				sb.WriteString(", " + strconv.Itoa(v))
			}

			filter = append(filter, sb.String()+")")
		}

		p := tipPlan([][]string{{"READ", "$1:_PARTITIONDATE", "FROM shop.sales.events"}, filter})
		b, ok := NewStepRender(p, nil).Body(0, 1)

		if !ok {
			t.Fatal("no step")
		}

		tips := 0

		for _, line := range b.Raw {
			tips += len(tipRuns(line))
		}

		if want := min(n, maxStageLitTips); tips != want {
			t.Errorf("%d literals: %d tips; want %d", n, tips, want)
		}
	}
}

// A number inside an item the Names form collapses to a chip goes on the
// chip's tooltip; the $n form keeps it on the number.
func TestStepLiteralTipsCollapsedChip(t *testing.T) {
	p := tipPlan([][]string{
		{"READ", "$1:event_date", "FROM shop.sales.events"},
		{"AGGREGATE", "$20 := COUNTIF(greater($1, 20123)), $21 := COUNTIF(less($1, 20067))"},
	})
	b, _ := NewStepRender(p, stubTypes).Body(0, 1)

	var chips []string

	for _, s := range b.Names[0] {
		if s.Var != plan.NoVar {
			chips = append(chips, s.Text+"|"+s.Tip)
		} else if s.Tip != "" {
			t.Errorf("Names text %q has tip %q", s.Text, s.Tip)
		}
	}

	want := []string{
		"COUNTIF(greater(event_date, 20123))|20123 = DATE 2025-02-04",
		"COUNTIF(less(event_date, 20067))|20067 = DATE 2024-12-10",
	}
	if !slices.Equal(chips, want) {
		t.Errorf("Names chips %q; want %q", chips, want)
	}

	if got := tipRuns(b.Raw[0]); !slices.Equal(got, []string{"20123=DATE 2025-02-04", "20067=DATE 2024-12-10"}) {
		t.Errorf("$n tips %q", got)
	}
}

// A chip's hidden numbers stop at MaxTipBytes; a list under it is whole.
func TestHiddenTipsBound(t *testing.T) {
	line := "20123 = DATE 2025-02-04"

	for _, n := range []int{MaxTipBytes / (len(line) + 1), 2 * MaxTipBytes / len(line)} {
		lits := make([]litTip, n)
		for i := range lits {
			lits[i] = litTip{Start: i * 10, End: i*10 + 5, Text: "20123", Tip: "DATE 2025-02-04"}
		}

		got := hiddenTips(lits, 0, n*10)
		whole := strings.TrimSuffix(strings.Repeat(line+"\n", n), "\n")

		if len(whole) <= MaxTipBytes && got != whole {
			t.Errorf("%d numbers: tip cut to %d bytes", n, len(got))
		}

		if len(whole) > MaxTipBytes && (len(got) > MaxTipBytes+len("…") || !strings.HasSuffix(got, "…")) {
			t.Errorf("%d numbers: tip of %d bytes, not cut at %d", n, len(got), MaxTipBytes)
		}
	}
}

// An operand up to maxTypedBytes is typed; a longer one is not.
func TestStepLiteralTipsOperandBound(t *testing.T) {
	for _, n := range []int{maxTypedBytes, maxTypedBytes + 1} {
		const head, tail = "date(concat($1, '", "'))"

		operand := head + strings.Repeat("x", n-len(head)-len(tail)) + tail
		p := tipPlan([][]string{{"READ", "$1:n", "FROM shop.sales.events"}, {"FILTER", "equal(" + operand + ", 20123)"}})

		got := len(stageTips(t, p, 0, stubTypes, false))
		if want := map[bool]int{true: 1, false: 0}[n <= maxTypedBytes]; got != want {
			t.Errorf("operand of %d bytes: %d tipped substeps; want %d", n, got, want)
		}
	}
}
