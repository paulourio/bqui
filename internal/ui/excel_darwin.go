//go:build darwin

package ui

import (
	"os"
	"path/filepath"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/export"
)

// excelBundleID is Microsoft Excel's bundle identifier.
const excelBundleID = "com.microsoft.Excel"

// Titles of the results context menu's Open in Excel entries.
const (
	openInExcelTitle          = "Open in Excel"
	openInExcelFormattedTitle = "Open in Excel (Formatted)"
)

// openWorkbook opens a finished workbook: the app's name, whether it is
// Excel, and false when no app opens XLSX files (smoke checks replace it).
var openWorkbook = func(path string) (string, bool, bool) { return appkit.OpenFileWith(path, excelBundleID) }

// SetOpenWorkbook replaces how Open in Excel opens its workbook (smoke
// checks); nil restores it.
func SetOpenWorkbook(fn func(path string) (name string, excel, ok bool)) {
	if fn == nil {
		fn = func(path string) (string, bool, bool) { return appkit.OpenFileWith(path, excelBundleID) }
	}

	openWorkbook = fn
}

// excelDir is the folder of Open in Excel workbooks.
func (s *Shell) excelDir() string {
	if s.opts.ExcelDir != "" {
		return s.opts.ExcelDir
	}

	if dir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(dir, "bqui", "excel")
	}

	return filepath.Join(os.TempDir(), "bqui-excel")
}

// OpenInExcel exports the results to a workbook in bqui's folder, as
// Export Results would (the whole result when it has a table to read,
// else the loaded rows), then opens it in Excel, or in the default app
// for XLSX files. formatted makes the sheet an Excel Table.
func (s *Shell) OpenInExcel(formatted bool) {
	src, name, cov := s.resultsExportSource()
	if src.Table == nil && src.Grid == nil && src.Run == nil {
		s.status("Nothing to open yet.")

		return
	}

	path, err := app.ExcelFile(s.excelDir(), name, formatted)
	if err != nil {
		s.status("✕ Open in Excel failed: " + err.Error())

		return
	}

	s.runExport(src, path, export.XLSX, export.Options{Table: formatted}, cov, func(p app.ExportProgress) string {
		opener, excel, ok := openWorkbook(path)

		switch {
		case !ok:
			appkit.RevealInFinder(path)

			return exportText("No app on this Mac opens XLSX files; the workbook is at "+path, p)
		case !excel:
			return exportText("✓ Opened in "+opener+" (Microsoft Excel is not installed)", p)
		}

		return exportText("✓ Opened in "+opener, p)
	})
}
