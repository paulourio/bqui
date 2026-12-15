package app

import "strings"

// TrimTrailingSpaces removes trailing ASCII spaces and tabs from each line of
// s, preserving LF (\n) and CRLF (\r\n) line endings. When no line ends with
// a space or tab it returns s without allocating.
func TrimTrailingSpaces(s string) string {
	if !hasTrailingSpaces(s) {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		nl := strings.IndexByte(s[i:], '\n')

		var line, eol string
		if nl < 0 {
			line = s[i:]
			i = len(s)
		} else {
			line = s[i : i+nl]
			eol = "\n"

			if strings.HasSuffix(line, "\r") {
				line = line[:len(line)-1]
				eol = "\r\n"
			}

			i += nl + 1
		}

		b.WriteString(strings.TrimRight(line, " \t"))
		b.WriteString(eol)
	}

	return b.String()
}

func hasTrailingSpaces(s string) bool {
	for i := range len(s) {
		if s[i] == '\n' {
			j := i
			if j > 0 && s[j-1] == '\r' {
				j--
			}

			if j > 0 && (s[j-1] == ' ' || s[j-1] == '\t') {
				return true
			}
		}
	}

	return len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t')
}
