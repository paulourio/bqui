package settings

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"
)

// Marker lines around each generated table in docs/settings.md. The table
// of [ui.<name>] sits between "<!-- generated: ui.<name> -->" and
// docEnd; the text around it is written by hand.
const (
	docBegin = "<!-- generated: "
	docEnd   = "<!-- end generated -->"
)

// RenderDoc rewrites the generated tables of docs/settings.md from the [ui]
// schema (go run ./tools/settingsdoc). Each table named by a begin marker
// must have at least one key, and each [ui] table must have a marker, so a
// new table cannot go undocumented.
func RenderDoc(doc string) (string, error) {
	var b strings.Builder

	seen := map[string]bool{}
	rest := doc

	for {
		i := strings.Index(rest, docBegin)
		if i < 0 {
			b.WriteString(rest)

			break
		}

		lineEnd := strings.Index(rest[i:], "-->")
		if lineEnd < 0 {
			return "", fmt.Errorf("settings doc: unterminated marker at %q", rest[i:min(len(rest), i+40)])
		}

		table := strings.TrimSpace(rest[i+len(docBegin) : i+lineEnd])

		end := strings.Index(rest[i:], docEnd)
		if end < 0 {
			return "", fmt.Errorf("settings doc: %s has no %q", table, docEnd)
		}

		rows := docTable(table)
		if rows == "" {
			return "", fmt.Errorf("settings doc: no [ui] keys under %s", table)
		}

		seen[table] = true

		b.WriteString(rest[:i])
		b.WriteString(docBegin)
		b.WriteString(table)
		b.WriteString(" -->\n")
		b.WriteString(rows)
		b.WriteString(docEnd)

		rest = rest[i+end+len(docEnd):]
	}

	for _, s := range uiSettings {
		if !seen[s.Section()] {
			return "", fmt.Errorf("settings doc: no generated table for [%s]", s.Section())
		}
	}

	return b.String(), nil
}

func docTable(table string) string {
	var b strings.Builder

	for _, s := range uiSettings {
		if s.Section() != table {
			continue
		}

		if b.Len() == 0 {
			b.WriteString("| Key | Values | Default | Description |\n|---|---|---|---|\n")
		}

		key := s.Path[len(table)+1:]
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", key, docValues(s), docDefaultOf(s), s.Description)
	}

	return b.String()
}

func docValues(s Setting) string {
	if s.docValues != "" {
		return s.docValues
	}

	switch s.Kind {
	case bqconfig.KindBool:
		return "`true` or `false`"
	case bqconfig.KindEnum:
		quoted := make([]string, len(s.Enum))
		for i, v := range s.Enum {
			quoted[i] = "`" + strconv.Quote(v) + "`"
		}

		return strings.Join(quoted, ", ")
	case bqconfig.KindInt:
		return fmt.Sprintf("whole number from %v to %v", *s.Min, *s.Max)
	case bqconfig.KindFloat:
		return fmt.Sprintf("number from %v to %v", *s.Min, *s.Max)
	case KindIntList:
		return fmt.Sprintf("list of whole numbers from %v to %v, such as `[80, 120]`", *s.Min, *s.Max)
	case bqconfig.KindSize:
		return "a size such as `\"20 GB\"`"
	default:
		return string(s.Kind)
	}
}

// docDefaultOf is the doc's Default column for s.
func docDefaultOf(s Setting) string {
	if s.defaultTitle != "" {
		return s.defaultTitle
	}

	return docDefault(s.Default)
}

func docDefault(v any) string {
	switch d := v.(type) {
	case nil:
		return "none"
	case string:
		return "`" + strconv.Quote(d) + "`"
	case []int64:
		parts := make([]string, len(d))
		for i, n := range d {
			parts[i] = strconv.FormatInt(n, 10)
		}

		return "`[" + strings.Join(parts, ", ") + "]`"
	case []string:
		parts := make([]string, len(d))
		for i, s := range d {
			parts[i] = strconv.Quote(s)
		}

		return "`[" + strings.Join(parts, ", ") + "]`"
	default:
		return fmt.Sprintf("`%v`", d)
	}
}
