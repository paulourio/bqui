//go:build darwin

package smoke

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// restoreStylesTable is the table whose preview the restore test styles.
const restoreStylesTable = "users"

// restoreSaveStyles runs the orders query from the open query file and
// styles its columns: Currency and Center on total, Brazilian in
// America/Sao_Paulo on created_at. It also formats a column of a table preview. The check
// phase runs the query again after the relaunch.
func restoreSaveStyles(s *ui.Shell, rep *Report) {
	waitRun(s, func() { s.RunSQL(colStylesSQL) })

	var ok bool

	onMain(func() {
		p := s.Results
		total, at := p.ColumnIndex("total"), p.ColumnIndex("created_at")
		ok = p.StyleKey() != "" &&
			p.RunHeaderMenuItem(total, "Format", "Currency ($)") &&
			p.RunHeaderMenuItem(total, "Align", "Center") &&
			p.RunHeaderMenuItem(total, "Background", "Gradient Min-Avg-Max") &&
			p.RunHeaderMenuItem(at, "Format", "Brazilian") &&
			p.RunHeaderMenuItem(at, "Format", "Time Zone", "America/Sao_Paulo")
	})

	preview, col := restorePreview(s)

	onMain(func() {
		ok = ok && col >= 0 && preview.RunHeaderMenuItem(col, "Format", "Number")
		s.Inspector.SelectSegment(1)
	})

	rep.check("restore-save-styles", ok, "styled total, created_at and the %s preview", restoreStylesTable)
}

// restorePreview previews analytics.users and returns the preview pane
// and its first column offering Number (-1 if none).
func restorePreview(s *ui.Shell) (*ui.ResultsPane, int) {
	info := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: restoreStylesTable}
	onMain(func() { s.Inspector.Show(info) })
	waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == info.Name && s.Inspector.TableLoaded() })
	onMain(func() { s.Inspector.SelectSegment(2) })

	preview := s.Inspector.PreviewPane()
	waitMain(runTimeout, func() bool {
		run := preview.Current()

		return run != nil && run.Snapshot().State == app.RunDone
	})

	col := -1

	onMain(func() {
		for i := 0; col < 0; i++ {
			titles := preview.HeaderMenuTitles(i)
			if titles == nil {
				break
			}

			for _, t := range titles {
				if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "✓")) == "Number" {
					col = i
				}
			}
		}
	})

	return preview, col
}

// restoreStylesCheck runs the orders query again from the same query file
// and previews the same table: both show the styles set before quitting.
// customer.name was never styled and stays raw (control).
func restoreStylesCheck(s *ui.Shell, rep *Report) {
	waitRun(s, func() { s.RunSQL(colStylesSQL) })

	var (
		key                       string
		total, at, name           int
		totalText, atText, raw    string
		align                     appkit.CellAlign
		nameMenuDefault, atZoned  bool
		totalBg                   bool
		previewText, previewTitle string
	)

	onMain(func() {
		p := s.Results
		key = p.StyleKey()
		total, at, name = p.ColumnIndex("total"), p.ColumnIndex("created_at"), p.ColumnIndex("customer.name")
	})

	loaded := waitMain(loadTimeout, func() bool { return strings.Contains(cell(s.Results, total).Text, "$") })

	onMain(func() {
		p := s.Results
		totalText, align = cell(p, total).Text, cell(p, total).Align
		atText, raw = cell(p, at).Text, cell(p, name).Text

		// customer.name (STRING) has no format to pick: Align says it is
		// unstyled.
		nameMenuDefault = slices.Contains(p.HeaderMenuTitles(name), "  ✓ Automatic")

		// The menu and the text: Brazilian in São Paulo, which has kept
		// -03 all year since 2019, whatever the Mac's own zone.
		menu := p.HeaderMenuTitles(at)
		atZoned = slices.Contains(menu, "  ✓ Brazilian") && slices.Contains(menu, "    ✓ America/Sao_Paulo") &&
			strings.Count(atText, "/") == 2 && strings.HasSuffix(atText, " -03")
		totalBg = slices.Contains(p.HeaderMenuTitles(total), "  ✓ Gradient Min-Avg-Max")
	})

	rep.check("restore-column-styles", loaded && key != "" && align == appkit.AlignCenter &&
		atZoned && totalBg && nameMenuDefault && !strings.Contains(raw, "$"),
		"key %q: total %q (align %d, background %v), created_at %q (Brazilian in São Paulo %v), customer.name %q (unstyled %v)",
		key, totalText, align, totalBg, atText, atZoned, raw, nameMenuDefault)

	preview, col := restorePreview(s)

	ok := waitMain(loadTimeout, func() bool { return slices.Contains(preview.HeaderMenuTitles(col), "  ✓ Number") })

	onMain(func() {
		previewText = cell(preview, col).Text
		previewTitle = preview.StyleKey()
	})

	// Number writes two decimals after the locale's decimal separator.
	twoDecimals := len(previewText) > 3 && strings.ContainsAny(previewText[len(previewText)-3:len(previewText)-2], ".,") &&
		strings.Trim(previewText[len(previewText)-2:], "0123456789") == ""
	rep.check("restore-preview-styles", col >= 0 && ok && twoDecimals, "preview %q column %d shows %q", previewTitle, col, previewText)
}
