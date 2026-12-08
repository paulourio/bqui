//go:build darwin

package smoke

import (
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	diagsLintSQL  = "SELECT\n  COUNT(1) AS n\nFROM UNNEST([1]) AS x;\n"
	diagsFixedSQL = "COUNT(*)"
)

type diagsResult struct {
	SelectedTab  int
	BadgeBefore  string
	Summary      string
	RowsBefore   int
	Code         string
	FilteredRows int
	JumpedLine   int
	JumpedCol    int
	JumpFocused  bool
	Copied       string
	Fixed        bool
	BadgeAfter   string
	RowsAfter    int
	Shot         string
}

func diagsFlow(s *ui.Shell, dir string) diagsResult {
	var (
		r       diagsResult
		origSQL string
		origTab int
	)

	onMain(func() {
		origSQL = s.Workspace.Tab().SQL
		origTab = s.SelectedTab()
		s.ShowBottomTab(ui.TabDiags)
		r.SelectedTab = s.SelectedTab()
		s.Editor.SetText(diagsLintSQL)
	})

	waitMain(lspProbeTimeout, func() bool {
		return s.Diags.Total() > 0 && s.Editor.LintMarkers() > 0 && s.CommandEnabled("bqui.fixAll")
	})

	onMain(func() {
		r.BadgeBefore = s.Tabs().SegmentLabel(4)
		r.Summary = s.Diags.SummaryText()
		rows := s.Diags.Rows()
		r.RowsBefore = len(rows)
		if len(rows) > 0 {
			r.Code = rows[0].Code
		}

		s.Diags.SetFilter("CV04")
		r.FilteredRows = len(s.Diags.Rows())
		s.Diags.SetFilter("")

		r.Shot = "pane-diags.png"
		if err := capturePane(s.Diags.View, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		s.Diags.CopyAll()
		r.Copied = appkit.PasteboardString()

		s.Explorer.Outline.Focus()
		s.Diags.GoToRow(0)
	})

	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().CursorLine == 1 && s.EditorFocused() })

	onMain(func() {
		r.JumpedLine = s.Workspace.Tab().CursorLine
		r.JumpedCol = s.Workspace.Tab().CursorCol
		r.JumpFocused = s.EditorFocused()
		s.Editor.FixAll()
	})

	r.Fixed = waitMain(lspProbeTimeout, func() bool {
		return strings.Contains(s.Workspace.Tab().SQL, diagsFixedSQL) && s.Diags.Total() == 0
	})

	onMain(func() {
		r.BadgeAfter = s.Tabs().SegmentLabel(4)
		r.RowsAfter = len(s.Diags.Rows())
		s.Editor.SetText(origSQL)
		s.SelectTab(origTab)
	})

	waitMain(loadTimeout, func() bool {
		return strings.TrimSpace(s.Workspace.Tab().SQL) == strings.TrimSpace(origSQL)
	})

	return r
}

func diagsChecks(rep *Report, r diagsResult) {
	rep.check("diags-tab-and-badge",
		r.SelectedTab == ui.TabDiags && r.BadgeBefore == "Diags (1)" && r.RowsBefore == 1 && r.Code == "CV04" &&
			r.Summary == "1 warning" && !strings.HasPrefix(r.Shot, "✕"),
		"selected=%d badge=%q rows=%d code=%q summary=%q shot=%s",
		r.SelectedTab, r.BadgeBefore, r.RowsBefore, r.Code, r.Summary, r.Shot)
	rep.check("diags-filter-copy-jump",
		r.FilteredRows == 1 && strings.Contains(r.Copied, "CV04") && r.JumpedLine == 1 && r.JumpFocused,
		"filtered=%d copied=%q line=%d col=%d focused=%v",
		r.FilteredRows, r.Copied, r.JumpedLine, r.JumpedCol, r.JumpFocused)
	rep.check("diags-fix-clears",
		r.Fixed && r.BadgeAfter == "Diags" && r.RowsAfter == 0,
		"fixed=%v badgeAfter=%q rowsAfter=%d",
		r.Fixed, r.BadgeAfter, r.RowsAfter)

	if !strings.HasPrefix(r.Shot, "✕") && r.Shot != "" {
		rep.Screenshots = append(rep.Screenshots, r.Shot)
	}
}
