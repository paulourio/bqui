//go:build darwin

package smoke

import (
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/ui"
)

const deriveSmokeSQL = "SELECT order_id, total FROM orders_storage ORDER BY order_id"

type deriveResult struct {
	Err string

	FormattedTotal     string
	PopOpened          bool
	WinFocus, OrdFocus bool
	InvalidBorder      float64
	InvalidErr         string

	MeanAdded     bool
	MeanLastCol   bool
	MeanCell      string
	MeanMenu      []string
	MeanSQL       string
	MeanSQLEdited bool

	ECDFNoPopup     bool
	ECDFAdded       bool
	ECDFLastCol     bool
	ECDFCell        string
	ECDFMenu        []string
	ECDFShadesReady bool
	ECDFLowStep     int
	ECDFHighStep    int
	ECDFShadedCount int
}

func findCurrencyMenuItem(titles []string) string {
	inFormat := false
	for _, line := range titles {
		switch {
		case line == "Format":
			inFormat = true
		case !strings.HasPrefix(line, "  "):
			inFormat = false
		case inFormat && !strings.HasPrefix(line, "    "):
			item := strings.TrimPrefix(strings.TrimPrefix(line, "  "), "✓ ")
			if strings.HasPrefix(item, "Currency") {
				return item
			}
		}
	}

	return "Currency ($)"
}

func deriveFlow(s *ui.Shell) deriveResult {
	var r deriveResult

	if Fake == nil {
		r.Err = "not on the fake backend: no result tables for derived columns"

		return r
	}

	defer func() {
		onMain(func() {
			s.Results.CloseDerivePopover()
			s.Results.SetDeriveConfirm(nil)
			s.Results.ClearStyles()
		})
		Fake.SetStorageResults(false)
	}()

	Fake.SetStorageResults(true)
	onMain(func() {
		s.SelectTab(ui.TabResults)
		s.Results.SetDeriveConfirm(func(int64) bool { return true })
	})

	if err := runEditorAtCursor(s, deriveSmokeSQL, 0, 0, nil); err != nil {
		r.Err = "initial query: " + err.Error()

		return r
	}

	var curItem string

	onMain(func() {
		p := s.Results
		total := p.ColumnIndex("total")
		curItem = findCurrencyMenuItem(p.HeaderMenuTitles(total))
		p.RunHeaderMenuItem(total, "Format", curItem)
		r.FormattedTotal = cell(p, total).Text
		p.RunHeaderMenuItem(total, ui.AddColumnMenuTitle, "Rolling Mean…")
	})

	r.PopOpened = waitMain(loadTimeout, s.Results.DerivePopoverOpen)
	if !r.PopOpened {
		r.Err = "Rolling Mean popover did not open"

		return r
	}

	onMain(func() {
		p := s.Results
		r.WinFocus, r.OrdFocus = p.DerivePopoverFocus()
		p.SetDeriveInputs("abc", "order_id")
		r.InvalidBorder = p.DeriveWindowBorderWidth()
		r.InvalidErr = p.DeriveWindowError()

		p.SetDeriveInputs("4", "order_id")
		p.SubmitDerivePopover()
	})

	r.MeanAdded = waitMain(loadTimeout, func() bool {
		return s.Results.ColumnIndex("avg_total") >= 0 && !s.Results.DerivePending()
	})
	if !r.MeanAdded {
		r.Err = "avg_total column never appeared"

		return r
	}

	r.MeanSQLEdited = waitMain(loadTimeout, func() bool {
		sql := s.Workspace.Tab().SQL

		return strings.Contains(sql, "|> EXTEND") && strings.Contains(sql, "avg_total")
	})

	onMain(func() {
		p := s.Results
		avgIdx := p.ColumnIndex("avg_total")
		ids := p.Table.ColumnIDs()
		r.MeanLastCol = len(ids) > 0 && ids[len(ids)-1] == "c"+strconv.Itoa(avgIdx)
		r.MeanCell = cell(p, avgIdx).Text
		r.MeanMenu = p.HeaderMenuTitles(avgIdx)
		r.MeanSQL = s.Workspace.Tab().SQL

		p.RunHeaderMenuItem(p.ColumnIndex("total"), ui.AddColumnMenuTitle, "ECDF")
		r.ECDFNoPopup = !p.DerivePopoverOpen()
	})

	r.ECDFAdded = waitMain(loadTimeout, func() bool {
		return s.Results.ColumnIndex("ecdf_total") >= 0 && !s.Results.DerivePending()
	})
	if !r.ECDFAdded {
		r.Err = "ecdf_total column never appeared"

		return r
	}

	r.ECDFShadesReady = waitMain(loadTimeout, s.Results.ScalesReady)

	onMain(func() {
		p := s.Results
		ecdfIdx := p.ColumnIndex("ecdf_total")
		ids := p.Table.ColumnIDs()
		r.ECDFLastCol = len(ids) > 0 && ids[len(ids)-1] == "c"+strconv.Itoa(ecdfIdx)
		r.ECDFCell = cell(p, ecdfIdx).Text
		r.ECDFMenu = p.HeaderMenuTitles(ecdfIdx)

		r.ECDFLowStep, r.ECDFHighStep = colstyle.ShadeSteps, -1
		for line := range p.Table.Rows() {
			if step, ok := p.CellShade(line, ecdfIdx); ok {
				r.ECDFShadedCount++
				r.ECDFLowStep = min(r.ECDFLowStep, step)
				r.ECDFHighStep = max(r.ECDFHighStep, step)
			}
		}
	})

	return r
}

func deriveChecks(rep *Report, r deriveResult) {
	rep.check("derive-popover", r.Err == "" && r.PopOpened && r.WinFocus && !r.OrdFocus &&
		r.InvalidBorder > 0 && r.InvalidErr != "",
		"err=%q opened=%v focus=(%v,%v) invalidBorder=%v invalidErr=%q",
		r.Err, r.PopOpened, r.WinFocus, r.OrdFocus, r.InvalidBorder, r.InvalidErr)

	hasCurrency := false
	for _, line := range r.MeanMenu {
		if strings.HasPrefix(strings.TrimSpace(line), "✓ Currency") {
			hasCurrency = true

			break
		}
	}

	rep.check("derive-rolling-mean", r.Err == "" && r.MeanAdded && r.MeanLastCol &&
		hasCurrency && r.MeanCell != "" && r.MeanCell != "0",
		"added=%v last=%v cell=%q formattedTotal=%q menu=%q",
		r.MeanAdded, r.MeanLastCol, r.MeanCell, r.FormattedTotal, r.MeanMenu)

	wantPipe := "FROM orders_storage |> EXTEND AVG(total) OVER (ORDER BY order_id ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS avg_total |> ORDER BY order_id"
	rep.check("derive-query-rewrite", r.Err == "" && r.MeanSQLEdited &&
		strings.Contains(r.MeanSQL, wantPipe) && !strings.Contains(r.MeanSQL, "FROM orders_storage ORDER BY order_id"),
		"edited=%v sql=%q", r.MeanSQLEdited, r.MeanSQL)

	rep.check("derive-ecdf", r.Err == "" && r.ECDFNoPopup && r.ECDFAdded && r.ECDFLastCol &&
		strings.Contains(r.ECDFCell, "%") &&
		slices.Contains(r.ECDFMenu, "  ✓ Percentage") &&
		slices.Contains(r.ECDFMenu, "  ✓ Gradient Min-Avg-Max") &&
		r.ECDFShadesReady && r.ECDFShadedCount > 0 && r.ECDFLowStep == 0 && r.ECDFHighStep == colstyle.ShadeSteps-1,
		"noPopup=%v added=%v last=%v cell=%q shadesReady=%v shaded=%d steps=(%d,%d) menu=%q",
		r.ECDFNoPopup, r.ECDFAdded, r.ECDFLastCol, r.ECDFCell, r.ECDFShadesReady,
		r.ECDFShadedCount, r.ECDFLowStep, r.ECDFHighStep, r.ECDFMenu)
}
