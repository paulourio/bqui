//go:build darwin

package smoke

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

const colStylesSQL = "SELECT order_id, created_at, customer, items, total FROM orders LIMIT 20"

// colStylesResult captures the column-title menu's formats and
// alignment on the results and preview grids.
type colStylesResult struct {
	Key                  string
	Raw, Bytes, Currency string
	CopyRows, RowJSON    string
	// Copy Cell Value and Copy Formatted Value of the Currency total, and
	// whether the unformatted customer.name cell offers the formatted one.
	CellRaw, CellFormatted       string
	NameFormatted                bool
	AlignCell                    appkit.CellAlign
	AlignTitle, WantTitle        int64
	NameMenu                     []string
	Saved, AfterReset            string
	PreviewKey, PreviewRaw       string
	PreviewText                  string
	PreviewRan, RanBytes, RanCur bool
	// Italic titles: the formatted total, the raw customer.name, total on
	// the second run and after Reset Column, the preview's formatted
	// column and after its reset.
	ItalicTotal, ItalicName     bool
	ItalicSaved, ItalicReset    bool
	PreviewItalic, PreviewReset bool
	ExplorerKey                 string // Results key after the explorer's Preview
	// Symbol* are the total column and its Currency menu item with
	// [ui.usage] currency_symbol = "R$", and the text after it is unset.
	SymbolText, SymbolBack string
	SymbolMenu             bool
	SymbolErr              string
}

// cell is the first line's cell of column col.
func cell(p *ui.ResultsPane, col int) appkit.CellText {
	return p.Table.VisibleText(0, "c"+strconv.Itoa(col))
}

// colStylesFlow formats and aligns the fake orders' total column, checks
// copies stay raw, runs the query again to see the saved style, changes
// the currency symbol in the user file, then formats a previewed table's
// column. It resets what it styled.
func colStylesFlow(s *ui.Shell, dir string) colStylesResult {
	var r colStylesResult

	waitRun(s, func() { s.SelectTab(ui.TabResults); s.RunSQL(colStylesSQL) })

	total, name := -1, -1

	onMain(func() {
		p := s.Results
		total, name = p.ColumnIndex("total"), p.ColumnIndex("customer.name")
		r.Key = p.StyleKey()
		r.Raw = cell(p, total).Text

		r.RanBytes = p.RunHeaderMenuItem(total, "Format", "Data Size")
		r.Bytes = cell(p, total).Text
		r.RanCur = p.RunHeaderMenuItem(total, "Format", "Currency ($)")
		r.Currency = cell(p, total).Text
		r.ItalicTotal = p.Table.ColumnItalic("c" + strconv.Itoa(total))
		r.ItalicName = p.Table.ColumnItalic("c" + strconv.Itoa(name))
	})

	// Copies run off the main thread: wait for the pasteboard.
	r.CopyRows, _ = pasteAfter(s, func() { s.Results.RunMenuItem("Copy Rows", 0, "") })
	r.CellRaw, _ = pasteAfter(s, func() { s.Results.RunMenuItem("Copy Cell Value", 0, "c"+strconv.Itoa(total)) })
	r.CellFormatted, _ = pasteAfter(s, func() {
		s.Results.RunMenuItem("Copy Formatted Value", 0, "c"+strconv.Itoa(total))
	})

	onMain(func() {
		p := s.Results
		r.RowJSON, _, _ = p.CopyText("Copy Row as JSON", 0, []int{0})

		p.RunHeaderMenuItem(total, "Align", "Center")
		r.AlignCell = cell(p, total).Align
		r.AlignTitle, r.WantTitle = p.Table.ColumnAlign("c"+strconv.Itoa(total)), appkit.TextAlignmentCenter

		r.NameMenu = p.HeaderMenuTitles(name)
		r.NameFormatted = p.HasMenuItem(0, "c"+strconv.Itoa(name), "Copy Formatted Value")
	})

	// The same query again: its styles come back from the saved record.
	waitRun(s, func() { s.RunSQL(colStylesSQL) })
	waitMain(loadTimeout, func() bool { return cell(s.Results, total).Text == r.Currency })
	onMain(func() {
		r.Saved = cell(s.Results, total).Text
		r.ItalicSaved = s.Results.Table.ColumnItalic("c" + strconv.Itoa(total))
	})
	r.symbolFlow(s, dir, total)
	onMain(func() {
		s.Results.RunHeaderMenuItem(total, "Reset Column")
		r.AfterReset = cell(s.Results, total).Text
		r.ItalicReset = s.Results.Table.ColumnItalic("c" + strconv.Itoa(total))
	})

	r.previewFlow(s)

	// The explorer's Preview shows a table in Results: its styles are the
	// table's, as in the inspector's Preview.
	info := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}
	waitRun(s, func() { s.Preview(info) })
	onMain(func() { r.ExplorerKey = s.Results.StyleKey() })

	return r
}

// symbolFlow sets [ui.usage] currency_symbol = "R$" in the user file and
// has the app reread it, as coming to the front does: the Currency column
// and its menu item follow. It then puts the user file back.
func (r *colStylesResult) symbolFlow(s *ui.Shell, dir string, total int) {
	user := filepath.Join(dir, "state", bqconfig.FileName)
	saved, readErr := os.ReadFile(user)

	if err := os.WriteFile(user, []byte("[ui.usage]\ncurrency_symbol = \"R$\"\n"), filePerm); err != nil {
		r.SymbolErr = err.Error()

		return
	}

	onMain(s.ApplyUserSettings)
	onMain(func() {
		r.SymbolText = cell(s.Results, total).Text
		r.SymbolMenu = slices.Contains(s.Results.HeaderMenuTitles(total), "  ✓ Currency (R$)")
	})

	if readErr == nil {
		_ = os.WriteFile(user, saved, filePerm) //nolint:gosec // the smoke run's own settings file
	} else {
		_ = os.Remove(user)
	}

	onMain(s.ApplyUserSettings)
	onMain(func() { r.SymbolBack = cell(s.Results, total).Text })
}

// previewFlow formats the first numeric column of a previewed table.
func (r *colStylesResult) previewFlow(s *ui.Shell) {
	info := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}
	onMain(func() { s.Inspector.Show(info) })
	waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == info.Name && s.Inspector.TableLoaded() })
	onMain(func() { s.Inspector.SelectSegment(2) })

	preview := s.Inspector.PreviewPane()
	waitMain(runTimeout, func() bool {
		run := preview.Current()

		return run != nil && run.Snapshot().State == app.RunDone
	})

	onMain(func() {
		r.PreviewKey = preview.StyleKey()

		for i := 0; ; i++ {
			titles := preview.HeaderMenuTitles(i)
			if titles == nil {
				return
			}

			if !slices.Contains(titles, "  Number") {
				continue
			}

			r.PreviewRaw = cell(preview, i).Text
			r.PreviewRan = preview.RunHeaderMenuItem(i, "Format", "Number")
			r.PreviewText = cell(preview, i).Text
			r.PreviewItalic = preview.Table.ColumnItalic("c" + strconv.Itoa(i))
			preview.RunHeaderMenuItem(i, "Reset Column")
			r.PreviewReset = preview.Table.ColumnItalic("c" + strconv.Itoa(i))

			return
		}
	})
}

func colStylesChecks(rep *Report, r colStylesResult) {
	rep.check("results-format", r.Key != "" && r.RanBytes && r.RanCur && r.Bytes != r.Raw &&
		strings.HasSuffix(r.Bytes, "B") && strings.HasPrefix(strings.TrimPrefix(r.Currency, "-"), "$"),
		"key %q, raw %q, Data Size %q, Currency %q", r.Key, r.Raw, r.Bytes, r.Currency)
	rep.check("results-format-raw-copy", strings.Contains(r.CopyRows, "\t"+r.Raw) && strings.Contains(r.RowJSON, r.Raw) &&
		!strings.Contains(r.CopyRows, "$"),
		"Copy Rows %.80q, Copy Row as JSON %.80q keep the raw %q", r.CopyRows, r.RowJSON, r.Raw)
	rep.check("results-copy-formatted", r.CellRaw == r.Raw && r.CellFormatted == r.Currency && !r.NameFormatted,
		"Copy Cell Value %q (want %q), Copy Formatted Value %q (want %q); offered on customer.name %v",
		r.CellRaw, r.Raw, r.CellFormatted, r.Currency, r.NameFormatted)
	rep.check("results-align", r.AlignCell == appkit.AlignCenter && r.AlignTitle == r.WantTitle,
		"cell align %d, title alignment %d (want %d)", r.AlignCell, r.AlignTitle, r.WantTitle)
	rep.check("results-format-disabled", len(r.NameMenu) > 3 && slices.Contains(r.NameMenu, "  [Data Size]") &&
		slices.Contains(r.NameMenu, "  ✓ Default"),
		"customer.name menu %q", r.NameMenu)
	rep.check("results-style-saved", r.Saved == r.Currency && r.AfterReset == r.Raw,
		"run again shows %q (want %q); after Reset Column %q", r.Saved, r.Currency, r.AfterReset)
	rep.check("results-format-currency-symbol", r.SymbolErr == "" && r.SymbolMenu &&
		strings.Contains(r.SymbolText, "R$") && r.SymbolText != r.Saved && r.SymbolBack == r.Saved,
		"currency_symbol R$: total %q (menu item checked %v), unset: %q (want %q) %s",
		r.SymbolText, r.SymbolMenu, r.SymbolBack, r.Saved, r.SymbolErr)
	rep.check("explorer-preview-style-key", r.ExplorerKey == "table:"+app.FakeProject+".analytics.users",
		"Results key after the explorer's Preview %q", r.ExplorerKey)
	rep.check("preview-format", strings.HasPrefix(r.PreviewKey, "table:") && r.PreviewRan && r.PreviewText != "" && r.PreviewText != r.PreviewRaw,
		"key %q, raw %q, Number %q", r.PreviewKey, r.PreviewRaw, r.PreviewText)
	rep.check("results-format-italic-title", r.ItalicTotal && !r.ItalicName && r.ItalicSaved && !r.ItalicReset,
		"total italic %v (customer.name %v), on the second run %v, after Reset Column %v",
		r.ItalicTotal, r.ItalicName, r.ItalicSaved, r.ItalicReset)
	rep.check("preview-format-italic-title", r.PreviewItalic && !r.PreviewReset,
		"preview title italic %v, after Reset Column %v", r.PreviewItalic, r.PreviewReset)
}
