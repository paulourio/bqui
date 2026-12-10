package bq

import (
	"context"
	"fmt"

	bigquery "google.golang.org/api/bigquery/v2"
)

// referencedFields asks jobs.insert for the referenced tables alone.
const referencedFields = "statistics(query(referencedTables))"

// ReferencedTables dry-runs req.SQL as a job (jobs.insert, free) and
// returns the tables BigQuery says it reads: for a query on a view, the
// view's base tables, also when the caller cannot read them (an
// authorized view). jobs.query's dry run does not report them. Only
// req's Project, Location and SQL are used.
func (c *Client) ReferencedTables(ctx context.Context, req QueryRequest) ([]TableRef, error) {
	project, err := c.projectOr(req.Project)
	if err != nil {
		return nil, err
	}

	legacy := false
	job := &bigquery.Job{
		Configuration: &bigquery.JobConfiguration{
			DryRun: true,
			Query:  &bigquery.JobConfigurationQuery{Query: req.SQL, UseLegacySql: &legacy},
		},
	}

	if loc := firstNonEmpty(req.Location, c.location); loc != "" {
		job.JobReference = &bigquery.JobReference{ProjectId: project, Location: loc}
	}

	got, err := c.svc.Jobs.Insert(project, job).Fields(referencedFields).Context(ctx).Do()
	if err != nil {
		if qe, ok := queryErrorOf(err); ok {
			return nil, qe
		}

		return nil, fmt.Errorf("bq: dry run: %w", err)
	}

	if got.Statistics == nil || got.Statistics.Query == nil {
		return nil, nil
	}

	out := make([]TableRef, 0, len(got.Statistics.Query.ReferencedTables))
	for _, t := range got.Statistics.Query.ReferencedTables {
		if t != nil {
			out = append(out, TableRef{Project: t.ProjectId, Dataset: t.DatasetId, Table: t.TableId})
		}
	}

	return out, nil
}
