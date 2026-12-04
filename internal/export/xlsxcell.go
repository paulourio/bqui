package export

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
)

// xlsxStyle is an index into styles.xml's cellXfs, in this order.
type xlsxStyle uint8

const (
	styleDefault       xlsxStyle = iota // General
	styleHeader                         // bold
	styleDate                           // yyyy-mm-dd
	styleDatetime                       // yyyy-mm-dd hh:mm:ss
	styleDatetimeFrac                   // yyyy-mm-dd hh:mm:ss.000
	styleTimestamp                      // yyyy-mm-dd hh:mm:ss" UTC"
	styleTimestampFrac                  // yyyy-mm-dd hh:mm:ss.000" UTC"
	styleTime                           // hh:mm:ss
	styleTimeFrac                       // hh:mm:ss.000
	styleGrouped                        // #,##0, then #,##0.0 and on to maxGroupedDecimals
	styleCount         = styleGrouped + maxGroupedDecimals + 1
)

// maxGroupedDecimals is the most decimals a grouped number style shows
// (Excel Table exports). A number with more decimals stays General, so
// no digit is hidden.
const maxGroupedDecimals = excelDigits

// Number format codes of the date, time and grouped styles (numFmtId 164
// onwards, in xlsxStyle order from styleDate). TIMESTAMP cells are UTC
// wall time, and their format says so with a literal " UTC", as the
// console does.
var xlsxNumFmts = func() []string {
	codes := []string{ // styleDate onwards
		"yyyy-mm-dd",
		"yyyy-mm-dd hh:mm:ss",
		"yyyy-mm-dd hh:mm:ss.000",
		`yyyy-mm-dd hh:mm:ss" UTC"`,
		`yyyy-mm-dd hh:mm:ss.000" UTC"`,
		"hh:mm:ss",
		"hh:mm:ss.000",
	}

	for d := range maxGroupedDecimals + 1 {
		code := "#,##0"
		if d > 0 {
			code += "." + strings.Repeat("0", d)
		}

		codes = append(codes, code)
	}

	return codes
}()

const firstCustomNumFmt = 164

// Excel keeps 15 significant decimal digits. Numbers that need more are
// written as text so no digit is lost; values that fit are numbers.
const excelDigits = 15

// maxExactInt is the first integer magnitude Excel cannot show exactly.
const maxExactInt = 1_000_000_000_000_000 // 10^excelDigits

// Excel's double range: no subnormals, and nothing above this.
const (
	minExcelFloat = 2.2250738585072014e-308
	maxExcelFloat = 9.99999999999999e307
)

// Serial dates: days since 1899-12-30, so 1900-03-01 is serial 61.
// Earlier dates are written as text. Excel counts a 1900-02-29 that never
// existed, so serials 1-59 mean different days in Excel and in other
// readers, and Excel has no serial below 1. Sub-second parts are cut to
// whole milliseconds, as the formats show: readers keep about 1e-10 of a
// day and round the shown milliseconds, so 23:59:59.999999 would
// otherwise show as the next midnight, and 9999-12-31 23:59:59.999999 as
// serial 2958466, past Excel's last day.
const (
	serialEpochUnix = -2_209_161_600 // 1899-12-30T00:00:00Z
	minSerialUnix   = -2_203_891_200 // 1900-03-01T00:00:00Z
	secondsPerDay   = 86_400
	millisPerDay    = 86_400e3
)

// invalidXMLChar replaces characters XML 1.0 cannot hold (control
// characters, U+FFFE, U+FFFF, invalid UTF-8) so the file always opens.
const invalidXMLChar = rune(0xFFFD)

// cutMark ends a text cell that was cut at Excel's per-cell limit.
const cutMark = '…'

// appendCell appends one <c> for a non-NULL value of a column of type typ.
// A value no rule places as a number is written as the console's text, so
// an export never fails on a value. grouped gives numbers thousands
// separators and as many decimals as the value has.
func appendCell(dst []byte, ref string, row int, typ string, v any, maxChars int, grouped bool) []byte {
	switch x := v.(type) {
	case int64:
		if intFits(x) {
			return closeNumber(strconv.AppendInt(openNumber(dst, ref, row, groupedStyle(grouped, 0)), x, 10))
		}
	case float64:
		if floatFits(x) {
			s := styleDefault
			if grouped {
				s = groupedStyle(true, floatDecimals(x))
			}

			return closeNumber(strconv.AppendFloat(openNumber(dst, ref, row, s), x, 'g', -1, 64))
		}
	case bool:
		dst = appendCellStart(dst, ref, row, styleDefault)
		dst = append(dst, ` t="b"><v>`...)
		dst = append(dst, boolDigit(x))

		return append(dst, "</v></c>"...)
	case time.Time:
		if s, frac, ok := timestampSerial(x); ok {
			return appendSerial(dst, ref, row, pick(frac, styleTimestampFrac, styleTimestamp), s)
		}
	case string:
		if out, ok := appendStringValue(dst, ref, row, typ, x, grouped); ok {
			return out
		}

		return appendText(dst, ref, row, styleDefault, x, maxChars)
	}

	return appendText(dst, ref, row, styleDefault, results.FormatValue(typ, v), maxChars)
}

// appendStringValue writes the string-decoded types that have a number
// form (NUMERIC, BIGNUMERIC, DATE, DATETIME, TIME). ok is false for text.
func appendStringValue(dst []byte, ref string, row int, typ, s string, grouped bool) ([]byte, bool) {
	switch typ {
	case results.TypeNumeric, results.TypeBigNumeric:
		if decimalFits(s) {
			_, frac, _ := strings.Cut(s, ".")

			return closeNumber(append(openNumber(dst, ref, row, groupedStyle(grouped, len(frac))), s...)), true
		}
	case results.TypeDate:
		if d, ok := dateSerial(s); ok {
			return closeNumber(strconv.AppendInt(openNumber(dst, ref, row, styleDate), d, 10)), true
		}
	case results.TypeDatetime:
		if v, frac, ok := datetimeSerial(s); ok {
			return appendSerial(dst, ref, row, pick(frac, styleDatetimeFrac, styleDatetime), v), true
		}
	case results.TypeTime:
		if v, frac, ok := timeSerial(s); ok {
			return appendSerial(dst, ref, row, pick(frac, styleTimeFrac, styleTime), v), true
		}
	}

	return dst, false
}

// groupedStyle is the style of a number with decimals digits after the
// point: General unless grouped, and General past maxGroupedDecimals.
func groupedStyle(grouped bool, decimals int) xlsxStyle {
	if !grouped || decimals < 0 || decimals > maxGroupedDecimals {
		return styleDefault
	}

	return styleGrouped + xlsxStyle(decimals)
}

// floatDecimals counts the digits after the point of f's shortest
// decimal form: 1234.5 has 1, 1.5e-07 has 8, 1e+20 has 0.
func floatDecimals(f float64) int {
	var b [32]byte

	e := strconv.AppendFloat(b[:0], f, 'e', -1, 64) // -d.ddde±xx

	i := slices.Index(e, 'e')
	if i < 0 {
		return -1
	}

	exp, err := strconv.Atoi(string(e[i+1:]))
	if err != nil {
		return -1
	}

	frac := 0
	if dot := slices.Index(e[:i], '.'); dot >= 0 {
		frac = i - dot - 1
	}

	return max(frac-exp, 0)
}

func pick(frac bool, yes, no xlsxStyle) xlsxStyle {
	if frac {
		return yes
	}

	return no
}

func boolDigit(b bool) byte {
	if b {
		return '1'
	}

	return '0'
}

func appendCellStart(dst []byte, ref string, row int, s xlsxStyle) []byte {
	dst = append(dst, `<c r="`...)
	dst = append(dst, ref...)
	dst = strconv.AppendInt(dst, int64(row), 10)
	dst = append(dst, '"')

	if s != styleDefault {
		dst = append(dst, ` s="`...)
		dst = strconv.AppendUint(dst, uint64(s), 10)
		dst = append(dst, '"')
	}

	return dst
}

// openNumber starts a number cell; the caller appends the digits and
// calls closeNumber.
func openNumber(dst []byte, ref string, row int, s xlsxStyle) []byte {
	return append(appendCellStart(dst, ref, row, s), "><v>"...)
}

func closeNumber(dst []byte) []byte { return append(dst, "</v></c>"...) }

func appendSerial(dst []byte, ref string, row int, s xlsxStyle, v float64) []byte {
	return closeNumber(strconv.AppendFloat(openNumber(dst, ref, row, s), v, 'f', -1, 64))
}

// appendText writes an inline string. It is never a formula, so text such
// as "=cmd|..." stays inert.
func appendText(dst []byte, ref string, row int, s xlsxStyle, text string, maxChars int) []byte {
	dst = appendCellStart(dst, ref, row, s)
	dst = append(dst, ` t="inlineStr"><is><t xml:space="preserve">`...)
	dst = appendXMLText(dst, text, maxChars)

	return append(dst, "</t></is></c>"...)
}

// intFits reports whether Excel holds v exactly (15 significant digits).
func intFits(v int64) bool { return v > -maxExactInt && v < maxExactInt }

// floatFits reports whether v is a number Excel can store.
func floatFits(f float64) bool {
	a := math.Abs(f)

	return a == 0 || (a >= minExcelFloat && a <= maxExcelFloat)
}

// decimalFits reports whether s is a plain decimal ("-?\d+(\.\d+)?") with
// at most 15 significant digits, counted from the first non-zero digit to
// the last.
func decimalFits(s string) bool {
	s = strings.TrimPrefix(s, "-")
	intPart, fracPart, hasDot := strings.Cut(s, ".")

	if intPart == "" || (hasDot && fracPart == "") || !allDigits(intPart) || !allDigits(fracPart) {
		return false
	}

	digits := strings.Trim(intPart+fracPart, "0")

	return len(digits) <= excelDigits
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

// dateSerial converts "YYYY-MM-DD" to days since 1899-12-30. ok is false
// for malformed input and dates before 1900-03-01.
func dateSerial(s string) (int64, bool) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil || t.Unix() < minSerialUnix {
		return 0, false
	}

	return (t.Unix() - serialEpochUnix) / secondsPerDay, true
}

// datetimeSerial converts "YYYY-MM-DD[T ]hh:mm:ss[.ffffff]" to a serial.
// frac reports a non-zero fractional second.
func datetimeSerial(s string) (serial float64, frac, ok bool) {
	if len(s) > 10 && s[10] == ' ' {
		s = s[:10] + "T" + s[11:]
	}

	t, err := time.Parse("2006-01-02T15:04:05", s)
	if err != nil {
		return 0, false, false
	}

	return timestampSerial(t)
}

// timestampSerial converts t's UTC wall time to a serial. It avoids
// time.Duration, which overflows past 292 years.
func timestampSerial(t time.Time) (serial float64, frac, ok bool) {
	t = t.UTC()

	unix := t.Unix()
	if unix < minSerialUnix {
		return 0, false, false
	}

	d := unix - serialEpochUnix
	days, secs := d/secondsPerDay, d%secondsPerDay
	millis := t.Nanosecond() / 1_000_000 // truncated, never rounded up

	return float64(days) + (float64(secs)*1e3+float64(millis))/millisPerDay, t.Nanosecond() != 0, true
}

// timeSerial converts "hh:mm:ss[.ffffff]" to a fraction of a day in [0, 1).
func timeSerial(s string) (serial float64, frac, ok bool) {
	t, err := time.Parse(time.TimeOnly, s)
	if err != nil {
		return 0, false, false
	}

	secs := t.Hour()*3600 + t.Minute()*60 + t.Second()
	millis := t.Nanosecond() / 1_000_000 // truncated, never rounded up

	return (float64(secs)*1e3 + float64(millis)) / millisPerDay, t.Nanosecond() != 0, true
}

// validXMLRune reports whether r is an XML 1.0 Char.
func validXMLRune(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return true
	case r < 0x20:
		return false
	case r == utf8.RuneError:
		return true // a real U+FFFD; invalid bytes are caught by the decoder's size
	case r >= 0xD800 && r <= 0xDFFF, r == 0xFFFE, r == 0xFFFF:
		return false
	}

	return r <= utf8.MaxRune
}

// nextRune decodes s[i:], mapping invalid UTF-8 and characters XML cannot
// hold to U+FFFD.
func nextRune(s string, i int) (r rune, size int) {
	if c := s[i]; c < utf8.RuneSelf {
		r, size = rune(c), 1
	} else {
		r, size = utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			return invalidXMLChar, 1
		}
	}

	if !validXMLRune(r) {
		return invalidXMLChar, size
	}

	return r, size
}

// utf16Units counts a rune as Excel does (two units above the BMP).
func utf16Units(r rune) int {
	if r >= 0x10000 {
		return 2
	}

	return 1
}

// appendXMLText appends s as XML character data: &, < and > escaped, CR
// as a character reference (a parser would turn a raw one into LF), tab
// and LF literal, and characters outside XML 1.0 as U+FFFD. Past maxChars
// UTF-16 units, it keeps maxChars-1 units and appends "…", never splitting
// a surrogate pair.
func appendXMLText(dst []byte, s string, maxChars int) []byte {
	limit := -1 // no cut

	// UTF-16 units never exceed UTF-8 bytes, so short strings need no count.
	if len(s) > maxChars && textUnits(s, maxChars) > maxChars {
		limit = maxChars - 1
	}

	units := 0

	for i := 0; i < len(s); {
		r, size := nextRune(s, i)
		i += size

		if limit >= 0 {
			units += utf16Units(r)
			if units > limit {
				return utf8.AppendRune(dst, cutMark)
			}
		}

		dst = appendEscapedRune(dst, r, false)
	}

	return dst
}

func textUnits(s string, maxChars int) int {
	n := 0

	for i := 0; i < len(s); {
		r, size := nextRune(s, i)
		i += size
		n += utf16Units(r)

		if n > maxChars {
			return n
		}
	}

	return n
}

func appendEscapedRune(dst []byte, r rune, attr bool) []byte {
	switch r {
	case '&':
		return append(dst, "&amp;"...)
	case '<':
		return append(dst, "&lt;"...)
	case '>':
		return append(dst, "&gt;"...)
	case '\r':
		return append(dst, "&#xD;"...)
	case '"':
		if attr {
			return append(dst, "&quot;"...)
		}
	}

	return utf8.AppendRune(dst, r)
}

// columnName returns the column letters of column i (0 is "A").
func columnName(i int) string {
	var b [4]byte

	n := len(b)

	for i++; i > 0; i = (i - 1) / 26 {
		n--
		b[n] = byte('A' + (i-1)%26)
	}

	return string(b[n:])
}

// Sheet name rules: at most 31 characters, none of : \ / ? * [ ], no
// leading or trailing apostrophe, and "History" is reserved.
const (
	maxSheetNameUnits = 31
	defaultSheetName  = "Results"
)

// sheetName makes s a valid sheet name (unescaped), or "Results".
func sheetName(s string) string {
	var b strings.Builder

	units := 0

	for i := 0; i < len(s); {
		r, size := nextRune(s, i)
		i += size

		switch {
		case strings.ContainsRune(`:\/?*[]`, r):
			r = '_'
		case r < 0x20 || r == invalidXMLChar:
			continue
		}

		if units += utf16Units(r); units > maxSheetNameUnits {
			break
		}

		b.WriteRune(r)
	}

	name := strings.Trim(b.String(), "'")
	if name == "" || strings.EqualFold(name, "History") {
		return defaultSheetName
	}

	return name
}

// appendXMLAttr appends s escaped for a double-quoted attribute.
func appendXMLAttr(dst []byte, s string) []byte {
	for i := 0; i < len(s); {
		r, size := nextRune(s, i)
		i += size
		dst = appendEscapedRune(dst, r, true)
	}

	return dst
}

// Column widths come from the schema alone (rows stream after the header):
// wide enough for the header and the date and time formats.
const (
	minColumnWidth = 8
	maxColumnWidth = 60
)

func columnWidth(c results.Column) int {
	return min(max(utf8.RuneCountInString(c.Name)+2, typeWidth(c.Type), minColumnWidth), maxColumnWidth)
}

// typeWidth is the width of the date and time formats; 0 for other types.
func typeWidth(typ string) int {
	switch typ {
	case results.TypeDate:
		return 12
	case results.TypeTime:
		return 14
	case results.TypeDatetime:
		return 25
	case results.TypeTimestamp:
		return 29
	}

	return 0
}
