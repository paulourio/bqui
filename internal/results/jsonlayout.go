package results

import (
	"bytes"
	"fmt"
	"log/slog"

	"github.com/paulourio/go-jsonfmt"
)

// Every JSON the app indents for people goes through formatJSON, so the
// inspector and the clipboard share one layout at one width, the
// [ui.results] json_width setting.
const (
	// DefaultColumns is json_width's default: wide enough that a row's
	// short containers and table rows stay on one line; the inspector
	// scrolls sideways rather than wrapping.
	DefaultColumns = 320
	// MinColumns and MaxColumns bound json_width. Indentation stops at
	// half the width, so a wider layout also lets deeply nested JSON
	// expand more before the output bound turns it compact.
	MinColumns = 40
	MaxColumns = 1000
	// MaxLayoutBytes caps the compact JSON IndentRowJSON lays out. The
	// layout takes about 16 bytes per JSON value besides its output, so
	// a larger row is returned compact, with a warning in the log.
	MaxLayoutBytes = 8 << 20
	// maxOutputRatio bounds a layout's output to this many times its
	// input plus 1 MiB (jsonfmt's default, set here so that it holds
	// whatever the library's default becomes). The test rows expand 1.1
	// to 1.8 times, and 24 nested STRUCTs 6.7 times; beyond the bound,
	// hostile JSON values say, the row stays compact.
	maxOutputRatio = 16
	// splitArrayItems puts each element of an array on its own line when
	// one element is a STRUCT or array with at least this many members:
	// at the default width a REPEATED RECORD would otherwise fit on one
	// line, which hides its records. Arrays of scalars stay inline.
	splitArrayItems = 2
)

// layoutOptions is the layout at cols columns (clamped to MinColumns and
// MaxColumns): jsonfmt's defaults (short containers inline, long arrays
// in columns, similar objects as tables) indented by two spaces, with one
// line per element in arrays of records (splitArrayItems).
func layoutOptions(cols int) jsonfmt.Options {
	o := jsonfmt.DefaultOptions()
	o.Width, o.Indent = min(max(cols, MinColumns), MaxColumns), 2
	o.MaxOutputRatio = maxOutputRatio
	o.SplitArrayElementItems = splitArrayItems

	return o
}

// formatJSON lays out one valid JSON value at cols columns, without the
// trailing newline jsonfmt adds. An error names the bound it crossed.
func formatJSON(src []byte, cols int) ([]byte, error) {
	out, err := jsonfmt.Format(src, layoutOptions(cols))
	if err != nil {
		return nil, fmt.Errorf("results: lay out %d bytes of JSON: %w", len(src), err)
	}

	return bytes.TrimSuffix(out, []byte{'\n'}), nil
}

// IndentRowJSON returns one row as a JSON object laid out for people at
// cols columns, in the same encoding as AppendRowJSON. Only whitespace
// differs from AppendRowJSON's output. A row over MaxLayoutBytes, or one
// whose layout crosses the output bound, is returned compact and the log
// says why.
func IndentRowJSON(fields []Field, row []any, cols int) []byte {
	out, _ := IndentRowJSONReport(fields, row, cols)

	return out
}

// IndentRowJSONReport is IndentRowJSON that also reports whether the row
// was left compact (too large to lay out), so a caller can say so.
func IndentRowJSONReport(fields []Field, row []any, cols int) (out []byte, compact bool) {
	return IndentCompactJSON(AppendRowJSON(nil, fields, row), cols)
}

// IndentCompactJSON lays out compact JSON already produced by AppendRowJSON or
// AppendRowJSONLimit at cols columns, returning it compact when it exceeds
// MaxLayoutBytes or jsonfmt's output bound.
func IndentCompactJSON(flat []byte, cols int) (out []byte, compact bool) {
	if len(flat) > MaxLayoutBytes {
		slog.Default().Warn("row JSON left compact", "bytes", len(flat), "limit", MaxLayoutBytes)

		return flat, true
	}

	out, err := formatJSON(flat, cols)
	if err != nil {
		slog.Default().Warn("row JSON left compact", "err", err)

		return flat, true
	}

	return out, false
}
