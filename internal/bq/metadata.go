package bq

import (
	"context"
	"errors"
	"fmt"

	bigquery "google.golang.org/api/bigquery/v2"
)

// MaxListedObjects caps the entries returned by metadata list calls
// (ListProjects, ListDatasets, ListTables, ListRoutines, ListModels) so a
// huge project or dataset cannot grow slices without bound.
const MaxListedObjects = 50_000

// maxListedObjects is a variable so tests can cross the cap cheaply.
var maxListedObjects = MaxListedObjects

var errStopPaging = errors.New("bq: list limit reached")

// Project is one entry of projects.list.
type Project struct {
	ID           string `json:"id"`
	FriendlyName string `json:"friendlyName,omitempty"`
	Number       uint64 `json:"number,omitempty"`
}

// ListProjects returns the projects the caller can use with BigQuery, up
// to MaxListedObjects.
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	var out []Project

	limit := maxListedObjects

	err := c.svc.Projects.List().MaxResults(pageSize).Pages(ctx, func(page *bigquery.ProjectList) error {
		for _, p := range page.Projects {
			if p == nil {
				continue
			}

			if len(out) >= limit {
				return errStopPaging
			}

			id := p.Id
			if p.ProjectReference != nil {
				id = p.ProjectReference.ProjectId
			}

			out = append(out, Project{ID: id, FriendlyName: p.FriendlyName, Number: p.NumericId})
		}

		if len(out) >= limit {
			return errStopPaging
		}

		return nil
	})
	if err != nil && !errors.Is(err, errStopPaging) {
		return nil, fmt.Errorf("bq: list projects: %w", err)
	}

	return out, nil
}

const pageSize = 1000

// Dataset is one entry of datasets.list.
type Dataset struct {
	Ref          DatasetRef        `json:"ref"`
	Location     string            `json:"location,omitempty"`
	FriendlyName string            `json:"friendlyName,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
}

// ListDatasets returns the datasets of project (including hidden ones when
// all is true), up to MaxListedObjects.
func (c *Client) ListDatasets(ctx context.Context, project string, all bool) ([]Dataset, error) {
	project, err := c.projectOr(project)
	if err != nil {
		return nil, err
	}

	var out []Dataset

	limit := maxListedObjects

	err = c.svc.Datasets.List(project).All(all).MaxResults(pageSize).Pages(ctx, func(page *bigquery.DatasetList) error {
		for _, d := range page.Datasets {
			if d == nil || d.DatasetReference == nil {
				continue
			}

			if len(out) >= limit {
				return errStopPaging
			}

			out = append(out, Dataset{
				Ref:          DatasetRef{Project: d.DatasetReference.ProjectId, Dataset: d.DatasetReference.DatasetId},
				Location:     d.Location,
				FriendlyName: d.FriendlyName,
				Labels:       d.Labels,
			})
		}

		if len(out) >= limit {
			return errStopPaging
		}

		return nil
	})
	if err != nil && !errors.Is(err, errStopPaging) {
		return nil, fmt.Errorf("bq: list datasets %s: %w", project, err)
	}

	return out, nil
}

// TableEntry is one entry of tables.list.
type TableEntry struct {
	Ref          TableRef `json:"ref"`
	Type         string   `json:"type"` // TABLE, VIEW, MATERIALIZED_VIEW, EXTERNAL, SNAPSHOT, CLONE
	CreationTime int64    `json:"creationTime,omitempty"`
	Partitioned  bool     `json:"partitioned,omitempty"`
	Clustered    bool     `json:"clustered,omitempty"`
	// Labels are the table's labels as tables.list returns them.
	Labels map[string]string `json:"labels,omitempty"`
}

// ListTables returns the tables, views and other table-like objects of a
// dataset, up to MaxListedObjects.
func (c *Client) ListTables(ctx context.Context, ds DatasetRef) ([]TableEntry, error) {
	var out []TableEntry

	limit := maxListedObjects

	err := c.svc.Tables.List(ds.Project, ds.Dataset).MaxResults(pageSize).Pages(ctx, func(page *bigquery.TableList) error {
		for _, t := range page.Tables {
			if t == nil || t.TableReference == nil {
				continue
			}

			if len(out) >= limit {
				return errStopPaging
			}

			out = append(out, TableEntry{
				Ref:          TableRef{Project: t.TableReference.ProjectId, Dataset: t.TableReference.DatasetId, Table: t.TableReference.TableId},
				Type:         t.Type,
				CreationTime: t.CreationTime,
				Partitioned:  t.TimePartitioning != nil || t.RangePartitioning != nil,
				Clustered:    t.Clustering != nil,
				Labels:       t.Labels,
			})
		}

		if len(out) >= limit {
			return errStopPaging
		}

		return nil
	})
	if err != nil && !errors.Is(err, errStopPaging) {
		return nil, fmt.Errorf("bq: list tables %s.%s: %w", ds.Project, ds.Dataset, err)
	}

	return out, nil
}

// GetDataset returns full dataset metadata.
func (c *Client) GetDataset(ctx context.Context, ds DatasetRef) (*bigquery.Dataset, error) {
	d, err := c.svc.Datasets.Get(ds.Project, ds.Dataset).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("bq: get dataset %s.%s: %w", ds.Project, ds.Dataset, err)
	}

	return d, nil
}

// GetTable returns full table metadata (schema, partitioning, storage stats, view SQL).
func (c *Client) GetTable(ctx context.Context, ref TableRef) (*bigquery.Table, error) {
	t, err := c.svc.Tables.Get(ref.Project, ref.Dataset, ref.Table).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("bq: get table %s: %w", ref, err)
	}

	return t, nil
}

// ListRoutines returns the routines (UDFs, TVFs, procedures) of a dataset,
// up to MaxListedObjects, without null entries.
func (c *Client) ListRoutines(ctx context.Context, ds DatasetRef) ([]*bigquery.Routine, error) {
	var out []*bigquery.Routine

	limit := maxListedObjects

	err := c.svc.Routines.List(ds.Project, ds.Dataset).MaxResults(pageSize).Pages(ctx, func(page *bigquery.ListRoutinesResponse) error {
		out = appendKept(out, page.Routines, limit)
		if len(out) >= limit {
			return errStopPaging
		}

		return nil
	})
	if err != nil && !errors.Is(err, errStopPaging) {
		return nil, fmt.Errorf("bq: list routines %s.%s: %w", ds.Project, ds.Dataset, err)
	}

	return out, nil
}

// ListModels returns the BigQuery ML models of a dataset, up to
// MaxListedObjects, without null entries.
func (c *Client) ListModels(ctx context.Context, ds DatasetRef) ([]*bigquery.Model, error) {
	var out []*bigquery.Model

	limit := maxListedObjects

	err := c.svc.Models.List(ds.Project, ds.Dataset).MaxResults(pageSize).Pages(ctx, func(page *bigquery.ListModelsResponse) error {
		out = appendKept(out, page.Models, limit)
		if len(out) >= limit {
			return errStopPaging
		}

		return nil
	})
	if err != nil && !errors.Is(err, errStopPaging) {
		return nil, fmt.Errorf("bq: list models %s.%s: %w", ds.Project, ds.Dataset, err)
	}

	return out, nil
}

// appendKept appends the non-nil entries of page to out until out holds
// limit entries; a malformed reply's null entries neither show nor count
// toward the cap.
func appendKept[T any](out, page []*T, limit int) []*T {
	for _, x := range page {
		if len(out) >= limit {
			break
		}

		if x != nil {
			out = append(out, x)
		}
	}

	return out
}

// ObjectRef identifies a dataset-scoped object (table, view, routine, model).
type ObjectRef = TableRef

// GetRoutine returns full routine metadata (arguments, body, return type).
func (c *Client) GetRoutine(ctx context.Context, ref ObjectRef) (*bigquery.Routine, error) {
	r, err := c.svc.Routines.Get(ref.Project, ref.Dataset, ref.Table).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("bq: get routine %s: %w", ref, err)
	}

	return r, nil
}

// GetModel returns full BigQuery ML model metadata.
func (c *Client) GetModel(ctx context.Context, ref ObjectRef) (*bigquery.Model, error) {
	m, err := c.svc.Models.Get(ref.Project, ref.Dataset, ref.Table).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("bq: get model %s: %w", ref, err)
	}

	return m, nil
}
