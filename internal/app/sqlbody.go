package app

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqlang/formatter"
)

// SQLBody is the SQL a detail row shows, whole and as BigQuery stores it.
type SQLBody struct {
	Text  string // the whole SQL as written; Detail.Value may be its cut
	Owner string // job ID or object ID, for the "Query of <Owner>" name
	Expr  bool   // a scalar or aggregate function body: an expression
}

// MaxShownSQLBytes caps the SQL shown in a details row: longer SQL is cut,
// and not highlighted past the cut.
const MaxShownSQLBytes = 64 << 10

// MaxFormatSQLBytes caps the SQL FormatBody parses. Parse time grows with
// the input (about 1.7 s for 240 KiB in the test VM), and parse trees from
// about 128 KiB grow the parser's WASM memory for good.
const MaxFormatSQLBytes = MaxShownSQLBytes

// ErrFormatTooLong is FormatBody's error for SQL over MaxFormatSQLBytes.
var ErrFormatTooLong = fmt.Errorf("over the %d KiB Format SQL limit", MaxFormatSQLBytes>>10)

// ErrCannotFormat matches the FormatError FormatBody returns when bqfmt
// cannot parse the SQL.
var ErrCannotFormat = errors.New("cannot format SQL")

// FormatError is bqfmt's reason for not formatting, on one line.
type FormatError struct {
	Reason string
}

func (e *FormatError) Error() string { return e.Reason }

// Is makes errors.Is(err, ErrCannotFormat) hold.
func (e *FormatError) Is(target error) bool { return target == ErrCannotFormat }

// MaxShownSQLLines caps the lines of SQL a details row shows. The row's
// height, and the time AppKit takes to measure it, grow with its lines
// more than with its bytes: 64 KiB of short lines (a long IN list) is a
// row over 150,000 points tall.
const MaxShownSQLLines = 2000

// sqlNote closes cut SQL; it names what is left out.
const sqlNote = " more not shown (Copy SQL or Open in Editor gives all of it)"

// ShownSQL is SQL as details show it: as written (without surrounding
// blanks), or, past MaxShownSQLLines lines or MaxShownSQLBytes bytes,
// the part before whichever cap comes first (cut on a rune boundary), with
// a closing comment saying how much is left out.
func ShownSQL(sql string) string {
	sql = strings.TrimSpace(sql)

	if cut := lineCut(sql, MaxShownSQLLines); cut >= 0 && cut <= MaxShownSQLBytes {
		lines, unit := strings.Count(sql[cut:], "\n")+1, " lines ("
		if lines == 1 {
			unit = " line ("
		}

		return strings.TrimRight(sql[:cut], " \t\r\n") + "\n-- … " + CountInt(int64(lines)) + unit +
			Bytes(int64(len(sql)-cut)) + ")" + sqlNote
	}

	if len(sql) <= MaxShownSQLBytes {
		return sql
	}

	cut := MaxShownSQLBytes
	for cut > 0 && !utf8.RuneStart(sql[cut]) {
		cut--
	}

	return strings.TrimRight(sql[:cut], " \t\r\n") + "\n-- … " + Bytes(int64(len(sql)-cut)) + sqlNote
}

// Caps of the SQL a job list's tooltip shows (SQLTip): AppKit sizes a
// tooltip's whole text when it appears.
const (
	MaxTipSQLBytes = 4 << 10
	MaxTipSQLLines = 40
)

// SQLTip is sql for a job list's tooltip: its first MaxTipSQLLines lines
// or MaxTipSQLBytes bytes, whichever is shorter, then a line saying the
// rest is left out.
func SQLTip(sql string) string {
	sql = strings.TrimSpace(sql)

	cut := len(sql)
	if c := lineCut(sql, MaxTipSQLLines); c >= 0 {
		cut = c
	}

	cut = runeCut(sql, min(cut, MaxTipSQLBytes))
	if cut == len(sql) {
		return sql
	}

	return strings.TrimRight(sql[:cut], " \t\r\n") + "\n… " + Bytes(int64(len(sql)-cut)) + " more (Copy SQL gives all of it)"
}

// lineCut is the offset where line n+1 of s starts (-1 when s has at most
// n lines). It reads only as far as that line.
func lineCut(s string, n int) int {
	at := 0

	for range n {
		i := strings.IndexByte(s[at:], '\n')
		if i < 0 {
			return -1
		}

		at += i + 1
	}

	if at >= len(s) {
		return -1
	}

	return at
}

// sqlDetail is a row showing sql as written, highlighted, with its body.
func sqlDetail(key, sql, owner string, expr bool) Detail {
	text := strings.TrimSpace(sql)
	shown := ShownSQL(text)

	return Detail{
		Key: key, Value: shown, Mono: true, SQL: HighlightSQL(shown),
		Body: &SQLBody{Text: text, Owner: owner, Expr: expr},
	}
}

// FormattedDetail is d showing formatted (the whole formatted text of
// d.Body) instead: cut like any SQL and highlighted. Body is unchanged.
func FormattedDetail(d Detail, formatted string) Detail {
	d.Value = ShownSQL(formatted)
	d.SQL = HighlightSQL(d.Value)

	return d
}

// FormatBody formats b's whole SQL with bqfmt and opts (bqfmt's defaults
// when nil). Over MaxFormatSQLBytes it returns ErrFormatTooLong without
// parsing. An expression body (b.Expr) that does not parse as a script is
// formatted as "SELECT <body>" with the SELECT taken back off. When bqfmt
// cannot parse it, the error is a *FormatError (ErrCannotFormat) holding
// the first line of bqfmt's message.
func FormatBody(b SQLBody, opts *formatter.PrintOptions) (string, error) {
	if len(b.Text) > MaxFormatSQLBytes {
		return "", ErrFormatTooLong
	}

	out, err := formatter.Format(b.Text, opts)
	if err == nil {
		return strings.TrimSpace(out), nil
	}

	if b.Expr {
		e, reason := formatExpr(b.Text, opts)
		if reason == "" {
			return e, nil
		}

		if reason != exprNotSelect {
			return "", &FormatError{Reason: reason}
		}
	}

	return "", &FormatError{Reason: formatReason(err)}
}

// selectWrap is what formatExpr puts before an expression; bqfmt aligns
// the expression's continuation lines len(selectWrap) columns in.
const selectWrap = "SELECT "

// formatExpr's reasons for not formatting: exprNotSelect when the wrapped
// expression does not format as one SELECT column (the caller then gives
// bqfmt's error for the body itself), exprMultiLine when taking the SELECT
// back off would change a string literal or comment spanning lines.
const (
	exprNotSelect = "not a SELECT column"
	exprMultiLine = "a string or comment spans lines, and formatting would change it"
)

// formatExpr formats expr as the single column of a SELECT and strips the
// SELECT back off; it returns a reason instead when it cannot. The output
// must have exactly that shape: the first line starts with SELECT and a
// blank, and every other non-empty line starts with as many blanks. No
// string literal or comment may span lines, since bqfmt keeps their text
// verbatim and stripping the blanks would change it.
func formatExpr(expr string, opts *formatter.PrintOptions) (string, string) {
	out, err := formatter.Format(selectWrap+expr, opts)
	if err != nil {
		return "", exprNotSelect
	}

	out = strings.TrimSpace(out)
	if len(out) < len(selectWrap) || !strings.EqualFold(out[:len(selectWrap)], selectWrap) {
		return "", exprNotSelect
	}

	if multiLineToken(out) {
		return "", exprMultiLine
	}

	indent := strings.Repeat(" ", len(selectWrap))
	lines := strings.Split(out[len(selectWrap):], "\n")

	for i := 1; i < len(lines); i++ {
		if lines[i] == "" {
			continue
		}

		if !strings.HasPrefix(lines[i], indent) {
			return "", exprNotSelect
		}

		lines[i] = lines[i][len(indent):]
	}

	return strings.Join(lines, "\n"), ""
}

// multiLineToken reports whether a string literal or a comment of sql
// spans lines (line comments end before their newline). SQL past
// MaxHighlightBytes is not tokenized, so it counts as spanning.
func multiLineToken(sql string) bool {
	if len(sql) > MaxHighlightBytes {
		return true
	}

	for _, sp := range HighlightSQL(sql) {
		if (sp.Kind == SQLString || sp.Kind == SQLComment) && strings.Contains(sp.Text, "\n") {
			return true
		}
	}

	return false
}

// formatReason is the first line of a bqfmt error, without the
// "Format: ParseScript: " wrapping.
func formatReason(err error) string {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	msg = strings.TrimPrefix(msg, "Format: ")
	msg = strings.TrimPrefix(msg, "ParseScript: ")

	return strings.TrimSpace(msg)
}
