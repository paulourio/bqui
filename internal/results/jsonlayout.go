package results

import (
	"bytes"
	"fmt"

	"github.com/paulourio/go-jsonfmt"
)

// Every JSON the app indents for people goes through formatJSON, so the
// inspector and the clipboard share one layout at one width.
const (
	// DefaultColumns is the layout width: wide enough that a row's short
	// containers and table rows stay on one line; the inspector scrolls
	// sideways rather than wrapping.
	DefaultColumns = 320
	// MinColumns and MaxColumns bound a layout's width. Indentation stops
	// at half the width, so a wider layout also lets deeply nested JSON
	// expand more before the output bound turns it compact.
	MinColumns = 40
	MaxColumns = 1000
)

// layoutOptions is the layout at cols columns (clamped to MinColumns and
// MaxColumns): jsonfmt's defaults (short containers inline, long arrays
// in columns, similar objects as tables) indented by two spaces.
func layoutOptions(cols int) jsonfmt.Options {
	o := jsonfmt.DefaultOptions()
	o.Width, o.Indent = min(max(cols, MinColumns), MaxColumns), 2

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
// differs from AppendRowJSON's output.
func IndentRowJSON(fields []Field, row []any, cols int) []byte {
	compact := AppendRowJSON(nil, fields, row)

	out, err := formatJSON(compact, cols)
	if err != nil {
		return compact // the encoder emits valid JSON, so only jsonfmt's output bound gets here
	}

	return out
}
