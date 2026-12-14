package colstyle

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits on a query's saved column styles.
const (
	// MaxColumns caps the styled columns of one query; setting another
	// drops the column styled longest ago.
	MaxColumns = 256
	// MaxBytes caps one encoded record.
	MaxBytes = 16 << 10
	// MaxNameBytes caps a column name that can be styled.
	MaxNameBytes = 1024
	// MaxTitleBytes caps a column's title (its new name).
	MaxTitleBytes = 256
	// Version is the saved form's version; Decode reads newer versions as
	// far as it knows them.
	Version = 1
)

// ErrTooLarge reports a record over MaxBytes, or a column name over
// MaxNameBytes or not valid UTF-8 (which JSON would not keep).
var ErrTooLarge = errors.New("column styles too large")

// Entry is one styled column.
type Entry struct {
	Column string
	Style  Style
}

// Styles holds the column styles of one query or table, oldest-set
// first. The zero value holds none. It is immutable: With returns a new
// value.
type Styles struct {
	entries []Entry
}

// Get returns the style of a column (the zero Style when unstyled).
func (s Styles) Get(column string) Style {
	if i := s.index(column); i >= 0 {
		return s.entries[i].Style
	}

	return Style{}
}

// Title is what a column is called: its title when renamed, else its
// name.
func (s Styles) Title(column string) string {
	if t := s.Get(column).Title; t != "" {
		return t
	}

	return column
}

// Len is the number of styled columns.
func (s Styles) Len() int { return len(s.entries) }

// Entries returns the styled columns, oldest-set first.
func (s Styles) Entries() []Entry { return slices.Clone(s.entries) }

func (s Styles) index(column string) int {
	return slices.IndexFunc(s.entries, func(e Entry) bool { return e.Column == column })
}

// With returns s with column set to st, as the newest entry; the zero
// Style removes it. Past MaxColumns, or when the saved record would pass
// MaxBytes, the oldest entries are dropped and named in dropped; the
// newest is always kept. A column name over MaxNameBytes or not valid
// UTF-8, or a title over MaxTitleBytes, is refused with ErrTooLarge and s
// returned unchanged.
func (s Styles) With(column string, st Style) (out Styles, dropped []string, err error) {
	if err := checkName(column); err != nil {
		return s, nil, err
	}

	if len(st.Title) > MaxTitleBytes {
		return s, nil, fmt.Errorf("%w: title of %d bytes exceeds %d", ErrTooLarge, len(st.Title), MaxTitleBytes)
	}

	es := slices.DeleteFunc(slices.Clone(s.entries), func(e Entry) bool { return e.Column == column })
	if !st.IsZero() {
		es = append(es, Entry{Column: column, Style: st})
	}

	if n := len(es) - MaxColumns; n > 0 {
		for _, e := range es[:n] {
			dropped = append(dropped, e.Column)
		}

		es = es[n:]
	}

	// Drop the oldest until the record fits (a column's entry is at most
	// MaxNameBytes and MaxTitleBytes, six times over when every byte is
	// escaped, plus a few dozen bytes: the newest always fits).
	for len(es) > 1 {
		if b, err := Encode(Styles{entries: es}); err == nil && len(b) <= MaxBytes {
			break
		}

		dropped = append(dropped, es[0].Column)
		es = es[1:]
	}

	return Styles{entries: es}, dropped, nil
}

// The saved form:
//
//	{"v":1,"columns":[{"name":"total","title":"Total (USD)",
//	  "format":{"kind":"currency"},"align":"right",
//	  "background":{"kind":"percentiles"}}]}
//
// A TIMESTAMP column's format may name a zone: {"kind":"brdate",
// "zone":"America/Sao_Paulo"}; "local" is the Mac's, and no zone is UTC.
// A numeric column's format may name a precision (0–6 decimals; omitted
// is Automatic): {"kind":"currency","precision":0}. An explicit 0 means
// no decimals; bqui before the Precision menu's 0 item read 0 as
// Automatic, so an older bqui shows such a column with the format's own
// decimals.
// Columns are oldest-set first. Unknown fields are ignored; an unknown
// format, zone, precision, alignment or background, or a title over
// MaxTitleBytes, drops that part of that column only. Retired kinds
// ("localtime", "ratio", "ratio2", "ratio4") decode to their replacement
// kind and option. Ratio with explicit decimals is still saved under a
// retired kind, {"kind":"ratio","precision":5}, so that an older bqui
// shows the same decimals (savedFormatOf).
// Forward compatibility has a limit: a newer bqui's options that this
// version does not know are dropped when it saves the record again, and a
// newer kind it does not know resets that part of the column.
type savedRecord struct {
	V       int           `json:"v"`
	Columns []savedColumn `json:"columns"`
}

type savedFormat struct {
	Kind      FormatKind `json:"kind"`
	Zone      Zone       `json:"zone,omitempty"`
	Precision *int       `json:"precision,omitempty"`
}

type savedColumn struct {
	Name       string       `json:"name"`
	Title      string       `json:"title,omitempty"`
	Format     *savedFormat `json:"format,omitempty"`
	Align      Align        `json:"align,omitempty"`
	Background *Background  `json:"background,omitempty"`
}

// Encode returns the saved form of s. A record over MaxBytes is an
// ErrTooLarge error.
func Encode(s Styles) ([]byte, error) {
	rec := savedRecord{V: Version, Columns: make([]savedColumn, 0, len(s.entries))}

	for _, e := range s.entries {
		if err := checkName(e.Column); err != nil {
			return nil, err
		}

		c := savedColumn{Name: e.Column, Title: e.Style.Title, Align: e.Style.Align}
		if e.Style.Format != (Format{}) {
			sf := savedFormatOf(e.Style.Format)
			c.Format = &sf
		}

		if e.Style.Background != (Background{}) {
			b := e.Style.Background
			c.Background = &b
		}

		rec.Columns = append(rec.Columns, c)
	}

	b, err := json.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("encode column styles: %w", err)
	}

	if len(b) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes of column styles exceed %d", ErrTooLarge, len(b), MaxBytes)
	}

	return b, nil
}

// checkName refuses a column name that cannot be saved and read back:
// over MaxNameBytes, or not valid UTF-8, which JSON replaces.
func checkName(column string) error {
	if len(column) > MaxNameBytes {
		return fmt.Errorf("%w: column name of %d bytes exceeds %d", ErrTooLarge, len(column), MaxNameBytes)
	}

	if !utf8.ValidString(column) {
		return fmt.Errorf("%w: column name %q is not valid UTF-8", ErrTooLarge, column)
	}

	return nil
}

// Decode reads a saved record. Input over MaxBytes or that is not a
// record is an error. Parts it cannot use (an unknown kind, a duplicate
// or over-long name, columns past MaxColumns) are skipped and described
// in notes for the caller to log.
func Decode(b []byte) (s Styles, notes []string, err error) {
	if len(b) > MaxBytes {
		return Styles{}, nil, fmt.Errorf("%w: %d bytes of column styles exceed %d", ErrTooLarge, len(b), MaxBytes)
	}

	var rec savedRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return Styles{}, nil, fmt.Errorf("decode column styles: %w", err)
	}

	if rec.V < 1 {
		return Styles{}, nil, fmt.Errorf("decode column styles: version %d", rec.V)
	}

	for _, c := range rec.Columns {
		st, cn := c.style()
		notes = append(notes, cn...)

		switch {
		case len(c.Name) > MaxNameBytes:
			notes = append(notes, fmt.Sprintf("column name of %d bytes exceeds %d", len(c.Name), MaxNameBytes))
		case s.index(c.Name) >= 0:
			// The last entry wins, as when the column is set again.
			notes = append(notes, fmt.Sprintf("column %q appears twice; the last is kept", c.Name))
			s.entries = slices.DeleteFunc(s.entries, func(e Entry) bool { return e.Column == c.Name })

			if !st.IsZero() {
				s.entries = append(s.entries, Entry{Column: c.Name, Style: st})
			}
		case !st.IsZero():
			s.entries = append(s.entries, Entry{Column: c.Name, Style: st})
		}
	}

	if len(s.entries) == 0 {
		s.entries = nil // one form for "no styles", so records compare equal
	}

	if n := len(s.entries) - MaxColumns; n > 0 {
		notes = append(notes, fmt.Sprintf("%d styled columns exceed %d; the oldest %d dropped", len(s.entries), MaxColumns, n))
		s.entries = s.entries[n:]
	}

	return s, notes, nil
}

// savedFormatOf is f's saved object. Ratio with explicit decimals is
// saved under a retired Ratio kind, so that a bqui before the Precision
// menu shows the same text: it reads "ratiofull" with a precision as at
// most that many decimals, but "ratio" with precision 1–6 as exactly that
// many. It ignores precision 0, so Ratio with 0 decimals is saved as
// "ratio2", the fewest fixed decimals it knows; Decode reads both back as
// Ratio with the saved precision.
func savedFormatOf(f Format) savedFormat {
	sf := savedFormat{Kind: f.Kind, Zone: f.Zone}

	dec, ok := f.Precision.Decimals()
	if !ok {
		return sf
	}

	sf.Precision = &dec

	switch {
	case f.Kind != FormatRatio:
	case dec == 0:
		sf.Kind = kindRatio2
	default:
		sf.Kind = kindRatio3
	}

	return sf
}

func (c savedColumn) style() (Style, []string) {
	var (
		st    Style
		notes []string
	)

	if t, err := CleanTitle(c.Name, c.Title); err != nil {
		notes = append(notes, fmt.Sprintf("column %q: %v", c.Name, err))
	} else {
		st.Title = t
	}

	if c.Format != nil {
		f, fn := c.format()
		st.Format = f
		notes = append(notes, fn...)
	}

	if knownAlign(c.Align) {
		st.Align = c.Align
	} else {
		notes = append(notes, fmt.Sprintf("column %q: unknown alignment %q", c.Name, c.Align))
	}

	if c.Background != nil {
		if knownBackground(c.Background.Kind) {
			st.Background = *c.Background
		} else {
			notes = append(notes, fmt.Sprintf("column %q: unknown background %q", c.Name, c.Background.Kind))
		}
	}

	return st, notes
}

// retired maps each retired saved kind to the format it reads as, for
// sidecars and chart picks alike: "localtime" showed a TIMESTAMP in the
// Mac's zone, and the Ratio kinds had fixed decimals before Precision.
var retired = map[FormatKind]Format{
	"localtime": {Zone: ZoneLocal},
	kindRatio2:  {Kind: FormatRatio, Precision: Decimals(2)},
	kindRatio3:  {Kind: FormatRatio, Precision: Decimals(3)},
	kindRatio4:  {Kind: FormatRatio, Precision: Decimals(4)},
}

// The retired Ratio kinds, which an older bqui shows with 2, 3 and 4
// fixed decimals.
const (
	kindRatio2 FormatKind = "ratio2"
	kindRatio3 FormatKind = "ratio"
	kindRatio4 FormatKind = "ratio4"
)

// RetiredFormat is the format the retired saved kind k reads as; ok is
// false for every other kind. A saved zone or precision next to k
// overrides the one it implies.
func RetiredFormat(k FormatKind) (f Format, ok bool) {
	f, ok = retired[k]

	return f, ok
}

// RetiredKind is the retired saved kind that reads as exactly f, for a
// saved form an older bqui must show the same; ok is false when no
// retired kind does.
func RetiredKind(f Format) (k FormatKind, ok bool) {
	for k, old := range retired {
		if old == f {
			return k, true
		}
	}

	return "", false
}

// format reads the column's saved format: an unknown kind, zone or
// precision drops that part only.
func (c savedColumn) format() (Format, []string) {
	var (
		f     Format
		notes []string
	)

	old, isRetired := RetiredFormat(c.Format.Kind)

	switch _, ok := lookup(c.Format.Kind); {
	case ok:
		f.Kind = c.Format.Kind
	case isRetired:
		f = old
	case c.Format.Kind != FormatDefault:
		notes = append(notes, fmt.Sprintf("column %q: unknown format %q", c.Name, c.Format.Kind))
	}

	switch {
	case c.Format.Zone == ZoneUTC:
	case knownZone(c.Format.Zone):
		f.Zone = c.Format.Zone
	default:
		notes = append(notes, fmt.Sprintf("column %q: unknown time zone %q", c.Name, c.Format.Zone))
	}

	switch {
	case c.Format.Precision == nil:
	case *c.Format.Precision >= 0 && *c.Format.Precision <= MaxPrecision:
		f.Precision = Decimals(*c.Format.Precision)
	default:
		notes = append(notes, fmt.Sprintf("column %q: unknown precision %d", c.Name, *c.Format.Precision))
	}

	return f, notes
}

// CleanTitle is the title to keep when the user renames column to title:
// one line (line breaks, tabs and other control characters become
// spaces) without leading or trailing spaces. It is "" (the column's own
// name) when title is blank or is the name. A title over MaxTitleBytes is
// refused with ErrTooLarge.
func CleanTitle(column, title string) (string, error) {
	title = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}

		return r
	}, title))

	if len(title) > MaxTitleBytes {
		return "", fmt.Errorf("%w: title of %d bytes exceeds %d", ErrTooLarge, len(title), MaxTitleBytes)
	}

	if title == column {
		return "", nil
	}

	return title, nil
}
