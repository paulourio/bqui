package app

import (
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// statementSummary is what a finished query shows instead of rows; nil
// when its statement may return rows (the grid path, as before).
func statementSummary(res *bq.QueryResult, job *bigquery.Job) *StatementSummary {
	sum, ok := SummarizeStatement(res, job)
	if !ok {
		return nil
	}

	sum.Rows = CreatedTable(&sum, job)

	return &sum
}
