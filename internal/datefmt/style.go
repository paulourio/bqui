package datefmt

import "fmt"

// Style is how a region writes a date, a time and both together: a
// Mac's medium date and time styles with its language's names.
type Style struct {
	Date     Pattern // "MMM d, y"
	Time     Pattern // "h:mm:ss a"
	DateTime Pattern // "MMM d, y 'at' h:mm:ss a"
	Names    Names
	set      bool
}

// EnUS is the en-US medium style, used when the Mac's cannot be read.
var EnUS = Style{
	Date:     MustCompile("MMM d, y"),
	Time:     MustCompile("h:mm:ss a"),
	DateTime: MustCompile("MMM d, y 'at' h:mm:ss a"),
	Names:    English,
	set:      true,
}

// NewStyle compiles the three patterns of a region's style and checks its
// names; the error wraps ErrPattern.
func NewStyle(date, clock, dateTime string, names Names) (Style, error) {
	if err := names.Validate(); err != nil {
		return Style{}, err
	}

	st := Style{Names: names, set: true}

	for _, p := range []struct {
		dst *Pattern
		src string
	}{{&st.Date, date}, {&st.Time, clock}, {&st.DateTime, dateTime}} {
		c, err := Compile(p.src)
		if err != nil {
			return Style{}, err
		}

		if len(c.fields) == 0 {
			return Style{}, fmt.Errorf("%w: empty pattern", ErrPattern)
		}

		*p.dst = c
	}

	return st, nil
}

// OrEnUS is st, or EnUS for the zero Style.
func (st Style) OrEnUS() Style {
	if !st.set {
		return EnUS
	}

	return st
}
