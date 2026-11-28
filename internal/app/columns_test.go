package app

import (
	"fmt"
	"testing"
)

func TestFitColumns(t *testing.T) {
	name := ColumnNeed{Want: 120, Min: 80}
	typ := ColumnNeed{Want: 60, Min: 48}
	attr := ColumnNeed{Want: 30, Min: 30}
	desc := ColumnNeed{Want: 900, Min: 100, Fill: true}

	tests := []struct {
		name   string
		budget float64
		cols   []ColumnNeed
		want   string
	}{
		{"spare width goes to the fill column", 400, []ColumnNeed{name, typ, {Want: 50, Min: 40, Fill: true}}, "[120 60 220]"},
		{"no fill column: the last one takes the spare", 300, []ColumnNeed{name, typ}, "[120 180]"},
		{"fill shrinks first, others keep Want", 400, []ColumnNeed{name, typ, attr, desc}, "[120 60 30 190]"},
		{"then others shrink by their slack, attr stays", 280, []ColumnNeed{name, typ, attr, desc}, "[96 53 30 101]"},
		{"never below Min: overflow", 200, []ColumnNeed{name, typ, attr, desc}, "[80 48 30 100]"},
		{"fill column order does not matter", 400, []ColumnNeed{desc, name, typ}, "[220 120 60]"},
		{"Min above Want wins", 100, []ColumnNeed{{Want: 10, Min: 40}, {Want: 10, Min: 20, Fill: true}}, "[40 60]"},
		{"fractions round down, leftover to fill", 301, []ColumnNeed{{Want: 100.6, Min: 50}, {Want: 100.6, Min: 50, Fill: true}}, "[100 201]"},
		{"empty", 100, nil, "[]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FitColumns(tt.budget, tt.cols)
			if fmt.Sprint(got) != tt.want {
				t.Errorf("FitColumns(%v) = %v, want %s", tt.budget, got, tt.want)
			}

			var total float64
			for _, w := range got {
				total += w
			}

			if len(got) > 0 && total != tt.budget && !overflows(tt.budget, tt.cols) {
				t.Errorf("widths sum to %v, want the budget %v", total, tt.budget)
			}
		})
	}
}

func overflows(budget float64, cols []ColumnNeed) bool {
	var mins float64
	for _, c := range cols {
		mins += c.Min
	}

	return mins > budget
}
