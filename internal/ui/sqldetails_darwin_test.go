//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestDetailsSQLSpans checks that an SQL detail row is colored by token
// kind while theme colors are set, without a tooltip, and plain without
// them; other rows keep their tooltip.
func TestDetailsSQLSpans(t *testing.T) {
	onMain(t, func() {
		sql := "SELECT 1 FROM t -- c"
		src := &detailsSource{}
		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{
			{Key: "SQL", Value: sql, Mono: true, SQL: app.HighlightSQL(sql)},
			{Key: "Job ID", Value: "p:US.j", Mono: true},
		}}})

		red := appkit.SystemColor("systemRedColor")
		src.sqlColors = map[app.SQLKind]objc.ID{app.SQLKeyword: red}

		c := src.CellText(2, "value")

		var b strings.Builder
		for _, sp := range c.Spans {
			b.WriteString(sp.Text)
		}

		if b.String() != sql || c.Spans[0].Color != red || c.ToolTip != "" {
			t.Errorf("SQL cell: spans join to %q, first color %v, tooltip %q", b.String(), c.Spans[0].Color, c.ToolTip)
		}

		if other := src.CellText(3, "value"); len(other.Spans) != 0 || other.ToolTip == "" {
			t.Errorf("Job ID cell: %d spans, tooltip %q", len(other.Spans), other.ToolTip)
		}

		src.sqlColors = nil
		if c := src.CellText(2, "value"); len(c.Spans) != 0 || c.Text != sql {
			t.Errorf("without colors: %d spans, text %q", len(c.Spans), c.Text)
		}
	})
}
