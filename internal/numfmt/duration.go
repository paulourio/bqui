package numfmt

import (
	"math/big"
	"math/bits"
	"strconv"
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

// quantaU64 computes quanta(q, qexp) in uint64 when d fits without big.Int.
func (d decimal) quantaU64(q int64, qexp int) (uint64, bool) {
	if d.big != nil {
		return 0, false
	}

	uq := uint64(q) //nolint:gosec // q > 0
	e := d.exp - qexp

	if e >= 0 {
		if d.small == 0 {
			return 0, true
		}

		if e >= len(pow10U64) {
			return 0, false
		}

		hi, lo := bits.Mul64(d.small, pow10U64[e])
		if hi >= uq {
			return 0, false
		}

		quo, rem := bits.Div64(hi, lo, uq)
		if rem >= uq-rem {
			quo++
			if quo == 0 {
				return 0, false
			}
		}

		return quo, true
	}

	if -e >= len(pow10U64) {
		return 0, true
	}

	dhi, dlo := bits.Mul64(uq, pow10U64[-e])
	if dhi == 0 {
		quo, rem := d.small/dlo, d.small%dlo
		if rem >= dlo-rem {
			quo++
		}

		return quo, true
	}

	// The divisor is at least 2^64 > |d|: the quotient is 0, or 1 when
	// 2|d| reaches the divisor (half away from zero). Add64 returns the
	// low word first and the carry second.
	rlo, rhi := bits.Add64(d.small, d.small, 0)
	if rhi > dhi || (rhi == dhi && rlo >= dlo) {
		return 1, true
	}

	return 0, true
}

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
	if abs, ok := ns.floorAbsU64(); ok {
		i := 0
		for i < top && abs >= uint64(durLadder[i+1].ns) { //nolint:gosec // ns > 0
			i++
		}

		return i
	}

	abs := ns.floorAbs()

	i := 0
	for i < top && abs.Cmp(big.NewInt(durLadder[i+1].ns)) >= 0 {
		i++
	}

	return i
}

func mulUnit(d decimal, u int64) decimal {
	if d.big == nil {
		if hi, lo := bits.Mul64(d.small, uint64(u)); hi == 0 { //nolint:gosec // u > 0
			return decimal{neg: d.neg, small: lo, exp: d.exp}
		}
	}

	return decimalFromBig(d.neg, new(big.Int).Mul(d.bigInt(), big.NewInt(u)), d.exp)
}

func (s Spec) duration(d decimal) (string, bool) {
	ns := mulUnit(d, unitNanos[s.unit])
	neg := ns.negative()

	if ns.intDigits() > MaxIntegerDigits {
		// Beyond about 10^26 days: days in scientific notation, which
		// keeps Units and Clock within MaxOutputBytes.
		text, _, remNeg := s.oneUnit(ns, ladderDays, ladderDays, neg)

		return text, remNeg
	}

	switch s.style {
	case Clock:
		return s.clock(ns, neg)
	case Compact:
		i := ladderIndex(ns, ladderDays)
		if s.pinned {
			i = min(max(s.pin, 0), ladderDays)
		}

		text, _, remNeg := s.oneUnit(ns, i, ladderDays, neg)

		return text, remNeg
	default:
		return s.units(ns, neg)
	}
}

// oneUnit writes |ns| in ladder step i, moving up while rounding carries
// to the next step (up to top). It returns the text, the step used, and
// whether the caller still needs to apply the negative sign.
func (s Spec) oneUnit(ns decimal, i, top int, neg bool) (string, int, bool) {
	if ns.isZero() {
		return s.zero(durLadder[ladderSeconds].label), ladderSeconds, false
	}

	for {
		u := durLadder[i]

		places, fixed := s.Decimals()
		if !fixed {
			places = durDigits - 1 - unitOrder(ns, u.ns)
		}

		var r decimal
		if q, ok := ns.quantaU64(u.ns, -places); ok {
			r = decimal{small: q, exp: -places}
		} else {
			r = decimalFromBig(false, ns.quanta(u.ns, -places), -places)
		}

		sciFrac := places

		if !fixed {
			r = r.trimFrac()
			places, sciFrac = r.fracDigits(), -1
		}

		if !s.pinned && i < top && carriesTo(r, u.next) {
			// Rounding reached the next unit: carry the rounded value, so
			// 59.95s reads "1m" and not "0.999m".
			ns = mulUnit(decimal{neg: ns.neg, small: r.small, big: r.big, exp: r.exp}, u.ns)
			i++

			continue
		}

		if places > MaxDecimals {
			return s.sci(r, -1) + u.label, i, neg // far below 1 ns
		}

		out, remNeg := s.posSigned(r, places, sciFrac, "", u.label, neg)

		return out, i, remNeg
	}
}

// carriesTo reports whether |r| rounded down is at least next (> 0), that
// is, whether rounding carried r into the next unit.
func carriesTo(r decimal, next int64) bool {
	if ip, ok := r.floorAbsU64(); ok {
		return ip >= uint64(next) //nolint:gosec // next > 0
	}

	return r.floorAbs().Cmp(big.NewInt(next)) >= 0
}

func (s Spec) zero(label string) string {
	if n, ok := s.Decimals(); ok && n > 0 {
		var buf [MaxOutputBytes]byte
		need := 1 + len(s.loc.Decimal) + n + len(label)
		if need <= len(buf) {
			b := append(buf[:0], '0')
			b = append(b, s.loc.Decimal...)
			for range n {
				b = append(b, '0')
			}

			b = append(b, label...)

			return string(b)
		}

		return "0" + s.loc.Decimal + strings.Repeat("0", n) + label
	}

	return "0" + label
}

// unitOrder is floor(log10(|ns| / unit)) for a non-zero ns: the order
// of ns less that of unit, or one below when |ns| < unit·10^o.
func unitOrder(ns decimal, unit int64) int {
	if ns.big == nil {
		uu := uint64(unit) //nolint:gosec // unit > 0
		o := ns.order() - (digitsU64(uu) - 1)
		e := ns.exp - o

		if e >= 0 && e < len(pow10U64) {
			hi, lo := bits.Mul64(ns.small, pow10U64[e])
			if hi == 0 && lo < uu {
				o--
			}

			return o
		}

		if e < 0 && -e < len(pow10U64) {
			rhi, rlo := bits.Mul64(uu, pow10U64[-e])
			if rhi > 0 || ns.small < rlo {
				o--
			}

			return o
		}
	}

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

func (s Spec) units(ns decimal, neg bool) (string, bool) {
	var underMinute bool
	if ip, ok := ns.floorAbsU64(); ok {
		underMinute = ip < uint64(durLadder[ladderMinutes].ns) //nolint:gosec // a ladder step is positive
	} else {
		underMinute = ns.floorAbs().Cmp(big.NewInt(durLadder[ladderMinutes].ns)) < 0
	}

	if underMinute {
		text, i, remNeg := s.oneUnit(ns, ladderIndex(ns, ladderSeconds), ladderSeconds+1, neg)
		if i <= ladderSeconds {
			return text, remNeg
		}
	}

	lead := ladderIndex(ns, ladderDays)
	lead = max(lead, ladderMinutes)

	if text, next, ok := s.componentsU64(ns, lead, neg); ok {
		if next != lead {
			if text2, _, ok2 := s.componentsU64(ns, next, neg); ok2 {
				return text2, false
			}

			text, _ = s.components(ns, next)

			return text, neg
		}

		return text, false
	}

	text, next := s.components(ns, lead)
	if next != lead {
		text, _ = s.components(ns, next) // rounding reached a larger unit
	}

	return text, neg
}

type partU64 struct {
	v       uint64
	frac    uint64
	hasFrac bool
	dec     int
	label   string
}

func (p partU64) isZero() bool { return p.v == 0 && (!p.hasFrac || p.frac == 0) }

func (s Spec) componentsU64(ns decimal, lead int, neg bool) (string, int, bool) {
	if lead == ladderDays {
		mins, ok := ns.quantaU64(durLadder[ladderMinutes].ns, 0)
		if !ok {
			return "", 0, false
		}

		d, rem := mins/(24*60), mins%(24*60)
		h, m := rem/60, rem%60
		parts := [3]partU64{{v: d, label: "d"}, {v: h, label: "h"}, {v: m, label: "m"}}
		text, ok := s.renderPartsU64(parts[:], neg)

		return text, lead, ok
	}

	dec, ok := s.Decimals()
	if !ok {
		dec = 0
	}

	if dec >= len(pow10U64) {
		return "", 0, false
	}

	q, ok := ns.quantaU64(1, 9-dec)
	if !ok {
		return "", 0, false
	}

	scale := pow10U64[dec]
	secs, frac := q/scale, q%scale
	mins, sec := secs/60, secs%60
	secPart := partU64{v: sec, frac: frac, hasFrac: true, dec: dec, label: "s"}

	if lead == ladderMinutes {
		next := lead
		if mins >= 60 {
			next = ladderHours
		}

		parts := [2]partU64{{v: mins, label: "m"}, secPart}
		text, rendered := s.renderPartsU64(parts[:], neg)

		return text, next, rendered
	}

	h, m := mins/60, mins%60
	next := lead
	if h >= 24 {
		next = ladderDays
	}

	parts := [3]partU64{{v: h, label: "h"}, {v: m, label: "m"}, secPart}
	text, ok := s.renderPartsU64(parts[:], neg)

	return text, next, ok
}

func (s Spec) renderPartsU64(parts []partU64, neg bool) (string, bool) {
	for len(parts) > 1 && parts[len(parts)-1].isZero() {
		parts = parts[:len(parts)-1]
	}

	var buf [MaxOutputBytes + 32]byte

	parens := s.neg == Parens
	dst := appendSignOpen(buf[:0], neg, parens)

	for i, p := range parts {
		var ok bool
		if dst, ok = s.appendPartU64(dst, p, i); !ok {
			return "", false
		}
	}

	dst, ok := appendSignClose(dst, neg && parens)
	if !ok {
		return "", false
	}

	return string(dst), true
}

// appendPartU64 appends part i of a Units duration: a space before every
// part but the first, the value (grouped when it leads, two digits when it
// follows), its fraction and its label. It fails rather than grow dst past
// its capacity.
func (s Spec) appendPartU64(dst []byte, p partU64, i int) ([]byte, bool) {
	if i > 0 {
		if len(dst)+1 > cap(dst) {
			return dst, false
		}

		dst = append(dst, ' ')
	}

	var raw [20]byte

	digits := strconv.AppendUint(raw[:0], p.v, 10)
	switch {
	case i == 0 && s.Grouping():
		var ok bool
		if dst, ok = s.loc.appendGroupBytes(dst, digits); !ok {
			return dst, false
		}
	case i > 0 && len(digits) < 2:
		if len(dst)+2 > cap(dst) {
			return dst, false
		}

		dst = append(dst, '0')
		dst = append(dst, digits...)
	default:
		if len(dst)+len(digits) > cap(dst) {
			return dst, false
		}

		dst = append(dst, digits...)
	}

	if p.hasFrac && p.dec > 0 {
		f := strconv.AppendUint(raw[:0], p.frac, 10)
		if len(dst)+len(s.loc.Decimal)+p.dec > cap(dst) {
			return dst, false
		}

		dst = append(dst, s.loc.Decimal...)
		for range p.dec - len(f) {
			dst = append(dst, '0')
		}

		dst = append(dst, f...)
	}

	if len(dst)+len(p.label) > cap(dst) {
		return dst, false
	}

	return append(dst, p.label...), true
}

// appendSignOpen appends the start of a negative sign to dst: "(" when
// parens, "-" otherwise. It appends nothing when !neg.
func appendSignOpen(dst []byte, neg, parens bool) []byte {
	switch {
	case !neg:
		return dst
	case parens:
		return append(dst, '(')
	default:
		return append(dst, '-')
	}
}

// appendSignClose appends the ")" of a parenthesized negative when parens
// is true. It fails rather than grow dst past its capacity.
func appendSignClose(dst []byte, parens bool) ([]byte, bool) {
	if !parens {
		return dst, true
	}

	if len(dst)+1 > cap(dst) {
		return dst, false
	}

	return append(dst, ')'), true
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

func (s Spec) clock(ns decimal, neg bool) (string, bool) {
	dec, fixed := s.Decimals()
	if !fixed {
		dec = clockDecimals
	}

	if dec < len(pow10U64) {
		if count, ok := ns.quantaU64(1, 9-dec); ok {
			if out, ok := s.clockU64(count, dec, fixed, neg); ok {
				return out, false
			}
		}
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
		return out, neg
	}

	f := frac.String()
	f = strings.Repeat("0", dec-len(f)) + f

	if !fixed {
		f = strings.TrimRight(f, "0")
	}

	if f == "" {
		return out, neg
	}

	return out + s.loc.Decimal + f, neg
}

func (s Spec) clockU64(count uint64, dec int, fixed, neg bool) (string, bool) {
	scale := pow10U64[dec]
	secs, frac := count/scale, count%scale
	mins, sec := secs/60, secs%60
	h, m := mins/60, mins%60

	var (
		buf [MaxOutputBytes + 32]byte
		raw [20]byte
	)

	parens := s.neg == Parens
	dst := appendSignOpen(buf[:0], neg, parens)

	hDigits := strconv.AppendUint(raw[:0], h, 10)
	if s.Grouping() {
		var ok bool
		if dst, ok = s.loc.appendGroupBytes(dst, hDigits); !ok {
			return "", false
		}
	} else {
		if len(dst)+len(hDigits) > cap(buf) {
			return "", false
		}

		dst = append(dst, hDigits...)
	}

	if len(dst)+6 > cap(buf) {
		return "", false
	}

	dst = append(dst, ':', byte('0'+m/10), byte('0'+m%10), ':', byte('0'+sec/10), byte('0'+sec%10))

	dst, ok := s.appendClockFrac(dst, frac, dec, fixed)
	if ok {
		dst, ok = appendSignClose(dst, neg && parens)
	}

	if !ok {
		return "", false
	}

	return string(dst), true
}

// appendClockFrac appends the dec fraction digits frac of a clock's
// seconds, zero-padded on the left and, unless fixed, with trailing zeros
// trimmed. It fails rather than grow dst past its capacity.
func (s Spec) appendClockFrac(dst []byte, frac uint64, dec int, fixed bool) ([]byte, bool) {
	if dec <= 0 {
		return dst, true
	}

	var fracBuf, padded [20]byte

	f := strconv.AppendUint(fracBuf[:0], frac, 10)
	lead := dec - len(f)
	for k := range lead {
		padded[k] = '0'
	}

	copy(padded[lead:], f)
	fp := padded[:dec]
	if !fixed {
		for len(fp) > 0 && fp[len(fp)-1] == '0' {
			fp = fp[:len(fp)-1]
		}
	}

	if len(fp) == 0 {
		return dst, true
	}

	if len(dst)+len(s.loc.Decimal)+len(fp) > cap(dst) {
		return dst, false
	}

	dst = append(dst, s.loc.Decimal...)

	return append(dst, fp...), true
}

func two(v *big.Int) string {
	t := v.String()
	if len(t) < 2 {
		return "0" + t
	}

	return t
}
