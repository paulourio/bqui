package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Fake query behavior: every SELECT returns deterministic nested "orders"
// rows (LIMIT n picks the count, default 1000), "SELEC" is a syntax error
// (at its real position), a reference to secret.forbidden is denied (403
// accessDenied, naming bqui-demo:secret.forbidden), and DDL and DML are
// statements without results (fake_statement.go). A query naming "refunds" returns the
// same orders with every silver order's total negative (REST only), so
// charts get negative values.
const (
	fakeDefaultRows = 1000
	fakeMaxRows     = 500_000
	fakeFirstPage   = 1000
	fakeRunTime     = 600 * time.Millisecond
	fakeStages      = 3
)

var (
	fakeLimit        = regexp.MustCompile(`(?i)\bLIMIT\s+(\d+)`)
	fakeStorageQuery = regexp.MustCompile(`(?i)\borders_storage\b`)
	fakeSyntaxError  = regexp.MustCompile(`(?i)\bSELEC\b`)
	fakeForbidden    = regexp.MustCompile(`(?i)\bsecret\.forbidden\b`)
	fakeRefunds      = regexp.MustCompile(`(?i)\brefunds\b`)
	// fakePreview matches a preview query (previewSQL), which only views
	// and materialized views dry-run.
	fakePreview = regexp.MustCompile("^SELECT \\* FROM `[^`]+` LIMIT \\d+$")
	// fakeScriptResort matches ResortSQL over a script statement's result
	// table (_script<job>.anon<i>).
	fakeScriptResort = regexp.MustCompile("(?s)^-- bqui: re-sort of job [^\n]*\nSELECT \\* FROM `" + FakeProject +
		"\\.(_script\\w+)\\.(anon\\d+)` ORDER BY `(\\w+)` (ASC|DESC)$")
	// fakeResort matches ResortSQL over a fake storage table.
	fakeResort = regexp.MustCompile("(?s)^-- bqui: re-sort of job [^\n]*\nSELECT \\* FROM `" + FakeProject +
		"\\." + FakeStorageDataset + "\\." + fakeStorageTable + "(\\d+)` ORDER BY `(\\w+)` (ASC|DESC)$")
)

// fakeBytesPerRow is the size of a fake order in table sizes and dry runs.
const fakeBytesPerRow = 100

// FakeDryRunBytes is what the dry run of a preview query reports
// (1.21 TiB): LIMIT does not reduce what a view's query reads.
const FakeDryRunBytes = 121 << 40 / 100

// fakeTotal is what ResultPage needs of a finished job's results.
type fakeTotal struct {
	rows        int
	refunds     bool   // silver totals negative (fakeRefunds)
	sortCol     string // a server sort's column (fakeResort); "": the table's order
	desc        bool   // sortCol descending
	custom      *fakeRows
	deriveTable string // a derived-column job's destination table name
}

// fakeQueryError is the error BigQuery would report for sql in the fake's
// world, or nil.
func fakeQueryError(sql string) error {
	if loc := fakeSyntaxError.FindStringIndex(sql); loc != nil {
		p := googleSQLPos(sql, loc[0])

		return &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: fmt.Sprintf(
			`Syntax error: Unexpected identifier "SELEC" at [%d:%d]`, p.Line, p.Column)}
	}

	if fakeForbidden.MatchString(sql) {
		const t = FakeProject + ":secret.forbidden"

		return &bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied: Table " + t +
			": User does not have permission to query table " + t + ", or perhaps it does not exist."}
	}

	return nil
}

var _ QueryBackend = (*FakeBackend)(nil)

// FakeOrdersSchema is the schema of fake query results.
func FakeOrdersSchema() *bigquery.TableSchema {
	return &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "order_id", Type: "INTEGER", Mode: "REQUIRED"},
		{Name: "created_at", Type: "TIMESTAMP"},
		{Name: "customer", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{
			{Name: "name", Type: "STRING"},
			{Name: "tier", Type: "STRING"},
		}},
		{Name: "items", Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{
			{Name: "sku", Type: "STRING"},
			{Name: "qty", Type: "INTEGER"},
			{Name: "price", Type: "NUMERIC"},
			{Name: "tags", Type: "STRING", Mode: "REPEATED"},
		}},
		{Name: "total", Type: "FLOAT"},
	}}
}

// Query implements QueryBackend.
func (f *FakeBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if !req.DryRun {
		return f.runJob(ctx, req)
	}

	// A dry run creates no job and no history entry.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return f.dryRun(strings.TrimSpace(req.SQL))
}

// runJob runs a query as a fake job, recorded in history.
func (f *FakeBackend) runJob(ctx context.Context, req bq.QueryRequest) (res *bq.QueryResult, err error) {
	f.mu.Lock()
	f.nextJob++
	job := bq.JobRef{Project: FakeProject, JobID: fmt.Sprintf("job_fake_%d", f.nextJob), Location: "US"}
	f.mu.Unlock()

	started := time.Now()
	sql := strings.TrimSpace(req.SQL)

	var script *fakeScriptRun
	if stmts := fakeScriptStatements(sql); stmts != nil {
		script = &fakeScriptRun{parent: job, stmts: stmts, started: started}
		script.failAt, script.failErr = fakeScriptFailure(stmts)
	}

	defer func() { f.record(job, req, started, res, err, script) }()

	if req.OnJob != nil {
		req.OnJob(job)
	}

	if f.QueryHold != nil {
		select {
		case <-f.QueryHold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if err := f.runStages(ctx, job, req, script); err != nil {
		return nil, err
	}

	if err := fakeQueryError(req.SQL); err != nil {
		return nil, scriptError(err, script)
	}

	res = &bq.QueryResult{Job: &job, JobDetails: fakeJob(job, fakeStages), SlotMs: 1234, BytesProc: 2 << 20, BytesBilled: 10 << 20}

	if req.MaxBytesBilled > 0 && req.MaxBytesBilled < res.BytesBilled {
		return nil, &bq.QueryError{Status: 400, Reason: "bytesBilledLimitExceeded", Message: fmt.Sprintf(
			"Query exceeded limit for bytes billed: %d. %d or higher required.", req.MaxBytesBilled, res.BytesBilled)}
	}

	switch {
	case req.SessionID != "":
		res.SessionID = req.SessionID
	case req.CreateSession:
		res.SessionID = "fake_session_" + job.JobID
	}

	if script != nil {
		return f.scriptAnswer(res, script, req.SQL), nil
	}

	if st, ok := f.statement(sql); ok {
		st.apply(res)

		return res, nil
	}

	if m := fakeResort.FindStringSubmatch(sql); m != nil {
		return f.resortResult(res, m, req.SkipJobRows)
	}

	if m := fakeScriptResort.FindStringSubmatch(sql); m != nil {
		return f.scriptResortResult(res, m)
	}

	if srcTable, step, ok := parseFakeDeriveSQL(sql); ok {
		return f.deriveResult(res, srcTable, step, req.SkipJobRows)
	}

	if pr, ok, err := partitionsResult(res, sql, req.SkipJobRows); ok {
		return pr, err
	}

	res = f.selectResult(res, sql)
	if m := fakeStatementOverride.FindStringSubmatch(sql); m != nil {
		res.Statement = m[1]
	}

	return res, nil
}

// scriptError is a script's error as BigQuery reports it: the failing
// statement's message and where that statement is in the script ("at
// [2:1]"), unless the message already places itself (a syntax error,
// found before the script runs).
func scriptError(err error, script *fakeScriptRun) error {
	if script == nil || script.failAt >= len(script.stmts) {
		return err
	}

	qe, ok := errors.AsType[*bq.QueryError](script.failErr)
	if !ok || strings.Contains(qe.Message, " at [") {
		return err
	}

	pos := script.stmts[script.failAt].pos
	out := *qe
	out.Message = fmt.Sprintf("%s at [%d:%d]", qe.Message, pos.Line, pos.Column)

	return &out
}

// scriptAnswer is a script's answer, as BigQuery gives it: statement
// type SCRIPT, the rows of its last statement when that is a query (none
// otherwise), and its parent job, with every statement a child job and
// no plan of its own. Each DDL statement applies to the fake's tables.
func (f *FakeBackend) scriptAnswer(res *bq.QueryResult, script *fakeScriptRun, sql string) *bq.QueryResult {
	for _, st := range script.stmts {
		f.statement(st.sql)
	}

	switch last := script.stmts[len(script.stmts)-1]; {
	case last.rows != nil:
		rows, _ := bq.EncodeRows(last.rows.tableRows())
		res.Schema, res.RawRows, res.TotalRows = last.rows.schema(), rows, uint64(len(last.rows.values))
	case fakeSelectLike(last.sql):
		res = f.selectResult(res, last.sql)
	}

	res.Statement = "SCRIPT"
	res.JobDetails = fakeScriptJob(*res.Job, sql, true, len(script.stmts))

	return res
}

// fakeSelectLike reports a statement that returns rows: a query.
func fakeSelectLike(sql string) bool {
	upper := strings.ToUpper(sql)

	return strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "WITH") || strings.HasPrefix(upper, "FROM")
}

// runStages simulates execution with per-stage progress (a script's
// children recorded as they start), held after the first step while
// ProgressHold is set; it honors cancellation.
func (f *FakeBackend) runStages(ctx context.Context, job bq.JobRef, req bq.QueryRequest, script *fakeScriptRun) error {
	for stage := 1; stage <= fakeStages; stage++ {
		select {
		case <-time.After(fakeRunTime / fakeStages):
		case <-ctx.Done():
			return ctx.Err()
		}

		progress := fakeJob(job, stage)
		if script != nil {
			progress = fakeScriptJob(job, req.SQL, false, f.progress(script, stage))
		}

		if req.OnProgress != nil {
			req.OnProgress(progress)
		}

		if stage == max(f.ProgressHoldStep, 1) && f.ProgressHold != nil {
			select {
			case <-f.ProgressHold:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	return nil
}

// selectResult fills res with the fake orders a SELECT returns: the
// LIMIT's rows or the default, the first page inline.
func (f *FakeBackend) selectResult(res *bq.QueryResult, sql string) *bq.QueryResult {
	n := fakeDefaultRows
	if m := fakeLimit.FindStringSubmatch(sql); m != nil {
		n, _ = strconv.Atoi(m[1])
	}

	n = min(n, fakeMaxRows)
	first := min(n, fakeFirstPage)

	res.Statement = "SELECT"
	res.Schema = FakeOrdersSchema()
	res.TotalRows = uint64(n)
	res.RawRows = appendFakeOrdersJSON(make([]byte, 0, fakeRowJSONBytes*first+2), 0, first, fakeRefunds.MatchString(sql))

	if first < n {
		res.PageToken = fmt.Sprintf("%d/%d", first, n)
	}

	if f.storageResults() && fakeStorageQuery.MatchString(sql) {
		res.Destination = &bq.TableRef{Project: FakeProject, Dataset: FakeStorageDataset, Table: fakeStorageTable + strconv.Itoa(n)}
	}

	return res
}

// ResultPage implements QueryBackend.
func (f *FakeBackend) ResultPage(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bigquery.GetQueryResultsResponse, error) {
	pg, err := f.page(ctx, job, token, maxRows)
	if err != nil {
		return nil, err
	}

	if c := pg.custom; c != nil {
		return &bigquery.GetQueryResultsResponse{
			JobComplete: true, Schema: c.schema(), Rows: c.tableRows()[pg.start:pg.end], TotalRows: pg.total, PageToken: pg.next,
		}, nil
	}

	schema := FakeOrdersSchema()
	if len(pg.steps) > 0 {
		schema = fakeOrdersSchemaWith(pg.steps)
	}

	var rows []*bigquery.TableRow

	switch {
	case len(pg.steps) > 0:
		rows = fakeOrdersWithDerived(pg.ids, pg.derived)
	case pg.ids == nil:
		rows = fakeOrders(pg.start, pg.end-pg.start, pg.refunds)
	default:
		rows = make([]*bigquery.TableRow, 0, len(pg.ids))
		for _, id := range pg.ids {
			rows = append(rows, fakeOrders(id, 1, false)...)
		}
	}

	return &bigquery.GetQueryResultsResponse{
		JobComplete: true, Schema: schema, Rows: rows, TotalRows: pg.total, PageToken: pg.next,
	}, nil
}

// ResultPageRaw serves ResultPage's page with its rows written straight
// as REST JSON, byte for byte what encoding the generic page gives, so
// the runner skips the generic tree as it does with bq.Client.
func (f *FakeBackend) ResultPageRaw(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bq.RawPage, error) {
	pg, err := f.page(ctx, job, token, maxRows)
	if err != nil {
		return nil, err
	}

	if c := pg.custom; c != nil {
		buf, err := bq.EncodeRows(c.tableRows()[pg.start:pg.end])
		if err != nil {
			return nil, err
		}

		return &bq.RawPage{Schema: c.schema(), Rows: buf, PageToken: pg.next, TotalRows: pg.total, JobComplete: true}, nil
	}

	schema := FakeOrdersSchema()
	if len(pg.steps) > 0 {
		schema = fakeOrdersSchemaWith(pg.steps)
	}

	buf := make([]byte, 0, fakeRowJSONBytes*(pg.end-pg.start)+2)
	switch {
	case len(pg.steps) > 0:
		buf = appendFakeOrdersWithDerivedJSON(buf, pg.ids, pg.derived)
	case pg.ids != nil:
		buf = appendFakeOrderIDsJSON(buf, pg.ids)
	default:
		buf = appendFakeOrdersJSON(buf, pg.start, pg.end-pg.start, pg.refunds)
	}

	return &bq.RawPage{Schema: schema, Rows: buf, PageToken: pg.next, TotalRows: pg.total, JobComplete: true}, nil
}

// fakePage is one result page: rows [start, end) of total, and the token
// of the next page ("" at the end).
type fakePage struct {
	start, end int
	total      uint64
	next       string
	refunds    bool             // silver totals negative (fakeRefunds)
	ids        []int            // a server sort's or derived job's page: its 0-based order ids, in order; nil: [start, end)
	custom     *fakeRows        // a fixture statement's own rows
	steps      []fakeDeriveStep // derived columns (if any)
	derived    [][]float64      // derived column values indexed by [step][id]
}

// page waits like a request and resolves a page token. Tokens are
// "start/total"; "" starts a finished job's results over.
func (f *FakeBackend) page(ctx context.Context, job bq.JobRef, token string, maxRows int64) (fakePage, error) {
	if err := f.wait(ctx); err != nil {
		return fakePage{}, err
	}

	var start, total int

	f.mu.Lock()
	ft, ok := f.totals[job.JobID]
	f.mu.Unlock()

	if token == "" {
		if !ok {
			return fakePage{}, fmt.Errorf("%w: results of %s", ErrFakeNotFound, job.JobID)
		}

		total = ft.rows
	} else if _, err := fmt.Sscanf(token, "%d/%d", &start, &total); err != nil || start < 0 || total > fakeMaxRows {
		return fakePage{}, fmt.Errorf("fake: bad page token %q for %s", token, job.JobID)
	}

	end := min(start+int(maxRows), total)
	pg := fakePage{start: start, end: end, total: uint64(total), refunds: ft.refunds, custom: ft.custom} //nolint:gosec // bounded above

	if end < total {
		pg.next = fmt.Sprintf("%d/%d", end, total)
	}

	switch {
	case ft.deriveTable != "":
		n, sc, sd, steps, ok := parseFakeStorageTable(ft.deriveTable)
		if !ok {
			return fakePage{}, fmt.Errorf("fake: bad derived table %q", ft.deriveTable)
		}

		order, vals, ok := fakeComputeDerived(n, sc, sd, steps)
		if !ok {
			return fakePage{}, fmt.Errorf("fake: cannot compute derived columns for %q", ft.deriveTable)
		}

		pg.ids = order[min(start, end):end]
		pg.steps = steps
		pg.derived = vals
	case ft.sortCol != "":
		// A server sort pages its table's orders sorted. The order is built
		// per page, bounded by fakeMaxRows, with no cache to bound.
		order, ok := FakeSortedOrders(total, ft.sortCol, ft.desc)
		if !ok {
			return fakePage{}, fmt.Errorf("fake: cannot sort by %s", ft.sortCol)
		}

		pg.ids = order[min(start, end):end]
	}

	return pg, nil
}

// CancelJob implements QueryBackend.
func (f *FakeBackend) CancelJob(context.Context, bq.JobRef) error { return nil }

// FakePlanJob is the fake backend's finished job: the recorded plan with
// its statement (darwin tests, which run without the package folder).
func FakePlanJob() *bigquery.Job {
	return fakeJob(bq.JobRef{Project: FakeProject, JobID: "job_fake_plan", Location: "US"}, fakeStages)
}

// fakeJob replays a real recorded 13-stage plan (fixtures/plan.job.json):
// after `done` of fakeStages progress steps, that share of stages is
// COMPLETE, the next one RUNNING, the rest PENDING.
func fakeJob(ref bq.JobRef, done int) *bigquery.Job {
	var recorded bigquery.Job
	if err := readFixture("plan.job", &recorded); err != nil || recorded.Statistics == nil || recorded.Statistics.Query == nil {
		panic("fake: plan fixture: " + fmt.Sprint(err))
	}

	stats := recorded.Statistics
	plan := stats.Query.QueryPlan
	complete := len(plan) * done / fakeStages

	for i, st := range plan {
		switch {
		case i < complete:
			st.Status = "COMPLETE"
		case i == complete:
			st.Status = "RUNNING"
		default:
			st.Status = "PENDING"
		}
	}

	state := "RUNNING"
	if done >= fakeStages {
		state = "DONE"
	}

	// The recorded statement rides along, so the Exec Graph tab's
	// statement pane boxes what each stage computes.
	var config *bigquery.JobConfiguration
	if c := recorded.Configuration; c != nil && c.Query != nil {
		config = &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: c.Query.Query}}
	}

	return &bigquery.Job{
		JobReference:  &bigquery.JobReference{ProjectId: ref.Project, JobId: ref.JobID, Location: ref.Location},
		UserEmail:     fakeUser,
		Configuration: config,
		Status:        &bigquery.JobStatus{State: state},
		Statistics: &bigquery.JobStatistics{
			TotalSlotMs: stats.TotalSlotMs * int64(done) / fakeStages,
			Query:       &bigquery.JobStatistics2{QueryPlan: plan, Timeline: stats.Query.Timeline, StatementType: "SELECT"},
		},
	}
}

// The fake orders' repeating values (by id): tiers ("" is NULL), customer
// names and item SKUs.
var (
	fakeTiers = []string{"gold", "silver", ""}
	fakeNames = []string{"Ana", "Bruno", "Carla", "Diego", "Elisa"}
	fakeSKUs  = []string{"A-1", "B-7", "C-3", "D-9"}
)

// fakeOrderRows encodes rows [start, start+n) exactly as the REST API does.
func fakeOrderRows(start, n int) []*bigquery.TableRow { return fakeOrders(start, n, false) }

// fakeOrders is fakeOrderRows, with the silver orders' totals negative
// when refunds is set.
func fakeOrders(start, n int, refunds bool) []*bigquery.TableRow {
	tiers, names, skus := fakeTiers, fakeNames, fakeSKUs

	rows := make([]*bigquery.TableRow, 0, n)

	for id := start; id < start+n; id++ {
		var tier any = tiers[id%len(tiers)]
		if tier == "" {
			tier = nil
		}

		var items []any

		for k := range id % 4 { // 0..3 items, so some rows have an empty array
			var tags []any
			for t := range (id + k) % 3 {
				tags = append(tags, map[string]any{"v": fmt.Sprintf("tag%d", t)})
			}

			items = append(items, map[string]any{"v": map[string]any{"f": []any{
				map[string]any{"v": skus[(id+k)%len(skus)]},
				map[string]any{"v": strconv.Itoa(k + 1)},
				map[string]any{"v": fakeNumericText(fakePriceCents(id, k))},
				map[string]any{"v": tags},
			}}})
		}

		created := int64(1_704_067_200_000_000) + int64(id)*3_600_000_000

		total := float64(id%1000) * 1.25
		if refunds && tier == "silver" {
			total = -total
		}

		rows = append(rows, &bigquery.TableRow{F: []*bigquery.TableCell{
			{V: strconv.Itoa(id + 1)},
			{V: strconv.FormatInt(created, 10)},
			{V: map[string]any{"f": []any{map[string]any{"v": names[id%len(names)]}, map[string]any{"v": tier}}}},
			{V: items},
			{V: strconv.FormatFloat(total, 'f', -1, 64)},
		}})
	}

	return rows
}

// fakeRowJSONBytes is about the longest fake order row in JSON, to size
// a page's buffer in one allocation.
const fakeRowJSONBytes = 480

// appendFakeOrdersJSON appends rows [start, start+n) as the REST "rows"
// JSON array, byte for byte bq.EncodeRows(fakeOrders(start, n, refunds)),
// without building the generic tree. The fake's strings need no
// escaping.
func appendFakeOrdersJSON(dst []byte, start, n int, refunds bool) []byte {
	dst = append(dst, '[')

	for id := start; id < start+n; id++ {
		if id > start {
			dst = append(dst, ',')
		}

		dst = appendFakeOrderJSON(dst, id, refunds)
	}

	return append(dst, ']')
}

// appendFakeOrderIDsJSON appends orders ids (0-based), in that order, as
// the REST "rows" JSON array.
func appendFakeOrderIDsJSON(dst []byte, ids []int) []byte {
	dst = append(dst, '[')

	for i, id := range ids {
		if i > 0 {
			dst = append(dst, ',')
		}

		dst = appendFakeOrderJSON(dst, id, false)
	}

	return append(dst, ']')
}

// appendFakeOrdersWithDerivedJSON appends orders ids (0-based) with extra
// derived float64 columns as the REST "rows" JSON array.
func appendFakeOrdersWithDerivedJSON(dst []byte, ids []int, derived [][]float64) []byte {
	dst = append(dst, '[')

	for i, id := range ids {
		if i > 0 {
			dst = append(dst, ',')
		}

		dst = appendFakeOrderJSON(dst, id, false)
		// Replace trailing "]}" with the extra cells, then close "]}".
		dst = dst[:len(dst)-2]
		for _, col := range derived {
			dst = append(dst, `,{"v":"`...)
			dst = strconv.AppendFloat(dst, col[id], 'f', -1, 64)
			dst = append(dst, `"}`...)
		}

		dst = append(dst, `]}`...)
	}

	return append(dst, ']')
}

func fakeOrdersWithDerived(ids []int, derived [][]float64) []*bigquery.TableRow {
	rows := make([]*bigquery.TableRow, 0, len(ids))
	for _, id := range ids {
		base := fakeOrders(id, 1, false)[0]
		for _, col := range derived {
			base.F = append(base.F, &bigquery.TableCell{V: strconv.FormatFloat(col[id], 'f', -1, 64)})
		}

		rows = append(rows, base)
	}

	return rows
}

// appendFakeOrderJSON appends order id as one REST row; refunds makes
// a silver order's total negative.
func appendFakeOrderJSON(dst []byte, id int, refunds bool) []byte {
	dst = append(dst, `{"f":[{"v":"`...)
	dst = strconv.AppendInt(dst, int64(id+1), 10)
	dst = append(dst, `"},{"v":"`...)
	dst = strconv.AppendInt(dst, int64(1_704_067_200_000_000)+int64(id)*3_600_000_000, 10)
	dst = append(dst, `"},{"v":{"f":[`...)
	dst = appendFakeCell(dst, fakeNames[id%len(fakeNames)])

	if tier := fakeTiers[id%len(fakeTiers)]; tier == "" {
		dst = append(dst, `,{"v":null}`...)
	} else {
		dst = appendFakeCell(append(dst, ','), tier)
	}

	dst = append(dst, `]}},{"v":`...)
	dst = appendFakeItemsJSON(dst, id)
	dst = append(dst, `},{"v":"`...)
	total := float64(id%1000) * 1.25
	if refunds && fakeTiers[id%len(fakeTiers)] == "silver" {
		total = -total
	}

	dst = strconv.AppendFloat(dst, total, 'f', -1, 64)

	return append(dst, `"}]}`...)
}

// appendFakeItemsJSON appends order id's items array (null when empty:
// a nil slice).
func appendFakeItemsJSON(dst []byte, id int) []byte {
	if id%4 == 0 {
		return append(dst, "null"...)
	}

	dst = append(dst, '[')

	for k := range id % 4 {
		if k > 0 {
			dst = append(dst, ',')
		}

		dst = append(dst, `{"v":{"f":[`...)
		dst = appendFakeCell(dst, fakeSKUs[(id+k)%len(fakeSKUs)])
		dst = appendFakeCell(append(dst, ','), strconv.Itoa(k+1))
		dst = append(dst, `,{"v":"`...)
		dst = appendFakeNumeric(dst, fakePriceCents(id, k))
		dst = append(dst, `"},{"v":`...)
		dst = appendFakeTagsJSON(dst, (id+k)%3)
		dst = append(dst, `}]}}`...)
	}

	return append(dst, ']')
}

// appendFakeTagsJSON appends an item's n tags (null when none).
func appendFakeTagsJSON(dst []byte, n int) []byte {
	if n == 0 {
		return append(dst, "null"...)
	}

	dst = append(dst, '[')

	for t := range n {
		if t > 0 {
			dst = append(dst, ',')
		}

		dst = append(dst, `{"v":"tag`...)
		dst = strconv.AppendInt(dst, int64(t), 10)
		dst = append(dst, `"}`...)
	}

	return append(dst, ']')
}

// appendFakeCell appends {"v":"v"}.
func appendFakeCell(dst []byte, v string) []byte {
	dst = append(dst, `{"v":"`...)
	dst = append(dst, v...)

	return append(dst, `"}`...)
}

// fakePriceCents is the price, in cents, of item k of fake order id: the
// one value both fake result paths (REST and Storage) send.
func fakePriceCents(id, k int) int64 { return int64((10+k)*100 + id%100) }

// fakeNumericText writes a NUMERIC of cents as the REST API sends it: no
// trailing zeros in the fraction, and no point when the fraction is zero
// ("10", "10.1", "-0.05").
func fakeNumericText(cents int64) string { return string(appendFakeNumeric(nil, cents)) }

// appendFakeNumeric appends fakeNumericText(cents).
func appendFakeNumeric(dst []byte, cents int64) []byte {
	if cents < 0 {
		dst, cents = append(dst, '-'), -cents
	}

	dst = strconv.AppendInt(dst, cents/100, 10)

	switch frac := cents % 100; {
	case frac == 0:
		return dst
	case frac%10 == 0:
		return append(dst, '.', byte('0'+frac/10))
	default:
		return append(dst, '.', byte('0'+frac/10), byte('0'+frac%10))
	}
}

// fakeUser is the account the fake backend runs as.
const fakeUser = "you@example.com"

// record stores a finished fake job for ListJobs/GetJob, with the
// request's SQL and labels.
func (f *FakeBackend) record(ref bq.JobRef, req bq.QueryRequest, started time.Time, res *bq.QueryResult, err error, script *fakeScriptRun) {
	sql := req.SQL
	j := &bigquery.Job{
		JobReference: &bigquery.JobReference{ProjectId: ref.Project, JobId: ref.JobID, Location: ref.Location},
		UserEmail:    fakeUser,
		Configuration: &bigquery.JobConfiguration{
			JobType: "QUERY", Labels: maps.Clone(req.Labels),
			Query: &bigquery.JobConfigurationQuery{Query: sql, Priority: "INTERACTIVE"},
		},
		Status: &bigquery.JobStatus{State: "DONE"},
		Statistics: &bigquery.JobStatistics{
			CreationTime: started.UnixMilli(), StartTime: started.UnixMilli(), EndTime: time.Now().UnixMilli(),
			Query: &bigquery.JobStatistics2{},
		},
	}

	switch {
	case err != nil && errors.Is(err, context.Canceled):
		j.Status.ErrorResult = &bigquery.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled: User requested cancellation"}
	case err != nil:
		j.Status.ErrorResult = fakeErrorProto(err)
	case res != nil:
		j.Statistics.TotalSlotMs = res.SlotMs
		j.Statistics.Query = &bigquery.JobStatistics2{
			StatementType: res.Statement, TotalBytesProcessed: res.BytesProc, TotalBytesBilled: res.BytesBilled,
			QueryPlan:        fakeJob(ref, fakeStages).Statistics.Query.QueryPlan,
			ReferencedTables: []*bigquery.TableReference{{ProjectId: FakeProject, DatasetId: "analytics", TableId: "events"}},
		}

		if d := res.JobDetails; d != nil && d.Statistics != nil && d.Statistics.Query != nil {
			q, src := j.Statistics.Query, d.Statistics.Query
			q.DdlOperationPerformed, q.DdlTargetTable, q.DdlTargetDataset = src.DdlOperationPerformed, src.DdlTargetTable, src.DdlTargetDataset
			q.DmlStats, q.NumDmlAffectedRows = src.DmlStats, src.NumDmlAffectedRows
		}

		if res.Schema != nil {
			// A result kept in a storage table (StorageResults, a server
			// sort) reopens from that table, as BigQuery's would.
			dest := &bigquery.TableReference{ProjectId: FakeProject, DatasetId: "_anon", TableId: "anon_" + ref.JobID}
			if d := res.Destination; d != nil {
				dest = &bigquery.TableReference{ProjectId: d.Project, DatasetId: d.Dataset, TableId: d.Table}
			}

			j.Configuration.Query.DestinationTable = dest
			t := fakeTotal{rows: int(res.TotalRows), refunds: fakeRefunds.MatchString(sql)} //nolint:gosec // bounded by fakeMaxRows

			// A server sort or derived-column job pages its rows over REST too,
			// for a runner without a Storage Read opener (the smoke app).
			if m := fakeResort.FindStringSubmatch(strings.TrimSpace(sql)); m != nil {
				t.sortCol, t.desc = m[2], m[3] == "DESC"
			} else if m := fakeScriptResort.FindStringSubmatch(strings.TrimSpace(sql)); m != nil {
				t.sortCol, t.desc = m[3], m[4] == "DESC"
			} else if d := res.Destination; d != nil && strings.Contains(d.Table, "__drv_") {
				t.deriveTable = d.Table
			} else if rows, ok := fakePartitionRows(strings.TrimSpace(sql)); ok {
				t.custom = rows
			}

			f.setTotal(ref.JobID, t)
		}
	}

	// A script's parent has no plan of its own; its children are
	// recorded as it ran, the rest now.
	if script != nil {
		j.Statistics.NumChildJobs = int64(f.finishScript(script, errors.Is(err, context.Canceled)))
		j.Statistics.Query.StatementType, j.Statistics.Query.QueryPlan = "SCRIPT", nil
	}

	f.mu.Lock()
	f.jobs = append(f.jobs, j)
	f.mu.Unlock()
}

func (f *FakeBackend) setTotal(jobID string, t fakeTotal) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.totals == nil {
		f.totals = make(map[string]fakeTotal)
	}

	f.totals[jobID] = t
}

// dryRun estimates a query: DryRunBytes, FakeDryRunBytes for a preview
// query, or 100 bytes per row of the LIMIT or the re-sorted table.
func (f *FakeBackend) dryRun(sql string) (*bq.QueryResult, error) {
	if err := fakeQueryError(sql); err != nil {
		return nil, err
	}

	n := fakeDefaultRows
	if m := fakeResort.FindStringSubmatch(sql); m != nil {
		n, _ = strconv.Atoi(m[1])
	} else if srcTable, _, ok := parseFakeDeriveSQL(sql); ok {
		parsedN, _, _, _, tok := parseFakeStorageTable(srcTable)
		if !tok || f.isExpired(srcTable) {
			return nil, &bq.QueryError{Status: 404, Reason: "notFound", Message: "Not found: Table " + srcTable}
		}

		n = parsedN
	} else if m := fakeLimit.FindStringSubmatch(sql); m != nil {
		n, _ = strconv.Atoi(m[1])
	}

	est := int64(n) * fakeBytesPerRow
	if fakePreview.MatchString(sql) {
		est = FakeDryRunBytes
	}

	if f.DryRunBytes > 0 {
		est = f.DryRunBytes
	}

	return &bq.QueryResult{DryRun: true, BytesProc: est, BytesBilled: est}, nil
}

// resortResult answers a re-sort of a fake storage table with the sorted
// table orders_<n>_by_<column>_<asc|desc> as its destination. Like
// jobs.query, it sends the first page of sorted rows inline unless the
// caller skips job rows (it reads the table instead).
func (f *FakeBackend) resortResult(res *bq.QueryResult, m []string, skipRows bool) (*bq.QueryResult, error) {
	n, _ := strconv.Atoi(m[1])
	if n > fakeMaxRows {
		return nil, &bq.QueryError{Status: 400, Reason: "resourcesExceeded", Message: "Resources exceeded during query execution"}
	}

	if f.isExpired(fakeStorageTable + m[1]) {
		return nil, &bq.QueryError{Status: 404, Reason: "notFound", Message: "Not found: Table " + m[1]}
	}

	if _, ok := FakeSortedOrders(0, m[2], false); !ok {
		return nil, &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: "fake: cannot sort by " + m[2]}
	}

	order := fakeStorageTable + m[1] + "_by_" + m[2] + "_" + strings.ToLower(m[3])
	res.Statement = "SELECT"
	res.Schema = FakeOrdersSchema()
	res.TotalRows = uint64(n) //nolint:gosec // bounded above
	res.Destination = &bq.TableRef{Project: FakeProject, Dataset: FakeStorageDataset, Table: order}

	if skipRows {
		res.RowsSkipped = true

		return res, nil
	}

	// n ≤ fakeMaxRows: the order is built once per job, like a page's.
	ids, _ := FakeSortedOrders(n, m[2], m[3] == "DESC")
	first := min(n, fakeFirstPage)
	res.RawRows = appendFakeOrderIDsJSON(make([]byte, 0, fakeRowJSONBytes*first+2), ids[:first])

	if first < n {
		res.PageToken = fmt.Sprintf("%d/%d", first, n)
	}

	return res, nil
}

// scriptResortResult answers a re-sort of a script statement's result
// table: that statement's orders, sorted, the first page inline (over
// REST: the table is not a storage one).
func (f *FakeBackend) scriptResortResult(res *bq.QueryResult, m []string) (*bq.QueryResult, error) {
	f.mu.Lock()
	n, ok := f.scriptTables[m[1]+"."+m[2]]
	f.mu.Unlock()

	if !ok {
		return nil, &bq.QueryError{Status: 404, Reason: "notFound", Message: "Not found: Table " + m[1] + "." + m[2]}
	}

	ids, ok := FakeSortedOrders(n, m[3], m[4] == "DESC")
	if !ok {
		return nil, &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: "fake: cannot sort by " + m[3]}
	}

	first := min(n, fakeFirstPage)
	res.Statement = "SELECT"
	res.Schema = FakeOrdersSchema()
	res.TotalRows = uint64(n) //nolint:gosec // bounded by fakeMaxRows
	res.RawRows = appendFakeOrderIDsJSON(make([]byte, 0, fakeRowJSONBytes*first+2), ids[:first])

	if first < n {
		res.PageToken = fmt.Sprintf("%d/%d", first, n)
	}

	return res, nil
}

func (f *FakeBackend) deriveResult(res *bq.QueryResult, srcTable string, step fakeDeriveStep, skipRows bool) (*bq.QueryResult, error) {
	n, sc, sd, prevSteps, ok := parseFakeStorageTable(srcTable)
	if !ok || f.isExpired(srcTable) {
		return nil, &bq.QueryError{Status: 404, Reason: "notFound", Message: "Not found: Table " + srcTable}
	}

	if n > fakeMaxRows {
		return nil, &bq.QueryError{Status: 400, Reason: "resourcesExceeded", Message: "Resources exceeded during query execution"}
	}

	destTable, ok := encodeFakeDeriveTable(srcTable, step)
	if !ok {
		return nil, &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: "fake: too many chained derived columns"}
	}

	allSteps := append(slices.Clone(prevSteps), step)

	order, vals, ok := fakeComputeDerived(n, sc, sd, allSteps)
	if !ok {
		return nil, &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: "fake: cannot compute derived column " + step.Alias}
	}

	res.Statement = "SELECT"
	res.Schema = fakeOrdersSchemaWith(allSteps)
	res.TotalRows = uint64(n) //nolint:gosec // bounded above
	res.Destination = &bq.TableRef{Project: FakeProject, Dataset: FakeStorageDataset, Table: destTable}

	if skipRows {
		res.RowsSkipped = true

		return res, nil
	}

	first := min(n, fakeFirstPage)
	res.RawRows = appendFakeOrdersWithDerivedJSON(make([]byte, 0, fakeRowJSONBytes*first+2), order[:first], vals)

	if first < n {
		res.PageToken = fmt.Sprintf("%d/%d", first, n)
	}

	return res, nil
}

// ExpireTable makes a fake storage table read as gone, as a query
// result does after about 24 hours.
func (f *FakeBackend) ExpireTable(table string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.expired == nil {
		f.expired = map[string]bool{}
	}

	f.expired[table] = true
}

func (f *FakeBackend) isExpired(table string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.expired[table]
}

// seedJobs adds older jobs by several users so history has content.
func (f *FakeBackend) seedJobs() {
	if f.seeded {
		return
	}

	f.seeded = true
	users := []string{fakeUser, "ana@example.com", "bruno@example.com"}
	base := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

	seed := make([]*bigquery.Job, 0, 120)

	for i := range 120 {
		created := base.Add(time.Duration(i) * 17 * time.Minute)
		j := &bigquery.Job{
			JobReference: &bigquery.JobReference{ProjectId: FakeProject, JobId: fmt.Sprintf("job_seed_%03d", i), Location: "US"},
			UserEmail:    users[i%len(users)],
			Configuration: &bigquery.JobConfiguration{JobType: "QUERY", Query: &bigquery.JobConfigurationQuery{
				Query: fmt.Sprintf("SELECT user_id, COUNT(*) AS n\nFROM `bqui-demo.analytics.events`\nWHERE day = '2026-11-%02d'\nGROUP BY user_id\nLIMIT %d", 1+i%28, 100+i),
			}},
			Status: &bigquery.JobStatus{State: "DONE"},
			Statistics: &bigquery.JobStatistics{
				CreationTime: created.UnixMilli(), StartTime: created.UnixMilli(), EndTime: created.Add(time.Duration(800+i*37) * time.Millisecond).UnixMilli(),
				TotalSlotMs: int64(2000 + i*91),
				Query:       &bigquery.JobStatistics2{StatementType: "SELECT", TotalBytesProcessed: int64(1+i) << 20, CacheHit: i%7 == 0},
			},
		}

		if i%13 == 5 {
			j.Status.ErrorResult = &bigquery.ErrorProto{Reason: "invalidQuery", Message: "Unrecognized name: usr_id at [1:8]"}
		}

		seed = append(seed, j)
	}

	f.jobs = append(seed, f.jobs...)
}

// ListJobs implements JobsBackend (newest first, paged by index tokens).
func (f *FakeBackend) ListJobs(ctx context.Context, filter bq.JobFilter) (*bq.JobPage, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if filter.ParentJobID != "" {
		f.lists++
	}

	f.seedJobs()

	var matched []*bigquery.Job

	for _, j := range slices.Backward(f.jobs) {
		if matchesFakeJobFilter(j, filter) {
			matched = append(matched, j)
		}
	}

	start := 0
	if filter.PageToken != "" {
		start, _ = strconv.Atoi(filter.PageToken)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = HistoryPage
	}

	end := min(start+limit, len(matched))
	page := &bq.JobPage{}

	for _, j := range matched[min(start, end):end] {
		stats := j.Statistics
		if f.ListWithoutPlans {
			stats = listedStatistics(stats)
		}

		status, errResult, state := f.listedChild(j)
		page.Jobs = append(page.Jobs, &bigquery.JobListJobs{
			JobReference: j.JobReference, UserEmail: j.UserEmail, Configuration: j.Configuration,
			Statistics: stats, Status: status, ErrorResult: errResult, State: state,
		})
	}

	if end < len(matched) {
		page.NextPageToken = strconv.Itoa(end)
	}

	return page, nil
}

// listedStatistics is a job's statistics without the query plan and
// timeline (ListWithoutPlans).
func matchesFakeJobFilter(j *bigquery.Job, filter bq.JobFilter) bool {
	if (!filter.AllUsers && j.UserEmail != fakeUser) || !childOf(j, filter) {
		return false
	}

	if len(filter.States) > 0 {
		state := ""
		if j.Status != nil {
			state = strings.ToLower(j.Status.State)
		}

		if !slices.ContainsFunc(filter.States, func(s string) bool { return strings.EqualFold(s, state) }) {
			return false
		}
	}

	if (filter.MinCreation.IsZero() && filter.MaxCreation.IsZero()) || j.Statistics == nil {
		return true
	}

	created := time.UnixMilli(j.Statistics.CreationTime)
	if !filter.MinCreation.IsZero() && created.Before(filter.MinCreation) {
		return false
	}

	return filter.MaxCreation.IsZero() || !created.After(filter.MaxCreation)
}

func listedStatistics(st *bigquery.JobStatistics) *bigquery.JobStatistics {
	if st == nil || st.Query == nil {
		return st
	}

	out, q := *st, *st.Query
	q.QueryPlan, q.Timeline = nil, nil
	out.Query = &q

	return &out
}

// AddJob records j as the newest job (profile workloads that need jobs
// no fake query makes, such as ones with very long SQL).
func (f *FakeBackend) AddJob(j *bigquery.Job) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.seedJobs()
	f.jobs = append(f.jobs, j)
}

// GetJob implements JobsBackend.
func (f *FakeBackend) GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.seedJobs()

	if j := ref.JobID; len(j) > len("script_job_") && j[:len("script_job_")] == "script_job_" {
		f.gets++
	}

	for _, j := range f.jobs {
		if j.JobReference.JobId == ref.JobID {
			return j, nil
		}
	}

	return nil, fmt.Errorf("%w: job %s", ErrFakeNotFound, ref.JobID)
}

// fakeErrorProto is the job error result of a failed fake query.
func fakeErrorProto(err error) *bigquery.ErrorProto {
	if qe, ok := errors.AsType[*bq.QueryError](err); ok {
		return &bigquery.ErrorProto{Reason: qe.Reason, Message: qe.Message}
	}

	return &bigquery.ErrorProto{Reason: "invalidQuery", Message: strings.TrimPrefix(err.Error(), "bq: query failed: ")}
}
