// Package datefmt writes dates and times from Unicode (CLDR) date
// patterns such as "d 'de' MMMM 'de' yyyy" or a Mac's medium style,
// "MMM d, y 'at' h:mm:ss a", with the month and weekday names of a
// language, and writes how long ago an instant was ("3 h ago").
//
// A pattern is compiled once and then renders any time without parsing.
// Inputs are bounded: a pattern by MaxPatternBytes and each name by
// MaxNameBytes, so a rendered text is at most a few KiB.
//
// It is UI-agnostic and tested on Linux.
package datefmt

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits on inputs.
const (
	// MaxPatternBytes caps a pattern. CLDR's longest full-style patterns
	// are about 40 bytes.
	MaxPatternBytes = 128
	// MaxNameBytes caps a month or weekday name or an AM/PM marker.
	MaxNameBytes = 64
	// maxField caps the letters of one field ("SSSSSSSSS" is nine).
	maxField = 9
)

// ErrPattern reports a pattern or set of names that cannot be used.
var ErrPattern = errors.New("datefmt: invalid pattern")

// Names are the words a language writes dates with.
type Names struct {
	Months      [12]string // "January"
	ShortMonths [12]string // "Jan"
	Weekdays    [7]string  // Sunday first: "Sunday"
	ShortDays   [7]string  // "Sun"
	AM, PM      string
}

// English is en-US.
var English = Names{
	Months: [12]string{
		"January", "February", "March", "April", "May", "June",
		"July", "August", "September", "October", "November", "December",
	},
	ShortMonths: [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
	Weekdays:    [7]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
	ShortDays:   [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
	AM:          "AM",
	PM:          "PM",
}

// Portuguese is pt-BR. The short months have no trailing dot ("mar", not
// CLDR's "mar."), the form Brazilian reports write as "mar/2024".
var Portuguese = Names{
	Months: [12]string{
		"janeiro", "fevereiro", "março", "abril", "maio", "junho",
		"julho", "agosto", "setembro", "outubro", "novembro", "dezembro",
	},
	ShortMonths: [12]string{"jan", "fev", "mar", "abr", "mai", "jun", "jul", "ago", "set", "out", "nov", "dez"},
	Weekdays: [7]string{
		"domingo", "segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira", "sábado",
	},
	ShortDays: [7]string{"dom", "seg", "ter", "qua", "qui", "sex", "sáb"},
	AM:        "AM",
	PM:        "PM",
}

// Validate reports whether every name is set, valid UTF-8 and at most
// MaxNameBytes; the error wraps ErrPattern.
func (n *Names) Validate() error {
	all := make([]string, 0, 12+12+7+7+2)
	all = append(all, n.Months[:]...)
	all = append(all, n.ShortMonths[:]...)
	all = append(all, n.Weekdays[:]...)
	all = append(all, n.ShortDays[:]...)
	all = append(all, n.AM, n.PM)

	for _, s := range all {
		switch {
		case s == "":
			return fmt.Errorf("%w: empty name", ErrPattern)
		case len(s) > MaxNameBytes:
			return fmt.Errorf("%w: name of %d bytes exceeds %d", ErrPattern, len(s), MaxNameBytes)
		case !utf8.ValidString(s) || strings.ContainsAny(s, "\r\n\t"):
			return fmt.Errorf("%w: name %q is not one line of UTF-8", ErrPattern, s)
		}
	}

	return nil
}

// field is one compiled piece of a pattern: a literal, or a letter
// repeated n times.
type field struct {
	letter byte // 0 for a literal
	n      int
	lit    string
}

// Pattern is a compiled date pattern. The zero Pattern writes nothing.
type Pattern struct {
	fields  []field
	hasZone bool
}

// Compile reads a Unicode date pattern. It knows the letters a Mac's
// short to full styles use: era G; years y, u; months M, L; day d;
// weekdays E, c, e (three letters or more); AM/PM a, b, B; hours h, H, k,
// K; minutes m; seconds s; fractions S; zones z, Z, O, v, V, x, X.
// Text in single quotes is literal (two quotes in a row write one), as
// is every other character but an ASCII letter. Other letters fail with
// ErrPattern.
func Compile(pattern string) (Pattern, error) {
	if len(pattern) > MaxPatternBytes {
		return Pattern{}, fmt.Errorf("%w: %d bytes exceed %d", ErrPattern, len(pattern), MaxPatternBytes)
	}

	if !utf8.ValidString(pattern) {
		return Pattern{}, fmt.Errorf("%w: %q is not UTF-8", ErrPattern, pattern)
	}

	var (
		p   Pattern
		lit strings.Builder
	)

	flush := func() {
		if lit.Len() > 0 {
			p.fields = append(p.fields, field{lit: lit.String()})
			lit.Reset()
		}
	}

	for i := 0; i < len(pattern); {
		c := pattern[i]

		switch {
		case c == '\'':
			end, text, err := quoted(pattern, i)
			if err != nil {
				return Pattern{}, err
			}

			lit.WriteString(text)
			i = end
		case isLetter(c):
			f, err := letterField(pattern, i)
			if err != nil {
				return Pattern{}, err
			}

			flush()
			p.fields = append(p.fields, f)
			p.hasZone = p.hasZone || strings.IndexByte("zZOvVxX", c) >= 0
			i += f.n
		default:
			lit.WriteByte(c)
			i++
		}
	}

	flush()

	return p, nil
}

// MustCompile is Compile for the package's fixed patterns; it panics on
// an invalid one, which the tests catch.
func MustCompile(pattern string) Pattern {
	p, err := Compile(pattern)
	if err != nil {
		panic(err)
	}

	return p
}

// letterField reads the run of one letter starting at pattern[i].
func letterField(pattern string, i int) (field, error) {
	c, j := pattern[i], i
	for j < len(pattern) && pattern[j] == c {
		j++
	}

	n := j - i
	if n > maxField {
		return field{}, fmt.Errorf("%w: %d %q in %q", ErrPattern, n, c, pattern)
	}

	if !known(c, n) {
		return field{}, fmt.Errorf("%w: field %q in %q", ErrPattern, pattern[i:j], pattern)
	}

	return field{letter: c, n: n}, nil
}

// quoted reads the quoted text that starts with the quote at pattern[i];
// it returns the index after it and the text. Two quotes in a row are one.
func quoted(pattern string, i int) (int, string, error) {
	if i+1 < len(pattern) && pattern[i+1] == '\'' {
		return i + 2, "'", nil
	}

	var b strings.Builder

	for j := i + 1; j < len(pattern); j++ {
		if pattern[j] != '\'' {
			b.WriteByte(pattern[j])

			continue
		}

		if j+1 < len(pattern) && pattern[j+1] == '\'' {
			b.WriteByte('\'')
			j++

			continue
		}

		return j + 1, b.String(), nil
	}

	return 0, "", fmt.Errorf("%w: unclosed quote in %q", ErrPattern, pattern)
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// known reports whether n letters c are a field Render writes.
func known(c byte, n int) bool {
	switch c {
	case 'G', 'y', 'u', 'M', 'L', 'd', 'E', 'a', 'b', 'B', 'h', 'H', 'k', 'K', 'm', 's', 'S',
		'z', 'Z', 'O', 'v', 'V', 'x', 'X':
		return true
	case 'c', 'e': // numeric weekdays (one or two letters) are not used by Mac styles
		return n >= 3
	}

	return false
}

// HasZone reports whether the pattern writes a time zone.
func (p Pattern) HasZone() bool { return p.hasZone }

// Format writes t, in its own location, with names n.
func (p Pattern) Format(t time.Time, n *Names) string {
	var buf [64]byte

	return string(p.Append(buf[:0], t, n))
}

// Append appends t written with names n to dst.
func (p Pattern) Append(dst []byte, t time.Time, n *Names) []byte {
	for _, f := range p.fields {
		if f.letter == 0 {
			dst = append(dst, f.lit...)

			continue
		}

		dst = appendField(dst, f, t, n)
	}

	return dst
}

func appendField(dst []byte, f field, t time.Time, n *Names) []byte {
	switch f.letter {
	case 'G':
		if t.Year() <= 0 {
			return append(dst, "BC"...)
		}

		return append(dst, "AD"...)
	case 'y':
		y := t.Year()
		if y <= 0 {
			y = 1 - y
		}

		if f.n == 2 {
			return pad(dst, y%100, 2)
		}

		return pad(dst, y, f.n)
	case 'u':
		return pad(dst, t.Year(), f.n)
	case 'M', 'L':
		return appendName(dst, f.n, int(t.Month()), n.ShortMonths[t.Month()-1], n.Months[t.Month()-1])
	case 'd':
		return pad(dst, t.Day(), f.n)
	case 'E', 'c', 'e':
		wd := t.Weekday()
		if f.n == 4 {
			return append(dst, n.Weekdays[wd]...)
		}

		if f.n >= 5 {
			return appendFirstRune(dst, n.Weekdays[wd])
		}

		return append(dst, n.ShortDays[wd]...)
	case 'a', 'b', 'B':
		if t.Hour() < 12 {
			return append(dst, n.AM...)
		}

		return append(dst, n.PM...)
	case 'h':
		h := t.Hour() % 12
		if h == 0 {
			h = 12
		}

		return pad(dst, h, f.n)
	case 'H':
		return pad(dst, t.Hour(), f.n)
	case 'k':
		h := t.Hour()
		if h == 0 {
			h = 24
		}

		return pad(dst, h, f.n)
	case 'K':
		return pad(dst, t.Hour()%12, f.n)
	case 'm':
		return pad(dst, t.Minute(), f.n)
	case 's':
		return pad(dst, t.Second(), f.n)
	case 'S':
		var digits [9]byte
		ns := t.Nanosecond()
		for k := 8; k >= 0; k-- {
			digits[k] = byte('0' + ns%10)
			ns /= 10
		}

		return append(dst, digits[:f.n]...)
	default: // zones
		return appendZone(dst, f, t)
	}
}

// appendName writes a month: one or two letters as a number, three as
// the short name, four as the full name, five as its first letter.
func appendName(dst []byte, n, num int, short, full string) []byte {
	switch {
	case n <= 2:
		return pad(dst, num, n)
	case n == 3:
		return append(dst, short...)
	case n == 4:
		return append(dst, full...)
	default:
		return appendFirstRune(dst, full)
	}
}

func appendFirstRune(dst []byte, s string) []byte {
	_, size := utf8.DecodeRuneInString(s)

	return append(dst, s[:size]...)
}

// appendZone writes the zone: its abbreviation ("UTC", "-03", "EST") for
// z, O, v and V; the offset as "-03:00" (or "Z" for X) for three or more
// x or X letters; otherwise "-0300".
func appendZone(dst []byte, f field, t time.Time) []byte {
	switch f.letter {
	case 'x':
		if f.n >= 3 {
			return t.AppendFormat(dst, "-07:00")
		}

		return t.AppendFormat(dst, "-0700")
	case 'X':
		if f.n >= 3 {
			return t.AppendFormat(dst, "Z07:00")
		}

		return t.AppendFormat(dst, "Z0700")
	case 'Z':
		return t.AppendFormat(dst, "-0700")
	default:
		return t.AppendFormat(dst, "MST")
	}
}

// pad writes v with at least width digits; a negative v keeps its sign
// ahead of the zeros.
func pad(dst []byte, v, width int) []byte {
	if v < 0 {
		dst = append(dst, '-')
		v = -v
	}

	if v >= 0 && v < 100 && width <= 2 { // days, hours, minutes, seconds
		if v >= 10 || width == 2 {
			dst = append(dst, byte('0'+v/10))
		}

		return append(dst, byte('0'+v%10))
	}

	var raw [20]byte
	s := strconv.AppendInt(raw[:0], int64(v), 10)
	for range width - len(s) {
		dst = append(dst, '0')
	}

	return append(dst, s...)
}
