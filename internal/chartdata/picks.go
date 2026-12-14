package chartdata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/colstyle"
)

// Kind is the chart type.
type Kind uint8

// Chart types.
const (
	Line    Kind = iota
	Bar          // vertical; grouped when several series
	Stacked      // stacked vertical bars
	Heatmap
)

// Scale is the Y scale.
type Scale uint8

// Y scales.
const (
	Linear Scale = iota
	Log10        // not offered for Stacked or Heatmap
	// Percent draws each value as its share of its X group, where the
	// absolute values of the group's drawn series add up to 100%. Bar and
	// Stacked only.
	Percent
)

// Offers reports whether a chart of kind k offers scale s: Linear always,
// Log10 for lines and bars, Percent for bars and stacked bars.
func (k Kind) Offers(s Scale) bool {
	switch s {
	case Linear:
		return true
	case Log10:
		return k == Line || k == Bar
	case Percent:
		return k == Bar || k == Stacked
	}

	return false
}

// Agg combines the values of the rows that share an X value and a series.
type Agg uint8

// Aggregations.
const (
	Sum Agg = iota
	Avg
	Min
	Max
	Count // non-NULL values; works on any column type
)

// Order is how X groups are sorted.
type Order uint8

// Orders.
const (
	XAsc Order = iota
	XDesc
	YAsc // by each X group's total across drawn series; category X only
	YDesc
)

// RowOrder is how a heatmap's rows (its series) are sorted; Order sorts
// its columns. The series cap keeps the largest series whatever the
// order.
type RowOrder uint8

// Row orders.
const (
	RowsTotalDesc RowOrder = iota // Series.Total, largest first: the legend order
	RowsTotalAsc
	RowsNameAsc // by name, digit runs compared as numbers ("9" before "10")
	RowsNameDesc
)

// HeatColors is the colour mode of a heatmap.
type HeatColors uint8

// Heatmap colour modes.
const (
	GradientMinAvgMax HeatColors = iota
	GradientPercentiles
)

// LegendPosition places a key relative to the chart's plot.
type LegendPosition uint8

// Legend positions. Automatic chooses between Right and Bottom at layout time.
const (
	LegendAutomatic LegendPosition = iota
	LegendTop
	LegendRight
	LegendBottom
	LegendLeft
	LegendInsideTopLeft
	LegendInsideTopRight
	LegendInsideBottomLeft
	LegendInsideBottomRight
	LegendHidden
)

// Inside reports whether the key overlays the plot.
func (pos LegendPosition) Inside() bool {
	return pos >= LegendInsideTopLeft && pos <= LegendInsideBottomRight
}

// Enum strings of the stored form; the index is the value.
var (
	legendNames = []string{"automatic", "top", "right", "bottom", "left", "inside-top-left", "inside-top-right", "inside-bottom-left", "inside-bottom-right", "hidden"}
	kindNames   = []string{"line", "bar", "stacked", "heatmap"}
	scaleNames  = []string{"linear", "log10", "percent"}
	aggNames    = []string{"sum", "avg", "min", "max", "count"}
	orderNames  = []string{"x-asc", "x-desc", "y-asc", "y-desc"}
	heatNames   = []string{"min-avg-max", "percentiles"}
	rowNames    = []string{"total-desc", "total-asc", "name-asc", "name-desc"}
)

func enumName[T ~uint8](v T, names []string) string {
	if int(v) < len(names) {
		return names[v]
	}

	return strconv.Itoa(int(v))
}

// parseEnum is the value named s; an unknown name is the default (0).
func parseEnum[T ~uint8](s string, names []string) T {
	return T(max(slices.Index(names, s), 0))
}

func (pos LegendPosition) String() string { return enumName(pos, legendNames) }

func (k Kind) String() string       { return enumName(k, kindNames) }
func (s Scale) String() string      { return enumName(s, scaleNames) }
func (a Agg) String() string        { return enumName(a, aggNames) }
func (o Order) String() string      { return enumName(o, orderNames) }
func (h HeatColors) String() string { return enumName(h, heatNames) }
func (r RowOrder) String() string   { return enumName(r, rowNames) }

// Picks are what the user chose for a query's chart. Names are result
// column names (results.Column.Name, dotted for STRUCT leaves). A run
// never changes picks; only the user does.
type Picks struct {
	// AutoColumns keeps automatic chart selection when only display
	// options (title or legend) were picked.
	AutoColumns     bool
	Title           string // optional chart title; "" draws none
	Legend          LegendPosition
	LegendTitle     string // custom legend title; "" uses the field's default
	HideLegendTitle bool   // omits the legend title even with a default field
	Kind            Kind
	X               string
	Y               []string // at most MaxY, no repeats
	Breakdown       string   // "" for none
	Scale           Scale
	Order           Order
	Agg             Agg
	Heat            HeatColors
	Rows            RowOrder // Heatmap only
	// Format is the number format of every drawn value (axis, hover,
	// cells, legend): a numeric colstyle format (colstyle.NumberSpec), or
	// "" for each Y column's own (Options.Format).
	Format colstyle.FormatKind
	// Precision is Format's decimals (colstyle.FormatSpec); always Auto
	// when Format is "".
	Precision colstyle.Precision
	// HideValues leaves the values out of a heatmap's cells.
	HideValues bool
}

// IsDefaultDisplay reports whether p keeps the default title and legend options.
func (p Picks) IsDefaultDisplay() bool {
	return p.Title == "" && p.Legend == LegendAutomatic && p.LegendTitle == "" && !p.HideLegendTitle
}

// SameDisplay reports whether p and q have the same title and legend options.
func (p Picks) SameDisplay(q Picks) bool {
	return p.Title == q.Title && p.Legend == q.Legend && p.LegendTitle == q.LegendTitle && p.HideLegendTitle == q.HideLegendTitle
}

// WithDisplay copies q's title and legend options onto p.
func (p Picks) WithDisplay(q Picks) Picks {
	p.Title = q.Title
	p.Legend = q.Legend
	p.LegendTitle = q.LegendTitle
	p.HideLegendTitle = q.HideLegendTitle

	return p
}

// EffectiveLegendTitle is the legend title to draw given the chart's
// default field title: "" when hidden, else LegendTitle if set, else
// defaultTitle.
func (p Picks) EffectiveLegendTitle(defaultTitle string) string {
	if p.HideLegendTitle {
		return ""
	}

	if p.LegendTitle != "" {
		return p.LegendTitle
	}

	return defaultTitle
}

// Errors of picks and their stored form.
var (
	ErrTooManyY      = errors.New("chartdata: a chart takes at most 32 Y columns")
	ErrPicksTooLarge = errors.New("chartdata: chart picks keep at most 16 KiB")
	ErrNameTooLong   = errors.New("chartdata: a column name in chart picks is over 1 KiB")
	ErrTitleTooLong  = errors.New("chartdata: a title in chart picks is over 256 bytes")
	ErrBadPicks      = errors.New("chartdata: unreadable chart picks")
	ErrPicksVersion  = errors.New("chartdata: chart picks of an unknown version")
)

// CleanTitle normalizes a chart or legend title to one trimmed line
// (control characters and Unicode line separators become spaces),
// capped at MaxTitleBytes (ErrTitleTooLong beyond).
func CleanTitle(title string) (string, error) {
	cleaned, err := colstyle.CleanTitle("", title)
	if err != nil {
		if errors.Is(err, colstyle.ErrTooLarge) {
			return "", ErrTitleTooLong
		}

		return "", err
	}

	return cleaned, nil
}

// picksVersion is the version of the stored form.
const picksVersion = 1

// Validate checks the limits (MaxY, MaxNameBytes), that every column name
// is valid UTF-8 (BigQuery's always are; JSON would not keep another),
// that no Y column is picked twice and that every enum is in range.
func (p Picks) Validate() error {
	if len(p.Y) > MaxY {
		return fmt.Errorf("%w: %d picked", ErrTooManyY, len(p.Y))
	}

	for _, n := range append([]string{p.X, p.Breakdown}, p.Y...) {
		if len(n) > MaxNameBytes {
			return fmt.Errorf("%w: %d bytes", ErrNameTooLong, len(n))
		}

		if !utf8.ValidString(n) {
			return fmt.Errorf("%w: column name %q is not valid UTF-8", ErrBadPicks, n)
		}
	}

	for _, t := range []string{p.Title, p.LegendTitle} {
		if len(t) > MaxTitleBytes {
			return fmt.Errorf("%w: %d bytes", ErrTitleTooLong, len(t))
		}
	}

	for i, n := range p.Y {
		if slices.Contains(p.Y[:i], n) {
			return fmt.Errorf("%w: Y column %q picked twice", ErrBadPicks, n)
		}
	}

	if int(p.Legend) >= len(legendNames) || int(p.Kind) >= len(kindNames) || int(p.Scale) >= len(scaleNames) || int(p.Order) >= len(orderNames) ||
		int(p.Agg) >= len(aggNames) || int(p.Heat) >= len(heatNames) || int(p.Rows) >= len(rowNames) {
		return fmt.Errorf("%w: an option is out of range", ErrBadPicks)
	}

	if _, ok := colstyle.NumberSpec(p.Format); p.Format != "" && !ok {
		return fmt.Errorf("%w: %q is not a number format", ErrBadPicks, p.Format)
	}

	if _, ok := p.Precision.Decimals(); !p.Precision.IsAuto() && (!ok || p.Format == "") {
		return fmt.Errorf("%w: precision %v without a number format", ErrBadPicks, p.Precision)
	}

	return nil
}

// picksJSON is the stored form (version 1). Keys added after the first
// release are left out at their default, so older picks read the same.
type picksJSON struct {
	Title           string   `json:"title,omitempty"`
	Legend          string   `json:"legend,omitempty"`
	LegendTitle     string   `json:"legend_title,omitempty"`
	HideLegendTitle bool     `json:"hide_legend_title,omitempty"`
	AutoColumns     bool     `json:"auto_columns,omitempty"`
	V               int      `json:"v"`
	Type            string   `json:"type"`
	X               string   `json:"x"`
	Y               []string `json:"y"`
	Breakdown       string   `json:"breakdown,omitempty"`
	Scale           string   `json:"scale"`
	Order           string   `json:"order"`
	Agg             string   `json:"agg"`
	Heat            string   `json:"heat"`
	Rows            string   `json:"rows,omitempty"`
	Format          string   `json:"format,omitempty"`
	Precision       *int     `json:"precision,omitempty"` // decimals; omitted is Auto
	Hide            bool     `json:"hide_values,omitempty"`
}

// Encode validates p and returns its stored form, JSON of at most
// MaxPicksBytes (ErrPicksTooLarge beyond).
func (p Picks) Encode() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}

	w := picksJSON{
		Title: p.Title, LegendTitle: p.LegendTitle, HideLegendTitle: p.HideLegendTitle,
		AutoColumns: p.AutoColumns, V: picksVersion, Type: p.Kind.String(), X: p.X, Y: append([]string{}, p.Y...),
		Breakdown: p.Breakdown, Scale: p.Scale.String(), Order: p.Order.String(),
		Agg: p.Agg.String(), Heat: p.Heat.String(), Format: string(p.Format), Hide: p.HideValues,
	}

	if p.Legend != LegendAutomatic {
		w.Legend = p.Legend.String()
	}

	if p.Rows != RowsTotalDesc {
		w.Rows = p.Rows.String()
	}

	// An older bqui ignores the precision but knows the retired Ratio
	// kinds, so Ratio with 2, 3 or 4 decimals is saved as "ratio2",
	// "ratio" or "ratio4" and shows the same there. Ratio with other
	// decimals stays "ratiofull" with its precision, which an older bqui
	// shows at full precision.
	if k, ok := colstyle.RetiredKind(colstyle.Format{Kind: p.Format, Precision: p.Precision}); ok {
		w.Format = string(k)
	} else if dec, ok := p.Precision.Decimals(); ok {
		w.Precision = &dec
	}

	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(w); err != nil {
		return nil, fmt.Errorf("chartdata: encode chart picks: %w", err)
	}

	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if len(b) > MaxPicksBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrPicksTooLarge, len(b))
	}

	return b, nil
}

// Decode reads picks stored by Encode. Input over MaxPicksBytes is
// refused before parsing. Unknown keys are ignored and an unknown enum
// value reads as that field's default; another version is
// ErrPicksVersion. The result is validated.
func Decode(b []byte) (Picks, error) {
	if len(b) > MaxPicksBytes {
		return Picks{}, fmt.Errorf("%w: %d bytes", ErrPicksTooLarge, len(b))
	}

	var head struct {
		V int `json:"v"`
	}

	if err := json.Unmarshal(b, &head); err != nil {
		return Picks{}, fmt.Errorf("%w: %w", ErrBadPicks, err)
	}

	if head.V != picksVersion {
		return Picks{}, fmt.Errorf("%w: %d", ErrPicksVersion, head.V)
	}

	var w picksJSON
	if err := json.Unmarshal(b, &w); err != nil {
		return Picks{}, fmt.Errorf("%w: %w", ErrBadPicks, err)
	}

	title, err := CleanTitle(w.Title)
	if err != nil {
		return Picks{}, err
	}

	legendTitle, err := CleanTitle(w.LegendTitle)
	if err != nil {
		return Picks{}, err
	}

	p := Picks{
		AutoColumns: w.AutoColumns, Title: title,
		Legend: parseEnum[LegendPosition](w.Legend, legendNames), LegendTitle: legendTitle, HideLegendTitle: w.HideLegendTitle,
		Kind: parseEnum[Kind](w.Type, kindNames), X: w.X, Y: w.Y, Breakdown: w.Breakdown,
		Scale: parseEnum[Scale](w.Scale, scaleNames), Order: parseEnum[Order](w.Order, orderNames),
		Agg: parseEnum[Agg](w.Agg, aggNames), Heat: parseEnum[HeatColors](w.Heat, heatNames),
		Rows: parseEnum[RowOrder](w.Rows, rowNames), HideValues: w.Hide,
	}

	// A retired kind ("ratio2") reads as its format and precision, as in
	// sidecars; a stored precision overrides the one it implies.
	f := colstyle.Format{Kind: colstyle.FormatKind(w.Format)}
	if old, ok := colstyle.RetiredFormat(f.Kind); ok {
		f = old
	}

	if w.Precision != nil && *w.Precision >= 0 && *w.Precision <= colstyle.MaxPrecision {
		f.Precision = colstyle.Decimals(*w.Precision)
	}

	if _, ok := colstyle.NumberSpec(f.Kind); ok {
		p.Format, p.Precision = f.Kind, f.Precision // an unknown one reads as the default
	}

	if err := p.Validate(); err != nil {
		return Picks{}, err
	}

	return p, nil
}

// Equal reports whether p and q pick the same (a nil and an empty Y are
// equal).
func (p Picks) Equal(q Picks) bool {
	return p.SameDisplay(q) && p.AutoColumns == q.AutoColumns && p.Kind == q.Kind && p.X == q.X && slices.Equal(p.Y, q.Y) && p.Breakdown == q.Breakdown &&
		p.Scale == q.Scale && p.Order == q.Order && p.Agg == q.Agg && p.Heat == q.Heat &&
		p.Rows == q.Rows && p.Format == q.Format && p.Precision == q.Precision && p.HideValues == q.HideValues
}
