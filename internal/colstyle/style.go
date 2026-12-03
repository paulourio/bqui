// Package colstyle describes how a result column is presented: its
// title, display format, alignment and background, the saved form of a
// query's column styles, and the cell text a format produces. Styles are
// display-only: copies, exports and the inspector keep raw values.
//
// It is UI-agnostic and tested on Linux.
package colstyle

import (
	"slices"

	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// FormatKind names a display format. The strings are stable: they are the
// saved form.
type FormatKind string

// Formats, in menu order. FormatDefault shows the raw value.
const (
	FormatDefault   FormatKind = ""
	FormatBytes     FormatKind = "bytes"
	FormatCurrency  FormatKind = "currency"
	FormatQuantity  FormatKind = "quantity"
	FormatPercent   FormatKind = "percent"
	FormatSI        FormatKind = "si"
	FormatNumber    FormatKind = "number"
	FormatRatio2    FormatKind = "ratio2"
	FormatRatio     FormatKind = "ratio" // three decimals; the name predates the others
	FormatRatio4    FormatKind = "ratio4"
	FormatRatioFull FormatKind = "ratiofull"
	FormatYesNo     FormatKind = "yesno"
	FormatLocalTime FormatKind = "localtime"
	FormatDuration  FormatKind = "duration"
)

// Format is a column's display format. Kind alone selects one fixed form
// today; per-format options (decimals, units, currency) become optional
// fields of this struct and of its saved object, whose zero values keep
// those fixed forms, so adding one changes no stored record.
type Format struct {
	Kind FormatKind `json:"kind"`
}

// Align is a column's horizontal alignment. The strings are the saved
// form.
type Align string

// Alignments. AlignAuto right-aligns numbers and left-aligns the rest.
const (
	AlignAuto   Align = ""
	AlignLeft   Align = "left"
	AlignCenter Align = "center"
	AlignRight  Align = "right"
)

// Aligns lists the alignments in menu order.
var Aligns = []Align{AlignAuto, AlignLeft, AlignCenter, AlignRight}

// BackgroundKind names a background colour scale. The strings are the
// saved form.
type BackgroundKind string

// Background scales.
const (
	BackgroundNone        BackgroundKind = ""
	BackgroundPercentiles BackgroundKind = "percentiles"
	BackgroundMinAvgMax   BackgroundKind = "minavgmax"
)

// Background is a column's colour scale; like Format, later options are
// optional fields.
type Background struct {
	Kind BackgroundKind `json:"kind"`
}

// Style is how one column is presented. The zero value is the default:
// the column's own name, raw values, automatic alignment, no background.
type Style struct {
	// Title replaces the column's name in the grid's title and in the
	// chart's axis titles, legend and hover ("": the name). Set it
	// through CleanTitle.
	Title      string
	Format     Format
	Align      Align
	Background Background
}

// IsZero reports whether s is the default style.
func (s Style) IsZero() bool { return s == Style{} }

var (
	numeric    = []string{results.TypeInt64, results.TypeFloat64, results.TypeNumeric, results.TypeBigNumeric}
	fractional = []string{results.TypeFloat64, results.TypeNumeric, results.TypeBigNumeric}
)

// ratio is the Ratio formats' base: no grouping, automatic decimals.
var ratio = numfmt.Number().WithGrouping(false)

// kindInfo is one format's menu title, the column types it suits and,
// for numeric formats, its fixed form. Each fixed form is one entry here,
// so changing it is a one-line change.
type kindInfo struct {
	kind  FormatKind
	title string
	types []string
	spec  numfmt.Spec // numeric formats only
}

// kinds is the format table, in menu order. Examples are en-US; the Mac's
// locale changes the separators and the currency layout.
var kinds = []kindInfo{
	// 1572864 → "1.5 MiB", 512 → "512 B": at most two decimals
	{FormatBytes, "Data Size", numeric, numfmt.Bytes(numfmt.IEC).WithTrimmedZeros(true)},
	// 1234.5 → "$1,234.50"; Formatter sets the symbol ([ui.usage] currency_symbol)
	{FormatCurrency, "Currency", numeric, numfmt.Currency(DefaultCurrencySymbol)},
	// 1234.56 → "1,235"
	{FormatQuantity, "Quantity", numeric, numfmt.Number().WithDecimals(0)},
	// 0.125 → "12.5%", at most two decimals
	{FormatPercent, "Percentage", numeric, numfmt.Percent()},
	// 1234567 → "1.23M", three significant digits
	{FormatSI, "Compact (SI)", numeric, numfmt.SI()},
	// 1234.5678 → "1,234.57"
	{FormatNumber, "Number", numeric, numfmt.Number().WithDecimals(2)},
	// 0.123456 → "0.12", no grouping
	{FormatRatio2, "Ratio (2)", fractional, ratio.WithDecimals(2)},
	// 0.123456 → "0.123"
	{FormatRatio, "Ratio (3)", fractional, ratio.WithDecimals(3)},
	// 0.123456 → "0.1235"
	{FormatRatio4, "Ratio (4)", fractional, ratio.WithDecimals(4)},
	// every digit: FLOAT64 shortest round-trip, NUMERIC exact, 0.1234567 → "0.1234567"
	{FormatRatioFull, "Ratio (Full)", fractional, ratio},
	// true or 1 → "Yes", false or 0 → "No"
	{FormatYesNo, "Yes/No", []string{results.TypeBool, results.TypeInt64}, numfmt.Spec{}},
	// TIMESTAMP in the Mac's time zone: "2024-01-01 21:04:05 -03"
	{FormatLocalTime, "Local Time", []string{results.TypeTimestamp}, numfmt.Spec{}},
	// 3723000 → "1h 02m 03s"
	{FormatDuration, "Duration (from ms)", numeric, numfmt.Duration(numfmt.Millis, numfmt.Units)},
}

func lookup(k FormatKind) (kindInfo, bool) {
	i := slices.IndexFunc(kinds, func(ki kindInfo) bool { return ki.kind == k })
	if i < 0 {
		return kindInfo{}, false
	}

	return kinds[i], true
}

// Kinds lists the formats in menu order, without FormatDefault.
func Kinds() []FormatKind {
	out := make([]FormatKind, len(kinds))
	for i, ki := range kinds {
		out[i] = ki.kind
	}

	return out
}

// NumberSpec is the number format of a numeric format kind; ok is false
// for FormatDefault, Yes/No, Local Time and unknown kinds.
func NumberSpec(k FormatKind) (spec numfmt.Spec, ok bool) {
	ki, found := lookup(k)
	if !found || k == FormatYesNo || k == FormatLocalTime {
		return numfmt.Spec{}, false
	}

	return ki.spec, true
}

// Title is the base menu title of a format ("Default" for FormatDefault, ""
// for an unknown kind); Formatter.Title adds Currency's symbol.
func Title(k FormatKind) string {
	if k == FormatDefault {
		return "Default"
	}

	ki, _ := lookup(k)

	return ki.title
}

// Enabled reports whether format k suits a column of type typ (a
// normalized results.Type* name). FormatDefault suits every column.
func Enabled(k FormatKind, typ string) bool {
	if k == FormatDefault {
		return true
	}

	ki, ok := lookup(k)

	return ok && slices.Contains(ki.types, typ)
}

// AlignTitle is the menu title of an alignment.
func AlignTitle(a Align) string {
	switch a {
	case AlignLeft:
		return "Left"
	case AlignCenter:
		return "Center"
	case AlignRight:
		return "Right"
	default:
		return "Automatic"
	}
}

func knownAlign(a Align) bool { return slices.Contains(Aligns, a) }

func knownBackground(k BackgroundKind) bool {
	return k == BackgroundNone || k == BackgroundPercentiles || k == BackgroundMinAvgMax
}
