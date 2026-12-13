//go:build darwin

package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// Crypto-like fixture: rows shaped like
// bigquery-public-data.crypto_bitcoin.transactions (repeated inputs and
// outputs records with nested repeated addresses, 64-hex hashes, long
// script_hex values) plus a JSON note of 2 KiB holding a line break.
// Fixed sizes: cryptoRows rows, row 0 carries the longest values.
const (
	cryptoRows      = 12
	cryptoLongHex   = 214 + 3*300 // row 0's fourth input: past results.MaxCellRunes
	cryptoNoteBytes = 2048
)

// cryptoHex is a deterministic hex string of n digits.
func cryptoHex(seed, n int) string {
	const digits = "0123456789abcdef"

	h := fnv.New32a()
	_, _ = h.Write([]byte(strconv.Itoa(seed)))

	b := make([]byte, n)
	x := h.Sum32()

	for i := range b {
		x = x*1103515245 + 12345
		b[i] = digits[(x>>16)&15]
	}

	return string(b)
}

// cryptoNote is row i's JSON note: cryptoNoteBytes long, with a line
// break between its members.
func cryptoNote(i int) string {
	head := `{"memo":"`
	tail := "\",\n\"row\":" + strconv.Itoa(i) + "}"

	return head + cryptoHex(i+500, cryptoNoteBytes-len(head)-len(tail)) + tail
}

func cryptoSchema() *bigquery.TableSchema {
	io := func(name string) *bigquery.TableFieldSchema {
		return &bigquery.TableFieldSchema{Name: name, Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{
			{Name: "index", Type: "INTEGER"},
			{Name: "spent_transaction_hash", Type: "STRING"},
			{Name: "script_asm", Type: "STRING"},
			{Name: "script_hex", Type: "STRING"},
			{Name: "type", Type: "STRING"},
			{Name: "addresses", Type: "STRING", Mode: "REPEATED"},
			{Name: "value", Type: "NUMERIC"},
		}}
	}

	return &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "hash", Type: "STRING"},
		{Name: "size", Type: "INTEGER"},
		{Name: "block_hash", Type: "STRING"},
		{Name: "block_number", Type: "INTEGER"},
		{Name: "input_count", Type: "INTEGER"},
		io("inputs"),
		io("outputs"),
		{Name: "fee", Type: "NUMERIC"},
		{Name: "note", Type: "JSON"},
	}}
}

func cryptoCell(v any) map[string]any { return map[string]any{"v": v} }

func cryptoRecord(vals ...any) map[string]any {
	f := make([]any, len(vals))
	for i, v := range vals {
		f[i] = cryptoCell(v)
	}

	return map[string]any{"v": map[string]any{"f": f}}
}

func cryptoTableRows() []*bigquery.TableRow {
	rows := make([]*bigquery.TableRow, 0, cryptoRows)

	for i := range cryptoRows {
		n := 4 - i%4 // row 0 has four inputs; its last one has the longest script_hex

		var ins, outs []any

		for j := range n {
			addrs := []any{cryptoCell("bc1q" + cryptoHex(i*31+j, 38))}
			if j%2 == 0 {
				addrs = append(addrs, cryptoCell("1"+cryptoHex(i*37+j, 33)))
			}

			asm := "3045022100" + cryptoHex(i*7+j, 64) + "02" + cryptoHex(i*11+j, 62) + "[ALL] 02" + cryptoHex(i*13+j, 64)
			ins = append(ins, cryptoRecord(strconv.Itoa(j), cryptoHex(i*17+j, 64), asm, cryptoHex(i*19+j, 214+j*300),
				"witness_v0_keyhash", addrs, "0.0"+strconv.Itoa(1000+i*j)))
			outs = append(outs, cryptoRecord(strconv.Itoa(j), nil, "OP_DUP OP_HASH160 "+cryptoHex(i*23+j, 40)+" OP_EQUALVERIFY OP_CHECKSIG",
				"76a914"+cryptoHex(i*29+j, 40)+"88ac", "pubkeyhash", addrs[:1], "1.25"))
		}

		rows = append(rows, &bigquery.TableRow{F: []*bigquery.TableCell{
			{V: cryptoHex(i, 64)},
			{V: strconv.Itoa(200 + i)},
			{V: "00000000000000000002" + cryptoHex(i+100, 44)},
			{V: strconv.Itoa(800000 + i)},
			{V: strconv.Itoa(n)},
			{V: ins},
			{V: outs},
			{V: "0.00012"},
			{V: cryptoNote(i)},
		}})
	}

	return rows
}

// smokeCryptoBackend answers every query with the crypto-like rows.
type smokeCryptoBackend struct{}

func (*smokeCryptoBackend) Query(context.Context, bq.QueryRequest) (*bq.QueryResult, error) {
	rows := cryptoTableRows()

	raw, err := bq.EncodeRows(rows)
	if err != nil {
		return nil, err
	}

	return &bq.QueryResult{Statement: "SELECT", Schema: cryptoSchema(), TotalRows: uint64(len(rows)), RawRows: raw}, nil
}

func (*smokeCryptoBackend) CancelJob(context.Context, bq.JobRef) error { return nil }

func (*smokeCryptoBackend) ResultPage(context.Context, bq.JobRef, string, int64) (*bigquery.GetQueryResultsResponse, error) {
	return &bigquery.GetQueryResultsResponse{}, nil
}

// previewRowsResult captures the crypto-like rows in the inspector's
// preview pane and the copies of their whole values.
type previewRowsResult struct {
	Cells  map[string]int      // width → rendered cells checked
	Bad    map[string][]string // width → cells that broke out of their row
	Shot   string
	Err    string
	Copies copyWholeResult // the preview pane
	Grid   copyWholeResult // the editor's results grid (same copy code)
}

// copyWholeResult holds what Copy Rows, Copy Cell Value and Copy Row as
// JSON pasted for row 0, and the problems found in them.
type copyWholeResult struct {
	Rows, Cell, RowJSON string
	Problems            []string
}

func previewRowsFlow(s *ui.Shell, dir string) previewRowsResult {
	r := previewRowsResult{Cells: map[string]int{}, Bad: map[string][]string{}}

	rn := app.NewRunner(app.RunnerOptions{Backend: &smokeCryptoBackend{}, Post: objc.Main, SpillDir: dir})
	run := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM crypto_transactions LIMIT 1024"})
	<-run.Done()

	pane := s.Inspector.PreviewPane()

	var width float64

	onMain(func() {
		width = appkit.ViewBounds(s.Inspector.View).Size.Width
		s.Inspector.SelectSegment(2)
		pane.ClearProblem()
		pane.Show(run)
	})

	defer func() {
		onMain(func() { setInspectorWidth(s, width) })
		pumpMainLoop()
	}()

	if !waitMain(loadTimeout, func() bool { return pane.Table.Rows() > cryptoRows }) {
		r.Err = "the crypto rows did not reach the preview pane"

		return r
	}

	var inputs string

	onMain(func() {
		g := run.Snapshot().Grid
		for i, c := range g.Columns() {
			if strings.HasPrefix(c.Name, "inputs.") {
				inputs = "c" + strconv.Itoa(i)

				break
			}
		}
	})

	for _, w := range []float64{440, 300} {
		onMain(func() { setInspectorWidth(s, w) })
		pumpMainLoop()
		onMain(func() {
			pane.Table.ScrollToColumn(inputs)
			layoutWindow(s.Window)
		})
		pumpMainLoop()
		onMain(func() {
			key := strconv.Itoa(int(w))
			r.Cells[key], r.Bad[key] = cellsInRows(pane.Table)
		})
	}

	onMain(func() { setInspectorWidth(s, 440) })
	pumpMainLoop()
	onMain(func() {
		r.Shot = "preview-rows.png"
		if err := appkit.WriteWindowPNG(s.Window, dir+"/"+r.Shot); err != nil {
			r.Shot = "✕ " + err.Error()
		}
	})

	r.Copies = copyWhole(pane, run)

	// The editor's results grid copies through the same code. It gets
	// its own run: a pane closes the run it replaces.
	run2 := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM crypto_transactions LIMIT 1024"})
	<-run2.Done()

	onMain(func() {
		s.ShowRun(run2)
		s.SelectTab(ui.TabResults)
	})

	if waitMain(loadTimeout, func() bool { return s.Results.Table.Rows() > cryptoRows }) {
		r.Grid = copyWhole(s.Results, run2)
	} else {
		r.Grid.Problems = []string{"the crypto rows did not reach the results grid"}
	}

	return r
}

// cellsInRows checks every rendered cell in the table's visible rect: its
// height is the row height, its text field lies inside it, and no text
// field reaches into another row's text. It returns the cells checked and
// the ones that broke out.
func cellsInRows(t *appkit.Table) (int, []string) {
	// The rows on screen show their cells after the table's layout.
	objc.Msg(t.View, "layoutSubtreeIfNeeded")

	rowH := objc.Send[float64](t.View, "rowHeight")
	visible := objc.Send[appkit.Rect](t.View, "visibleRect")
	rows := objc.Send[nsRange](t.View, "rowsInRect:", visible)

	type text struct {
		row   int
		frame appkit.Rect
	}

	var (
		n     int
		bad   []string
		texts []text
	)

	for row := int(rows.Location); row < int(rows.Location+rows.Length); row++ {
		for _, id := range t.ColumnIDs() {
			frame, problems, ok := cellInRow(t, row, id, rowH)
			if !ok {
				continue
			}

			n++
			bad = append(bad, problems...)
			texts = append(texts, text{row, frame})
		}
	}

	for i, a := range texts {
		for _, b := range texts[i+1:] {
			if a.row != b.row && overlap(a.frame, b.frame) {
				bad = append(bad, fmt.Sprintf("rows %d and %d: text frames %+v and %+v intersect", a.row, b.row, a.frame, b.frame))
			}
		}
	}

	return n, bad
}

// cellInRow checks one rendered cell (ok is false when it is not
// rendered) and returns its text field's frame in the table.
func cellInRow(t *appkit.Table, row int, id string, rowH float64) (appkit.Rect, []string, bool) {
	c := appkit.TableRenderedCell(t, row, id)
	if !c.Found || c.Hidden {
		return appkit.Rect{}, nil, false
	}

	var bad []string

	if c.Bounds.Size.Height > rowH+0.5 {
		bad = append(bad, fmt.Sprintf("row %d %s: cell height %.1f > row height %.1f", row, id, c.Bounds.Size.Height, rowH))
	}

	f := c.Frame
	if f.Origin.Y < -0.5 || f.Origin.Y+f.Size.Height > c.Bounds.Size.Height+0.5 {
		bad = append(bad, fmt.Sprintf("row %d %s: text %+v outside its cell %+v", row, id, f, c.Bounds))
	}

	cv := objc.Msg(t.View, "viewAtColumn:row:makeIfNecessary:",
		objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(id)), int64(row), false)

	return appkit.ViewFrameIn(objc.Msg(cv, "textField"), t.View), bad, true
}

// overlap reports whether two rects share area (touching edges do not).
func overlap(a, b appkit.Rect) bool {
	const e = 0.5

	return a.Origin.X+e < b.Origin.X+b.Size.Width && b.Origin.X+e < a.Origin.X+a.Size.Width &&
		a.Origin.Y+e < b.Origin.Y+b.Size.Height && b.Origin.Y+e < a.Origin.Y+a.Size.Height
}

// paneCopy presets the pasteboard to the marker, runs fn on the main
// thread, waits for the copy job to end and returns the pasteboard.
func paneCopy(pane *ui.ResultsPane, fn func()) string {
	var pasted string

	onMain(func() {
		appkit.CopyToPasteboard(copyMarker)
		fn()
	})
	waitMain(loadTimeout, func() bool { return !pane.CopyBusy() })
	onMain(func() { pasted = appkit.PasteboardString() })

	return pasted
}

// tsvQuoted is a value as a TSV field holding a tab or a line break.
func tsvQuoted(v string) string { return `"` + strings.ReplaceAll(v, `"`, `""`) + `"` }

// copyWhole runs Copy Rows on row 0's lines, Copy Cell Value on its JSON
// note and Copy Row as JSON, and checks each paste holds the whole
// values: the 1,114-digit script_hex and the 2 KiB note, with no "…" or
// ⏎ from the grid's display form.
func copyWhole(pane *ui.ResultsPane, run *app.Run) copyWholeResult {
	var (
		r  copyWholeResult
		r0 cryptoRow0
	)

	onMain(func() { r0 = readCryptoRow0(run.Snapshot().Grid) })

	lines, noteCol, hex, note, noteTypeJSON := r0.lines, r0.noteCol, r0.hex, r0.note, r0.noteJSON

	if len(hex) != cryptoLongHex || len(note) != cryptoNoteBytes || lines < 4 || !noteTypeJSON {
		r.Problems = append(r.Problems, fmt.Sprintf("fixture: script_hex %d, note %d bytes (JSON %v), row 0 has %d lines",
			len(hex), len(note), noteTypeJSON, lines))

		return r
	}

	r.Rows = paneCopy(pane, func() {
		pane.Table.SelectRows(0, lines-1)
		pane.RunMenuItem("Copy Rows", 0, "")
	})
	r.Cell = paneCopy(pane, func() { pane.RunMenuItem("Copy Cell Value", 0, noteCol) })
	r.RowJSON = paneCopy(pane, func() { pane.RunMenuItem(ui.CopyRowJSONPath, 0, "") })

	onMain(func() { objc.Msg(pane.Table.View, "deselectAll:", objc.Nil) })

	display := func(name, text string) {
		if strings.ContainsAny(text, "…⏎⇥") {
			r.Problems = append(r.Problems, name+" holds the grid's display symbols")
		}
	}

	if !strings.Contains(r.Rows, "\t"+hex+"\t") || !strings.Contains(r.Rows, "\t"+tsvQuoted(note)) {
		r.Problems = append(r.Problems, fmt.Sprintf("Copy Rows lacks the whole script_hex or note (%d bytes)", len(r.Rows)))
	}

	display("Copy Rows", r.Rows)

	if r.Cell != note {
		r.Problems = append(r.Problems, fmt.Sprintf("Copy Cell Value is %d bytes, want the %d-byte note", len(r.Cell), len(note)))
	}

	var obj map[string]any
	if err := json.Unmarshal([]byte(r.RowJSON), &obj); err != nil || !strings.Contains(r.RowJSON, hex) {
		r.Problems = append(r.Problems, fmt.Sprintf("Copy Row as JSON: %v, holds script_hex %v", err, strings.Contains(r.RowJSON, hex)))
	}

	display("Copy Row as JSON", r.RowJSON)

	return r
}

// cryptoRow0 is what copyWhole expects of the fixture's row 0.
type cryptoRow0 struct {
	lines     int    // grid lines the row spans
	noteCol   string // the note column's ID
	hex, note string // the longest script_hex and the JSON note
	noteJSON  bool
}

// readCryptoRow0 reads row 0's longest values from the grid.
func readCryptoRow0(g *results.Grid) cryptoRow0 {
	var r cryptoRow0

	if pos, err := g.Locate(0); err == nil {
		r.lines = pos.Lines
	}

	for i, c := range g.Columns() {
		if c.Name == "note" {
			r.noteCol, r.noteJSON = "c"+strconv.Itoa(i), c.Type == results.TypeJSON
		}
	}

	row, err := g.Row(0)
	if err != nil || len(row) != len(cryptoSchema().Fields) {
		return r
	}

	r.note, _ = row[len(row)-1].(string)

	if inputs, _ := row[5].([]any); len(inputs) == 4 {
		if in, ok := inputs[3].([]any); ok {
			r.hex, _ = in[3].(string)
		}
	}

	return r
}

func previewRowsChecks(rep *Report, r previewRowsResult) {
	if !strings.HasPrefix(r.Shot, "✕") && r.Shot != "" {
		rep.Screenshots = append(rep.Screenshots, r.Shot)
	}

	var bad []string
	for _, w := range []string{"440", "300"} {
		bad = append(bad, r.Bad[w]...)
	}

	rep.check("preview-rows-cells", r.Err == "" && r.Cells["440"] > 0 && r.Cells["300"] > 0 && len(bad) == 0 && !strings.HasPrefix(r.Shot, "✕"),
		"%s cells checked at 440 %d, at 300 %d; %d broke out %q; %s", r.Err, r.Cells["440"], r.Cells["300"], len(bad), first(bad, 3), r.Shot)
	rep.check("preview-copy-whole", r.Err == "" && len(r.Copies.Problems) == 0,
		"%s preview pane: %q (Copy Rows %d bytes, cell %d, row JSON %d)", r.Err, r.Copies.Problems, len(r.Copies.Rows), len(r.Copies.Cell), len(r.Copies.RowJSON))
	rep.check("results-copy-whole", r.Err == "" && len(r.Grid.Problems) == 0,
		"%s results grid: %q (Copy Rows %d bytes, cell %d, row JSON %d)", r.Err, r.Grid.Problems, len(r.Grid.Rows), len(r.Grid.Cell), len(r.Grid.RowJSON))
}

func first(s []string, n int) []string { return s[:min(n, len(s))] }
