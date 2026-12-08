package numfmt

import (
	"math/big"
	"strings"
)

// TimeUnit is the unit of a duration column's values.
type TimeUnit uint8

// Time units. The zero value is milliseconds, the unit of most job and
// plan statistics.
const (
	Millis TimeUnit = iota
	Nanos
	Micros
	Seconds
	Minutes
	Hours
	Days
)

// DurStyle is how a duration is written.
type DurStyle uint8

// Duration styles.
const (
	Units   DurStyle = iota // "1h 02m 03s", "4.25s", "250ms"
	Clock                   // "1:02:03", hours not wrapped
	Compact                 // one unit, three significant digits: "1.03h"
)

var unitNanos = [...]int64{
	Millis: 1e6, Nanos: 1, Micros: 1e3, Seconds: 1e9,
	Minutes: 6e10, Hours: 3.6e12, Days: 8.64e13,
}

// durUnit is one step of the display ladder; next is how many of it make
// the next step (0 for the last).
type durUnit struct {
	ns    int64
	next  int64
	label string
}

var durLadder = [...]durUnit{
	{1, 1000, "ns"},
	{1e3, 1000, "µs"},
	{1e6, 1000, "ms"},
	{1e9, 60, "s"},
	{6e10, 60, "m"},
	{3.6e12, 24, "h"},
	{8.64e13, 0, "d"},
}

const (
	ladderSeconds = 3
	ladderMinutes = 4
	ladderHours   = 5
	ladderDays    = 6
	durDigits     = 3 // automatic significant digits of a one-unit duration
	clockDecimals = 3 // automatic fraction digits of Clock, trimmed
)

// Duration formats a duration given in unit. Minutes are "m" in every
// style; weeks, months and years are not used (they depend on the
// calendar). Fixed decimals apply to the smallest unit shown when it is a
// unit below a minute.
func Duration(u TimeUnit, st DurStyle) Spec {
	return Spec{kind: KindDuration, unit: u, style: st}
}

// TimeUnit returns the unit of the values (meaningful for KindDuration).
func (s Spec) TimeUnit() TimeUnit { return s.unit }

// DurStyle returns the duration style (meaningful for KindDuration).
func (s Spec) DurStyle() DurStyle { return s.style }

// quanta is |d| / (q·10^qexp) rounded half away from zero.
func (d decimal) quanta(q int64, qexp int) *big.Int {
	num, den := d.bigInt(), big.NewInt(q)
	if e := d.exp - qexp; e >= 0 {
		num = new(big.Int).Mul(num, pow10(e))
	} else {
		den.Mul(den, pow10(-e))
	}

	return divRound(num, den)
}

// ladderIndex is the largest ladder step not above |ns|, at most top.
func ladderIndex(ns decimal, top int) int {
	abs := ns.floorAbs()

	i := 0
	for i < top && abs.Cmp(big.NewInt(durLadder[i+1].ns)) >= 0 {
		i++
	}

	return i
}

func (s Spec) duration(d decimal) (string, bool) {
	ns := decimalFromBig(d.neg, new(big.Int).Mul(d.bigInt(), big.NewInt(unitNanos[s.unit])), d.exp)
	neg := ns.negative()

	if ns.intDigits() > MaxIntegerDigits {
		// Beyond about 10^26 days: days in scientific notation, which
		// keeps Units and Clock within MaxOutputBytes.
		text, _ := s.oneUnit(ns, ladderDays, ladderDays)

		return text, neg
	}

	switch s.style {
	case Clock:
		return s.clock(ns), neg
	case Compact:
		i := ladderIndex(ns, ladderDays)
		if s.pinned {
			i = min(max(s.pin, 0), ladderDays)
		}

		text, _ := s.oneUnit(ns, i, ladderDays)

		return text, neg
	default:
		return s.units(ns), neg
	}
}

// oneUnit writes |ns| in ladder step i, moving up while rounding carries
// to the next step (up to top). It returns the text and the step used.
func (s Spec) oneUnit(ns decimal, i, top int) (string, int) {
	if ns.isZero() {
		return s.zero(durLadder[ladderSeconds].label), ladderSeconds
	}

	for {
		u := durLadder[i]

		places, fixed := s.Decimals()
		if !fixed {
			places = durDigits - 1 - unitOrder(ns, u.ns)
		}

		r := decimalFromBig(false, ns.quanta(u.ns, -places), -places)
		sciFrac := places

		if !fixed {
			r = r.trimFrac()
			places, sciFrac = r.fracDigits(), -1
		}

		if !s.pinned && i < top && r.floorAbs().Cmp(big.NewInt(u.next)) >= 0 {
			// Rounding reached the next unit: carry the rounded value, so
			// 59.95s reads "1m" and not "0.999m".
			ns = decimalFromBig(ns.neg, new(big.Int).Mul(r.bigInt(), big.NewInt(u.ns)), r.exp)
			i++

			continue
		}

		if places > MaxDecimals {
			return s.sci(r, -1) + u.label, i // far below 1 ns
		}

		return s.pos(r, places, sciFrac) + u.label, i
	}
}

func (s Spec) zero(label string) string {
	if n, ok := s.Decimals(); ok && n > 0 {
		return "0" + s.loc.Decimal + strings.Repeat("0", n) + label
	}

	return "0" + label
}

// unitOrder is floor(log10(|ns| / unit)) for a non-zero ns: the order
// of ns less that of unit, or one below when |ns| < unit·10^o.
func unitOrder(ns decimal, unit int64) int {
	u := big.NewInt(unit)
	o := ns.order() - (numDigits(u) - 1)

	lhs, rhs := ns.bigInt(), u
	if e := ns.exp - o; e >= 0 {
		lhs = new(big.Int).Mul(lhs, pow10(e))
	} else {
		rhs = new(big.Int).Mul(rhs, pow10(-e))
	}

	if lhs.Cmp(rhs) < 0 {
		o--
	}

	return o
}

func (s Spec) units(ns decimal) string {
	minute := big.NewInt(durLadder[ladderMinutes].ns)
	if ns.floorAbs().Cmp(minute) < 0 {
		text, i := s.oneUnit(ns, ladderIndex(ns, ladderSeconds), ladderSeconds+1)
		if i <= ladderSeconds {
			return text
		}
	}

	lead := ladderIndex(ns, ladderDays)
	lead = max(lead, ladderMinutes)

	text, next := s.components(ns, lead)
	if next != lead {
		text, _ = s.components(ns, next) // rounding reached a larger unit
	}

	return text
}

// part is one component of a Units duration; frac holds dec fraction
// digits of seconds.
type part struct {
	v     *big.Int
	frac  *big.Int
	dec   int
	label string
}

func (p part) isZero() bool { return p.v.Sign() == 0 && (p.frac == nil || p.frac.Sign() == 0) }

// components writes |ns| as up to three units starting at lead (minutes,
// hours or days); it also returns the lead the rounded value calls for.
func (s Spec) components(ns decimal, lead int) (string, int) {
	if lead == ladderDays {
		mins := ns.quanta(durLadder[ladderMinutes].ns, 0)
		d, rem := new(big.Int).QuoRem(mins, big.NewInt(24*60), new(big.Int))
		h, m := new(big.Int).QuoRem(rem, big.NewInt(60), new(big.Int))

		return s.renderParts([]part{{v: d, label: "d"}, {v: h, label: "h"}, {v: m, label: "m"}}), lead
	}

	dec, ok := s.Decimals()
	if !ok {
		dec = 0
	}

	secs, frac := new(big.Int).QuoRem(ns.quanta(1, 9-dec), pow10(dec), new(big.Int))
	mins, sec := new(big.Int).QuoRem(secs, big.NewInt(60), new(big.Int))
	secPart := part{v: sec, frac: frac, dec: dec, label: "s"}

	if lead == ladderMinutes {
		next := lead
		if mins.Cmp(big.NewInt(60)) >= 0 {
			next = ladderHours
		}

		return s.renderParts([]part{{v: mins, label: "m"}, secPart}), next
	}

	h, m := new(big.Int).QuoRem(mins, big.NewInt(60), new(big.Int))

	next := lead
	if h.Cmp(big.NewInt(24)) >= 0 {
		next = ladderDays
	}

	return s.renderParts([]part{{v: h, label: "h"}, {v: m, label: "m"}, secPart}), next
}

// renderParts drops trailing zero components and writes the rest: the
// leading one unpadded, the others with two digits ("1h 00m 03s").
func (s Spec) renderParts(parts []part) string {
	for len(parts) > 1 && parts[len(parts)-1].isZero() {
		parts = parts[:len(parts)-1]
	}

	out := make([]string, len(parts))

	for i, p := range parts {
		t := p.v.String()

		switch {
		case i == 0 && s.Grouping():
			t = s.loc.group(t)
		case i > 0:
			t = two(p.v)
		}

		if p.frac != nil && p.dec > 0 {
			f := p.frac.String()
			t += s.loc.Decimal + strings.Repeat("0", p.dec-len(f)) + f
		}

		out[i] = t + p.label
	}

	return strings.Join(out, " ")
}

func (s Spec) clock(ns decimal) string {
	dec, fixed := s.Decimals()
	if !fixed {
		dec = clockDecimals
	}

	count := ns.quanta(1, 9-dec)
	secs, frac := new(big.Int).QuoRem(count, pow10(dec), new(big.Int))
	mins, sec := new(big.Int).QuoRem(secs, big.NewInt(60), new(big.Int))
	h, m := new(big.Int).QuoRem(mins, big.NewInt(60), new(big.Int))

	hours := h.String()
	if s.Grouping() {
		hours = s.loc.group(hours)
	}

	out := hours + ":" + two(m) + ":" + two(sec)
	if dec == 0 {
		return out
	}

	f := frac.String()
	f = strings.Repeat("0", dec-len(f)) + f

	if !fixed {
		f = strings.TrimRight(f, "0")
	}

	if f == "" {
		return out
	}

	return out + s.loc.Decimal + f
}

func two(v *big.Int) string {
	t := v.String()
	if len(t) < 2 {
		return "0" + t
	}

	return t
}
