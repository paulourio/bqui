package app

import (
	"log/slog"
	"sort"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/plan"
)

// maxStageLitTips bounds the literal tooltips one stage gets; past it,
// numbers show no tooltip.
const maxStageLitTips = 4096

// maxTypeDepth bounds the nesting argType follows through variables and
// calls.
const maxTypeDepth = 8

// litTip is a number in a substep, its Text at [Start, End) of the
// substep, and its decoded tooltip.
type litTip struct {
	Start, End int
	Text, Tip  string
}

// fixedResult are calls whose result has one temporal type.
var fixedResult = map[string]Temporal{
	"date": TemporalDate, "current_date": TemporalDate, "parse_date": TemporalDate, "date_from_unix_date": TemporalDate,
	"timestamp": TemporalTimestamp, "current_timestamp": TemporalTimestamp, "parse_timestamp": TemporalTimestamp,
	"timestamp_seconds": TemporalTimestamp, "timestamp_millis": TemporalTimestamp, "timestamp_micros": TemporalTimestamp,
	"datetime": TemporalDatetime, "current_datetime": TemporalDatetime, "parse_datetime": TemporalDatetime,
	"time": TemporalTime, "current_time": TemporalTime, "parse_time": TemporalTime,
}

// sameAsFirst are calls whose result has their first argument's type.
var sameAsFirst = map[string]bool{
	"date_trunc": true, "datetime_trunc": true, "timestamp_trunc": true, "time_trunc": true,
	"date_add": true, "date_sub": true, "datetime_add": true, "datetime_sub": true,
	"timestamp_add": true, "timestamp_sub": true, "time_add": true, "time_sub": true,
	"min": true, "max": true, "any_value": true, "ifnull": true, "coalesce": true,
}

// literalTips finds the numbers substep compares with a value of a known
// temporal type, and their tooltips, in text order. Each comparison takes
// the type of its first argument that is not a number and types as
// temporal. A stage gets at most maxStageLitTips.
func (sr *StepRender) literalTips(stage int64, substep string) []litTip {
	var out []litTip

	for _, c := range plan.Comparisons(substep) {
		typ := sr.comparedType(stage, c)
		if typ == NotTemporal {
			continue
		}

		for _, a := range c.Args {
			tip, ok := "", false
			if isNumberLit(a.Text) {
				tip, ok = LiteralTip(typ, a.Text)
			}

			if !ok {
				continue
			}

			if sr.litTips[stage] >= maxStageLitTips {
				if sr.litTips[stage] == maxStageLitTips { // once per stage
					sr.litTips[stage]++
					slog.Default().Debug("stage literal tooltips: bound reached; later numbers get none", "stage", stage, "max", maxStageLitTips)
				}

				return sortLits(out)
			}

			sr.litTips[stage]++
			out = append(out, litTip{Start: a.Off, End: a.Off + len(a.Text), Text: a.Text, Tip: tip})
		}
	}

	return sortLits(out)
}

// comparedType is the type of c's first argument that is not a number
// and types as temporal; NotTemporal when none does.
func (sr *StepRender) comparedType(stage int64, c plan.Comparison) Temporal {
	for _, a := range c.Args {
		if isNumberLit(a.Text) {
			continue
		}

		if t := sr.argType(stage, a.Text, 0); t != NotTemporal {
			return t
		}
	}

	return NotTemporal
}

func sortLits(l []litTip) []litTip {
	sort.Slice(l, func(i, j int) bool { return l[i].Start < l[j].Start })

	return l
}

// isNumberLit reports whether s reads -?[0-9]+(\.[0-9]+)?.
func isNumberLit(s string) bool {
	whole, frac, dotted := strings.Cut(strings.TrimPrefix(s, "-"), ".")

	return allDigits(whole) && (!dotted || allDigits(frac))
}

// argType is the temporal type of text, an expression of stage: a lone
// variable's, a CAST's target, a date or time call's result, or what a
// call such as DATE_TRUNC or MAX passes on from its first argument.
//
// Only the call names it knows are parsed, and an operand longer than
// maxTypedBytes is not typed, so typing costs little however long and
// deeply nested the substep's other calls are.
func (sr *StepRender) argType(stage int64, text string, depth int) Temporal {
	text = strings.TrimSpace(text)
	if depth > maxTypeDepth || text == "" || len(text) > maxTypedBytes {
		return NotTemporal
	}

	if v, ok := loneVar(text); ok {
		return sr.varType(stage, v, depth)
	}

	lower := strings.ToLower(callName(text))
	fixed, cast := fixedResult[lower], lower == "cast" || lower == "safe_cast"
	passes := lower == "safe_expr" || sameAsFirst[lower]

	if fixed == NotTemporal && !cast && !passes {
		return NotTemporal
	}

	_, args, ok := plan.SplitCall(text) // text is one call
	switch {
	case !ok:
		return NotTemporal
	case fixed != NotTemporal:
		return fixed
	case len(args) == 0:
		return NotTemporal
	case cast:
		if _, typ, ok := strings.CutLast(strings.ToUpper(args[0]), " AS "); ok {
			return TemporalOf(typ)
		}

		return NotTemporal
	}

	return sr.argType(stage, args[0], depth+1)
}

// maxTypedBytes is the longest operand argType types.
const maxTypedBytes = 1 << 10

// callName is the identifier text starts with when a "(" follows it, ""
// otherwise.
func callName(text string) string {
	i := 0
	for i < len(text) && (text[i] == '_' || text[i] >= 'a' && text[i] <= 'z' || text[i] >= 'A' && text[i] <= 'Z' ||
		i > 0 && text[i] >= '0' && text[i] <= '9') {
		i++
	}

	if i == 0 || i >= len(text) || text[i] != '(' {
		return ""
	}

	return text[:i]
}

// loneVar reads text as one variable, "$" and 1 to plan.MaxVarDigits
// digits.
func loneVar(text string) (int, bool) {
	digits := strings.TrimPrefix(text, "$")
	if len(digits) == len(text) || len(digits) > plan.MaxVarDigits || !allDigits(digits) {
		return 0, false
	}

	v, err := strconv.Atoi(digits)

	return v, err == nil
}

// varType is the temporal type of variable v of stage, from the table
// column or expression it comes from; memoised.
func (sr *StepRender) varType(stage int64, v, depth int) Temporal {
	k := stageVar{stage, v}
	if t, ok := sr.varTypes[k]; ok {
		return t
	}

	sr.varTypes[k] = NotTemporal // a cycle reads as unknown

	t := NotTemporal

	if e := sr.r.Explain(stage, v); e.End == plan.EndDefined && len(e.Hops) > 0 {
		last := e.Hops[len(e.Hops)-1]

		switch d := last.Def; d.Kind {
		case plan.DefColumn:
			if plan.IsTable(d.Source) {
				t = sr.columnType(d.Source, d.Column)
			}
		case plan.DefExpr:
			t = sr.argType(last.Stage, d.Expr, depth+1)
		case plan.DefStageRead, plan.DefOtherRead, plan.DefUnpack:
		}
	}

	sr.varTypes[k] = t

	return t
}

// columnType is the temporal type of column of table: the partition
// pseudo-columns by name, others through sr.types.
func (sr *StepRender) columnType(table, column string) Temporal {
	switch strings.ToUpper(column) {
	case "_PARTITIONTIME":
		return TemporalTimestamp
	case "_PARTITIONDATE":
		return TemporalDate
	}

	if sr.types == nil || column == "" {
		return NotTemporal
	}

	return TemporalOf(sr.types(table, column))
}
