//go:build darwin

package ui

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// styledRun is a finished run of n rows: id INT64, size INT64, name
// STRING, at TIMESTAMP, ok BOOL and ratio FLOAT64, plus extra INT64
// columns up to cols columns.
func styledRun(t *testing.T, n, cols int) *app.Run {
	t.Helper()

	fields := []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER"},
		{Name: "size", Type: "INTEGER"},
		{Name: "name", Type: "STRING"},
		{Name: "at", Type: "TIMESTAMP"},
		{Name: "ok", Type: "BOOLEAN"},
		{Name: "ratio", Type: "FLOAT"},
	}
	for i := len(fields); i < cols; i++ {
		fields = append(fields, &bigquery.TableFieldSchema{Name: "n" + strconv.Itoa(i), Type: "INTEGER"})
	}

	var rows []*bigquery.TableRow

	for i := range n {
		cells := []*bigquery.TableCell{
			{V: strconv.Itoa(i)},
			{V: strconv.Itoa(1572864 * (i + 1))},
			{V: "name-" + strconv.Itoa(i)},
			{V: "1704153845.5"},
			{V: strconv.FormatBool(i%2 == 0)},
			{V: "0.123456"},
		}
		for j := len(cells); j < cols; j++ {
			cells = append(cells, &bigquery.TableCell{V: strconv.Itoa(i * 7919 * j)})
		}

		rows = append(rows, &bigquery.TableRow{F: cells})
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: &bigquery.TableSchema{Fields: fields}, rows: rows},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT * FROM t"})
	<-run.Done()

	t.Cleanup(run.Close)

	return run
}

// styledPane shows run in a results pane in a window.
func styledPane(run *app.Run, keeper *app.ColumnStyles) (*ResultsPane, objc.ID) {
	p := newResultsPane(objc.Main)
	p.style.keeper = keeper
	fm, _ := colstyle.NewFormatter(numfmt.EnUS, datefmt.Style{}, time.Local, colstyle.DefaultCurrencySymbol)
	p.SetFormatting(fm)

	win := appkit.NewWindow("ui-colstyles", appkit.MakeRect(0, 0, 1200, 900))
	appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)
	p.Show(run)
	objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

	return p, win
}

const (
	colID = iota
	colSize
	colName
	colAt
	colOK
	colRatio
)

func colKey(i int) string { return colPrefix + strconv.Itoa(i) }

// menuFormats lists every item of a column's Format menu itself,
// disabled ones in brackets and submenus by their titles but not their
// items; nil when Format is disabled.
func menuFormats(p *ResultsPane, i int) []string {
	var out []string

	inFormat := false

	for _, line := range p.HeaderMenuTitles(i) {
		switch {
		case line == "Format":
			inFormat = true
		case !strings.HasPrefix(line, "  "):
			inFormat = false
		case inFormat && line != "  —" && !strings.HasPrefix(line, "    "):
			out = append(out, strings.TrimPrefix(strings.TrimPrefix(line, "  "), "✓ "))
		}
	}

	return out
}

func TestResultsColumnStyles(t *testing.T) {
	run := styledRun(t, 20, 6)

	onMain(t, func() {
		p, win := styledPane(run, app.NewColumnStyles(nil, nil, nil))
		defer objc.Msg(win, "close")

		// The menu lists only what suits each column's type; a STRING
		// column's Format is disabled.
		numeric := []string{"Default", "Data Size", "Currency ($)", "Short Currency ($)", "Quantity", "Percentage", "Compact (SI)", "Number", "Duration (from ms)"}
		dates := []string{
			"Default", "Date", "Seconds", "Month", "Month (Name)", "ISO 8601", "Mac Style", "Mac Style (Date)",
			"Brazilian", "Brazilian (Date)", "Brazilian (Extended)", "Brazilian (Extended, Date)", "Brazilian Month",
			"Relative", "Time Zone",
		}
		for i, want := range map[int][]string{
			colName:  nil,
			colAt:    dates,
			colOK:    {"Default", "Yes/No"},
			colSize:  append(slices.Clone(numeric[:8]), "Yes/No", "Duration (from ms)"),
			colRatio: append(slices.Clone(numeric[:8]), "Ratio", "Duration (from ms)"),
		} {
			if got := menuFormats(p, i); !slices.Equal(got, want) {
				t.Errorf("column %d formats %v, want %v", i, got, want)
			}
		}

		// Precision is a top-level menu after Format: enabled on numeric
		// columns, disabled on non-numeric columns.
		for _, i := range []int{colName, colAt, colOK} {
			if menu := p.HeaderMenuTitles(i); !slices.Contains(menu, "[Precision]") || p.RunHeaderMenuItem(i, "Precision", "2") {
				t.Errorf("column %d Precision is not disabled: %q", i, menu)
			}
		}

		if menu := p.HeaderMenuTitles(colRatio); slices.Index(menu, "Precision") <= slices.Index(menu, "Format") ||
			!slices.Contains(menu, "  ✓ Auto") || !slices.Contains(menu, "  0") || !slices.Contains(menu, "  6") {
			t.Errorf("numeric column Precision menu unexpected: %q", menu)
		}

		if menu := p.HeaderMenuTitles(colName); !slices.Contains(menu, "[Format]") || p.RunHeaderMenuItem(colName, "Format", "Default") {
			t.Errorf("STRING column's Format is not disabled: %q", menu)
		}

		if p.HeaderMenuTitles(-1) != nil || len(p.headerMenu(gutterID)) != 0 {
			t.Error("the gutter has a title menu")
		}

		fm, _ := colstyle.NewFormatter(numfmt.EnUS, datefmt.Style{}, time.Local, "R$")
		p.SetFormatting(fm)
		before := p.Table.FitWidth(colKey(colSize))

		if p.Table.ColumnItalic(colKey(colSize)) {
			t.Error("an unformatted title is italic")
		}

		if !p.RunHeaderMenuItem(colSize, "Format", "Short Currency (R$)") {
			t.Fatal("Short Currency not offered")
		}

		wantShort, _ := fm.Text(colstyle.Format{Kind: colstyle.FormatShortCurrency}, results.TypeInt64, int64(1572864))
		if got := p.Table.VisibleText(0, colKey(colSize)).Text; got != wantShort || wantShort != "R$1.6M" {
			t.Errorf("short currency cell %q, want %q", got, wantShort)
		}

		if menu := p.HeaderMenuTitles(colSize); !slices.Contains(menu, "  ✓ Short Currency (R$)") || slices.Contains(menu, "[Precision]") {
			t.Errorf("menu after Short Currency (Precision should be enabled): %v", menu)
		}

		// Short Currency + Precision ▸ 2 shows two decimals, as on master.
		if !p.RunHeaderMenuItem(colSize, "Precision", "2") {
			t.Fatal("Short Currency's Precision ▸ 2 not offered")
		}

		if got := p.Table.VisibleText(0, colKey(colSize)).Text; got != "R$1.57M" {
			t.Errorf("short currency precision 2 cell %q, want R$1.57M", got)
		}

		// Yes/No cannot use a precision, so picking it clears the 2: none
		// stays hidden for the next format.
		if !p.RunHeaderMenuItem(colSize, "Format", "Yes/No") || !p.RunHeaderMenuItem(colSize, "Format", "Short Currency (R$)") {
			t.Fatal("Yes/No or Short Currency not offered")
		}

		if got := p.Table.VisibleText(0, colKey(colSize)).Text; got != wantShort {
			t.Errorf("short currency after Yes/No %q, want %q (precision cleared)", got, wantShort)
		}

		if !p.RunHeaderMenuItem(colSize, "Format", "Currency (R$)") {
			t.Fatal("Currency not offered")
		}

		want, _ := fm.Text(colstyle.Format{Kind: colstyle.FormatCurrency}, results.TypeInt64, int64(1572864))
		if got := p.Table.VisibleText(0, colKey(colSize)).Text; got != want || want != "R$1,572,864.00" {
			t.Errorf("formatted cell %q, want %q", got, want)
		}

		if after := p.Table.FitWidth(colKey(colSize)); after <= before {
			t.Errorf("fit width %v did not grow from %v", after, before)
		}

		// A formatted column's title is italic; the others stay upright.
		if !p.Table.ColumnItalic(colKey(colSize)) || p.Table.ColumnItalic(colKey(colName)) {
			t.Errorf("italic titles: formatted %v, unformatted %v",
				p.Table.ColumnItalic(colKey(colSize)), p.Table.ColumnItalic(colKey(colName)))
		}

		menu := p.HeaderMenuTitles(colSize)
		if f := slices.Index(menu, "Format"); f < 0 || f+1 >= len(menu) || menu[f+1] != "  Default" || !slices.Contains(menu, "  ✓ Currency (R$)") {
			t.Errorf("menu after the change: %v", p.HeaderMenuTitles(colSize))
		}

		// Raw everywhere else: copies keep the value.
		copied := app.BuildCopy(context.Background(), app.CopyRequest{Kind: app.CopyTSV, Grid: p.grid, Lines: intLines([]int{0})})
		if got := copied.Text; !strings.Contains(got, "\t1572864\t") {
			t.Errorf("Copy Rows has %q", got)
		}

		wantAt := checkDateFormats(t, p, fm)

		// Align Center: cells and title.
		p.RunHeaderMenuItem(colSize, "Align", "Center")

		if c := p.Table.VisibleText(0, colKey(colSize)); c.Align != appkit.AlignCenter {
			t.Errorf("cell align %d", c.Align)
		}

		if got := p.Table.ColumnAlign(colKey(colSize)); got != appkit.TextAlignmentCenter {
			t.Errorf("title align %d", got)
		}

		// Formatting another column re-sets its title font; its alignment
		// stays (the attributed title must not reset it).
		p.RunHeaderMenuItem(colRatio, "Align", "Right")
		p.RunHeaderMenuItem(colRatio, "Format", "Ratio")
		p.RunHeaderMenuItem(colRatio, "Precision", "3")

		if got := p.Table.ColumnAlign(colKey(colRatio)); got != appkit.TextAlignmentRight || !p.Table.ColumnItalic(colKey(colRatio)) {
			t.Errorf("ratio title: align %d, italic %v", got, p.Table.ColumnItalic(colKey(colRatio)))
		}

		p.RunHeaderMenuItem(colRatio, "Reset Column")

		// Reset Column: raw text, automatic alignment; the other style stays.
		if !p.RunHeaderMenuItem(colSize, "Reset Column") {
			t.Fatal("Reset Column disabled on a styled column")
		}

		if c := p.Table.VisibleText(0, colKey(colSize)); c.Text != "1572864" || c.Align != appkit.AlignAuto || !c.Right {
			t.Errorf("after reset: %+v", c)
		}

		if p.Table.ColumnItalic(colKey(colSize)) {
			t.Error("title still italic after Reset Column")
		}

		if p.RunHeaderMenuItem(colSize, "Reset Column") {
			t.Error("Reset Column enabled on an unstyled column")
		}

		if got := p.Table.VisibleText(0, colKey(colAt)).Text; got != wantAt {
			t.Errorf("reset of one column changed another: %q", got)
		}
	})
}

// TestResultsColumnStylesSaved keeps styles under a key: a second pane
// (the same query run again) shows them once they load.
func TestResultsColumnStylesSaved(t *testing.T) {
	run, again := styledRun(t, 5, 6), styledRun(t, 5, 6)
	keeper := app.NewColumnStyles(nil, nil, nil)

	var (
		p, p2   *ResultsPane
		win, w2 objc.ID
	)

	defer onMain(t, func() { objc.Msg(win, "close"); objc.Msg(w2, "close") })

	onMain(t, func() {
		p, win = styledPane(run, keeper)
		p.SetStyleKey("file-1")
	})

	// Changes wait for the key's saved styles (none here) to load.
	if !pumpUntil(t, func() bool { return p.style.loaded }) {
		t.Fatal("styles never loaded")
	}

	onMain(t, func() {
		p.RunHeaderMenuItem(colOK, "Format", "Yes/No")

		if got := p.Table.VisibleText(0, colKey(colOK)).Text; got != "Yes" {
			t.Errorf("Yes/No cell %q", got)
		}

		p2, w2 = styledPane(again, keeper)
		p2.SetStyleKey("file-1") // loads off the main thread
	})

	// The load posts back to the main thread; wait for it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var got string

		onMain(t, func() { got = p2.Table.VisibleText(1, colKey(colOK)).Text })

		if got == "No" {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("saved style not shown: %q", got)
		}

		time.Sleep(20 * time.Millisecond)
	}

	onMain(t, func() {
		// The saved format marks the title as on the first run.
		if !p2.Table.ColumnItalic(colKey(colOK)) {
			t.Error("title of a column with a saved format is upright")
		}

		// Another key shows none (control).
		p2.SetStyleKey("file-2")

		if got := p2.Table.VisibleText(1, colKey(colOK)).Text; got != "false" {
			t.Errorf("unstyled key shows %q", got)
		}

		if p2.Table.ColumnItalic(colKey(colOK)) {
			t.Error("title stays italic under an unstyled key")
		}
	})
}

// TestResultsFormattedDrawCost draws a 48-line viewport of 12 columns with
// every column formatted and without formats; formatting may cost at most
// half again the raw drawing.
func TestResultsFormattedDrawCost(t *testing.T) {
	run := styledRun(t, 48, 12)

	onMain(t, func() {
		p, win := styledPane(run, app.NewColumnStyles(nil, nil, nil))
		defer objc.Msg(win, "close")

		draw := func() time.Duration {
			best := time.Duration(1 << 62)

			for range 7 {
				start := time.Now()

				objc.Msg(p.Table.View, "reloadData")
				objc.Msg(p.Table.View, "display")

				best = min(best, time.Since(start))
			}

			return best
		}

		raw := draw()

		for i := range p.cols {
			for _, k := range colstyle.Kinds() {
				if colstyle.Enabled(k, p.cols[i].Type) && k != colstyle.FormatYesNo {
					p.RunHeaderMenuItem(i, "Format", p.style.formatter.Title(k))

					break
				}
			}
		}

		formatted := draw()
		ratio := float64(formatted) / float64(raw)
		t.Logf("viewport draw: raw %v, formatted %v, ratio %.2f (absolute times pending real hardware)", raw, formatted, ratio)

		if ratio > 1.5 {
			t.Errorf("formatted drawing costs %.2f× the raw drawing", ratio)
		}
	})
}

// checkDateFormats picks a zone, then a Date & Time format, on the
// TIMESTAMP column: each keeps the other, the cells follow, and the title
// is italic with a tooltip naming both.
func checkDateFormats(t *testing.T, p *ResultsPane, fm colstyle.Formatter) string {
	t.Helper()

	at := time.Unix(1704153845, 500_000_000)

	if !p.RunHeaderMenuItem(colAt, "Format", "Time Zone", "Local (Mac)") {
		t.Fatal("Time Zone › Local (Mac) not offered")
	}

	want, _ := fm.Text(colstyle.Format{Zone: colstyle.ZoneLocal}, results.TypeTimestamp, at)
	if got := p.Table.VisibleText(0, colKey(colAt)).Text; got != want || want == "" {
		t.Errorf("local time %q, want %q", got, want)
	}

	if !p.RunHeaderMenuItem(colAt, "Format", "Brazilian") {
		t.Fatal("Format › Brazilian not offered")
	}

	want, _ = fm.Text(colstyle.Format{Kind: colstyle.FormatBrazilian, Zone: colstyle.ZoneLocal}, results.TypeTimestamp, at)
	if got := p.Table.VisibleText(0, colKey(colAt)).Text; got != want || !strings.Contains(want, "/2024 ") {
		t.Errorf("Brazilian %q, want %q", got, want)
	}

	if !p.Table.ColumnItalic(colKey(colAt)) {
		t.Error("the formatted TIMESTAMP title is upright")
	}

	if got := p.Table.ColumnToolTip(colKey(colAt)); !strings.HasSuffix(got, "TIMESTAMP · Brazilian, in Local (Mac)") {
		t.Errorf("title tooltip %q", got)
	}

	menu := strings.Join(p.HeaderMenuTitles(colAt), "\n")
	for _, line := range []string{"  ✓ Brazilian", "    ✓ Local (Mac)", "  Relative"} {
		if !strings.Contains(menu, line) {
			t.Errorf("menu lacks %q:\n%s", line, menu)
		}
	}

	// Time Zone › UTC keeps Brazilian; the time then ends with "UTC".
	p.RunHeaderMenuItem(colAt, "Format", "Time Zone", "UTC")

	if got := p.Table.VisibleText(0, colKey(colAt)).Text; !strings.HasSuffix(got, " UTC") {
		t.Errorf("Brazilian in UTC %q", got)
	}

	// Default in UTC is the raw text: upright title, plain tooltip.
	p.RunHeaderMenuItem(colAt, "Format", "Default")

	if p.Table.ColumnItalic(colKey(colAt)) || strings.Contains(p.Table.ColumnToolTip(colKey(colAt)), "Default") {
		t.Errorf("raw TIMESTAMP: italic %v, tooltip %q", p.Table.ColumnItalic(colKey(colAt)), p.Table.ColumnToolTip(colKey(colAt)))
	}

	// Leave the raw text in the Mac's zone, for the caller to check later.
	p.RunHeaderMenuItem(colAt, "Format", "Time Zone", "Local (Mac)")
	want, _ = fm.Text(colstyle.Format{Zone: colstyle.ZoneLocal}, results.TypeTimestamp, at)

	return want
}

func TestResultsDecimalAlign(t *testing.T) {
	fields := []*bigquery.TableFieldSchema{
		{Name: "amount", Type: "FLOAT"},
		{Name: "rate", Type: "FLOAT"},
		{Name: "label", Type: "STRING"},
	}
	rawAmounts := []any{"12345.6", "123.45", "42", "0.1234565", "0.1500001", "1.5e-7", nil, "NaN"}
	rawRates := []any{"0.125", "0.1234", "0.5", "0.125", "0.125", "0.125", nil, "0.125"}

	rows := make([]*bigquery.TableRow, len(rawAmounts))
	for i := range rawAmounts {
		rows[i] = &bigquery.TableRow{F: []*bigquery.TableCell{
			{V: rawAmounts[i]},
			{V: rawRates[i]},
			{V: "row-" + strconv.Itoa(i)},
		}}
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: &bigquery.TableSchema{Fields: fields}, rows: rows},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT amount, rate, label FROM t"})
	<-run.Done()
	t.Cleanup(run.Close)

	onMain(t, func() {
		p, win := styledPane(run, app.NewColumnStyles(nil, nil, nil))
		defer objc.Msg(win, "close")

		// STRING column disables Align ▸ Decimal; FLOAT64 enables it.
		if menu := p.HeaderMenuTitles(2); !slices.Contains(menu, "  [Decimal]") || p.RunHeaderMenuItem(2, "Align", "Decimal") {
			t.Errorf("STRING column Align ▸ Decimal not disabled: %v", menu)
		}

		if !p.RunHeaderMenuItem(0, "Align", "Decimal") {
			t.Fatal("FLOAT64 column Align ▸ Decimal not offered")
		}

		digitW, dotW, ok := p.Table.DecimalMetrics(".")
		if !ok || digitW <= 0 || dotW <= 0 {
			t.Fatalf("DecimalMetrics(\".\") = (%v, %v, %v)", digitW, dotW, ok)
		}

		// Check display rounding (0.1234565 → 0.123457, 0.1500001 → 0.15) and trailing pads.
		wantRows := []struct {
			text string
			pad  float64
		}{
			{"12345.6", 5 * digitW},
			{"123.45", 4 * digitW},
			{"42", 6*digitW + dotW},
			{"0.123457", 0},
			{"0.15", 4 * digitW},
			{"1.5e-07", 0},
			{"null", 0},
			{"NaN", 0},
		}

		for row, w := range wantRows {
			c := p.Table.VisibleText(row, colKey(0))
			if c.Text != w.text {
				t.Errorf("row %d text = %q, want %q", row, c.Text, w.text)
			}

			if math.Abs(c.TrailingPad-w.pad) > 1e-6 {
				t.Errorf("row %d (%q) TrailingPad = %.4f, want %.4f", row, c.Text, c.TrailingPad, w.pad)
			}
		}

		// Copy keeps exact raw values (never rounded, never padded).
		copied := app.BuildCopy(context.Background(), app.CopyRequest{Kind: app.CopyTSV, Grid: p.grid, Lines: intLines([]int{3, 4})})
		if !strings.Contains(copied.Text, "0.1234565\t") || !strings.Contains(copied.Text, "0.1500001\t") {
			t.Errorf("Copy Rows did not preserve raw float values: %q", copied.Text)
		}

		// Compose Format ▸ Percentage with Align ▸ Decimal: 12.5%, 12.34%, 50%.
		if !p.RunHeaderMenuItem(1, "Format", "Percentage") || !p.RunHeaderMenuItem(1, "Align", "Decimal") {
			t.Fatal("Percentage + Align ▸ Decimal not offered")
		}

		wantPct := []struct {
			text string
			pad  float64
		}{
			{"12.5%", 1 * digitW},
			{"12.34%", 0},
			{"50%", 2*digitW + dotW},
		}
		for row, w := range wantPct {
			c := p.Table.VisibleText(row, colKey(1))
			if c.Text != w.text || math.Abs(c.TrailingPad-w.pad) > 1e-6 {
				t.Errorf("pct row %d: got (%q, %.4f), want (%q, %.4f)", row, c.Text, c.TrailingPad, w.text, w.pad)
			}
		}

		// Composing Data Size with Align ▸ Decimal degrades to right alignment (pad 0).
		if !p.RunHeaderMenuItem(1, "Format", "Data Size") {
			t.Fatal("Data Size not offered")
		}

		if c := p.Table.VisibleText(0, colKey(1)); c.TrailingPad != 0 || c.Align != appkit.AlignRight {
			t.Errorf("Data Size + Align ▸ Decimal: got (%v, pad %v), want (Right, 0)", c.Align, c.TrailingPad)
		}

		// Data Size + Precision ▸ 2 shows exactly two decimals: 0.125 → 0.13 B.
		if !p.RunHeaderMenuItem(1, "Precision", "2") {
			t.Fatal("Data Size's Precision ▸ 2 not offered")
		}

		if c := p.Table.VisibleText(0, colKey(1)); c.Text != "0.13 B" {
			t.Errorf("Data Size precision 2 row 0 = %q, want \"0.13 B\"", c.Text)
		}

		// Top-level Precision ▸ 0..6 works complementarily with Format and Align ▸ Decimal.
		// Default + Precision ▸ 0: 123.45 → 123, 0.1500001 → 0, tooltip notes "0 decimals".
		if !p.RunHeaderMenuItem(0, "Precision", "0") {
			t.Fatal("Precision ▸ 0 not offered")
		}

		if got := p.Table.ColumnToolTip(colKey(0)); !strings.HasSuffix(got, "FLOAT64 · Default, 0 decimals") {
			t.Errorf("precision 0 tooltip = %q", got)
		}

		if c := p.Table.VisibleText(1, colKey(0)); c.Text != "123" || c.TrailingPad != 0 {
			t.Errorf("precision 0 row 1: got (%q, %.4f), want (\"123\", 0)", c.Text, c.TrailingPad)
		}

		// Default + Precision ▸ 1 + Align ▸ Decimal: 0.15 → 0.2, 123.45 → 123.5, 42 padded by 1 digit + dot.
		if !p.RunHeaderMenuItem(0, "Precision", "1") {
			t.Fatal("Precision ▸ 1 not offered")
		}

		if got := p.Table.ColumnToolTip(colKey(0)); !strings.HasSuffix(got, "FLOAT64 · Default, 1 decimal") {
			t.Errorf("precision tooltip = %q", got)
		}

		wantP1 := []struct {
			row  int
			text string
			pad  float64
		}{
			{0, "12345.6", 0},
			{1, "123.5", 0},
			{2, "42", 1*digitW + dotW},
			{3, "0.1", 0},
			{4, "0.2", 0}, // 0.1500001 rounds half-away-from-zero at 1 decimal to 0.2
		}
		for _, w := range wantP1 {
			c := p.Table.VisibleText(w.row, colKey(0))
			if c.Text != w.text || math.Abs(c.TrailingPad-w.pad) > 1e-6 {
				t.Errorf("precision 1 row %d: got (%q, %.4f), want (%q, %.4f)", w.row, c.Text, c.TrailingPad, w.text, w.pad)
			}
		}

		// Precision ▸ 3 + Align ▸ Decimal: 0.1234565 → 0.123, 123.45 padded by 1 digit, 42 by 3 digits + dot.
		if !p.RunHeaderMenuItem(0, "Precision", "3") {
			t.Fatal("Precision ▸ 3 not offered")
		}

		if c := p.Table.VisibleText(3, colKey(0)); c.Text != "0.123" || c.TrailingPad != 0 {
			t.Errorf("precision 3 row 3: got (%q, %.4f), want (\"0.123\", 0)", c.Text, c.TrailingPad)
		}

		if c := p.Table.VisibleText(1, colKey(0)); c.Text != "123.45" || math.Abs(c.TrailingPad-1*digitW) > 1e-6 {
			t.Errorf("precision 3 row 1: got (%q, %.4f), want (\"123.45\", %.4f)", c.Text, c.TrailingPad, 1*digitW)
		}

		// Percentage + Precision ▸ 3 + Align ▸ Decimal: 12.5% (1 digit pad), 12.34% (0 pad), 50% (2 digits + dot).
		// Here max frac in rawRates is 2 (12.34%), so maxFrac stays tight at 2 while Precision ▸ 3 allows up to 3.
		if !p.RunHeaderMenuItem(1, "Format", "Percentage") || !p.RunHeaderMenuItem(1, "Precision", "3") {
			t.Fatal("Percentage + Precision ▸ 3 not offered")
		}

		if c := p.Table.VisibleText(0, colKey(1)); c.Text != "12.5%" || math.Abs(c.TrailingPad-1*digitW) > 1e-6 {
			t.Errorf("pct precision 3 row 0: got (%q, %.4f), want (\"12.5%%\", %.4f)", c.Text, c.TrailingPad, 1*digitW)
		}

		// Switching to a unit format keeps the precision, and the tooltip says so.
		if !p.RunHeaderMenuItem(1, "Format", "Compact (SI)") {
			t.Fatal("Compact (SI) not offered")
		}

		if got := p.Table.ColumnToolTip(colKey(1)); !strings.HasSuffix(got, "Compact (SI), 3 decimals") {
			t.Errorf("Compact (SI) tooltip should note 3 decimals: %q", got)
		}

		// Precision ▸ Auto restores the default cap (6 for Default + Align ▸ Decimal).
		if !p.RunHeaderMenuItem(0, "Precision", "Auto") {
			t.Fatal("Precision ▸ Auto not offered")
		}

		if c := p.Table.VisibleText(3, colKey(0)); c.Text != "0.123457" || c.TrailingPad != 0 {
			t.Errorf("precision automatic row 3: got (%q, %.4f), want (\"0.123457\", 0)", c.Text, c.TrailingPad)
		}
	})
}
