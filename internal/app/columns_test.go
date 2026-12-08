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

func TestFitColumnsFillMax(t *testing.T) {
	// Schema-style overflow columns: each column has Min == Want (capped),
	// non-Fill columns have FillMax == Want so panel resizes never change them,
	// and Description grows from its capped Want up to its full content FillMax.
	name := ColumnNeed{Want: 140, Min: 140, FillMax: 140}
	typ := ColumnNeed{Want: 70, Min: 70, FillMax: 70}
	attr := ColumnNeed{Want: 40, Min: 40, FillMax: 40}
	desc := ColumnNeed{Want: 260, Min: 260, Fill: true, FillMax: 500}

	tests := []struct {
		name   string
		budget float64
		cols   []ColumnNeed
		want   string
	}{
		{"narrow pane overflows without shrinking any column", 300, []ColumnNeed{name, typ, attr, desc}, "[140 70 40 260]"},
		{"pane wider than capped sum gives spare only to Fill", 650, []ColumnNeed{name, typ, attr, desc}, "[140 70 40 400]"},
		{"Fill stops at FillMax when pane grows past full content", 1200, []ColumnNeed{name, typ, attr, desc}, "[140 70 40 500]"},
		{"no Fill column: FillMax prevents fallback expansion on wider pane", 900, []ColumnNeed{name, typ, attr}, "[140 70 40]"},
		{"hand-sized Description (Fill=false) stays fixed on wider pane", 900, []ColumnNeed{name, typ, {Want: 180, Min: 180, FillMax: 180}}, "[140 70 180]"},
		{"Fill column reordered first still takes spare up to FillMax", 650, []ColumnNeed{desc, name, typ, attr}, "[400 140 70 40]"},
		{"rounding leftovers respect FillMax", 650, []ColumnNeed{{Want: 100.6, Min: 100.6, FillMax: 100.6}, {Want: 200.6, Min: 200.6, Fill: true, FillMax: 250.4}}, "[100 250]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FitColumns(tt.budget, tt.cols); fmt.Sprint(got) != tt.want {
				t.Errorf("FitColumns(%v) = %v, want %s", tt.budget, got, tt.want)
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
