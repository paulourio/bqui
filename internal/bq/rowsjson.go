package bq

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"
)

// ErrBadJSON is returned for malformed REST row JSON.
var ErrBadJSON = errors.New("bq: malformed row JSON")

// errSlow sends a row to the reference decoder (encoding/json, then
// DecodeRows' rules): anything the fast path does not handle exactly,
// including every error, so values and messages match DecodeRows.
var errSlow = errors.New("bq: row needs the reference decoder")

// maxJSONDepth matches encoding/json's nesting limit.
const maxJSONDepth = 10000

// RowDecoder decodes REST rows from their raw JSON into exactly the values
// DecodeRows produces, without building the generic map[string]any tree.
// It is immutable and safe for concurrent use.
type RowDecoder struct {
	invalid bool
	fields  []*bigquery.TableFieldSchema
	plan    []colPlan
}

// colPlan is a field's decoding rules, compiled once per schema.
type colPlan struct {
	typ      string
	repeated bool
	record   bool
	rangeTS  bool // RANGE<TIMESTAMP>: normalized like DecodeRows does
	children []colPlan
}

// NewRowDecoder compiles a decoder for fields.
func NewRowDecoder(fields []*bigquery.TableFieldSchema) *RowDecoder {
	if !validFields(fields) {
		return &RowDecoder{invalid: true}
	}
	return &RowDecoder{fields: fields, plan: compilePlan(fields)}
}

func compilePlan(fields []*bigquery.TableFieldSchema) []colPlan {
	plan := make([]colPlan, len(fields))

	for i, f := range fields {
		plan[i] = colPlan{
			typ:      f.Type,
			repeated: f.Mode == "REPEATED",
			record:   isRecord(f.Type),
			rangeTS:  f.Type == "RANGE" && f.RangeElementType != nil && f.RangeElementType.Type == "TIMESTAMP",
		}

		if plan[i].record {
			plan[i].children = compilePlan(f.Fields)
		}
	}

	return plan
}

// DecodeRowsJSON decodes a REST "rows" array; see RowDecoder.Decode,
// including its valid-JSON precondition.
func DecodeRowsJSON(fields []*bigquery.TableFieldSchema, raw []byte) ([][]any, error) {
	return NewRowDecoder(fields).Decode(raw)
}

// Decode decodes a JSON array of REST rows ([{"f":[{"v":...}]}, ...]);
// empty input and null are zero rows. Values and errors match
// json.Unmarshal into []*bigquery.TableRow followed by DecodeRows.
//
// Precondition: raw must already be valid JSON, as ParseRawPage
// (encoding/json over the whole body), EncodeRows and SplitRows chunks of
// those are. The fast path does not validate skipped values, so some
// invalid JSON (e.g. a missing comma inside an unknown key's value) is
// accepted instead of rejected. Decode never panics on any input.
func (d *RowDecoder) Decode(raw []byte) ([][]any, error) {
	s := &scanner{b: raw}

	switch s.peek() {
	case 0:
		if d.invalid {
			return nil, ErrBadRow
		}

		return [][]any{}, nil
	case 'n':
		if err := s.null(); err != nil {
			return nil, err
		}

		if err := s.end(); err != nil {
			return nil, err
		}

		if d.invalid {
			return nil, ErrBadRow
		}

		return [][]any{}, nil
	case '[':
		s.i++
	default:
		return nil, fmt.Errorf("%w: rows are not an array", ErrBadJSON)
	}

	if d.invalid {
		if !json.Valid(raw) {
			return nil, ErrBadJSON
		}

		return nil, ErrBadRow
	}

	out := [][]any{}
	if s.consume(']') {
		return out, s.end()
	}

	for i := 0; ; i++ {
		row, err := d.row(s)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}

		out = append(out, row)

		if s.consume(',') {
			continue
		}

		if s.consume(']') {
			return out, s.end()
		}

		return nil, fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
	}
}

// row decodes one row, falling back to the reference decoder for any row
// the fast path rejects.
func (d *RowDecoder) row(s *scanner) ([]any, error) {
	s.ws()
	start := s.i

	vals, err := d.fastRow(s)
	if err == nil {
		return vals, nil
	}

	s.i = start
	if err := s.skip(false); err != nil {
		return nil, err
	}

	return d.slowRow(s.b[start:s.i])
}

// slowRow is the reference decoder for one row's JSON.
func (d *RowDecoder) slowRow(span []byte) ([]any, error) {
	var r *bigquery.TableRow
	if err := json.Unmarshal(span, &r); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadJSON, err)
	}

	if r == nil {
		return nil, fmt.Errorf("%w: null row", ErrBadRow)
	}

	for _, c := range r.F {
		if c == nil {
			return nil, fmt.Errorf("%w: null cell", ErrBadRow)
		}
	}

	return decodeCells(d.fields, r.F, func(c *bigquery.TableCell) any { return c.V })
}

// fastRow decodes {"f": [cells]}. Top-level rows and cells are Go structs
// in the reference, so their keys match case-insensitively.
func (d *RowDecoder) fastRow(s *scanner) ([]any, error) {
	if !s.consume('{') {
		return nil, errSlow
	}

	var vals []any

	seen := false

	for first := true; ; first = false {
		k, done, err := s.nextKey(first)
		if err != nil {
			return nil, err
		}

		if done {
			break
		}

		if !foldsTo(k, 'f') {
			if err = s.skip(true); err != nil {
				return nil, err
			}

			continue
		}

		if seen {
			return nil, errSlow // duplicate keys: leave the merge rules to encoding/json
		}

		seen = true

		if vals, err = d.topCells(s); err != nil {
			return nil, err
		}
	}

	if !seen {
		return d.noCells(d.plan)
	}

	return vals, nil
}

// noCells is a row or RECORD value without cells.
func (*RowDecoder) noCells(plan []colPlan) ([]any, error) {
	if len(plan) != 0 {
		return nil, errSlow
	}

	return []any{}, nil
}

func (d *RowDecoder) topCells(s *scanner) ([]any, error) {
	switch s.peek() {
	case 'n':
		if err := s.null(); err != nil {
			return nil, err
		}

		return d.noCells(d.plan)
	case '[':
		s.i++
	default:
		return nil, errSlow
	}

	vals := make([]any, len(d.plan))

	n := 0
	for first := true; ; first = false {
		done, err := s.nextItem(first)
		if err != nil {
			return nil, err
		}

		if done {
			break
		}

		if n >= len(d.plan) {
			return nil, errSlow
		}

		if vals[n], err = d.topCell(s, &d.plan[n]); err != nil {
			return nil, err
		}

		n++
	}

	if n != len(d.plan) {
		return nil, errSlow
	}

	return vals, nil
}

// topCell decodes {"v": value}, "v" matched case-insensitively.
func (d *RowDecoder) topCell(s *scanner, col *colPlan) (any, error) {
	if !s.consume('{') {
		return nil, errSlow
	}

	return d.cellObject(s, col, topCell)
}

// cellKind says how a {"v": value} object is matched and decoded.
type cellKind int

const (
	topCell    cellKind = iota // struct in the reference: "v" or "V"; value is a field
	recordCell                 // map: exactly "v"; value is a field
	itemCell                   // REPEATED element, a map: exactly "v"; value is one element
)

// cellObject decodes the rest of a {"v": value} object whose '{' was
// consumed. A missing "v" is NULL.
func (d *RowDecoder) cellObject(s *scanner, col *colPlan, kind cellKind) (any, error) {
	var (
		v    any
		seen bool
	)

	for first := true; ; first = false {
		k, done, err := s.nextKey(first)
		if err != nil {
			return nil, err
		}

		if done {
			break
		}

		if !kind.isValueKey(k) {
			if err = s.skip(true); err != nil {
				return nil, err
			}

			continue
		}

		if seen {
			return nil, errSlow
		}

		seen = true

		if v, err = d.cellValue(s, col, kind); err != nil {
			return nil, err
		}
	}

	if !seen && kind != itemCell {
		return nullField(col), nil
	}

	return v, nil
}

func (k cellKind) isValueKey(key []byte) bool {
	if k == topCell {
		return foldsTo(key, 'v')
	}

	return string(key) == "v"
}

func (d *RowDecoder) cellValue(s *scanner, col *colPlan, kind cellKind) (any, error) {
	if kind == itemCell {
		return d.value(s, col)
	}

	return d.field(s, col)
}

func nullField(col *colPlan) any {
	if col.repeated {
		return []any{}
	}

	return nil
}

// field is decodeField: a REPEATED array of items or a single value.
func (d *RowDecoder) field(s *scanner, col *colPlan) (any, error) {
	if !col.repeated {
		return d.value(s, col)
	}

	switch s.peek() {
	case 'n':
		return []any{}, s.null()
	case '[':
		s.i++
	default:
		return nil, errSlow
	}

	// Collect short arrays on the stack, then copy them to an exact-size
	// slice: one allocation per array instead of one per growth step.
	var buf [16]any

	out := buf[:0]

	for first := true; ; first = false {
		done, err := s.nextItem(first)
		if err != nil {
			return nil, err
		}

		if done {
			return append(make([]any, 0, len(out)), out...), nil
		}

		v, err := d.item(s, col)
		if err != nil {
			return nil, err
		}

		out = append(out, v)
	}
}

// item is one REPEATED element: {"v": value} (exact key) or a bare value.
func (d *RowDecoder) item(s *scanner, col *colPlan) (any, error) {
	if !s.consume('{') {
		return d.value(s, col)
	}

	return d.cellObject(s, col, itemCell)
}

// value is decodeValue: NULL, a RECORD object or a scalar string.
func (d *RowDecoder) value(s *scanner, col *colPlan) (any, error) {
	c := s.peek()
	if c == 'n' {
		return nil, s.null()
	}

	if col.record {
		if c != '{' {
			return nil, errSlow
		}

		s.i++

		return d.record(s, col.children)
	}

	if c != '"' {
		return nil, errSlow
	}

	str, err := s.str()
	if err != nil {
		return nil, err
	}

	if col.rangeTS {
		return normalizeTimestampRange(str), nil
	}

	v, err := parseScalar(col.typ, str)
	if err != nil {
		return nil, errSlow // the reference reports the error with its field path
	}

	return v, nil
}

// record decodes the rest of {"f": [cells]} after '{'. Nested cells are
// maps in the reference, so the keys must match exactly.
func (d *RowDecoder) record(s *scanner, plan []colPlan) (any, error) {
	var (
		vals []any
		seen bool
	)

	for first := true; ; first = false {
		k, done, err := s.nextKey(first)
		if err != nil {
			return nil, err
		}

		if done {
			break
		}

		if string(k) != "f" {
			if err = s.skip(true); err != nil {
				return nil, err
			}

			continue
		}

		if seen || s.peek() != '[' {
			return nil, errSlow
		}

		seen = true
		s.i++

		if vals, err = d.recordCells(s, plan); err != nil {
			return nil, err
		}
	}

	if !seen {
		return d.noCells(plan)
	}

	return vals, nil
}

func (d *RowDecoder) recordCells(s *scanner, plan []colPlan) ([]any, error) {
	vals := make([]any, len(plan))

	n := 0
	for first := true; ; first = false {
		done, err := s.nextItem(first)
		if err != nil {
			return nil, err
		}

		if done {
			break
		}

		if n >= len(plan) {
			return nil, errSlow
		}

		if s.consume('{') {
			vals[n], err = d.cellObject(s, &plan[n], recordCell)
		} else {
			vals[n], err = d.field(s, &plan[n])
		}

		if err != nil {
			return nil, err
		}

		n++
	}

	if n != len(plan) {
		return nil, errSlow
	}

	return vals, nil
}

func foldsTo(k []byte, lower byte) bool {
	return len(k) == 1 && (k[0] == lower || k[0] == lower-'a'+'A')
}

// SplitRows cuts a REST "rows" array into standalone JSON arrays of at
// most maxRows rows and about maxBytes bytes each (a larger row gets a
// chunk of its own), copying the bytes without decoding them. It returns
// the chunks and the total row count; empty input and null are zero rows.
//
// Precondition: raw must already be valid JSON (see Decode). SplitRows
// finds row boundaries without validating the rows, so invalid rows (a
// bare token, an object missing a colon) are counted and copied as is.
func SplitRows(raw []byte, maxRows, maxBytes int) ([][]byte, int, error) {
	s := &scanner{b: raw}

	switch s.peek() {
	case 0:
		return nil, 0, nil
	case 'n':
		if err := s.null(); err != nil {
			return nil, 0, err
		}

		return nil, 0, s.end()
	case '[':
		s.i++
	default:
		return nil, 0, fmt.Errorf("%w: rows are not an array", ErrBadJSON)
	}

	var (
		chunks   [][]byte
		from, to int // the current chunk's rows, separators included
		inCur    int
		total    int
	)

	// A chunk is "[" + its rows as sent, with their separators, + "]":
	// one exact-size copy.
	flush := func() {
		if inCur > 0 {
			c := make([]byte, 0, to-from+2)
			c = append(append(append(c, '['), raw[from:to]...), ']')
			chunks = append(chunks, c)
			inCur = 0
		}
	}

	for first := true; ; first = false {
		done, err := s.nextItem(first)
		if err != nil {
			return nil, 0, err
		}

		if done {
			break
		}

		start := s.i
		if err := s.skip(false); err != nil {
			return nil, 0, err
		}

		if inCur >= maxRows || inCur > 0 && s.i-from+2 > maxBytes {
			flush()
		}

		if inCur == 0 {
			from = start
		}

		to = s.i
		inCur++
		total++
	}

	flush()

	return chunks, total, s.end()
}

// EncodeRows is the REST wire form of rows, as the API sends them.
func EncodeRows(rows []*bigquery.TableRow) ([]byte, error) {
	b, err := json.Marshal(rows)
	if err != nil {
		return nil, fmt.Errorf("bq: encode rows: %w", err)
	}

	return b, nil
}

// scanner walks JSON bytes. It validates only what decoding needs; the
// reference decoder validates every row the fast path rejects, and page
// bodies are validated by encoding/json before their rows get here.
type scanner struct {
	b       []byte
	i       int
	strings *[internSlots]string // recent short strings (see intern)
}

const (
	internSlots  = 256
	internMaxLen = 16
)

// intern copies a short string, reusing an equal string decoded earlier
// in the same call. Results repeat short values (enums, tags, names)
// row after row; sharing them saves an allocation and retained bytes per
// value, as encoding/json does for object keys and short strings.
func (s *scanner) intern(b []byte) string {
	if len(b) == 0 || len(b) > internMaxLen {
		return string(b)
	}

	if s.strings == nil {
		s.strings = new([internSlots]string)
	}

	h := uint32(2166136261) // FNV-1a

	for _, c := range b {
		h = (h ^ uint32(c)) * 16777619
	}

	slot := &s.strings[h%internSlots]
	if *slot == string(b) {
		return *slot
	}

	*slot = string(b)

	return *slot
}

func (s *scanner) ws() {
	for s.i < len(s.b) {
		switch s.b[s.i] {
		case ' ', '\t', '\n', '\r':
			s.i++
		default:
			return
		}
	}
}

// peek returns the next non-space byte (0 at the end).
func (s *scanner) peek() byte {
	s.ws()

	if s.i >= len(s.b) {
		return 0
	}

	return s.b[s.i]
}

func (s *scanner) consume(c byte) bool {
	if s.peek() == c {
		s.i++

		return true
	}

	return false
}

func (s *scanner) end() error {
	if s.peek() != 0 {
		return fmt.Errorf("%w: data after the rows at offset %d", ErrBadJSON, s.i)
	}

	return nil
}

// null consumes the literal null.
func (s *scanner) null() error {
	if len(s.b)-s.i < 4 || string(s.b[s.i:s.i+4]) != "null" {
		return fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
	}

	s.i += 4

	return nil
}

// nextItem moves to the next array element after '[' (first) or after
// the previous element; done reports the closing ']'.
func (s *scanner) nextItem(first bool) (done bool, err error) {
	if s.consume(']') {
		return true, nil
	}

	if !first && !s.consume(',') {
		return false, fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
	}

	if s.peek() == 0 {
		return false, fmt.Errorf("%w: unexpected end", ErrBadJSON)
	}

	return false, nil
}

// nextKey reads the next object key and its ':' after '{' (first) or
// after the previous value; done reports the closing '}'. Escaped keys go
// to the reference decoder.
func (s *scanner) nextKey(first bool) (key []byte, done bool, err error) {
	if s.consume('}') {
		return nil, true, nil
	}

	if !first && !s.consume(',') {
		return nil, false, fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
	}

	if s.peek() != '"' {
		return nil, false, fmt.Errorf("%w: key expected at offset %d", ErrBadJSON, s.i)
	}

	start := s.i + 1

	end, escaped, err := s.stringEnd()
	if err != nil {
		return nil, false, err
	}

	if escaped {
		return nil, false, errSlow
	}

	if !s.consume(':') {
		return nil, false, fmt.Errorf("%w: ':' expected at offset %d", ErrBadJSON, s.i)
	}

	return s.b[start:end], false, nil
}

// stringEnd moves past the string at s.i and returns the offset of its
// closing quote, and whether it holds escapes.
func (s *scanner) stringEnd() (end int, escaped bool, err error) {
	for j := s.i + 1; j < len(s.b); j++ {
		switch s.b[j] {
		case '\\':
			escaped = true
			j++
		case '"':
			s.i = j + 1

			return j, escaped, nil
		}
	}

	return 0, false, fmt.Errorf("%w: unterminated string", ErrBadJSON)
}

// str decodes the string at s.i. Plain spans are copied; anything with
// escapes, control bytes or invalid UTF-8 is unquoted by encoding/json,
// so replacement characters match the reference exactly.
func (s *scanner) str() (string, error) {
	start := s.i

	end, escaped, err := s.stringEnd()
	if err != nil {
		return "", err
	}

	span := s.b[start+1 : end]
	if !escaped && plainString(span) {
		return s.intern(span), nil
	}

	var out string
	if err := json.Unmarshal(s.b[start:end+1], &out); err != nil {
		return "", errSlow
	}

	return out, nil
}

func plainString(b []byte) bool {
	ascii := true

	for _, c := range b {
		if c < 0x20 {
			return false
		}

		ascii = ascii && c < utf8.RuneSelf
	}

	return ascii || utf8.Valid(b)
}

// skip moves past one value without decoding it, iteratively so hostile
// nesting cannot exhaust the stack. With numbers set it rejects numbers
// encoding/json cannot hold in a float64, as the reference decodes nested
// cells into map[string]any trees.
func (s *scanner) skip(numbers bool) error {
	depth := 0

	for {
		switch c := s.peek(); c {
		case 0:
			return fmt.Errorf("%w: unexpected end", ErrBadJSON)
		case '"':
			if _, _, err := s.stringEnd(); err != nil {
				return err
			}
		case '{', '[':
			depth++
			if depth > maxJSONDepth {
				return fmt.Errorf("%w: nested too deeply", ErrBadJSON)
			}

			s.i++

			continue
		case '}', ']':
			depth--
			if depth < 0 {
				return fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
			}

			s.i++
		case ',', ':':
			if depth == 0 {
				return fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
			}

			s.i++

			continue
		default:
			if err := s.skipLiteral(numbers); err != nil {
				return err
			}
		}

		if depth == 0 {
			return nil
		}
	}
}

// skipLiteral moves past a number, true, false or null.
func (s *scanner) skipLiteral(numbers bool) error {
	start := s.i

	for s.i < len(s.b) {
		switch s.b[s.i] {
		case ',', ']', '}', ':', ' ', '\t', '\n', '\r', '"', '[', '{':
			goto done
		}

		s.i++
	}

done:
	lit := s.b[start:s.i]

	switch {
	case len(lit) == 0:
		return fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
	case string(lit) == "true" || string(lit) == "false" || string(lit) == "null":
		return nil
	case numbers:
		if _, err := strconv.ParseFloat(string(lit), 64); err != nil {
			return errSlow
		}
	}

	return nil
}
