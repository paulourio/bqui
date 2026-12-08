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
	if dec, ok := s.Decimals(); ok {
		r := d.round(dec)

		return s.pos(r, dec, dec), r.negative()
	}

	r := d.round(auto).trimFrac()

	return s.pos(r, r.fracDigits(), -1), r.negative()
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

		return s.pos(r, r.fracDigits(), -1), r.negative()
	}

	t := d.trimFrac()
	if t.fracDigits() > MaxDecimals {
		return s.sci(t, -1), t.negative()
	}

	return s.pos(t, t.fracDigits(), -1), t.negative()
}

func (s Spec) percent(d decimal) (string, bool) {
	auto := 2
	if capDec, ok := s.MaxDecimals(); ok {
		auto = capDec
	}

	body, neg := s.fixedOr(d.shift(2), auto)

	return body + "%", neg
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

	return s.currencyLayout(s.pos(r, dec, dec), r.negative())
}

func (s Spec) currencyLayout(body string, neg bool) (string, bool) {
	if neg && s.neg == Minus {
		return s.loc.currencyNeg().layout(s.symbol, body), false // the pattern holds the sign
	}

	return s.loc.currency().layout(s.symbol, body), neg
}

// pos renders |d| in positional notation with s's locale and grouping;
// see decimal.positional.
func (s Spec) pos(d decimal, decimals, sciFrac int) string {
	return d.positional(decimals, sciFrac, s.loc, s.Grouping())
}

// sci renders |d| in scientific notation with s's decimal separator.
func (s Spec) sci(d decimal, frac int) string { return d.sci(frac, s.loc.Decimal) }
