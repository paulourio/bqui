package settings

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"
)

// FormatValue is a setting's value as its text field shows it: a list
// joined with ", ", nil as "".
func FormatValue(v any) string {
	switch l := v.(type) {
	case nil:
		return ""
	case []any:
		parts := make([]string, len(l))
		for i, x := range l {
			parts[i] = fmt.Sprint(x)
		}

		return strings.Join(parts, ", ")
	case []string:
		return strings.Join(l, ", ")
	case []int64:
		parts := make([]string, len(l))
		for i, x := range l {
			parts[i] = strconv.FormatInt(x, 10)
		}

		return strings.Join(parts, ", ")
	default:
		return fmt.Sprint(v)
	}
}

// ParseValue reads a text field as setting s's kind; an empty field (only
// white space) removes the key. Lists are separated by commas, their
// empty items dropped.
func ParseValue(s Setting, text string) (value any, remove bool, err error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, true, nil
	}

	switch s.Kind {
	case bqconfig.KindInt:
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, false, fmt.Errorf("use a whole number, not %q", text)
		}

		return n, false, nil
	case bqconfig.KindFloat:
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, false, fmt.Errorf("use a number such as 6.25, not %q", text)
		}

		return f, false, nil
	case KindIntList:
		var out []int64

		for _, part := range splitList(text) {
			n, err := strconv.ParseInt(part, 10, 64)
			if err != nil {
				return nil, false, fmt.Errorf("use whole numbers separated by commas, not %q", part)
			}

			out = append(out, n)
		}

		return out, false, nil
	case bqconfig.KindStringList, bqconfig.KindRuleSelectors, bqconfig.KindGlobs:
		return splitList(text), false, nil
	default:
		return text, false, nil
	}
}

// splitList is text's comma-separated items, trimmed, without empty ones.
func splitList(text string) []string {
	var out []string

	for part := range strings.SplitSeq(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}

	return out
}
