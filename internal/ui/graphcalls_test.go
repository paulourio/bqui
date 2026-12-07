package ui

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

func callsPlan(n int, status, sub string) *plan.Plan {
	stages := make([]*bigquery.ExplainQueryStage, n)
	for i := range stages {
		stages[i] = &bigquery.ExplainQueryStage{
			Id: int64(i), Name: "S" + strconv.Itoa(i), Status: status,
			Steps: []*bigquery.ExplainQueryStep{{Kind: "AGGREGATE", Substeps: []string{sub, sub, sub}}},
		}
	}

	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: stages}}})
}

// TestGraphCallsReuse checks that a complete stage's calls carry over
// to the next update of the same plan, a running stage's and a changed
// stage's are read again.
func TestGraphCallsReuse(t *testing.T) {
	t.Parallel()

	first := graphCalls(callsPlan(2, "COMPLETE", "$1 := SUM($2)"), nil)
	if !reflect.DeepEqual(first[0].calls, []string{"SUM"}) {
		t.Fatalf("calls %+v", first)
	}

	// Mark the stored result so reuse shows.
	c := first[0]
	c.calls = []string{"KEPT"}
	first[0] = c

	again := graphCalls(callsPlan(2, "COMPLETE", "$1 := SUM($2)"), first)
	if !reflect.DeepEqual(again[0].calls, []string{"KEPT"}) {
		t.Errorf("a complete stage was read again: %q", again[0].calls)
	}

	changed := graphCalls(callsPlan(2, "COMPLETE", "$1 := MAX($2)"), first)
	if !reflect.DeepEqual(changed[0].calls, []string{"MAX"}) {
		t.Errorf("another plan's stage kept old calls: %q", changed[0].calls)
	}

	running := graphCalls(callsPlan(2, "RUNNING", "$1 := SUM($2)"), nil)
	r := running[0]
	r.calls = []string{"KEPT"}
	running[0] = r

	if got := graphCalls(callsPlan(2, "RUNNING", "$1 := SUM($2)"), running); !reflect.DeepEqual(got[0].calls, []string{"SUM"}) {
		t.Errorf("a running stage was not read again: %q", got[0].calls)
	}
}

// TestGraphCallsBudget crosses graphCallsBudget: stages past it get no
// calls in this update; a plan under it reads every stage (control).
func TestGraphCallsBudget(t *testing.T) {
	t.Parallel()

	sub := "$1 := SUM($2), " + strings.Repeat("x", 8<<10-20)
	per := plan.MaxCallScanBytes // each stage reads its cap (3 × 8 KiB of text)

	under := graphCallsBudget / per
	if got := graphCalls(callsPlan(under, "RUNNING", sub), nil); len(got) != under {
		t.Errorf("under the budget: %d of %d stages read", len(got), under)
	}

	if got := graphCalls(callsPlan(under+3, "RUNNING", sub), nil); len(got) != under {
		t.Errorf("over the budget: %d stages read, want %d", len(got), under)
	}

	// Calls reads at most MaxCallScanBytes of a stage: a call past it
	// is not seen.
	st := plan.Stage{Steps: []plan.Step{{Kind: "AGGREGATE", Substeps: []string{strings.Repeat("x", plan.MaxCallScanBytes), "$1 := SUM($2)"}}}}
	if got := st.Calls(); len(got) != 0 {
		t.Errorf("calls past the scan cap: %q", got)
	}
}
