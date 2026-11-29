package numfmt

import "fmt"

// Format renders n. It fails only for an invalid spec (ErrSpec) or text
// over MaxOutputBytes (ErrTooLong), and never panics.
func (s Spec) Format(n Value) (string, error) {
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

		return r.positional(dec, dec, s.Grouping()), r.negative()
	}

	r := d.round(auto).trimFrac()

	return r.positional(r.fracDigits(), -1, s.Grouping()), r.negative()
}

func (s Spec) number(n Value, d decimal) (string, bool) {
	if _, ok := s.Decimals(); ok {
		return s.fixedOr(d, 0)
	}

	if n.sciFloat() {
		return d.sci(-1), d.negative()
	}

	t := d.trimFrac()
	if t.fracDigits() > MaxDecimals {
		return t.sci(-1), t.negative()
	}

	return t.positional(t.fracDigits(), -1, s.Grouping()), t.negative()
}

func (s Spec) percent(d decimal) (string, bool) {
	body, neg := s.fixedOr(d.shift(2), 2)

	return body + "%", neg
}

func (s Spec) currency(d decimal) (string, bool) {
	dec := 2
	if n, ok := s.Decimals(); ok {
		dec = n
	}

	r := d.round(dec)
	sym := s.symbol

	if isCode(sym) {
		sym += " "
	}

	return sym + r.positional(dec, dec, s.Grouping()), r.negative()
}
