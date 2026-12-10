package colstyle

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// DefaultCurrencySymbol is the Currency format's symbol when the user
// sets none ([ui.usage] currency_symbol).
const DefaultCurrencySymbol = "$"

// Formatter writes cell text for a column's format in one region (number
// separators and the Mac's date style), local time zone and currency
// symbol. It is immutable and safe for concurrent use. The zero Formatter
// writes en-US in time.Local with DefaultCurrencySymbol, and without
// America/Sao_Paulo.
type Formatter struct {
	loc      numfmt.CheckedLocale // checked once, not per cell
	dates    datefmt.Style        // the zero Style is datefmt.EnUS
	zone     *time.Location       // ZoneLocal
	saoPaulo *time.Location       // ZoneSaoPaulo; nil when it cannot be loaded
	symbol   string               // "" is DefaultCurrencySymbol
	now      func() time.Time     // Relative's clock; nil is time.Now
}

// NewFormatter returns a Formatter for the number locale loc, the Mac's
// date style dates (the zero Style: datefmt.EnUS), its time zone (nil:
// time.Local) and the Currency format's symbol. An invalid loc falls back
// to numfmt.EnUS, an invalid symbol to DefaultCurrencySymbol, and a
// missing America/Sao_Paulo zone leaves those columns in UTC; the error
// says why, for the caller to log.
func NewFormatter(loc numfmt.Locale, dates datefmt.Style, zone *time.Location, symbol string) (Formatter, error) {
	if zone == nil {
		zone = time.Local
	}

	fm := Formatter{dates: dates.OrEnUS(), zone: zone, symbol: symbol}

	var errs []error

	if err := numfmt.Currency(symbol).Validate(); err != nil {
		fm.symbol = DefaultCurrencySymbol
		errs = append(errs, fmt.Errorf("currency symbol: %w", err))
	}

	checked, err := loc.Check()
	if err != nil {
		errs = append(errs, fmt.Errorf("number locale: %w", err)) // the zero CheckedLocale is EnUS
	} else {
		fm.loc = checked
	}

	if sp, err := saoPaulo(); err != nil {
		errs = append(errs, fmt.Errorf("time zone %s: %w", ZoneSaoPaulo, err))
	} else {
		fm.saoPaulo = sp
	}

	return fm, errors.Join(errs...)
}

// WithClock returns fm with Relative measured from now() (tests; nil
// restores time.Now).
func (fm Formatter) WithClock(now func() time.Time) Formatter {
	fm.now = now

	return fm
}

// Symbol is the Currency format's symbol.
func (fm Formatter) Symbol() string {
	if fm.symbol == "" {
		return DefaultCurrencySymbol
	}

	return fm.symbol
}

// Title is the menu title of format k, which for Currency formats names
// the symbol: "Currency (R$)", "Short Currency (R$)".
func (fm Formatter) Title(k FormatKind) string {
	if k == FormatCurrency || k == FormatShortCurrency {
		return Title(k) + " (" + fm.Symbol() + ")"
	}

	return Title(k)
}

// NumberSpec is the number format of a numeric format kind using fm's
// currency symbol; ok is false for FormatDefault, Yes/No, Date & Time
// formats and unknown kinds.
func (fm Formatter) NumberSpec(k FormatKind) (numfmt.Spec, bool) {
	spec, ok := NumberSpec(k)
	if !ok {
		return numfmt.Spec{}, false
	}

	switch k {
	case FormatCurrency:
		return numfmt.Currency(fm.Symbol()), true
	case FormatShortCurrency:
		return numfmt.Currency(fm.Symbol()).WithShort(true), true
	default:
		return spec, true
	}
}

// FormatSpec is the number format for f using fm's currency symbol, with
// f.Precision applied: at most that many decimals for Percentage, and
// exactly that many for every other numeric format. FormatDefault has a
// spec only with an explicit Precision: the chart's default Number, still
// grouped, with at most that many decimals (the grid's Default text is
// ungrouped; see Text). ok is false for FormatDefault with Auto, Yes/No,
// Date & Time formats and unknown kinds.
func (fm Formatter) FormatSpec(f Format) (numfmt.Spec, bool) {
	if f.Kind == FormatDefault {
		if dec, ok := f.Precision.Decimals(); ok {
			return numfmt.Number().WithMaxDecimals(dec), true
		}

		return numfmt.Spec{}, false
	}

	spec, ok := fm.NumberSpec(f.Kind)
	if !ok {
		return numfmt.Spec{}, false
	}

	if dec, hasDec := f.Precision.Decimals(); hasDec {
		switch f.Kind {
		case FormatPercent:
			spec = spec.WithMaxDecimals(dec)
		default:
			spec = spec.WithDecimals(dec)
		}
	}

	return spec, true
}

// FormatSpec is Formatter.FormatSpec with the default currency symbol,
// for charts whose number format is picked apart from the grid's.
func FormatSpec(f Format) (numfmt.Spec, bool) { return Formatter{}.FormatSpec(f) }

// Text returns the text of v (a cell value of a column of type typ) in
// format f. It returns false, and the caller shows the raw
// results.FormatCell text, when f does not change the column's text (see
// Shows), for NULL, a value that does not suit the format (a 2 in a
// Yes/No column, NaN or ±Infinity, unparsable date text) and any format
// error. It never panics.
func (fm Formatter) Text(f Format, typ string, v any) (string, bool) {
	if v == nil || !Shows(f, typ) {
		return "", false
	}

	if !Enabled(f.Kind, typ) {
		f.Kind = FormatDefault // a TIMESTAMP shown in another zone, or a saved format that no longer suits typ
	}

	switch {
	case f.Kind == FormatDefault:
		if HasZone(typ) {
			return fm.zonedRaw(f.Zone, v)
		}

		if dec, ok := f.Precision.Decimals(); ok && PrecisionEnabled(FormatDefault, typ) {
			return fm.defaultText(dec, typ, v)
		}

		return "", false
	case f.Kind == FormatYesNo:
		return yesNo(typ, v)
	case IsDate(f.Kind):
		return fm.dateText(f, typ, v)
	}

	spec, ok := fm.FormatSpec(f)
	if !ok {
		return "", false
	}

	return fm.numberText(spec, true, typ, v)
}

// defaultText is a Default column's text with at most precision
// decimals: ungrouped, with '.' whatever the locale, like the raw text.
func (fm Formatter) defaultText(precision int, typ string, v any) (string, bool) {
	return fm.numberText(ratio.WithMaxDecimals(precision), false, typ, v)
}

// numberText formats the number v in spec, in fm's locale when local is
// true and in en-US otherwise. It returns false for NULL, a value that is
// not a number, NaN or ±Infinity, and any format error.
func (fm Formatter) numberText(spec numfmt.Spec, local bool, typ string, v any) (string, bool) {
	if v == nil {
		return "", false
	}

	n, ok := results.NumberValue(typ, v)
	if !ok {
		return "", false
	}

	if x, isFloat := v.(float64); isFloat && (math.IsNaN(x) || math.IsInf(x, 0)) {
		return "", false
	}

	var (
		out string
		err error
	)

	if local {
		out, err = spec.FormatChecked(fm.loc, n)
	} else {
		out, err = spec.Format(n)
	}

	return out, err == nil
}

func yesNo(typ string, v any) (string, bool) {
	switch x := v.(type) {
	case bool:
		if typ != results.TypeBool {
			return "", false
		}

		if x {
			return "Yes", true
		}

		return "No", true
	case int64:
		if typ != results.TypeInt64 {
			return "", false
		}

		switch x {
		case 1:
			return "Yes", true
		case 0:
			return "No", true
		}
	}

	return "", false
}
