// Package colstyle describes how a result column is presented: its
// title, display format, alignment and background, the saved form of a
// query's column styles, and the cell text a format produces. Styles are
// display-only: copies, exports and the inspector keep raw values.
//
// It is UI-agnostic and tested on Linux.
package colstyle

import (
	"slices"
	"strconv"

	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// FormatKind names a display format. The strings are stable: they are the
// saved form.
type FormatKind string

// Formats, in menu order. FormatDefault shows the raw value.
const (
	FormatDefault       FormatKind = ""
	FormatBytes         FormatKind = "bytes"
	FormatCurrency      FormatKind = "currency"
	FormatShortCurrency FormatKind = "shortcurrency"
	FormatQuantity      FormatKind = "quantity"
	FormatPercent       FormatKind = "percent"
	FormatSI            FormatKind = "si"
	FormatNumber        FormatKind = "number"
	FormatRatio         FormatKind = "ratiofull" // ungrouped digits; legacy "ratio"/"ratio2"/"ratio4" decode with Precision 3/2/4
	FormatYesNo         FormatKind = "yesno"
	FormatDuration      FormatKind = "duration"
)

// Date & Time formats, in submenu order. Examples are for
// 2024-03-05 14:07:09.25; a TIMESTAMP is first moved to its Format's Zone.
const (
	FormatDate       FormatKind = "date"       // 2024-03-05
	FormatSeconds    FormatKind = "seconds"    // 2024-03-05 14:07:09
	FormatMonth      FormatKind = "month"      // 2024-03
	FormatMonthName  FormatKind = "monthname"  // Mar, 2024
	FormatISO        FormatKind = "iso8601"    // 2024-03-05T14:07:09.25Z
	FormatMacStyle   FormatKind = "macstyle"   // Mar 5, 2024 at 2:07:09 PM
	FormatMacDate    FormatKind = "macdate"    // Mar 5, 2024
	FormatBrazilian  FormatKind = "brazilian"  // 05/03/2024 14:07:09
	FormatBRDate     FormatKind = "brdate"     // 05/03/2024
	FormatBRExtended FormatKind = "brextended" // 5 de março de 2024, 14:07
	FormatBRExtDate  FormatKind = "brextdate"  // 5 de março de 2024
	FormatBRMonth    FormatKind = "brmonth"    // mar/2024
	FormatRelative   FormatKind = "relative"   // 3 h ago
)

// Zone is the time zone a TIMESTAMP column is shown in. The strings are
// the saved form; other column types ignore it.
type Zone string

// Zones, in menu order. ZoneUTC is BigQuery's own, the raw text's zone.
const (
	ZoneUTC      Zone = ""
	ZoneSaoPaulo Zone = "America/Sao_Paulo"
	ZoneLocal    Zone = "local" // the Mac's zone, following its changes
)

// Zones lists the time zones in menu order.
var Zones = []Zone{ZoneUTC, ZoneSaoPaulo, ZoneLocal}

// ZoneTitle is the menu title of a time zone.
func ZoneTitle(z Zone) string {
	switch z {
	case ZoneSaoPaulo:
		return "America/Sao_Paulo"
	case ZoneLocal:
		return "Local (Mac)"
	default:
		return "UTC"
	}
}

func knownZone(z Zone) bool { return slices.Contains(Zones, z) }

// HasZone reports whether a column of type typ can be shown in a time
// zone (TIMESTAMP only).
func HasZone(typ string) bool { return typ == results.TypeTimestamp }

// Precision is the decimal precision applied to a numeric column. The
// zero value is PrecisionAuto (the format's own default); explicit values
// 0–6 are stored as decimals + 1 so Format stays comparable and its zero
// value means Automatic.
type Precision uint8

// PrecisionAuto uses the format's own decimal rules.
const PrecisionAuto Precision = 0

// MaxPrecision is the highest explicit decimal count offered in the
// Precision menu (0–6).
const MaxPrecision = 6

// Decimals returns the Precision for n explicit decimal places (0–6).
// Out-of-range values return PrecisionAuto.
func Decimals(n int) Precision {
	if n < 0 || n > MaxPrecision {
		return PrecisionAuto
	}

	return Precision(n + 1)
}

// IsAuto reports whether p is PrecisionAuto.
func (p Precision) IsAuto() bool { return p == PrecisionAuto }

// Decimals returns the explicit decimal count (0–6); ok is false for
// PrecisionAuto or an invalid value.
func (p Precision) Decimals() (n int, ok bool) {
	if p == PrecisionAuto || p > Precision(MaxPrecision+1) {
		return 0, false
	}

	return int(p) - 1, true
}

// String is p's decimal count, "auto", or the stored value of an invalid
// p, for messages.
func (p Precision) String() string {
	if n, ok := p.Decimals(); ok {
		return strconv.Itoa(n)
	}

	if p.IsAuto() {
		return "auto"
	}

	return "invalid(" + strconv.Itoa(int(p)) + ")"
}

// Precisions lists the precision choices in menu order (Auto, then 0–6).
var Precisions = []Precision{
	PrecisionAuto,
	Decimals(0),
	Decimals(1),
	Decimals(2),
	Decimals(3),
	Decimals(4),
	Decimals(5),
	Decimals(6),
}

// PrecisionTitle is the menu title of a precision choice.
func PrecisionTitle(p Precision) string {
	n, ok := p.Decimals()
	if !ok {
		return "Auto"
	}

	return strconv.Itoa(n)
}

// PrecisionEnabled reports whether the Precision menu applies to a column
// of type typ currently using format kind k: a numeric column in Default
// (or a format that no longer suits typ) or in any numeric format but
// Yes/No.
func PrecisionEnabled(k FormatKind, typ string) bool {
	if !slices.Contains(numeric, typ) {
		return false
	}

	if k == FormatDefault || !Enabled(k, typ) {
		return true
	}

	_, ok := NumberSpec(k)

	return ok
}

// Format is a column's display format: a Kind with one fixed form, for a
// TIMESTAMP column the Zone it is shown in, and for a numeric column the
// Precision (Auto or 0–6 decimals). Both Zone and Precision apply to
// FormatDefault too. Per-format options are optional fields of this
// struct and of its saved object, whose zero values keep the fixed forms,
// so adding one changes no stored record.
type Format struct {
	Kind      FormatKind
	Zone      Zone
	Precision Precision
}

// WithKind is f switched to format kind k on a column of type typ. It
// keeps the zone, and the precision when both the current and the new
// format can use it: a precision the current format cannot use (a Yes/No
// column saved with one by an older bqui) is hidden, and a switch must
// not bring it to light.
func (f Format) WithKind(k FormatKind, typ string) Format {
	if !PrecisionEnabled(f.Kind, typ) || !PrecisionEnabled(k, typ) {
		f.Precision = PrecisionAuto
	}

	f.Kind = k

	return f
}

// Shows reports whether f changes the text of a column of type typ: its
// kind suits the type, the column is a TIMESTAMP shown outside UTC, or it
// is a numeric column with an explicit Precision supported by its format.
// Such a column's title is in italics.
func Shows(f Format, typ string) bool {
	_, explicit := f.Precision.Decimals()

	return (f.Kind != FormatDefault && Enabled(f.Kind, typ)) ||
		(f.Zone != ZoneUTC && HasZone(typ)) ||
		(explicit && PrecisionEnabled(f.Kind, typ))
}

// Align is a column's horizontal alignment. The strings are the saved
// form.
type Align string

// Alignments. AlignAuto right-aligns numbers and left-aligns the rest.
// AlignDecimal lines up the decimal separator of a numeric column.
const (
	AlignAuto    Align = ""
	AlignLeft    Align = "left"
	AlignCenter  Align = "center"
	AlignRight   Align = "right"
	AlignDecimal Align = "decimal"
)

// Aligns lists the alignments in menu order.
var Aligns = []Align{AlignAuto, AlignLeft, AlignCenter, AlignRight, AlignDecimal}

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

	// Date & Time types: a format is listed only where it changes the text.
	withDate  = []string{results.TypeDate, results.TypeDatetime, results.TypeTimestamp}
	withTime  = []string{results.TypeDatetime, results.TypeTimestamp, results.TypeTime}
	dateOfDay = []string{results.TypeDatetime, results.TypeTimestamp} // the date part of a date and time
	allDates  = []string{results.TypeDate, results.TypeDatetime, results.TypeTimestamp, results.TypeTime}
	instants  = []string{results.TypeDate, results.TypeTimestamp} // Relative: DATETIME has no zone
)

// group is the Format menu section a format is listed in.
type group uint8

const (
	groupNumber   group = iota // numeric, with a number spec
	groupValue                 // Yes/No, in the numbers' section
	groupDate                  // Date & Time: fixed ISO-like forms
	groupMac                   // Date & Time: the Mac's style
	groupBrazil                // Date & Time: pt-BR forms
	groupRelative              // Date & Time: Relative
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
	spec  numfmt.Spec // groupNumber only
	group group
}

// kinds is the format table, in menu order. Examples are en-US; the Mac's
// locale changes the separators and the currency layout.
var kinds = []kindInfo{
	// 1572864 → "1.5 MiB", 512 → "512 B": at most two decimals
	{FormatBytes, "Data Size", numeric, numfmt.Bytes(numfmt.IEC).WithTrimmedZeros(true), groupNumber},
	// 1234.5 → "$1,234.50"; Formatter sets the symbol ([ui.usage] currency_symbol)
	{FormatCurrency, "Currency", numeric, numfmt.Currency(DefaultCurrencySymbol), groupNumber},
	// 1234567 → "$1.2M", 500.75 → "$501"; Formatter sets the symbol ([ui.usage] currency_symbol)
	{FormatShortCurrency, "Short Currency", numeric, numfmt.Currency(DefaultCurrencySymbol).WithShort(true), groupNumber},
	// 1234.56 → "1,235"
	{FormatQuantity, "Quantity", numeric, numfmt.Number().WithDecimals(0), groupNumber},
	// 0.125 → "12.5%", at most two decimals
	{FormatPercent, "Percentage", numeric, numfmt.Percent(), groupNumber},
	// 1234567 → "1.23M", three significant digits
	{FormatSI, "Compact (SI)", numeric, numfmt.SI(), groupNumber},
	// 1234.5678 → "1,234.57"
	{FormatNumber, "Number", numeric, numfmt.Number().WithDecimals(2), groupNumber},
	// ungrouped digits: FLOAT64 shortest round-trip, NUMERIC exact, 0.1234567 → "0.1234567"
	{FormatRatio, "Ratio", fractional, ratio, groupNumber},
	// true or 1 → "Yes", false or 0 → "No"
	{FormatYesNo, "Yes/No", []string{results.TypeBool, results.TypeInt64}, numfmt.Spec{}, groupValue},
	// 3723000 → "1h 02m 03s"
	{FormatDuration, "Duration (from ms)", numeric, numfmt.Duration(numfmt.Millis, numfmt.Units), groupNumber},

	// Date & Time; dates.go writes them.
	{FormatDate, "Date", dateOfDay, numfmt.Spec{}, groupDate},
	{FormatSeconds, "Seconds", withTime, numfmt.Spec{}, groupDate},
	{FormatMonth, "Month", withDate, numfmt.Spec{}, groupDate},
	{FormatMonthName, "Month (Name)", withDate, numfmt.Spec{}, groupDate},
	{FormatISO, "ISO 8601", withTime, numfmt.Spec{}, groupDate},
	{FormatMacStyle, "Mac Style", allDates, numfmt.Spec{}, groupMac},
	{FormatMacDate, "Mac Style (Date)", dateOfDay, numfmt.Spec{}, groupMac},
	{FormatBrazilian, "Brazilian", withDate, numfmt.Spec{}, groupBrazil},
	{FormatBRDate, "Brazilian (Date)", dateOfDay, numfmt.Spec{}, groupBrazil},
	{FormatBRExtended, "Brazilian (Extended)", withDate, numfmt.Spec{}, groupBrazil},
	{FormatBRExtDate, "Brazilian (Extended, Date)", dateOfDay, numfmt.Spec{}, groupBrazil},
	{FormatBRMonth, "Brazilian Month", withDate, numfmt.Spec{}, groupBrazil},
	{FormatRelative, "Relative", instants, numfmt.Spec{}, groupRelative},
}

func lookup(k FormatKind) (kindInfo, bool) {
	i := slices.IndexFunc(kinds, func(ki kindInfo) bool { return ki.kind == k })
	if i < 0 {
		return kindInfo{}, false
	}

	return kinds[i], true
}

// Kinds lists the numeric formats and Yes/No in menu order, without
// FormatDefault and the Date & Time formats.
func Kinds() []FormatKind {
	var out []FormatKind

	for _, ki := range kinds {
		if ki.group < groupDate {
			out = append(out, ki.kind)
		}
	}

	return out
}

// Sections lists the formats that suit a column of type typ, without
// FormatDefault, in menu order: one slice per section (the runs between
// separators). The numeric formats and Yes/No are one section, and the
// Date & Time formats are four. It is empty for a type no format suits.
func Sections(typ string) [][]FormatKind {
	var (
		out  [][]FormatKind
		last group
	)

	for _, ki := range kinds {
		if !slices.Contains(ki.types, typ) {
			continue
		}

		g := max(ki.group, groupValue) // numbers and Yes/No share a section
		if len(out) == 0 || g != last {
			out = append(out, nil)
		}

		out[len(out)-1] = append(out[len(out)-1], ki.kind)
		last = g
	}

	return out
}

// IsDate reports whether k is a Date & Time format.
func IsDate(k FormatKind) bool {
	ki, ok := lookup(k)

	return ok && ki.group >= groupDate
}

// NumberSpec is the number format of a numeric format kind; ok is false
// for FormatDefault, Yes/No, the Date & Time formats and unknown kinds.
func NumberSpec(k FormatKind) (spec numfmt.Spec, ok bool) {
	ki, found := lookup(k)
	if !found || ki.group != groupNumber {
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
	case AlignDecimal:
		return "Decimal"
	default:
		return "Automatic"
	}
}

// AlignEnabled reports whether alignment a suits a column of type typ (a
// normalized results.Type* name). AlignDecimal suits numeric columns only.
func AlignEnabled(a Align, typ string) bool {
	if a == AlignDecimal {
		return slices.Contains(numeric, typ)
	}

	return knownAlign(a)
}

func knownAlign(a Align) bool { return slices.Contains(Aligns, a) }

func knownBackground(k BackgroundKind) bool {
	return k == BackgroundNone || k == BackgroundPercentiles || k == BackgroundMinAvgMax
}
