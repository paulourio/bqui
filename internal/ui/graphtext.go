package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/plan"
)

// metricTitle is a highlight metric's name in the graph's Highlight by
// pull-down.
func metricTitle(m plan.Metric) string {
	switch m {
	case plan.MetricDuration:
		return "Duration"
	case plan.MetricRecordsWritten:
		return "Records written"
	case plan.MetricShuffle:
		return "Shuffle output"
	case plan.MetricSpilled:
		return "Spilled to disk"
	case plan.MetricSlot:
	}

	return "Slot time"
}

// metricTitles are the pull-down's titles, in plan.Metrics order.
func metricTitles() []string {
	out := make([]string, len(plan.Metrics))
	for i, m := range plan.Metrics {
		out[i] = metricTitle(m)
	}

	return out
}

// nodeDetail is a stage node's second line: the chosen metric's value
// first, then slot time (or rows, when slot time is the metric).
func nodeDetail(m plan.Metric, st plan.Stage) string {
	slot := msShort(st.SlotMs) + " slot"
	rows := app.CountInt(st.RecordsWritten) + " rows"

	switch m {
	case plan.MetricDuration:
		return msShort(st.DurationMs()) + " · " + slot
	case plan.MetricRecordsWritten:
		return rows + " · " + slot
	case plan.MetricShuffle:
		return app.Bytes(st.ShuffleBytes) + " shuffle · " + slot
	case plan.MetricSpilled:
		return app.Bytes(st.SpilledBytes) + " spilled · " + slot
	case plan.MetricSlot:
	}

	return slot + " · " + rows
}

// msShort is a duration as Exec Details and the graph show it ("87 ms",
// "1.8 s").
func msShort(v int64) string {
	if v < 1000 {
		return strconv.FormatInt(v, 10) + " ms"
	}

	return strconv.FormatFloat((time.Duration(v)*time.Millisecond).Seconds(), 'f', 1, 64) + " s"
}

// edgeLabel is the record count under a node with edges leaving it:
// "164,656 records" (Exec Details' format); "" when unknown.
func edgeLabel(records int64) string {
	if records < 0 {
		return ""
	}

	if records == 1 {
		return "1 record"
	}

	return app.CountInt(records) + " records"
}

// graphMaxPills is the most call pills a node shows; the rest fold into
// a "+n" pill.
const graphMaxPills = 3

// nodePills are the pill texts of a node calling calls: the first
// graphMaxPills, then "+n" for the rest.
func nodePills(calls []string) []string {
	if len(calls) <= graphMaxPills {
		return calls
	}

	out := append([]string(nil), calls[:graphMaxPills]...)

	return append(out, "+"+app.CountInt(int64(len(calls)-graphMaxPills)))
}

// callsTip is a node's tooltip over its pills: every call.
func callsTip(calls []string) string {
	if len(calls) == 0 {
		return ""
	}

	return "Calls " + strings.Join(calls, ", ")
}

// graphMaxNoteStages is the most stage names the calls note lists.
const graphMaxNoteStages = 12

// callsNote is the graph toolbar's note while a call is picked: "Stages
// calling SUM: S00, S01", the names cut after graphMaxNoteStages.
func callsNote(call string, stages []string) string {
	shown := stages
	if len(shown) > graphMaxNoteStages {
		shown = shown[:graphMaxNoteStages]
	}

	note := "Stages calling " + call + ": " + strings.Join(shown, ", ")
	if n := len(stages) - len(shown); n > 0 {
		note += " and " + app.CountInt(int64(n)) + " more"
	}

	return note
}

// tableTip is a data source node's tooltip: its full name and the stage
// that reads it.
func tableTip(t plan.TableNode, reader string) string {
	return t.Name + "\nData source read by " + reader
}

// cutLeft keeps the end of name that fits: "…samples.shakespeare". fits
// reports whether a text fits; it is asked at most about log2(len) + 2
// times.
func cutLeft(name string, fits func(string) bool) string {
	if fits(name) {
		return name
	}

	runes := []rune(name)
	lo, hi := 0, len(runes) // keep runes[hi:]; the answer is in (lo, hi]

	for lo+1 < hi {
		mid := (lo + hi) / 2
		if fits("…" + string(runes[mid:])) {
			hi = mid
		} else {
			lo = mid
		}
	}

	return "…" + string(runes[hi:])
}
