//go:build live

package app

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
)

// liveTipsMaxBytes bounds what the query may bill.
const liveTipsMaxBytes = 20 << 20

// liveTemporalSQL filters a public table with a literal of each
// temporal type, so its plan shows how BigQuery writes them.
const liveTemporalSQL = "SELECT name FROM `bigquery-public-data.austin_bikeshare.bikeshare_stations`\n" +
	"WHERE modified_date > TIMESTAMP '2020-01-01 00:00:00.25'\n" +
	"   OR DATE(modified_date) = DATE '2025-02-04'\n" +
	"   OR DATE(modified_date) < DATE '1959-12-31'\n" +
	"   OR DATETIME(modified_date) = DATETIME '2024-12-10 08:30:00'\n" +
	"   OR TIME(modified_date) = TIME '08:30:00.5'\n" +
	"   OR modified_date < TIMESTAMP_SUB(TIMESTAMP '2024-12-10', INTERVAL 1 DAY)"

// TestLivePlanTemporalLiterals runs liveTemporalSQL once, with the cache
// off, and checks that every number its plan compares with a typed
// operand decodes, and to the values the query wrote:
//
//	BQUI_LIVE_PROJECT=<project> go test -tags live -run TestLivePlanTemporalLiterals -v ./internal/app/
func TestLivePlanTemporalLiterals(t *testing.T) {
	project := os.Getenv("BQUI_LIVE_PROJECT")
	if project == "" {
		t.Skip("BQUI_LIVE_PROJECT not set")
	}

	svc, err := bigquery.NewService(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	stages, err := runForPlan(t, svc, project, liveTemporalSQL)
	if err != nil {
		t.Fatal(err)
	}

	p := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: stages}}})
	types := func(table, column string) string {
		if strings.HasSuffix(table, "austin_bikeshare.bikeshare_stations") && column == "modified_date" {
			return "TIMESTAMP"
		}

		return ""
	}

	sr := NewStepRender(p, types)

	var tips []string

	for _, st := range p.Stages {
		for i, step := range st.Steps {
			for _, sub := range step.Substeps {
				t.Logf("%s %s: %s", plan.ShortName(st), step.Kind, sub)
			}

			b, ok := sr.Body(st.ID, i)
			if !ok {
				continue
			}

			for _, line := range b.Raw {
				for _, s := range line {
					if s.Tip != "" && !slices.Contains(tips, s.Tip) {
						tips = append(tips, s.Tip)
					}
				}
			}

			untipped(t, sr, st.ID, step.Substeps)
		}
	}

	t.Logf("tips: %q", tips)

	for _, want := range []string{"TIMESTAMP 2020-01-01 00:00:00.250000 UTC", "DATE 2025-02-04", "DATE 1959-12-31"} {
		if !slices.Contains(tips, want) {
			t.Errorf("no tip %q", want)
		}
	}

	// On 2026-12-10 BigQuery wrote the DATETIME literal as text
	// ("equal(datetime($2), 2024-12-10 08:30:00)") and cut the WHERE
	// with "..." before the TIME and TIMESTAMP_SUB filters, so those
	// show no number to decode.
	if !slices.Contains(tips, "TIMESTAMP 2024-12-09 00:00:00 UTC") {
		t.Log("no tip for TIMESTAMP_SUB: the plan cut or rewrote that filter")
	}
}

// untipped fails for a number a substep compares with an operand of
// known temporal type that does not decode: a form the decoder misreads.
func untipped(t *testing.T, sr *StepRender, stage int64, substeps []string) {
	t.Helper()

	for _, sub := range substeps {
		for _, c := range plan.Comparisons(sub) {
			typ := sr.comparedType(stage, c)
			if typ == NotTemporal {
				continue
			}

			for _, a := range c.Args {
				if isNumberLit(a.Text) {
					if _, ok := DecodePlanLiteral(typ, a.Text); !ok {
						t.Errorf("%s %s does not decode in %q", typ, a.Text, sub)
					}
				}
			}
		}
	}
}

// runForPlan runs sql and returns its plan's stages (a copy of the
// sqlmap capture's helper, which a test cannot import).
func runForPlan(t *testing.T, svc *bigquery.Service, project, sql string) ([]*bigquery.ExplainQueryStage, error) {
	t.Helper()

	ctx := t.Context()
	off := false
	job := &bigquery.Job{Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
		Query: sql, UseLegacySql: &off, UseQueryCache: &off, MaximumBytesBilled: liveTipsMaxBytes,
	}}}

	j, err := svc.Jobs.Insert(project, job).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(2 * time.Minute)

	for j.Status == nil || j.Status.State != "DONE" {
		if time.Now().After(deadline) {
			return nil, errors.New("timed out")
		}

		time.Sleep(time.Second)

		if j, err = svc.Jobs.Get(project, j.JobReference.JobId).Location(j.JobReference.Location).Context(ctx).Do(); err != nil {
			return nil, err
		}
	}

	if j.Status.ErrorResult != nil {
		return nil, errors.New(j.Status.ErrorResult.Message)
	}

	if j.Statistics == nil || j.Statistics.Query == nil || len(j.Statistics.Query.QueryPlan) == 0 {
		return nil, errors.New("no plan")
	}

	return j.Statistics.Query.QueryPlan, nil
}
