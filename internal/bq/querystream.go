package bq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
)

// inlineRowsWait bounds how long a jobs.query response that names a job
// may spend sending its rows when the caller reads job results elsewhere
// (QueryRequest.SkipJobRows). BigQuery streams rows at ~0.2–0.4 MB/s (a
// 10 MB row takes ~36 s) while the Storage Read API reads them at tens of
// MB/s after ~0.7 s of setup; a page of 1000 small rows (~550 KB) arrives
// in ~0.3 s and stays inline. A variable for tests.
var inlineRowsWait = time.Second

// maxErrorBodyBytes bounds the error body of a failed jobs.query read.
// BigQuery's error replies are a few hundred bytes; a longer body is cut
// (it then fails to parse as JSON and is kept as googleapi.Error.Body).
const maxErrorBodyBytes = 1 << 20

// postQuery sends jobs.query as the generated JobsQueryCall does and
// decodes the response as it streams in. With skipJobRows, the rows of a
// response that names a job are dropped when they cannot be the whole
// result (totalRows beyond maxRows) or take longer than inlineRowsWait;
// skipped reports that. A response names a job when its jobReference has
// a jobId (namesJob); jobless responses are always read in full: their
// rows exist nowhere else. The rows come back raw (rawRows, the "rows"
// array as sent, nil when absent or skipped), never in resp.Rows. The
// answer is read within MaxResponseBytes.
func (c *Client) postQuery(ctx context.Context, project string, qr *bigquery.QueryRequest, skipJobRows bool,
	abandoned *queryAbandon,
) (
	resp *bigquery.QueryResponse, rawRows []byte, skipped bool, err error,
) {
	body, err := json.Marshal(qr)
	if err != nil {
		return nil, nil, false, err
	}

	rctx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(rctx, http.MethodPost,
		googleapi.ResolveRelative(c.svc.BasePath, "projects/{+projectId}/queries")+"?alt=json&prettyPrint=false", bytes.NewReader(body))
	if err != nil {
		return nil, nil, false, err
	}

	googleapi.Expand(req.URL, map[string]string{"projectId": project})
	req.Header.Set("User-Agent", googleapi.UserAgent)
	req.Header.Set("Content-Type", "application/json")

	res, err := c.raw.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, false, ctx.Err()
		}

		return nil, nil, false, err
	}
	defer func() { _ = res.Body.Close() }()

	if cerr := googleapi.CheckResponse(res); cerr != nil { // the transport cut the body at maxErrorBodyBytes
		return nil, nil, false, cerr
	}

	resp, rawRows, skipped, err = readQueryResponse(res.Body, qr.MaxResults, skipJobRows, abandoned, cancel)
	if err != nil && ctx.Err() != nil {
		return nil, nil, false, ctx.Err()
	}

	return resp, rawRows, skipped, err
}

// readQueryResponse decodes a jobs.query body field by field. BigQuery
// sends schema, jobReference and totalRows before the rows, so whether the
// rows are needed is known when they start. cut cancels the request when
// the rows run past inlineRowsWait. The rows stay raw JSON, which the
// decoder validates (RowDecoder's precondition); a JSON null is no rows.
// greedyReader passes reads straight through while decoding metadata so
// streamed header tokens arrive without waiting even when a large schema
// (> 64 KiB) grows json.Decoder's buffer. Only when greedy is enabled around
// decoding the "rows" RawMessage does it fill >= 64 KiB buffers via
// io.ReadFull, keeping large inline row arrays O(log N) in fetches instead
// of shifting buffers on every 4 KiB HTTP chunk.
type greedyReader struct {
	r      io.Reader
	greedy bool
}

func (g *greedyReader) Read(p []byte) (int, error) {
	if !g.greedy || len(p) < 64<<10 {
		return g.r.Read(p)
	}

	n, err := io.ReadFull(g.r, p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return n, io.EOF
	}

	return n, err
}

func readQueryResponse(body io.Reader, maxRows int64, skipJobRows bool, abandoned *queryAbandon,
	cut context.CancelFunc,
) (
	*bigquery.QueryResponse, []byte, bool, error,
) {
	gr := &greedyReader{r: body}
	dec := json.NewDecoder(gr)

	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, nil, false, fmt.Errorf("bq: query response is not an object: %v (%w)", tok, err)
	}

	var (
		resp    bigquery.QueryResponse
		rows    json.RawMessage
		meta    = map[string]json.RawMessage{}
		skipped bool
	)

	for !skipped && dec.More() {
		var err error
		if skipped, err = readQueryField(dec, gr, meta, &rows, maxRows, skipJobRows, abandoned, cut); err != nil {
			if !skipJobRows || !namesJob(meta) || !isTooLarge(err) {
				return nil, nil, false, err
			}

			// Past the body cap, a job's rows are left to its destination
			// table, as rows past inlineRowsWait are.
			cut()

			skipped = true
		}
	}

	if !skipped {
		if err := closeQueryResponse(dec); err != nil {
			return nil, nil, false, err
		}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return nil, nil, false, err
	}

	if err := json.Unmarshal(raw, &resp); err != nil { // meta has no rows
		return nil, nil, false, fmt.Errorf("bq: query response: %w", err)
	}

	if resp.Schema != nil && !validFields(resp.Schema.Fields) {
		return nil, nil, false, ErrBadRow
	}
	if skipped {
		// Rows are only sent for a finished query; what follows them
		// (cache hit, bytes, statement, creation reason) comes from jobs.get.
		resp.JobComplete = true

		return &resp, nil, true, nil
	}

	if string(rows) == "null" {
		rows = nil
	}

	return &resp, rows, false, nil
}

func closeQueryResponse(dec *json.Decoder) error {
	if _, err := dec.Token(); err != nil {
		return fmt.Errorf("bq: closing query response: %w", err)
	}

	tok, err := dec.Token()
	if errors.Is(err, io.EOF) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("bq: trailing data in query response: %w", err)
	}

	return fmt.Errorf("bq: trailing data in query response: %v", tok)
}

// readQueryField reads one field of a jobs.query answer: metadata into
// meta, or the rows (see readRows). Errors at the body cap stay unwrapped:
// their message already names the limit.
func readQueryField(dec *json.Decoder, gr *greedyReader, meta map[string]json.RawMessage, rows *json.RawMessage,
	maxRows int64, skipJobRows bool, abandoned *queryAbandon, cut context.CancelFunc,
) (skipped bool, err error) {
	wrap := func(what string, err error) error {
		if isTooLarge(err) {
			return err
		}

		return fmt.Errorf("bq: query response%s: %w", what, err)
	}

	tok, err := dec.Token()
	if err != nil {
		return false, wrap("", err)
	}

	key, _ := tok.(string)
	if key == "rows" {
		if skipped, err = readRows(dec, gr, meta, rows, maxRows, skipJobRows, abandoned, cut); err != nil {
			return false, wrap(" rows", err)
		}

		return skipped, nil
	}

	var v json.RawMessage
	if err = dec.Decode(&v); err != nil {
		return false, wrap(" "+key, err)
	}

	meta[key] = v

	return false, nil
}

// queryAbandon tells a jobs.query read that its caller gave up on it
// (startQuery). Only the job named before the rows is then still wanted:
// rows are not read, and a read already in the rows is cut by the caller.
type queryAbandon struct {
	gaveUp atomic.Bool // set by the caller
	inRows atomic.Bool // set by the read when the rows start
}

// cutsRows marks the read as in the rows and reports whether the caller
// gave up. The caller sets gaveUp before reading inRows, and the read the
// reverse, so at least one of them sees the other and cuts the rows.
func (a *queryAbandon) cutsRows() bool {
	if a == nil {
		return false
	}

	a.inRows.Store(true)

	return a.gaveUp.Load()
}

// stopped reports whether the caller gave up.
func (a *queryAbandon) stopped() bool { return a != nil && a.gaveUp.Load() }

// readRows decodes the rows array, or (with skipJobRows, for a response
// naming a job) leaves it unread when it cannot be the whole result and
// abandons it when it takes longer than inlineRowsWait. Once the caller
// has abandoned the query (abandoned, may be nil), the rows are skipped,
// also when that happens while they are read.
func readRows(dec *json.Decoder, gr *greedyReader, meta map[string]json.RawMessage, rows *json.RawMessage,
	maxRows int64, skipJobRows bool, abandoned *queryAbandon, cut context.CancelFunc,
) (skipped bool, err error) {
	if abandoned.cutsRows() {
		cut()

		return true, nil
	}

	skipped, err = readRowsLive(dec, gr, meta, rows, maxRows, skipJobRows, cut)
	if err != nil && abandoned.stopped() { // the caller cut the read
		*rows = nil

		return true, nil
	}

	return skipped, err
}

// readRowsLive is readRows for a caller still waiting for the answer.
func readRowsLive(dec *json.Decoder, gr *greedyReader, meta map[string]json.RawMessage, rows *json.RawMessage,
	maxRows int64, skipJobRows bool, cut context.CancelFunc,
) (bool, error) {
	if !skipJobRows || !namesJob(meta) {
		gr.greedy = true
		defer func() { gr.greedy = false }()

		return false, dec.Decode(rows)
	}

	if total, ok := totalRowsOf(meta); ok && total > uint64(max(0, maxRows)) {
		cut()

		return true, nil
	}

	return decodeRowsWithin(dec, gr, rows, cut)
}

// decodeRowsWithin decodes the rows array unless it takes longer than
// inlineRowsWait, in which case cut aborts the request and the rows are
// reported skipped.
func decodeRowsWithin(dec *json.Decoder, gr *greedyReader, rows *json.RawMessage, cut context.CancelFunc) (
	bool, error,
) {
	var late atomic.Bool

	timer := time.AfterFunc(inlineRowsWait, func() {
		late.Store(true)
		cut()
	})

	gr.greedy = true
	defer func() { gr.greedy = false }()

	err := dec.Decode(rows)
	timer.Stop()

	if late.Load() {
		*rows = nil

		return true, nil
	}

	return false, err
}

// namesJob reports whether decoded metadata names a job, by the rule
// fromQueryResponse applies (jobRefFrom): a null jobReference or one
// without a jobId is a jobless answer, whose rows exist nowhere else.
func namesJob(meta map[string]json.RawMessage) bool {
	var ref *bigquery.JobReference
	if err := json.Unmarshal(meta["jobReference"], &ref); err != nil {
		return false
	}

	return jobRefFrom(ref) != nil
}

// totalRowsOf reads totalRows (a decimal string) from decoded metadata.
func totalRowsOf(meta map[string]json.RawMessage) (uint64, bool) {
	raw, ok := meta["totalRows"]
	if !ok {
		return 0, false
	}

	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, false
	}

	n, err := strconv.ParseUint(s, 10, 64)

	return n, err == nil
}
