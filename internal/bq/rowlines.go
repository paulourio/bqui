package bq

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"unsafe"
)

// LineCounts returns, for each row of a REST "rows" array, how many
// visual lines the console layout gives the row Decode returns
// (results.Lines, whose rule bq duplicates because it must not import
// results):
//
//	lines(scalar)   = 1
//	lines(RECORD)   = max(1, lines(fields)), 1 when NULL or without fields
//	lines(REPEATED) = Σ lines(element), 1 when empty or NULL
//
// and the row is capped at maxLines. It walks the rows without building
// values, but fails exactly when Decode fails, with the same error: it
// checks every scalar with Decode's parse rules, and any row its walk
// does not accept goes through Decode's reference decoder and is counted
// from the decoded values. The precondition is Decode's: raw must be
// valid JSON.
func (d *RowDecoder) LineCounts(raw []byte, maxLines int) ([]int, error) {
	s := &scanner{b: raw}
	l := &liner{d: d}

	switch s.peek() {
	case 0:
		if d.invalid {
			return nil, ErrBadRow
		}

		return []int{}, nil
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

		return []int{}, nil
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

	out := []int{}
	if s.consume(']') {
		return out, s.end()
	}

	for i := 0; ; i++ {
		n, err := l.row(s)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}

		out = append(out, min(n, maxLines))

		if s.consume(',') {
			continue
		}

		if s.consume(']') {
			return out, s.end()
		}

		return nil, fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
	}
}

// liner is the walk of LineCounts: the structure of RowDecoder's fast
// path, returning line counts instead of values. A walk that succeeds
// implies the fast path succeeds on the same row; one that fails sends
// the row to the reference decoder, as Decode does.
type liner struct {
	d     *RowDecoder
	bytes []byte // scratch for BYTES checks, reused across the call
}

func (l *liner) row(s *scanner) (int, error) {
	s.ws()
	start := s.i

	n, err := l.fastRow(s)
	if err == nil {
		return n, nil
	}

	s.i = start
	if err = s.skip(false); err != nil {
		return 0, err
	}

	vals, err := l.d.slowRow(s.b[start:s.i])
	if err != nil {
		return 0, err
	}

	return valuesLines(l.d.plan, vals), nil
}

func (l *liner) fastRow(s *scanner) (int, error) {
	if !s.consume('{') {
		return 0, errSlow
	}

	n, seen := 0, false

	for first := true; ; first = false {
		k, done, err := s.nextKey(first)
		if err != nil {
			return 0, err
		}

		if done {
			break
		}

		if !foldsTo(k, 'f') {
			if err = s.skip(true); err != nil {
				return 0, err
			}

			continue
		}

		if seen {
			return 0, errSlow
		}

		seen = true

		if n, err = l.topCells(s); err != nil {
			return 0, err
		}
	}

	if !seen {
		return noCellsLines(l.d.plan)
	}

	return n, nil
}

// noCellsLines is noCells: a row or RECORD without cells takes one line,
// and only a schema without fields allows it.
func noCellsLines(plan []colPlan) (int, error) {
	if len(plan) != 0 {
		return 0, errSlow
	}

	return 1, nil
}

func (l *liner) topCells(s *scanner) (int, error) {
	switch s.peek() {
	case 'n':
		if err := s.null(); err != nil {
			return 0, err
		}

		return noCellsLines(l.d.plan)
	case '[':
		s.i++
	default:
		return 0, errSlow
	}

	lines, n := 1, 0

	for first := true; ; first = false {
		done, err := s.nextItem(first)
		if err != nil {
			return 0, err
		}

		if done {
			break
		}

		if n >= len(l.d.plan) || !s.consume('{') {
			return 0, errSlow
		}

		c, err := l.cellObject(s, &l.d.plan[n], topCell)
		if err != nil {
			return 0, err
		}

		lines = max(lines, c)
		n++
	}

	if n != len(l.d.plan) {
		return 0, errSlow
	}

	return lines, nil
}

// cellObject is RowDecoder.cellObject: a missing "v" is NULL, one line.
func (l *liner) cellObject(s *scanner, col *colPlan, kind cellKind) (int, error) {
	lines, seen := 1, false

	for first := true; ; first = false {
		k, done, err := s.nextKey(first)
		if err != nil {
			return 0, err
		}

		if done {
			break
		}

		if !kind.isValueKey(k) {
			if err = s.skip(true); err != nil {
				return 0, err
			}

			continue
		}

		if seen {
			return 0, errSlow
		}

		seen = true

		if kind == itemCell {
			lines, err = l.value(s, col)
		} else {
			lines, err = l.field(s, col)
		}

		if err != nil {
			return 0, err
		}
	}

	return lines, nil
}

func (l *liner) field(s *scanner, col *colPlan) (int, error) {
	if !col.repeated {
		return l.value(s, col)
	}

	switch s.peek() {
	case 'n':
		return 1, s.null()
	case '[':
		s.i++
	default:
		return 0, errSlow
	}

	sum := 0

	for first := true; ; first = false {
		done, err := s.nextItem(first)
		if err != nil {
			return 0, err
		}

		if done {
			return max(sum, 1), nil
		}

		var n int
		if s.consume('{') {
			n, err = l.cellObject(s, col, itemCell)
		} else {
			n, err = l.value(s, col)
		}

		if err != nil {
			return 0, err
		}

		sum += n
	}
}

// value is one element: NULL, a RECORD or a checked scalar.
func (l *liner) value(s *scanner, col *colPlan) (int, error) {
	c := s.peek()
	if c == 'n' {
		return 1, s.null()
	}

	if col.record {
		if c != '{' {
			return 0, errSlow
		}

		s.i++

		return l.record(s, col.children)
	}

	if c != '"' {
		return 0, errSlow
	}

	return 1, l.scalar(s, col)
}

func (l *liner) record(s *scanner, plan []colPlan) (int, error) {
	lines, seen := 1, false

	for first := true; ; first = false {
		k, done, err := s.nextKey(first)
		if err != nil {
			return 0, err
		}

		if done {
			break
		}

		if string(k) != "f" {
			if err = s.skip(true); err != nil {
				return 0, err
			}

			continue
		}

		if seen || s.peek() != '[' {
			return 0, errSlow
		}

		seen = true
		s.i++

		if lines, err = l.recordCells(s, plan); err != nil {
			return 0, err
		}
	}

	if !seen {
		return noCellsLines(plan)
	}

	return lines, nil
}

func (l *liner) recordCells(s *scanner, plan []colPlan) (int, error) {
	lines, n := 1, 0

	for first := true; ; first = false {
		done, err := s.nextItem(first)
		if err != nil {
			return 0, err
		}

		if done {
			break
		}

		if n >= len(plan) {
			return 0, errSlow
		}

		var c int
		if s.consume('{') {
			c, err = l.cellObject(s, &plan[n], recordCell)
		} else {
			c, err = l.field(s, &plan[n])
		}

		if err != nil {
			return 0, err
		}

		lines = max(lines, c)
		n++
	}

	if n != len(plan) {
		return 0, errSlow
	}

	return lines, nil
}

// scalar checks the string at s.i the way value decodes it, without
// keeping it. Text types accept what Decode accepts: a plain span, or a
// string encoding/json can unquote (valid JSON string syntax). Parsed
// types are parsed as parseScalar does, and one with escapes, control
// bytes or invalid UTF-8 goes to the reference decoder.
func (l *liner) scalar(s *scanner, col *colPlan) error {
	start := s.i

	end, escaped, err := s.stringEnd()
	if err != nil {
		return err
	}

	span := s.b[start+1 : end]
	plain := !escaped && plainString(span)

	switch {
	case col.rangeTS || !parsedType(col.typ):
		if plain || jsonStringBody(span) {
			return nil
		}

		return errSlow
	case !plain:
		return errSlow
	}

	var str string
	if len(span) > 0 {
		str = unsafe.String(&span[0], len(span)) // only parsed, never kept
	}

	ok := true

	switch col.typ {
	case "INTEGER", "INT64":
		_, perr := strconv.ParseInt(str, 10, 64)
		ok = perr == nil
	case "FLOAT", "FLOAT64":
		_, perr := parseFloat(str)
		ok = perr == nil
	case "BOOLEAN", "BOOL":
		ok = boolText(span)
	case "BYTES":
		ok = l.base64(span)
	case "TIMESTAMP":
		_, perr := parseTimestamp(str)
		ok = perr == nil
	}

	if !ok {
		return errSlow
	}

	return nil
}

// parsedType reports whether parseScalar parses typ (others keep the text).
func parsedType(typ string) bool {
	switch typ {
	case "INTEGER", "INT64", "FLOAT", "FLOAT64", "BOOLEAN", "BOOL", "BYTES", "TIMESTAMP":
		return true
	}

	return false
}

// jsonStringBody reports whether b, the bytes between a string's quotes,
// is valid JSON string syntax: no control bytes, and only the escapes
// \" \\ \/ \b \f \n \r \t and \uXXXX. Invalid UTF-8 and lone surrogates
// are valid (encoding/json replaces them).
func jsonStringBody(b []byte) bool {
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c < 0x20:
			return false
		case c != '\\':
			continue
		}

		i++
		if i >= len(b) {
			return false
		}

		switch b[i] {
		case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		case 'u':
			if i+4 >= len(b) {
				return false
			}

			for _, h := range b[i+1 : i+5] {
				if !isHex(h) {
					return false
				}
			}

			i += 4
		default:
			return false
		}
	}

	return true
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// boolText reports whether strconv.ParseBool accepts the lower-cased b,
// as parseScalar parses BOOL. Non-ASCII text is left to the reference.
func boolText(b []byte) bool {
	var low [5]byte

	if len(b) > len(low) {
		return false
	}

	for i, c := range b {
		switch {
		case c >= 0x80:
			return false
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		}

		low[i] = c
	}

	switch string(low[:len(b)]) {
	case "1", "t", "true", "0", "f", "false":
		return true
	}

	return false
}

// base64 reports whether b is standard base64, decoding into the
// call's scratch buffer.
func (l *liner) base64(b []byte) bool {
	n := base64.StdEncoding.DecodedLen(len(b))
	if cap(l.bytes) < n {
		l.bytes = make([]byte, n)
	}

	_, err := base64.StdEncoding.Decode(l.bytes[:n], b)

	return err == nil
}

// valuesLines is the line rule over decoded values.
func valuesLines(plan []colPlan, vals []any) int {
	n := 1

	for i := range plan {
		var v any
		if i < len(vals) {
			v = vals[i]
		}

		n = max(n, fieldValueLines(&plan[i], v))
	}

	return n
}

func fieldValueLines(col *colPlan, v any) int {
	if !col.repeated {
		return elemValueLines(col, v)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		return 1
	}

	n := 0
	for _, it := range items {
		n += elemValueLines(col, it)
	}

	return n
}

func elemValueLines(col *colPlan, v any) int {
	if !col.record || len(col.children) == 0 || v == nil {
		return 1
	}

	vals, _ := v.([]any)

	return valuesLines(col.children, vals)
}
