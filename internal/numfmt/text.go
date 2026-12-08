package numfmt

import (
	"fmt"
	"strconv"
	"strings"
)

// MaxSpecBytes caps the text Parse accepts.
const MaxSpecBytes = 128

// The textual form is space-separated tokens, the kind first, defaults
// omitted:
//
//	number   [decimals=N] [nogroup] [parens]
//	percent  [decimals=N] [nogroup] [parens]
//	currency SYMBOL [short] [decimals=N] [nogroup] [parens]
//	bytes    [iec|si] [trim] [decimals=N] [nogroup] [parens]
//	si       [decimals=N] [nogroup] [parens]
//	duration [ns|us|ms|s|min|h|d] [units|clock|compact] [decimals=N] [nogroup] [parens]
//
// "µs" is accepted for "us". Tick pinning (ForTicks) has no text form.

var (
	kindNames  = [...]string{KindNumber: "number", KindPercent: "percent", KindCurrency: "currency", KindBytes: "bytes", KindSI: "si", KindDuration: "duration"}
	unitNames  = [...]string{Millis: "ms", Nanos: "ns", Micros: "us", Seconds: "s", Minutes: "min", Hours: "h", Days: "d"}
	styleNames = [...]string{Units: "units", Clock: "clock", Compact: "compact"}
)

// String is the canonical text of s: Parse(s.String()) == s for every
// valid spec without tick pinning.
func (s Spec) String() string {
	if s.Validate() != nil {
		return "invalid"
	}

	parts := []string{kindNames[s.kind]}

	switch s.kind {
	case KindCurrency:
		parts = append(parts, s.symbol)
		if s.short {
			parts = append(parts, "short")
		}
	case KindBytes:
		if s.bytes == SIBytes {
			parts = append(parts, "si")
		}

		if s.trim {
			parts = append(parts, "trim")
		}
	case KindDuration:
		if s.unit != Millis {
			parts = append(parts, unitNames[s.unit])
		}

		if s.style != Units {
			parts = append(parts, styleNames[s.style])
		}
	default:
	}

	if n, ok := s.Decimals(); ok {
		parts = append(parts, "decimals="+strconv.Itoa(n))
	}

	if n, ok := s.MaxDecimals(); ok {
		parts = append(parts, "maxdecimals="+strconv.Itoa(n))
	}

	if s.noGroup {
		parts = append(parts, "nogroup")
	}

	if s.neg == Parens {
		parts = append(parts, "parens")
	}

	return strings.Join(parts, " ")
}

// Parse reads the textual form. The error wraps ErrSpec (or ErrTooLong
// over MaxSpecBytes) and names the offending token.
func Parse(text string) (Spec, error) {
	if len(text) > MaxSpecBytes {
		return Spec{}, fmt.Errorf("%w: format of %d bytes exceeds %d", ErrTooLong, len(text), MaxSpecBytes)
	}

	toks := strings.Fields(text)
	if len(toks) == 0 {
		return Spec{}, fmt.Errorf("%w: empty format", ErrSpec)
	}

	s, rest, err := parseKind(toks)
	if err != nil {
		return Spec{}, err
	}

	seen := map[string]bool{}

	for _, tok := range rest {
		group, next, err := s.option(tok)
		if err != nil {
			return Spec{}, err
		}

		if seen[group] {
			return Spec{}, fmt.Errorf("%w: %q repeats an option", ErrSpec, tok)
		}

		seen[group], s = true, next
	}

	return s, s.Validate()
}

func parseKind(toks []string) (Spec, []string, error) {
	for k, name := range kindNames {
		if toks[0] != name {
			continue
		}

		s := Spec{kind: Kind(k)}
		if s.kind != KindCurrency {
			return s, toks[1:], nil
		}

		if len(toks) < 2 {
			return Spec{}, nil, fmt.Errorf("%w: currency needs a symbol", ErrSpec)
		}

		s.symbol = toks[1]

		return s, toks[2:], checkSymbol(s.symbol)
	}

	return Spec{}, nil, fmt.Errorf("%w: unknown kind %q", ErrSpec, toks[0])
}

// option applies one token; group names the option so repeats are caught.
func (s Spec) option(tok string) (group string, next Spec, err error) {
	switch {
	case tok == "nogroup":
		return "group", s.WithGrouping(false), nil
	case tok == "parens":
		return "negative", s.WithNegative(Parens), nil
	case strings.HasPrefix(tok, "decimals="):
		n, err := parseDecimals(tok, "decimals=")

		return "decimals", s.WithDecimals(n), err
	case s.kind == KindCurrency && tok == "short":
		return "short", s.WithShort(true), nil
	case (s.kind == KindNumber || s.kind == KindPercent) && strings.HasPrefix(tok, "maxdecimals="):
		n, err := parseDecimals(tok, "maxdecimals=")

		return "maxdecimals", s.WithMaxDecimals(n), err
	case s.kind == KindBytes && tok == "trim":
		return "trim", s.WithTrimmedZeros(true), nil
	case s.kind == KindBytes && (tok == "iec" || tok == "si"):
		s.bytes = IEC
		if tok == "si" {
			s.bytes = SIBytes
		}

		return "bytes", s, nil
	case s.kind == KindDuration:
		return s.durationOption(tok)
	}

	return "", s, fmt.Errorf("%w: %q does not apply to %s", ErrSpec, tok, kindNames[s.kind])
}

func (s Spec) durationOption(tok string) (string, Spec, error) {
	if tok == "µs" {
		tok = "us"
	}

	for u, name := range unitNames {
		if tok == name {
			s.unit = TimeUnit(u)

			return "unit", s, nil
		}
	}

	for st, name := range styleNames {
		if tok == name {
			s.style = DurStyle(st)

			return "style", s, nil
		}
	}

	return "", s, fmt.Errorf("%w: %q does not apply to duration", ErrSpec, tok)
}

func parseDecimals(tok, prefix string) (int, error) {
	v := strings.TrimPrefix(tok, prefix)
	if v == "" || len(v) > 3 || strings.Trim(v, "0123456789") != "" {
		return 0, fmt.Errorf("%w: %q is not a decimal count", ErrSpec, tok)
	}

	n, err := strconv.Atoi(v)
	if err != nil || n > MaxDecimals {
		return 0, fmt.Errorf("%w: %q exceeds %d decimals", ErrSpec, tok, MaxDecimals)
	}

	return n, nil
}
