package sqlorder

import (
	"regexp"
	"strings"
)

var plainIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reserved are GoogleSQL's reserved keywords, which must be quoted as
// identifiers.
var reserved = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq(`ALL AND ANY ARRAY AS ASC ASSERT_ROWS_MODIFIED AT BETWEEN BY CASE CAST
		COLLATE CONTAINS CREATE CROSS CUBE CURRENT DEFAULT DEFINE DESC DISTINCT ELSE END ENUM ESCAPE
		EXCEPT EXCLUDE EXISTS EXTRACT FALSE FETCH FOLLOWING FOR FROM FULL GROUP GROUPING GROUPS HASH
		HAVING IF IGNORE IN INNER INTERSECT INTERVAL INTO IS JOIN LATERAL LEFT LIKE LIMIT LOOKUP MERGE
		NATURAL NEW NO NOT NULL NULLS OF ON OR ORDER OUTER OVER PARTITION PRECEDING PROTO QUALIFY RANGE
		RECURSIVE RESPECT RIGHT ROLLUP ROWS SELECT SET SOME STRUCT TABLESAMPLE THEN TO TREAT TRUE
		UNBOUNDED UNION UNNEST USING WHEN WHERE WINDOW WITH WITHIN`) {
		reserved[w] = true
	}
}

// quoteEscapes escapes a name inside backticks: the backslash, the
// backtick and line breaks, which a quoted identifier cannot hold as is.
var quoteEscapes = strings.NewReplacer("\\", "\\\\", "`", "\\`", "\n", "\\n", "\r", "\\r")

// QuoteIdent writes name as a GoogleSQL quoted identifier: in backticks,
// with the backslash, the backtick and line breaks escaped, so GoogleSQL
// reads back name. A dotted name stays one identifier, which BigQuery
// reads as a path (`p.d.t`).
func QuoteIdent(name string) string { return "`" + quoteEscapes.Replace(name) + "`" }

// QuoteName writes one name for SQL as quotePath writes a path's part: as
// is when it is a plain identifier and not a reserved word, else
// `quoted`.
func QuoteName(name string) string { return quotePath([]string{name}) }

// quotePath writes a column path for SQL: each part as is when it is a
// plain identifier and not a reserved word, else `quoted`.
func quotePath(path []string) string {
	parts := make([]string, len(path))

	for i, p := range path {
		if plainIdent.MatchString(p) && !reserved[strings.ToUpper(p)] {
			parts[i] = p
		} else {
			parts[i] = QuoteIdent(p)
		}
	}

	return strings.Join(parts, ".")
}
