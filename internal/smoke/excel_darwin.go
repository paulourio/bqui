//go:build darwin

package smoke

import (
	"archive/zip"
	"io"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/ui"
)

// excelOpen captures one Open in Excel entry: the workbook it asked to
// open, the status, and what the file holds.
type excelOpen struct {
	Ran    bool // the menu had the entry
	Path   string
	Status string
	Err    string
	Table  bool // the file has an Excel Table part
	Rows   int  // sheet rows, header included
}

type excelResult struct {
	Plain, Formatted excelOpen
	GridLines        int64
}

// excelFlow runs the results menu's Open in Excel entries on the
// 5,000-row result. The opener is stubbed: Excel answers the plain
// entry, Numbers (no Excel installed) the formatted one.
func excelFlow(s *ui.Shell) excelResult {
	var (
		r      excelResult
		opened []string
	)

	answers := []struct {
		app   string
		excel bool
	}{{"Microsoft Excel", true}, {"Numbers", false}}

	ui.SetOpenWorkbook(func(path string) (string, bool, bool) {
		a := answers[min(len(opened), len(answers)-1)]
		opened = append(opened, path)

		return a.app, a.excel, true
	})
	defer ui.SetOpenWorkbook(nil)

	onMain(func() { _, r.GridLines, _ = s.Results.Current().Snapshot().Grid.Size() })

	run := func(title string) excelOpen {
		var o excelOpen

		n := len(opened)

		onMain(func() {
			for _, it := range s.Results.MenuItems(0, "") {
				if it.Title == title && it.Run != nil {
					o.Ran = true
					it.Run()
				}
			}
		})

		if !o.Ran {
			return o
		}

		waitMain(loadTimeout, func() bool {
			p := s.LastExport()

			return len(opened) > n || (p.Done && p.Err != nil && strings.HasSuffix(p.Path, ".xlsx"))
		})
		onMain(func() {
			o.Status = s.Message().Text
			if err := s.LastExport().Err; err != nil {
				o.Err = err.Error()
			}

			if len(opened) > n {
				o.Path = opened[n]
			}
		})

		if o.Path != "" {
			o.Table, o.Rows = readWorkbook(o.Path)
		}

		return o
	}

	r.Plain = run("Open in Excel")
	r.Formatted = run("Open in Excel (Formatted)")

	return r
}

// readWorkbook reports whether an XLSX file has a table part and counts
// its sheet rows (-1 when it cannot be read).
func readWorkbook(path string) (table bool, rows int) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return false, -1
	}
	defer zr.Close()

	rows = -1

	for _, f := range zr.File {
		switch f.Name {
		case "xl/tables/table1.xml":
			table = true
		case "xl/worksheets/sheet1.xml":
			rc, err := f.Open()
			if err != nil {
				continue
			}

			data, err := io.ReadAll(io.LimitReader(rc, 64<<20))
			_ = rc.Close()

			if err == nil {
				rows = strings.Count(string(data), "<row ")
			}
		}
	}

	return table, rows
}

// excelChecks: both workbooks hold the same lines, at least the loaded
// grid's (the whole result when Storage serves its table) plus the header.
func excelChecks(rep *Report, r excelResult) {
	least := int(r.GridLines) + 1

	p, f := r.Plain, r.Formatted
	rep.check("open-in-excel",
		p.Ran && p.Err == "" && !p.Table && p.Rows >= least && filepath.Base(filepath.Dir(p.Path)) == "excel" &&
			strings.HasPrefix(p.Status, "✓ Opened in Microsoft Excel"),
		"ran %v; %s: table %v, %d rows (grid %d + header); status %q %s", p.Ran, p.Path, p.Table, p.Rows, least, p.Status, p.Err)
	rep.check("open-in-excel-formatted",
		f.Ran && f.Err == "" && f.Table && f.Rows == p.Rows && strings.HasSuffix(f.Path, " formatted.xlsx") &&
			strings.HasPrefix(f.Status, "✓ Opened in Numbers (Microsoft Excel is not installed)"),
		"ran %v; %s: table %v, %d rows (plain %d); status %q %s", f.Ran, f.Path, f.Table, f.Rows, p.Rows, f.Status, f.Err)
}
