package colstyle

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	// Version is the saved form's version; Decode reads newer versions as
	// far as it knows them.
	Version = 1
)

// ErrTooLarge reports a record over MaxBytes, or a column name over
// MaxNameBytes.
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
// newest is always kept. A column name over MaxNameBytes is refused with
// ErrTooLarge and s returned unchanged.
func (s Styles) With(column string, st Style) (out Styles, dropped []string, err error) {
	if len(column) > MaxNameBytes {
		return s, nil, fmt.Errorf("%w: column name of %d bytes exceeds %d", ErrTooLarge, len(column), MaxNameBytes)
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
	// MaxNameBytes plus a few dozen bytes, so the newest always fits).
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
//	{"v":1,"columns":[{"name":"total","format":{"kind":"currency"},
//	  "align":"right","background":{"kind":"percentiles"}}]}
//
// A TIMESTAMP column's format may name a zone: {"kind":"brdate",
// "zone":"America/Sao_Paulo"}; "local" is the Mac's, and no zone is UTC.
// Columns are oldest-set first. Unknown fields are ignored; an unknown
// format, zone, alignment or background drops that part of that column
// only. The retired {"kind":"localtime"} reads as {"zone":"local"}.
// Forward compatibility has a limit: a newer bqui's options that this
// version does not know are dropped when it saves the record again, and a
// newer kind it does not know resets that part of the column.
type savedRecord struct {
	V       int           `json:"v"`
	Columns []savedColumn `json:"columns"`
}

type savedColumn struct {
	Name       string      `json:"name"`
	Format     *Format     `json:"format,omitempty"`
	Align      Align       `json:"align,omitempty"`
	Background *Background `json:"background,omitempty"`
}

// Encode returns the saved form of s. A record over MaxBytes is an
// ErrTooLarge error.
func Encode(s Styles) ([]byte, error) {
	rec := savedRecord{V: Version, Columns: make([]savedColumn, 0, len(s.entries))}

	for _, e := range s.entries {
		c := savedColumn{Name: e.Column, Align: e.Style.Align}
		if e.Style.Format != (Format{}) {
			f := e.Style.Format
			c.Format = &f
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

func (c savedColumn) style() (Style, []string) {
	var (
		st    Style
		notes []string
	)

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

// legacyLocalTime is the saved name of the Local Time format, which
// showed a TIMESTAMP in the Mac's zone; it reads as Default in ZoneLocal.
const legacyLocalTime FormatKind = "localtime"

// format reads the column's saved format: an unknown kind or zone drops
// that part only.
func (c savedColumn) format() (Format, []string) {
	var (
		f     Format
		notes []string
	)

	switch _, ok := lookup(c.Format.Kind); {
	case c.Format.Kind == legacyLocalTime:
		f.Zone = ZoneLocal
	case ok:
		f.Kind = c.Format.Kind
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

	return f, notes
}
