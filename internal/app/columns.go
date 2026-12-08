package app

import "math"

// ColumnNeed is what one visible column asks of FitColumns.
type ColumnNeed struct {
	Want    float64 // width that shows every cell (and the header) on one line
	Min     float64 // narrowest width before the column is unusable; text wraps below Want
	Fill    bool    // takes the width left once every column has its Want
	FillMax float64 // if > 0, upper bound on spare width taken when the budget exceeds sum(Want)
}

// FitColumns sizes columns to share budget points without a horizontal
// scrollbar. Each column gets its Want when they all fit, and the spare
// width goes to the Fill column (the last column when none is marked),
// capped at FillMax when positive. When they do not fit, Fill columns
// shrink first, down to their Min; then the others shrink in proportion
// to how far each sits above its Min. Columns never go below Min, so a
// budget below the sum of the mins overflows. Widths are whole points;
// rounding leftovers go to the Fill column (also respecting FillMax).
func FitColumns(budget float64, cols []ColumnNeed) []float64 {
	w := make([]float64, len(cols))
	if len(cols) == 0 {
		return w
	}

	fill := len(cols) - 1

	for i, c := range cols {
		w[i] = math.Max(c.Want, c.Min)

		if c.Fill {
			fill = i
		}
	}

	switch deficit := sum(w) - budget; {
	case deficit <= 0:
		spare := -deficit
		if capW := cols[fill].FillMax; capW > 0 {
			spare = math.Min(spare, math.Max(0, capW-w[fill]))
		}

		w[fill] += spare
	default:
		deficit = shrink(w, cols, deficit, func(i int) bool { return cols[i].Fill })
		shrink(w, cols, deficit, func(i int) bool { return !cols[i].Fill })
	}

	for i := range w {
		w[i] = math.Floor(w[i])
	}

	if rest := math.Floor(budget - sum(w)); rest > 0 {
		if capW := cols[fill].FillMax; capW > 0 {
			rest = math.Min(rest, math.Max(0, math.Floor(capW)-w[fill]))
		}

		w[fill] += rest
	}

	return w
}

// shrink takes up to deficit points from the columns pick selects, in
// proportion to their slack above Min, and returns the deficit left.
func shrink(w []float64, cols []ColumnNeed, deficit float64, pick func(int) bool) float64 {
	var slack float64

	for i := range w {
		if pick(i) {
			slack += w[i] - cols[i].Min
		}
	}

	if slack <= 0 || deficit <= 0 {
		return deficit
	}

	take := math.Min(1, deficit/slack)

	for i := range w {
		if pick(i) {
			w[i] -= (w[i] - cols[i].Min) * take
		}
	}

	return math.Max(0, deficit-slack)
}

func sum(w []float64) float64 {
	var s float64
	for _, x := range w {
		s += x
	}

	return s
}
