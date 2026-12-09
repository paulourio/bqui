package chartdata

import "strings"

// Titles are what a drawn chart calls its axes and series, in the names
// the user gave its columns (a results column's title; see
// colstyle.Styles.Title).
type Titles struct {
	// X and Y are the axis titles; "" draws none.
	X, Y string
	// Legend is the default title of the legend's field ("" without one):
	// the breakdown column on non-heatmaps, or the sole Y column on a
	// heatmap.
	Legend string
	// Series names c.Series, in its order: the legend, the hover and a
	// heatmap's row labels.
	Series []string
}

// Titles names c's axes, legend field and series with title, which gives
// a column's name as the user calls it (nil: the column names).
//
//   - X is the X column's title.
//   - Y is the Y columns' titles, comma-separated. A heatmap's rows are
//     its series, so its Y is the breakdown's title, or none without one
//     (the row labels name the Y columns).
//   - Legend is the breakdown's title on non-heatmaps ("" without one),
//     or the sole Y column's title on a heatmap ("" with multiple Ys).
//   - A series is its Y column's title without breakdown, the breakdown
//     value with one Y column, and "title · value" otherwise, as Build
//     names them.
func (c *Chart) Titles(title func(column string) string) Titles {
	if title == nil {
		title = func(column string) string { return column }
	}

	t := Titles{X: title(c.X.Name), Series: make([]string, len(c.Series))}

	switch {
	case c.Kind != Heatmap:
		ys := make([]string, len(c.Ys))
		for i, y := range c.Ys {
			ys[i] = title(y)
		}

		t.Y = strings.Join(ys, ", ")
		if c.Breakdown != "" {
			t.Legend = title(c.Breakdown)
		}
	case c.Breakdown != "":
		t.Y = title(c.Breakdown)
	}

	if c.Kind == Heatmap && len(c.Ys) == 1 {
		t.Legend = title(c.Ys[0])
	}

	for i, s := range c.Series {
		switch {
		case c.Breakdown == "":
			t.Series[i] = title(s.Y)
		case len(c.Ys) == 1:
			t.Series[i] = s.Key
		default:
			t.Series[i] = title(s.Y) + " · " + s.Key
		}
	}

	return t
}
