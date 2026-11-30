// Package colstyle describes how a result column is presented: its
// display format, its alignment and its background, the saved form of a
// query's column styles, and the cell text a format produces. Styles are
// display-only: copies, exports and the inspector keep raw values.
//
// It is UI-agnostic and tested on Linux.
package colstyle

import (
	"slices"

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
	FormatRatio     FormatKind = "ratio"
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
// raw values, automatic alignment, no background.
type Style struct {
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

// kindInfo is one format's menu title and the column types it suits.
type kindInfo struct {
	kind  FormatKind
	title string
	types []string
}

// kinds is the format table, in menu order.
var kinds = []kindInfo{
	{FormatBytes, "Data Size", numeric},
	{FormatCurrency, "Currency (R$)", numeric},
	{FormatQuantity, "Quantity", numeric},
	{FormatPercent, "Percentage", numeric},
	{FormatSI, "Compact (SI)", numeric},
	{FormatNumber, "Number", numeric},
	{FormatRatio, "Round Ratio", fractional},
	{FormatYesNo, "Yes/No", []string{results.TypeBool, results.TypeInt64}},
	{FormatLocalTime, "Local Time", []string{results.TypeTimestamp}},
	{FormatDuration, "Duration (from ms)", numeric},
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

// Title is the menu title of a format ("Default" for FormatDefault, ""
// for an unknown kind).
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
