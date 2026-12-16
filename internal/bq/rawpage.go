package bq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/option/internaloption"
	htransport "google.golang.org/api/transport/http"
)

// RawPage is a getQueryResults page whose rows stay raw JSON, to be
// decoded with a RowDecoder (or split with SplitRows) without building
// the generic map[string]any tree the generated client produces.
type RawPage struct {
	Schema      *bigquery.TableSchema
	Rows        []byte // the "rows" array as sent; nil when absent
	PageToken   string
	TotalRows   uint64
	JobComplete bool
}

// rawPageJSON mirrors the GetQueryResultsResponse fields bqui reads; the
// tags are the generated struct's.
type rawPageJSON struct {
	Schema      *bigquery.TableSchema `json:"schema,omitempty"`
	Rows        json.RawMessage       `json:"rows,omitempty"`
	PageToken   string                `json:"pageToken,omitempty"`
	TotalRows   uint64                `json:"totalRows,omitempty,string"`
	JobComplete bool                  `json:"jobComplete,omitempty"`
}

// ParseRawPage parses a getQueryResults response body. encoding/json
// validates the whole body, so the rows are well-formed JSON. A page's
// errors list is not read: its entries "do not necessarily mean that the
// job has completed or was unsuccessful" (BigQuery's docs); a failed job's
// pages come back as HTTP errors.
func ParseRawPage(body []byte) (*RawPage, error) {
	var p rawPageJSON
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("bq: parse result page: %w", err)
	}

	if p.Schema != nil && !validFields(p.Schema.Fields) {
		return nil, ErrBadRow
	}
	rows := []byte(p.Rows)
	if string(rows) == "null" {
		rows = nil
	}

	return &RawPage{Schema: p.Schema, Rows: rows, PageToken: p.PageToken, TotalRows: p.TotalRows, JobComplete: p.JobComplete}, nil
}

// RawPageFrom re-encodes a decoded page (backends without raw access).
func RawPageFrom(resp *bigquery.GetQueryResultsResponse) (*RawPage, error) {
	p := &RawPage{Schema: resp.Schema, PageToken: resp.PageToken, TotalRows: resp.TotalRows, JobComplete: resp.JobComplete}

	if resp.Rows != nil {
		rows, err := EncodeRows(resp.Rows)
		if err != nil {
			return nil, err
		}

		p.Rows = rows
	}

	return p, nil
}

// newRawHTTPClient builds an authenticated client with the options
// bigquery.NewService adds, so raw requests take the same auth and
// transport path as the generated client's.
func newRawHTTPClient(ctx context.Context, opts []option.ClientOption) (*http.Client, error) {
	all := append([]option.ClientOption{internaloption.WithDefaultScopes(
		"https://www.googleapis.com/auth/bigquery",
		"https://www.googleapis.com/auth/bigquery.insertdata",
		"https://www.googleapis.com/auth/cloud-platform",
		"https://www.googleapis.com/auth/cloud-platform.read-only",
		"https://www.googleapis.com/auth/devstorage.full_control",
		"https://www.googleapis.com/auth/devstorage.read_only",
		"https://www.googleapis.com/auth/devstorage.read_write",
	)}, opts...)
	all = append(all,
		internaloption.WithDefaultEndpoint("https://bigquery.googleapis.com/bigquery/v2/"), //nolint:staticcheck // NewService passes it too
		internaloption.WithDefaultEndpointTemplate("https://bigquery.UNIVERSE_DOMAIN/bigquery/v2/"),
		internaloption.WithDefaultMTLSEndpoint("https://bigquery.mtls.googleapis.com/bigquery/v2/"),
		internaloption.EnableNewAuthLibrary(),
	)

	client, _, err := htransport.NewClient(ctx, all...)
	if err != nil {
		return nil, fmt.Errorf("bq: raw http client: %w", err)
	}

	return client, nil
}

// ResultPageRaw fetches a further page of a job's results like
// ResultPage, keeping the rows as raw JSON.
func (c *Client) ResultPageRaw(ctx context.Context, job JobRef, pageToken string, maxRows int64) (*RawPage, error) {
	body, err := c.getQueryResultsBody(ctx, job, pageToken, maxRows)
	if err != nil {
		return nil, pageError(job, err)
	}

	page, err := ParseRawPage(body)
	if err != nil {
		return nil, fmt.Errorf("bq: result page %s: %w", job.JobID, err)
	}

	return page, nil
}

// ListRowsRaw reads a page of a table's rows with tabledata.list (free,
// no job; the response has no schema), keeping the rows as raw JSON.
func (c *Client) ListRowsRaw(ctx context.Context, ref TableRef, pageToken string, maxRows int64) (*RawPage, error) {
	params := url.Values{
		"maxResults":                      {strconv.FormatInt(rowsOrDefault(maxRows), 10)},
		"formatOptions.useInt64Timestamp": {"true"},
	}
	if pageToken != "" {
		params.Set("pageToken", pageToken)
	}

	body, err := c.getRawBody(ctx, "projects/{+projectId}/datasets/{+datasetId}/tables/{+tableId}/data",
		map[string]string{"projectId": ref.Project, "datasetId": ref.Dataset, "tableId": ref.Table}, params)
	if err != nil {
		return nil, fmt.Errorf("bq: list rows %s: %w", ref, err)
	}

	page, err := ParseRawPage(body)
	if err != nil {
		return nil, fmt.Errorf("bq: list rows %s: %w", ref, err)
	}

	return page, nil
}

// getQueryResultsBody sends the request JobsGetQueryResultsCall.Do sends
// and returns the response body.
func (c *Client) getQueryResultsBody(ctx context.Context, job JobRef, pageToken string, maxRows int64) ([]byte, error) {
	params := url.Values{
		"maxResults":                      {strconv.FormatInt(rowsOrDefault(maxRows), 10)},
		"formatOptions.useInt64Timestamp": {"true"},
		"pageToken":                       {pageToken}, // set even when empty, as the generated call does
	}

	if job.Location != "" {
		params.Set("location", job.Location)
	}

	return c.getRawBody(ctx, "projects/{+projectId}/queries/{+jobId}", map[string]string{"projectId": job.Project, "jobId": job.JobID}, params)
}

// getRawBody GETs a REST path (a URI template relative to the service base
// path) the way the generated calls do and returns the response body, of
// at most MaxResponseBytes (boundedTransport).
func (c *Client) getRawBody(ctx context.Context, tmpl string, vars map[string]string, params url.Values) ([]byte, error) {
	params.Set("alt", "json")
	params.Set("prettyPrint", "false")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		googleapi.ResolveRelative(c.svc.BasePath, tmpl)+"?"+params.Encode(), http.NoBody)
	if err != nil {
		return nil, err
	}

	googleapi.Expand(req.URL, vars)
	req.Header.Set("User-Agent", googleapi.UserAgent)

	res, err := c.raw.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		return nil, err
	}
	defer func() { _ = res.Body.Close() }()

	if err := googleapi.CheckResponse(res); err != nil {
		return nil, err
	}

	return io.ReadAll(res.Body)
}
