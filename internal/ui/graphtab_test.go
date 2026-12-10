package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

func TestStatementFit(t *testing.T) {
	for _, tc := range []struct {
		name        string
		total, want float64
		fit         float64
	}{
		{"room for both", 900, 360, 360},
		{"graph keeps its minimum", 420, 360, 420 - statementDividerW - statementMinGraphW},
		{"pane keeps its minimum", 300, 360, app.MinStatementWidth},
		{"below the minimum", 900, 50, app.MinStatementWidth},
		{"tab narrower than the pane's minimum", 100, 360, 100 - statementDividerW},
		{"no width yet", 0, 360, 0},
	} {
		if got := statementFit(tc.total, tc.want); got != tc.fit {
			t.Errorf("%s: statementFit(%v, %v) = %v, want %v", tc.name, tc.total, tc.want, got, tc.fit)
		}
	}
}
