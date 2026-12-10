package app

import (
	"maps"
	"strings"
	"unicode"

	"github.com/paulourio/bqui/internal/bq"
)

// Labels bqui adds to the jobs a preview runs (a view's query, or a
// table's LIMIT query without the Storage Read API) and to a partitions
// listing's query.
const (
	LabelOp     = "bqui-op"     // the operation: "preview" or "partitions"
	LabelObject = "bqui-object" // the previewed object, as labelValue writes it

	// maxLabelValue and maxJobLabels are BigQuery's label limits: 63
	// characters per value, 64 labels per job.
	maxLabelValue = 63
	maxJobLabels  = 64
)

// PreviewLabels returns the labels of a preview job of ref: the user's
// (never dropped) plus bqui-op = preview and bqui-object = ref, which
// override user labels with those keys. A key bqui adds is left out when
// the job already holds maxJobLabels labels, bqui-object first, so a
// user file at the limit keeps every label it sets.
func PreviewLabels(user map[string]string, ref bq.TableRef) map[string]string {
	return objectLabels(user, ref, "preview")
}

// objectLabels is PreviewLabels with bqui-op = op.
func objectLabels(user map[string]string, ref bq.TableRef, op string) map[string]string {
	out := make(map[string]string, len(user)+2)
	maps.Copy(out, user)

	for _, l := range [][2]string{{LabelOp, op}, {LabelObject, labelValue(ref.String())}} {
		if _, set := out[l[0]]; set || len(out) < maxJobLabels {
			out[l[0]] = l[1]
		}
	}

	return out
}

// labelValue writes s as a BigQuery label value (labelChars). A value
// over maxLabelValue characters keeps its last ones, where a table ID
// keeps the table's name.
func labelValue(s string) string {
	v := labelChars(s)
	if len(v) > maxLabelValue {
		v = v[len(v)-maxLabelValue:]
	}

	return string(v)
}

// labelChars writes s in the characters a BigQuery label value accepts:
// lowercase (letters without case, such as CJK, stay), digits, "_" and
// "-"; a dot becomes "-" and any other character "_".
func labelChars(s string) []rune {
	var b strings.Builder

	for _, r := range strings.ToLower(s) {
		switch {
		case r == '.':
			b.WriteRune('-')
		case r == '_' || r == '-' || unicode.IsDigit(r) || unicode.IsLetter(r) && !unicode.IsUpper(r) && !unicode.IsTitle(r):
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}

	return []rune(b.String())
}
