package sqlmap

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// normNumber normalizes a numeric literal so that the SQL text and the
// plan's text compare by value: "30", "30.0" and "0x1E" are all "30".
// Text that is not a number comes back unchanged.
func normNumber(s string) string {
	s = strings.TrimSpace(s)

	base := 10
	if hasHexPrefix(s) {
		base = 0
	}

	if i, err := strconv.ParseInt(s, base, 64); err == nil {
		return strconv.FormatInt(i, 10)
	}

	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return s
	}

	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}

	return strconv.FormatFloat(f, 'g', -1, 64)
}

// timestampLayouts are the TIMESTAMP literal forms without a time zone,
// which BigQuery reads as UTC.
var timestampLayouts = []string{
	"2006-01-02", "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05Z07:00", "2006-01-02T15:04:05Z07:00",
	"2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04:05.999999999Z07:00",
}

func hasHexPrefix(s string) bool {
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}

	return strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X")
}

// epochOf is a TIMESTAMP literal's value in seconds since the epoch, as a
// plan's FILTER writes it (1577836800.000000000); text it cannot read
// comes back unchanged.
func epochOf(v string) string {
	for _, l := range timestampLayouts {
		if t, err := time.Parse(l, v); err == nil {
			sec, ns := t.Unix(), t.Nanosecond()
			if ns == 0 {
				return strconv.FormatInt(sec, 10)
			}

			sign := ""
			if sec < 0 {
				sec++
				ns = 1_000_000_000 - ns
				if sec == 0 {
					sign = "-"
				}
			}

			return normNumber(fmt.Sprintf("%s%d.%09d", sign, sec, ns))
		}
	}

	return v
}

// literal is n's value when n is a literal, normalized as the plan side
// normalizes its literals: numbers by value, strings and dates by their
// content, NULL, TRUE and FALSE in upper case.
func (w *walker) literal(n googlesql.ASTNode) (string, bool) {
	switch x := n.(type) {
	case *googlesql.ASTIntLiteral, *googlesql.ASTFloatLiteral:
		return normNumber(w.text(n)), true
	case *googlesql.ASTNumericLiteral:
		return stringOf(x.StringLiteral())
	case *googlesql.ASTBigNumericLiteral:
		return stringOf(x.StringLiteral())
	case *googlesql.ASTStringLiteral:
		s, err := x.StringValue()

		return s, err == nil
	case *googlesql.ASTBooleanLiteral:
		v, err := x.Value()

		return strings.ToUpper(strconv.FormatBool(v)), err == nil
	case *googlesql.ASTNullLiteral:
		return "NULL", true
	case *googlesql.ASTDateOrTimeLiteral:
		v, ok := stringOf(x.StringLiteral())
		if ok && strings.HasPrefix(strings.ToUpper(w.text(n)), "TIMESTAMP") {
			v = epochOf(v)
		}

		return v, ok
	case *googlesql.ASTUnaryExpression:
		return w.negative(x)
	}

	return "", false
}

// negative is the value of -<number>.
func (w *walker) negative(x *googlesql.ASTUnaryExpression) (string, bool) {
	if op, err := x.GetSQLForOperator(); err != nil || op != "-" {
		return "", false
	}

	kids := sqlorder.Children(x)
	if len(kids) != 1 {
		return "", false
	}

	switch kids[0].(type) {
	case *googlesql.ASTIntLiteral, *googlesql.ASTFloatLiteral:
		return normNumber("-" + w.text(kids[0])), true
	}

	return "", false
}

// stringOf is a string literal's value; NUMERIC and DATE literals hold
// one.
func stringOf(s *googlesql.ASTStringLiteral, err error) (string, bool) {
	if err != nil || s == nil {
		return "", false
	}

	v, err := s.StringValue()
	if err != nil {
		return "", false
	}

	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return normNumber(v), true
	}

	return v, true
}
