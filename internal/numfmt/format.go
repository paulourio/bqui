package numfmt

import "fmt"

// Format renders n in EnUS. It fails only for an invalid spec (ErrSpec)
// or text over MaxOutputBytes (ErrTooLong), and never panics.
func (s Spec) Format(n Value) (string, error) {
	s.loc = EnUS

	return s.format(n)
}

// format renders n in s.loc, which the caller has validated.
func (s Spec) format(n Value) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}

	if sp := n.special(); sp != "" {
		return sp, nil
	}

	d := n.decimal()

	var (
		body string
		neg  bool
	)

	switch {
	case s.tickSci:
		body, neg = s.sciTick(d)
	case s.kind == KindPercent:
		body, neg = s.percent(d)
	case s.kind == KindCurrency:
		body, neg = s.currency(d)
	case s.kind == KindBytes:
		body, neg = s.byteCount(d)
	case s.kind == KindSI:
		body, neg = s.si(d)
	case s.kind == KindDuration:
		body, neg = s.duration(d)
	default:
		body, neg = s.number(n, d)
	}

	out := s.sign(body, neg)
	if len(out) > MaxOutputBytes {
		return "", fmt.Errorf("%w: %d bytes of output exceed %d", ErrTooLong, len(out), MaxOutputBytes)
	}

	return out, nil
}

func (s Spec) sign(body string, neg bool) string {
	switch {
	case !neg:
		return body
	case s.neg == Parens:
		return "(" + body + ")"
	default:
		return "-" + body
	}
}

// fixedOr rounds d to the fixed decimals, or to auto decimals with
// trailing fraction zeros dropped, and renders it.
func (s Spec) fixedOr(d decimal, auto int) (string, bool) {
	return s.fixedOrSuffix(d, auto, "")
}

func (s Spec) fixedOrSuffix(d decimal, auto int, suffix string) (string, bool) {
	if dec, ok := s.Decimals(); ok {
		r := d.round(dec)

		return s.posSigned(r, dec, dec, "", suffix, r.negative())
	}

	r := d.round(auto).trimFrac()

	return s.posSigned(r, r.fracDigits(), -1, "", suffix, r.negative())
}

func (s Spec) number(n Value, d decimal) (string, bool) {
	if _, ok := s.Decimals(); ok {
		return s.fixedOr(d, 0)
	}

	if n.sciFloat() {
		return s.sci(d, -1), d.negative()
	}

	if capDec, ok := s.MaxDecimals(); ok {
		r := d.round(capDec).trimFrac()

		return s.posSigned(r, r.fracDigits(), -1, "", "", r.negative())
	}

	t := d.trimFrac()
	if t.fracDigits() > MaxDecimals {
		return s.sci(t, -1), t.negative()
	}

	return s.posSigned(t, t.fracDigits(), -1, "", "", t.negative())
}

func (s Spec) percent(d decimal) (string, bool) {
	auto := 2
	if capDec, ok := s.MaxDecimals(); ok {
		auto = capDec
	}

	return s.fixedOrSuffix(d.shift(2), auto, "%")
}

func (s Spec) currency(d decimal) (string, bool) {
	if s.short {
		return s.shortCurrency(d)
	}

	dec := 2
	if n, ok := s.Decimals(); ok {
		dec = n
	}

	r := d.round(dec)

	return s.currencySigned(r, dec, dec, "")
}

func (s Spec) currencySigned(r decimal, dec, sciFrac int, unitSuffix string) (string, bool) {
	neg := r.negative()
	if r.big == nil && r.intDigits() <= MaxIntegerDigits {
		if out, ok := s.currencySmall(r, dec, unitSuffix, neg); ok {
			return out, false
		}
	}

	body := s.pos(r, dec, sciFrac) + unitSuffix

	return s.currencyLayout(body, neg)
}

// currencySmall renders r (which fits appendFixedSmall) as currency, sign
// included, in one allocation. It fails when the text outgrows the stack
// buffer.
func (s Spec) currencySmall(r decimal, dec int, unitSuffix string, neg bool) (string, bool) {
	var buf [MaxOutputBytes + 32]byte

	aff := s.loc.currency()
	if neg && s.neg == Minus {
		aff = s.loc.currencyNeg() // the pattern holds the sign
	}

	outerParens := neg && s.neg != Minus
	b := appendSignOpen(buf[:0], outerParens, true)

	b, ok := aff.appendPrefix(b, s.symbol)
	if ok {
		b, ok = r.appendFixedSmall(b, dec, &s.loc, s.Grouping())
	}

	if !ok || len(b)+len(unitSuffix)+1 > cap(buf) {
		return "", false
	}

	b = append(b, unitSuffix...)
	if b, ok = aff.appendSuffix(b, s.symbol); ok {
		b, ok = appendSignClose(b, outerParens)
	}

	if !ok {
		return "", false
	}

	return string(b), true
}

func (s Spec) currencyLayout(body string, neg bool) (string, bool) {
	if neg && s.neg == Minus {
		return s.loc.currencyNeg().layout(s.symbol, body), false // the pattern holds the sign
	}

	return s.loc.currency().layout(s.symbol, body), neg
}

// posSigned renders r with optional sign, sep, and suffix in a single stack
// allocation when r fits appendFixedSmall; when it succeeds, neg is returned
// false because the sign is already included.
func (s Spec) posSigned(r decimal, decimals, sciFrac int, sep, suffix string, neg bool) (string, bool) {
	if r.big == nil && r.intDigits() <= MaxIntegerDigits {
		var buf [MaxOutputBytes + 32]byte

		parens := s.neg == Parens
		dst := appendSignOpen(buf[:0], neg, parens)
		if b, ok := r.appendFixedSmall(dst, decimals, &s.loc, s.Grouping()); ok && len(b)+len(sep)+len(suffix) <= cap(buf) {
			if sep != "" {
				b = append(b, sep...)
			}

			if suffix != "" {
				b = append(b, suffix...)
			}

			if b, ok = appendSignClose(b, neg && parens); ok {
				return string(b), false
			}
		}
	}

	return s.pos(r, decimals, sciFrac) + sep + suffix, neg
}

// pos renders |d| in positional notation with s's locale and grouping;
// see decimal.positional.
func (s Spec) pos(d decimal, decimals, sciFrac int) string {
	return d.positional(decimals, sciFrac, s.loc, s.Grouping())
}

// sci renders |d| in scientific notation with s's decimal separator.
func (s Spec) sci(d decimal, frac int) string { return d.sci(frac, s.loc.Decimal) }
