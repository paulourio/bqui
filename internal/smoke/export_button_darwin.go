//go:build darwin

package smoke

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// exportButtonResult captures the Export as button on the 5,000-row
// result and after DDL.
type exportButtonResult struct {
	Title        string
	Shown        bool
	Native       bool   // a titled icon button: no link class, neutral tint, no underline
	Picked       bool   // NDJSON… ran from the results menu's Export Results
	PickedTitle  string // the button's title after that pick
	ClickedLines int64  // lines of the file the button exported
	ClickedErr   string
	Shot         string
	DDLShown     bool
	DDLRan       bool
	Restored     bool
}

// runExportItem runs the results context menu's Export Results ▸ title
// for line 0; false when the menu lacks it (main thread).
func runExportItem(s *ui.Shell, title string) bool {
	for _, it := range s.Results.MenuItems(0, "") {
		if it.Title != "Export Results" || it.Submenu == nil {
			continue
		}

		for _, sub := range it.Submenu.Items {
			if sub.Title == title && sub.Run != nil {
				sub.Run()

				return true
			}
		}
	}

	return false
}

// exportButtonFlow checks the Export as button: titled CSV at first,
// NDJSON after an Export Results pick, a click exports every row, and it
// hides after DDL. The save panel is stubbed. It runs the 5,000-row query
// again at the end.
func exportButtonFlow(s *ui.Shell, dir string) exportButtonResult {
	var r exportButtonResult

	paths := []string{filepath.Join(dir, "button-pick.ndjson"), filepath.Join(dir, "button.ndjson"), ""}
	ui.SetSaveFile(func(string, string) (string, bool) {
		p := paths[0]
		paths = paths[1:]

		return p, p != ""
	})

	defer ui.SetSaveFile(nil)

	onMain(func() {
		r.Title, r.Shown = s.Results.ExportButton()
		b := s.Results.ExportButtonView()
		r.Native = !appkit.IsLinkButton(b) && appkit.IsIconButton(b) && appkit.IconTint(b) == "rest" && !appkit.TitleUnderlined(b)
	})

	waitExport := func(path string) {
		waitMain(loadTimeout, func() bool { return s.LastExport().Done && s.LastExport().Path == path })
	}

	onMain(func() { r.Picked = runExportItem(s, "NDJSON…") })
	waitExport(filepath.Join(dir, "button-pick.ndjson"))
	onMain(func() {
		r.PickedTitle, _ = s.Results.ExportButton()
		s.Results.ClickExport()
	})

	clicked := filepath.Join(dir, "button.ndjson")
	waitExport(clicked)

	onMain(func() {
		if err := s.LastExport().Err; err != nil {
			r.ClickedErr = err.Error()
		}

		r.Shot = "results-export-button.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		runExportItem(s, "CSV…") // back to the default pick; the stub cancels the save
	})

	if b, err := os.ReadFile(clicked); err == nil {
		r.ClickedLines = int64(strings.Count(string(b), "\n"))
	}

	r.DDLRan = waitRun(s, func() { s.RunSQL("CREATE TEMP TABLE smoke_button AS SELECT 1 AS x") }) != nil
	onMain(func() { _, r.DDLShown = s.Results.ExportButton() })

	r.Restored = waitRun(s, func() { s.RunSQL(replacedSQL) }) != nil

	return r
}

func exportButtonChecks(rep *Report, r exportButtonResult) {
	rep.check("results-export-button",
		r.Shown && r.Title == "Export as CSV…" && r.Native && r.Picked && r.PickedTitle == "Export as NDJSON…" &&
			r.ClickedLines == 5000 && r.ClickedErr == "" && r.DDLRan && !r.DDLShown && r.Restored,
		"shown %v %q native %v; picked NDJSON %v → %q; click exported %d lines %s (shot %s); after DDL shown %v (ran %v)",
		r.Shown, r.Title, r.Native, r.Picked, r.PickedTitle, r.ClickedLines, r.ClickedErr, r.Shot, r.DDLShown, r.DDLRan)
}
