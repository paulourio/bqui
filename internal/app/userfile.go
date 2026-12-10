package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/numfmt"
)

// MaxUserFileBytes bounds the user file bqui edits.
const MaxUserFileBytes = 1 << 20

// UserKey is one key bqui sets in the user file: Value is a string or a
// bool.
type UserKey struct {
	Name  string
	Value any
}

// ErrUserFileForm reports a user file that defines the table in a way
// bqui does not edit (dotted keys or an inline table); the user changes
// it by hand.
var ErrUserFileForm = errors.New("the settings file sets these options in a form bqui does not edit; change them in the file")

// bareKey is a TOML bare key; bqui writes only those.
var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ReadUserCurrencySymbol reads [cost] currency_symbol from the user file at
// path: the one symbol bqui writes with every amount it shows, and the
// symbol bqls labels estimates with in a file that sets none. A missing or
// unusable value gives colstyle.DefaultCurrencySymbol; a value bqlang
// accepts but bqui's Currency format cannot write (it has a space, say)
// adds a warning and gives the default too.
func ReadUserCurrencySymbol(path string) (string, []string) {
	fallback := colstyle.DefaultCurrencySymbol
	if path == "" {
		return fallback, nil
	}

	b, err := fsbound.ReadFile(path, MaxUserFileBytes)
	if errors.Is(err, os.ErrNotExist) {
		return fallback, nil
	}

	if err != nil {
		return fallback, []string{"settings file: " + err.Error()}
	}

	// A file that does not decode is reported by the bqlang loader; here
	// it only means no symbol.
	var file struct {
		Cost struct {
			CurrencySymbol *string `toml:"currency_symbol"`
		} `toml:"cost"`
		UI struct {
			Usage struct {
				CurrencySymbol *string `toml:"currency_symbol"`
			} `toml:"usage"`
		} `toml:"ui"`
	}

	if _, decodeErr := toml.Decode(string(b), &file); decodeErr != nil {
		return fallback, nil
	}

	if file.Cost.CurrencySymbol != nil {
		return checkCurrencySymbol(*file.Cost.CurrencySymbol, "[cost]")
	}

	// Before this key moved, the Settings window wrote it under [ui.usage].
	// It still applies, with a warning, until [cost] sets its own.
	if file.UI.Usage.CurrencySymbol != nil {
		sym, warnings := checkCurrencySymbol(*file.UI.Usage.CurrencySymbol, "[ui.usage]")
		warnings = append(warnings, "[ui.usage] currency_symbol moved to [cost] currency_symbol; set it there")

		return sym, warnings
	}

	return fallback, nil
}

// checkCurrencySymbol validates a symbol the user file sets in table (such
// as "[cost]"), and returns it, or the default with a warning that names it.
func checkCurrencySymbol(raw, table string) (string, []string) {
	fallback := colstyle.DefaultCurrencySymbol

	sym, err := bqconfig.NormalizeCurrencySymbol(raw)
	if err != nil {
		return fallback, []string{table + " " + err.Error() + "; using " + fallback}
	}

	if numfmt.Currency(sym).Validate() != nil {
		return fallback, []string{fmt.Sprintf("%s currency_symbol %q: the Currency format takes no spaces; using %s", table, sym, fallback)}
	}

	return sym, nil
}

// SetUserKeys sets keys of one table, such as "ui.compose", in the user
// file at path, and leaves every other line as it is: a key already set
// keeps its place, indentation and trailing comment; a new key goes after
// the table's last key; a missing table is added at the end. The result
// is parsed before it is written, and the file is replaced atomically, so
// a file bqui cannot edit cleanly is never changed.
func SetUserKeys(path, table string, keys []UserKey) error {
	parts := strings.Split(table, ".")
	for _, p := range parts {
		if !bareKey.MatchString(p) {
			return fmt.Errorf("table %q: only bare keys", table)
		}
	}

	if err := EnsureUserConfig(path); err != nil {
		return err
	}

	b, err := fsbound.ReadFile(path, MaxUserFileBytes)
	if err != nil {
		return fmt.Errorf("settings file: %w", err)
	}

	if _, err = toml.Decode(string(b), new(map[string]any)); err != nil {
		return fmt.Errorf("the settings file has an error; fix it first: %w", err)
	}

	out, err := setKeys(string(b), parts, keys)
	if err != nil {
		return err
	}

	if err = checkKeys(string(b), out, parts, keys); err != nil {
		return err
	}

	return replaceFile(path, out)
}

// setKeys edits the text line by line.
func setKeys(text string, table []string, keys []UserKey) (string, error) {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	start, end := findTable(lines, table)
	if start < 0 {
		return appendTable(lines, table, keys)
	}

	lines, err := setInTable(lines, start, end, keys)
	if err != nil {
		return "", err
	}

	return strings.Join(lines, ""), nil
}

// findTable returns the header line of the table and the line where the
// next table starts, or -1 when the table has no header. It tracks TOML
// multi-line strings and brackets so lines inside them are never mistaken
// for table headers.
func findTable(lines, table []string) (start, end int) {
	header := regexp.MustCompile(`^\s*\[\s*` + strings.Join(table, `\s*\.\s*`) + `\s*\]\s*(#.*)?$`)
	anyHeader := regexp.MustCompile(`^\s*\[`)

	start = -1
	var mlQuote byte
	depth := 0

	for i, l := range lines {
		t := strings.TrimRight(l, "\r\n")

		if mlQuote == 0 && depth == 0 {
			if start < 0 {
				if header.MatchString(t) {
					start = i
				}
			} else if anyHeader.MatchString(t) {
				return start, i
			}
		}

		mlQuote, depth, _ = scanTOMLLine(t, mlQuote, depth)
	}

	return start, len(lines)
}

// appendTable adds the table with its keys at the end of the text.
func appendTable(lines, table []string, keys []UserKey) (string, error) {
	var b strings.Builder

	b.WriteString(strings.Join(lines, ""))

	if len(lines) > 0 && !strings.HasSuffix(lines[len(lines)-1], "\n") {
		b.WriteString("\n")
	}

	b.WriteString("\n[" + strings.Join(table, ".") + "]\n")

	for _, k := range keys {
		line, err := keyLine(k)
		if err != nil {
			return "", err
		}

		b.WriteString(line + "\n")
	}

	return b.String(), nil
}

// setInTable replaces the keys set in lines (start, end) and adds the
// others after the table's last key.
func setInTable(lines []string, start, end int, keys []UserKey) ([]string, error) {
	var added []string

	for _, k := range keys {
		line, err := keyLine(k)
		if err != nil {
			return nil, err
		}

		if from, to, indent, comment := findKey(lines, start+1, end, k.Name); from >= 0 {
			eol := lines[to][len(strings.TrimRight(lines[to], "\r\n")):]
			replaced := indent + line + comment + eol
			lines = append(lines[:from], append([]string{replaced}, lines[to+1:]...)...)
			end -= to - from

			continue
		}

		added = append(added, line+"\n")
	}

	if len(added) == 0 {
		return lines, nil
	}

	lastKey := start // the line new keys go after
	var mlQuote byte
	depth := 0

	for i := start + 1; i < end; i++ {
		t := strings.TrimRight(lines[i], "\r\n")
		if mlQuote != 0 || depth > 0 {
			lastKey = i
		} else if s := strings.TrimSpace(t); s != "" && !strings.HasPrefix(s, "#") {
			lastKey = i
		}

		mlQuote, depth, _ = scanTOMLLine(t, mlQuote, depth)
	}

	if !strings.HasSuffix(lines[lastKey], "\n") {
		lines[lastKey] += "\n"
	}

	return append(lines[:lastKey+1], append(added, lines[lastKey+1:]...)...), nil
}

// findKey finds the line span [fromLine, toLine] setting name in lines [from, to),
// with its indentation and any trailing comment after its value.
func findKey(lines []string, from, to int, name string) (fromLine, toLine int, indent, comment string) {
	re := regexp.MustCompile(`^(\s*)` + regexp.QuoteMeta(name) + `\s*=`)

	var mlQuote byte
	depth := 0

	for i := from; i < to; i++ {
		t := strings.TrimRight(lines[i], "\r\n")
		if mlQuote == 0 && depth == 0 {
			if m := re.FindStringSubmatch(lines[i]); m != nil {
				rest := strings.TrimRight(lines[i][len(m[0]):], "\r\n")
				curML, curDepth, cmt := scanTOMLLine(rest, 0, 0)
				endLine := i

				for (curML != 0 || curDepth > 0) && endLine+1 < to {
					endLine++
					curML, curDepth, cmt = scanTOMLLine(strings.TrimRight(lines[endLine], "\r\n"), curML, curDepth)
				}

				return i, endLine, m[1], cmt
			}
		}

		mlQuote, depth, _ = scanTOMLLine(t, mlQuote, depth)
	}

	return -1, -1, "", ""
}

// scanTOMLLine advances TOML multi-line string and bracket/brace nesting state
// across a single line (without trailing newline) and returns any trailing
// "# ..." comment found outside strings.
func scanTOMLLine(line string, mlQuote byte, depth int) (nextML byte, nextDepth int, comment string) {
	nextML, nextDepth = mlQuote, depth

	for i := 0; i < len(line); i++ {
		if nextML != 0 {
			i, nextML = advanceMultilineTOML(line, i, nextML)

			continue
		}

		c := line[i]
		switch {
		case c == '#':
			return nextML, nextDepth, "  " + strings.TrimSpace(line[i:])
		case c == '"' || c == '\'':
			i, nextML = advanceQuotedTOML(line, i, c)
		case c == '[' || c == '{':
			nextDepth++
		case (c == ']' || c == '}') && nextDepth > 0:
			nextDepth--
		}
	}

	return nextML, nextDepth, ""
}

func advanceMultilineTOML(line string, i int, mlQuote byte) (int, byte) {
	if mlQuote == '"' && line[i] == '\\' {
		return i + 1, mlQuote
	}

	if hasTripleQuote(line, i, mlQuote) {
		i += 2
		for extra := 0; extra < 2 && i+1 < len(line) && line[i+1] == mlQuote; extra++ {
			i++
		}

		return i, 0
	}

	return i, mlQuote
}

func advanceQuotedTOML(line string, i int, quote byte) (int, byte) {
	if hasTripleQuote(line, i, quote) {
		return i + 2, quote
	}

	for i++; i < len(line); i++ {
		if quote == '"' && line[i] == '\\' {
			i++

			continue
		}

		if line[i] == quote {
			break
		}
	}

	return i, 0
}

func hasTripleQuote(line string, i int, q byte) bool {
	return line[i] == q && i+2 < len(line) && line[i+1] == q && line[i+2] == q
}

// keyLine renders "name = value" for a bare key.
func keyLine(k UserKey) (string, error) {
	if !bareKey.MatchString(k.Name) {
		return "", fmt.Errorf("key %q: only bare keys", k.Name)
	}

	v, err := tomlValue(k.Value)
	if err != nil {
		return "", err
	}

	return k.Name + " = " + v, nil
}

// tomlValue writes a string or bool as TOML.
func tomlValue(v any) (string, error) {
	switch v := v.(type) {
	case bool:
		return strconv.FormatBool(v), nil
	case string:
		var b strings.Builder

		b.WriteByte('"')

		for _, r := range v {
			switch {
			case r == '"' || r == '\\':
				b.WriteByte('\\')
				b.WriteRune(r)
			case r < 0x20 || r == 0x7f:
				fmt.Fprintf(&b, `\u%04X`, r)
			default:
				b.WriteRune(r)
			}
		}

		b.WriteByte('"')

		return b.String(), nil
	default:
		return "", fmt.Errorf("unsupported value %T", v)
	}
}

// checkKeys parses before and after, confirms each key reads back as set, and
// confirms no other key or table in the document changed.
func checkKeys(before, after string, table []string, keys []UserKey) error {
	var beforeDoc, doc map[string]any
	if _, err := toml.Decode(before, &beforeDoc); err != nil {
		return ErrUserFileForm
	}

	if _, err := toml.Decode(after, &doc); err != nil {
		return ErrUserFileForm
	}

	if !sameExceptTableKeys(beforeDoc, doc, table, keys) {
		return ErrUserFileForm
	}

	return nil
}

func sameExceptTableKeys(beforeDoc, afterDoc map[string]any, table []string, keys []UserKey) bool {
	if len(table) == 0 || !sameSiblingMaps(beforeDoc, afterDoc, table[0]) {
		return false
	}

	seg := table[0]
	afterSub, ok := afterDoc[seg].(map[string]any)
	if !ok {
		return false
	}

	beforeSub, ok := beforeSubMap(beforeDoc, seg)
	if !ok {
		return false
	}

	if len(table) > 1 {
		return sameExceptTableKeys(beforeSub, afterSub, table[1:], keys)
	}

	return sameLeafTable(beforeSub, afterSub, keys)
}

func sameSiblingMaps(a, b map[string]any, skip string) bool {
	for k, av := range a {
		if k != skip && !reflect.DeepEqual(av, b[k]) {
			return false
		}
	}

	for k := range b {
		if k != skip {
			if _, ok := a[k]; !ok {
				return false
			}
		}
	}

	return true
}

func beforeSubMap(doc map[string]any, seg string) (map[string]any, bool) {
	raw, exists := doc[seg]
	if !exists {
		return nil, true
	}

	sub, ok := raw.(map[string]any)

	return sub, ok
}

func sameLeafTable(beforeSub, afterSub map[string]any, keys []UserKey) bool {
	keyVals := make(map[string]any, len(keys))
	for _, k := range keys {
		keyVals[k.Name] = k.Value
	}

	for k, bv := range beforeSub {
		if _, set := keyVals[k]; set {
			continue
		}

		av, exists := afterSub[k]
		if !exists || !reflect.DeepEqual(bv, av) {
			return false
		}
	}

	for k := range afterSub {
		if _, set := keyVals[k]; set {
			continue
		}

		if _, exists := beforeSub[k]; !exists {
			return false
		}
	}

	for _, k := range keys {
		if !reflect.DeepEqual(afterSub[k.Name], k.Value) {
			return false
		}
	}

	return true
}

// replaceFile writes text to a temporary file next to path and renames
// it over path, keeping path's permissions.
func replaceFile(path, text string) error {
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}

	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return fmt.Errorf("settings file: %w", err)
	}

	tmp := f.Name()

	_, err = f.WriteString(text)
	if err == nil {
		err = f.Chmod(mode)
	}

	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err == nil {
		err = os.Rename(tmp, path)
	}

	if err != nil {
		_ = os.Remove(tmp)

		return fmt.Errorf("settings file: %w", err)
	}

	return nil
}
