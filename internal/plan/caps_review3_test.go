package plan

import (
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// TestFromJobCutCounts: inputs past MaxInputs and insights past
// MaxInsights are counted, so the view can say what it left out; one
// under each cap counts nothing (control).
func TestFromJobCutCounts(t *testing.T) {
	for _, over := range []int{0, 5} {
		stages := []*bigquery.ExplainQueryStage{
			{Id: 0, InputStages: make([]int64, MaxInputs+over)},
			{Id: 1, InputStages: make([]int64, MaxInputs+over)},
		}

		job := jobOf(stages, nil)

		var insights []*bigquery.StagePerformanceChangeInsight
		for range MaxInsights + over {
			insights = append(insights, &bigquery.StagePerformanceChangeInsight{StageId: 1})
		}

		job.Statistics.Query.PerformanceInsights = &bigquery.PerformanceInsights{StagePerformanceChangeInsights: insights}

		p := FromJob(job)
		if p.CutInputs != 2*over || p.CutInsights != over || len(p.Insights[1]) != MaxInsights {
			t.Errorf("over %d: CutInputs %d, CutInsights %d, %d insights kept", over, p.CutInputs, p.CutInsights, len(p.Insights[1]))
		}
	}
}
