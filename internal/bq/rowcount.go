package bq

import "fmt"

// CountRows returns how many rows a REST "rows" array holds, scanning its
// structure without decoding the rows; empty input and null are zero
// rows. It fails on JSON that is not an array of values, but does not
// check the rows against a schema (Decode does). The precondition is
// Decode's: raw must be valid JSON.
func CountRows(raw []byte) (int, error) {
	s := &scanner{b: raw}

	switch s.peek() {
	case 0:
		return 0, nil
	case 'n':
		if err := s.null(); err != nil {
			return 0, err
		}

		return 0, s.end()
	case '[':
		s.i++
	default:
		return 0, fmt.Errorf("%w: rows are not an array", ErrBadJSON)
	}

	if s.consume(']') {
		return 0, s.end()
	}

	for n := 1; ; n++ {
		if err := s.skip(false); err != nil {
			return 0, fmt.Errorf("row %d: %w", n-1, err)
		}

		if s.consume(',') {
			continue
		}

		if s.consume(']') {
			return n, s.end()
		}

		return 0, fmt.Errorf("%w: at offset %d", ErrBadJSON, s.i)
	}
}
